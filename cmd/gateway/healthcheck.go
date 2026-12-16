package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultHealthcheckTimeout = 2 * time.Second

func shouldHealthcheck(args []string) bool {
	return len(args) > 1 && args[1] == "healthcheck"
}

func runHealthcheckCommand(rawURL, addrEnv string) error {
	target, err := resolveHealthcheckURL(rawURL, addrEnv)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultHealthcheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("build healthcheck request: %w", err)
	}
	client := &http.Client{Timeout: defaultHealthcheckTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", target, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d from %s", resp.StatusCode, target)
	}
	return nil
}

func resolveHealthcheckURL(rawURL, addrEnv string) (string, error) {
	if rawURL = strings.TrimSpace(rawURL); rawURL != "" {
		parsed, err := url.Parse(rawURL)
		if err != nil {
			return "", fmt.Errorf("GATEWAY_HEALTHCHECK_URL is invalid: %w", err)
		}
		if parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return "", fmt.Errorf("GATEWAY_HEALTHCHECK_URL must use http or https with a host")
		}
		return rawURL, nil
	}

	addr := strings.TrimSpace(addrEnv)
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("GATEWAY_ADDR is invalid: %w", err)
	}
	host = strings.Trim(host, "[]")
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}
