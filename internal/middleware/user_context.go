package middleware

import (
	"context"
	"net/http"
	"strings"

	"open-ai-gateway/internal/compat"
	"open-ai-gateway/internal/routes"
)

// EndUserIDHeader 标识 gateway client 之下的最终用户，由持有 client key
// 的下游服务设置；网关不做 end-user 鉴权，只做格式校验。
const EndUserIDHeader = "X-User-Id"

// MaxEndUserIDLength 限制 end-user 标识长度，避免无界桶基数。
const MaxEndUserIDLength = 128

type userKey struct{}

// UserContext 解析并严格校验 X-User-Id：合法时写入 request context，
// 非法返回 400 invalid_request_error，缺失时直通。公开路由不解析。
func UserContext(errors ErrorWriter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw := strings.TrimSpace(r.Header.Get(EndUserIDHeader))
			if raw == "" || routes.IsPublicPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			if !ValidEndUserID(raw) {
				SetLogError(r.Context(), "invalid_request_error", nil)
				errors.WriteError(w, compat.InvalidRequest("invalid X-User-Id header", ""))
				return
			}
			SetLogUser(r.Context(), raw)
			r = r.WithContext(WithUser(r.Context(), raw))
			next.ServeHTTP(w, r)
		})
	}
}

func WithUser(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, userKey{}, user)
}

func UserFromContext(ctx context.Context) string {
	user, _ := ctx.Value(userKey{}).(string)
	return user
}

// ValidEndUserID 严格校验 header 路径的 end-user 标识：
// 1-128 个 [A-Za-z0-9._:@-] 字符。
func ValidEndUserID(raw string) bool {
	if raw == "" || len(raw) > MaxEndUserIDLength {
		return false
	}
	for _, ch := range raw {
		if !validEndUserChar(ch) {
			return false
		}
	}
	return true
}

// NormalizeEndUser 规范化请求体 user 字段（OpenAI 协议的自由字符串）：
// trim、非法字符替换为 _、截断到 MaxEndUserIDLength 个字符。
func NormalizeEndUser(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var normalized strings.Builder
	count := 0
	for _, ch := range trimmed {
		if count >= MaxEndUserIDLength {
			break
		}
		if !validEndUserChar(ch) {
			ch = '_'
		}
		normalized.WriteRune(ch)
		count++
	}
	return normalized.String()
}

func validEndUserChar(ch rune) bool {
	switch {
	case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
		return true
	case ch == '.' || ch == '_' || ch == ':' || ch == '@' || ch == '-':
		return true
	default:
		return false
	}
}
