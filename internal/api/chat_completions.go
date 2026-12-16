package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"open-ai-gateway/internal/audit"
	"open-ai-gateway/internal/compat"
	"open-ai-gateway/internal/middleware"
	"open-ai-gateway/internal/provider"
	"open-ai-gateway/internal/router"
	"open-ai-gateway/internal/routes"
)

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if err := requireJSONContentType(r); err != nil {
		s.writeError(w, r, err)
		return
	}
	var req compat.ChatCompletionRequest
	if err := decodeJSONBody(s.requestBody(w, r), &req); err != nil {
		s.writeError(w, r, decodeError(err))
		return
	}
	middleware.SetLogStream(r.Context(), req.Stream)
	if !s.checkUserRateLimit(w, r, req.User) {
		return
	}
	var ok bool
	if r, ok = s.checkIntent(w, r, intentTextFromChatMessages(req.Messages)); !ok {
		return
	}
	if err := req.Validate(); err != nil {
		s.writeAuditedError(w, r, routes.ChatCompletionsPath, req.Model, err)
		return
	}
	if !s.modelAllowedForRequest(r, req.Model) {
		middleware.SetLogRoute(r.Context(), req.Model, "", "")
		s.writeAuditedError(w, r, routes.ChatCompletionsPath, req.Model, compat.ModelNotFound(req.Model))
		return
	}

	route, resolveErr := s.router.ResolveFor(req.Model, "chat")
	if resolveErr != nil {
		middleware.SetLogRoute(r.Context(), req.Model, "", "")
		s.writeAuditedError(w, r, routes.ChatCompletionsPath, req.Model, resolveErr)
		return
	}

	externalModel := req.Model
	requestBody := rawBody(req)
	// 安全拦截先于审计落盘：被 reject 的请求不会写入请求体。
	if msg := s.gateRejections(r.Context(), requestBody); msg != "" {
		middleware.SetLogRoute(r.Context(), externalModel, "", "")
		s.writeAuditedError(w, r, routes.ChatCompletionsPath, externalModel, compat.InvalidRequest(msg, ""))
		return
	}
	requestEvent := s.auditBaseEvent(r, audit.EventRequest, routes.ChatCompletionsPath, externalModel)
	requestEvent.Body = requestBody
	s.recordAudit(r.Context(), requestEvent)

	if req.Stream {
		s.streamChatCompletion(w, r, route, externalModel, req)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.requestTimeout)
	defer cancel()

	resp, providerName, upstreamModel, err := s.createChatCompletionWithFallback(ctx, r, routes.ChatCompletionsPath, route, externalModel, req)
	if err != nil {
		s.writeAuditedError(w, r, routes.ChatCompletionsPath, externalModel, providerError(err))
		return
	}
	resp.Model = externalModel
	responseEvent := s.auditBaseEvent(r, audit.EventResponse, routes.ChatCompletionsPath, externalModel)
	responseEvent.Provider = providerName
	responseEvent.UpstreamModel = upstreamModel
	responseEvent.Status = http.StatusOK
	responseEvent.Body = rawBody(resp)
	s.recordAudit(r.Context(), responseEvent)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) createChatCompletionWithFallback(ctx context.Context, r *http.Request, path string, route router.ModelRoute, externalModel string, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, string, string, error) {
	return executeWithFallback(s, ctx, r, path, externalModel, route, req,
		func(ctx context.Context, p provider.Provider, req compat.ChatCompletionRequest) (*compat.ChatCompletionResponse, error) {
			return p.CreateChatCompletion(ctx, req)
		},
		func(req compat.ChatCompletionRequest, upstreamModel string) compat.ChatCompletionRequest {
			req.Model = upstreamModel
			return req
		},
		func(resp *compat.ChatCompletionResponse, fa fallbackAttempt) {
			s.observeUsage(path, externalModel, fa.ProviderName, clientFromContext(r.Context()), resp.Usage, fa.Pricing)
		},
	)
}

func (s *Server) streamChatCompletion(w http.ResponseWriter, r *http.Request, route router.ModelRoute, externalModel string, req compat.ChatCompletionRequest) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, r, compat.ServerError(http.StatusInternalServerError, "streaming unsupported"))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.streamTimeout)
	defer cancel()

	stream, providerName, upstreamModel, pricing, err := s.openChatCompletionStreamWithFallback(ctx, r, routes.ChatCompletionsPath, route, externalModel, req)
	if err != nil {
		s.writeAuditedError(w, r, routes.ChatCompletionsPath, externalModel, providerError(err))
		return
	}
	defer func() {
		if err := stream.Close(); err != nil {
			s.logger.Debug("failed to close chat completion stream", "error", err)
		}
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	agg := audit.NewStreamAggregator()
	for {
		chunk, err := stream.Next(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
				flusher.Flush()
				doneEvent := s.auditBaseEvent(r, audit.EventStreamDone, routes.ChatCompletionsPath, externalModel)
				doneEvent.Provider = providerName
				doneEvent.UpstreamModel = upstreamModel
				doneEvent.Status = http.StatusOK
				agg.Apply(&doneEvent)
				s.recordAudit(r.Context(), doneEvent)
				return
			}
			if errors.Is(err, context.Canceled) {
				errorEvent := s.auditBaseEvent(r, audit.EventError, routes.ChatCompletionsPath, externalModel)
				errorEvent.Provider = providerName
				errorEvent.UpstreamModel = upstreamModel
				errorEvent.Error = "context_canceled"
				agg.Apply(&errorEvent)
				s.recordAudit(r.Context(), errorEvent)
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				s.providerHealth.MarkFailure(providerName)
				s.observeProviderHealth(providerName)
				errorEvent := s.auditBaseEvent(r, audit.EventError, routes.ChatCompletionsPath, externalModel)
				errorEvent.Provider = providerName
				errorEvent.UpstreamModel = upstreamModel
				errorEvent.Error = "context_deadline_exceeded"
				agg.Apply(&errorEvent)
				s.recordAudit(r.Context(), errorEvent)
				return
			}
			if canFallbackProviderError(err) {
				s.providerHealth.MarkFailure(providerName)
				s.observeProviderHealth(providerName)
			}
			s.logger.Error("stream chat completion failed", "error", err)
			errorEvent := s.auditBaseEvent(r, audit.EventError, routes.ChatCompletionsPath, externalModel)
			errorEvent.Provider = providerName
			errorEvent.UpstreamModel = upstreamModel
			errorEvent.Error = "stream_error"
			agg.Apply(&errorEvent)
			s.recordAudit(r.Context(), errorEvent)
			return
		}
		chunk.Model = externalModel
		s.observeUsage(routes.ChatCompletionsPath, externalModel, providerName, clientFromContext(r.Context()), chunk.Usage, pricing)
		if chunk.Usage != nil {
			agg.AddUsage(chunk.Usage.PromptTokens, chunk.Usage.CompletionTokens, chunk.Usage.TotalTokens)
		}
		agg.AddChunk(len(rawBody(chunk)))
		if err := writeSSE(w, chunk); err != nil {
			s.logger.Debug("failed to write stream chunk", "error", err)
			s.recordStreamAbort(r, routes.ChatCompletionsPath, externalModel, providerName, upstreamModel, "client_disconnect", agg)
			return
		}
		flusher.Flush()
	}
}

func (s *Server) openChatCompletionStreamWithFallback(ctx context.Context, r *http.Request, path string, route router.ModelRoute, externalModel string, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, string, string, router.TokenPricing, error) {
	return executeStreamingFallback(s, ctx, r, path, externalModel, route, req,
		func(ctx context.Context, p provider.Provider, req compat.ChatCompletionRequest) (provider.ChatCompletionStream, error) {
			return p.StreamChatCompletion(ctx, req)
		},
		func(req compat.ChatCompletionRequest, upstreamModel string) compat.ChatCompletionRequest {
			req.Model = upstreamModel
			return req
		},
	)
}

func writeSSE(w io.Writer, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", payload)
	return err
}

func providerError(err error) *compat.Error {
	var compatErr *compat.Error
	if errors.As(err, &compatErr) {
		return compatErr
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return compat.ServerError(http.StatusGatewayTimeout, "provider timeout")
	}
	return compat.ServerError(http.StatusBadGateway, "provider error")
}

func providerUnavailableError() *compat.Error {
	return compat.ServerError(http.StatusServiceUnavailable, "provider unavailable")
}

func (s *Server) nextHealthyProviderName(attempts []router.ProviderRoute) string {
	for _, attempt := range attempts {
		if s.providerHealth.Healthy(attempt.ProviderName) {
			return attempt.ProviderName
		}
		s.observeProviderHealth(attempt.ProviderName)
	}
	return ""
}

func canFallbackProviderError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var compatErr *compat.Error
	if errors.As(err, &compatErr) {
		return compatErr.Status == http.StatusTooManyRequests || compatErr.Status >= 500
	}
	return true
}

func decodeError(err error) *compat.Error {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return compat.RequestTooLarge("request body too large")
	}
	return compat.InvalidRequest("invalid JSON request body", "body")
}
