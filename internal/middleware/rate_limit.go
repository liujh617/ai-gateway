package middleware

import (
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"open-ai-gateway/internal/compat"
	"open-ai-gateway/internal/routes"
)

type RateLimiter struct {
	defaultLimit     int
	clientLimits     map[string]int
	defaultUserLimit int
	userLimits       map[string]int
	window           time.Duration
	now              func() time.Time
	observer         RateLimitRejectionObserver

	mu      sync.Mutex
	buckets map[string]bucket

	lastCleanup time.Time
}

type bucket struct {
	start time.Time
	count int
}

type RateLimitRejectionObserver interface {
	ObserveRateLimitRejection(path, client, level string)
}

// RateLimitLevelClient 与 RateLimitLevelUser 是限流拒绝的层级标签。
const (
	RateLimitLevelClient = "client"
	RateLimitLevelUser   = "user"
)

const (
	clientKeyPrefix = "client:"
	userKeyPrefix   = "user:"
)

func NewRateLimiter(requestsPerMinute int) *RateLimiter {
	return NewClientRateLimiter(requestsPerMinute, nil)
}

func NewClientRateLimiter(defaultRequestsPerMinute int, clientLimits map[string]int) *RateLimiter {
	return NewTieredRateLimiter(defaultRequestsPerMinute, clientLimits, 0, nil)
}

// NewTieredRateLimiter 构造带 end-user 级配额的 limiter：
// defaultUserRequestsPerMinute 是全局默认每用户 RPM（0 = 不启用），
// userClientLimits 是 client -> 每用户 RPM 覆盖（显式 0 = 关闭该 client 的 user 级限流）。
func NewTieredRateLimiter(defaultRequestsPerMinute int, clientLimits map[string]int, defaultUserRequestsPerMinute int, userClientLimits map[string]int) *RateLimiter {
	return &RateLimiter{
		defaultLimit:     defaultRequestsPerMinute,
		clientLimits:     copyLimitMap(clientLimits),
		defaultUserLimit: defaultUserRequestsPerMinute,
		userLimits:       copyLimitMap(userClientLimits),
		window:           time.Minute,
		now:              time.Now,
		buckets:          make(map[string]bucket),
	}
}

func copyLimitMap(in map[string]int) map[string]int {
	out := make(map[string]int, len(in))
	for key, limit := range in {
		if key != "" {
			out[key] = limit
		}
	}
	return out
}

func (l *RateLimiter) SetRejectionObserver(observer RateLimitRejectionObserver) {
	if l == nil {
		return
	}
	l.observer = observer
}

func (l *RateLimiter) Middleware(errors ErrorWriter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if routes.IsPublicPath(r.URL.Path) || l == nil {
				next.ServeHTTP(w, r)
				return
			}
			limit := l.limitFor(r)
			if limit > 0 {
				if allowed, retryAfter := l.allow(rateLimitKey(r), limit, l.now()); !allowed {
					l.reject(w, r, errors, retryAfter, RateLimitLevelClient)
					return
				}
			}
			if user := UserFromContext(r.Context()); user != "" {
				if allowed, retryAfter := l.CheckUser(ClientFromContext(r.Context()), user); !allowed {
					l.reject(w, r, errors, retryAfter, RateLimitLevelUser)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (l *RateLimiter) reject(w http.ResponseWriter, r *http.Request, errors ErrorWriter, retryAfter time.Duration, level string) {
	SetLogError(r.Context(), "rate_limit_error", nil)
	l.observeRejection(r, level)
	w.Header().Set("Retry-After", RetryAfterSeconds(retryAfter))
	message := "rate limit exceeded"
	if level == RateLimitLevelUser {
		message = "user rate limit exceeded"
	}
	errors.WriteError(w, compat.RateLimit(message))
}

func (l *RateLimiter) limitFor(r *http.Request) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if client := ClientFromContext(r.Context()); client != "" {
		if limit, ok := l.clientLimits[client]; ok {
			return limit
		}
	}
	return l.defaultLimit
}

// CheckUser 检查 client 下某个 end-user 的限流桶，供 handler 侧
// body user 字段回落路径复用；与 middleware 路径共用同一桶存储。
// 返回是否放行和被违反桶的窗口剩余时间。
func (l *RateLimiter) CheckUser(client, user string) (bool, time.Duration) {
	if l == nil || user == "" {
		return true, 0
	}
	limit := l.limitForUser(client)
	if limit <= 0 {
		return true, 0
	}
	return l.allow(userRateLimitKey(client, user), limit, l.now())
}

func userRateLimitKey(client, user string) string {
	return userKeyPrefix + client + "/" + user
}

func (l *RateLimiter) limitForUser(client string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if limit, ok := l.userLimits[client]; ok {
		return limit
	}
	return l.defaultUserLimit
}

func (l *RateLimiter) allow(key string, limit int, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.pruneExpiredBuckets(now)

	current := l.buckets[key]
	if current.start.IsZero() || now.Sub(current.start) >= l.window {
		l.buckets[key] = bucket{start: now, count: 1}
		return true, 0
	}
	if current.count >= limit {
		return false, current.start.Add(l.window).Sub(now)
	}
	current.count++
	l.buckets[key] = current
	return true, 0
}

func (l *RateLimiter) observeRejection(r *http.Request, level string) {
	if l.observer == nil {
		return
	}
	client := ClientFromContext(r.Context())
	if client == "" {
		client = "unconfigured"
	}
	l.observer.ObserveRateLimitRejection(r.URL.Path, client, level)
}

// RetryAfterSeconds 把窗口剩余时间转换为 Retry-After 头的秒数（向上取整，至少 1）。
func RetryAfterSeconds(duration time.Duration) string {
	seconds := int((duration + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}

func (l *RateLimiter) pruneExpiredBuckets(now time.Time) {
	if !l.lastCleanup.IsZero() && now.Sub(l.lastCleanup) < l.window {
		return
	}
	for key, current := range l.buckets {
		if now.Sub(current.start) >= l.window {
			delete(l.buckets, key)
		}
	}
	l.lastCleanup = now
}

func rateLimitKey(r *http.Request) string {
	if client := ClientFromContext(r.Context()); client != "" {
		return clientKeyPrefix + client
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "anonymous"
}

// RateLimitBucketSnapshot is a point-in-time view of one active rate limit bucket.
type RateLimitBucketSnapshot struct {
	Key             string `json:"key"`    // "client:<name>", "user:<client>/<user>" or raw API key / IP / "anonymous"
	Client          string `json:"client"` // client name when Key has a known prefix, else ""
	User            string `json:"user"`   // end-user name for "user:" buckets, else ""
	Count           int    `json:"count"`
	Limit           int    `json:"limit"`             // effective limit for this key; 0 = unlimited
	Remaining       int    `json:"remaining"`         // limit - count, clamped at 0; -1 when Limit <= 0 (unlimited)
	ResetsInSeconds int    `json:"resets_in_seconds"` // seconds until the window rolls; >= 0
}

// RateLimiterSnapshot is a point-in-time view of the limiter configuration and active buckets.
type RateLimiterSnapshot struct {
	DefaultRequestsPerMinute     int                       `json:"default_requests_per_minute"`
	ClientRequestsPerMinute      map[string]int            `json:"client_requests_per_minute"`
	DefaultUserRequestsPerMinute int                       `json:"default_user_requests_per_minute"`
	UserRequestsPerMinute        map[string]int            `json:"user_requests_per_minute"`
	WindowSeconds                int                       `json:"window_seconds"`
	Buckets                      []RateLimitBucketSnapshot `json:"buckets"`
}

// Snapshot returns the current limiter configuration and all active buckets.
// Returns nil when l is nil.
func (l *RateLimiter) Snapshot() *RateLimiterSnapshot {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	clientLimits := make(map[string]int, len(l.clientLimits))
	for client, limit := range l.clientLimits {
		clientLimits[client] = limit
	}
	userLimits := make(map[string]int, len(l.userLimits))
	for client, limit := range l.userLimits {
		userLimits[client] = limit
	}

	snap := &RateLimiterSnapshot{
		DefaultRequestsPerMinute:     l.defaultLimit,
		ClientRequestsPerMinute:      clientLimits,
		DefaultUserRequestsPerMinute: l.defaultUserLimit,
		UserRequestsPerMinute:        userLimits,
		WindowSeconds:                int(l.window / time.Second),
		Buckets:                      make([]RateLimitBucketSnapshot, 0, len(l.buckets)),
	}
	for key, current := range l.buckets {
		if now.Sub(current.start) >= l.window {
			continue
		}
		entry := RateLimitBucketSnapshot{
			Key:   key,
			Count: current.count,
			Limit: l.limitForKey(key),
		}
		if client, user, ok := splitUserRateLimitKey(key); ok {
			entry.Client = client
			entry.User = user
		} else if strings.HasPrefix(key, clientKeyPrefix) {
			entry.Client = strings.TrimPrefix(key, clientKeyPrefix)
		}
		if entry.Limit > 0 {
			entry.Remaining = entry.Limit - current.count
			if entry.Remaining < 0 {
				entry.Remaining = 0
			}
		} else {
			entry.Remaining = -1
		}
		entry.ResetsInSeconds = int((current.start.Add(l.window).Sub(now) + time.Second - 1) / time.Second)
		if entry.ResetsInSeconds < 0 {
			entry.ResetsInSeconds = 0
		}
		snap.Buckets = append(snap.Buckets, entry)
	}
	sort.Slice(snap.Buckets, func(i, j int) bool { return snap.Buckets[i].Key < snap.Buckets[j].Key })
	return snap
}

// limitForKey returns the effective limit for a bucket key. Callers must hold l.mu.
func (l *RateLimiter) limitForKey(key string) int {
	if client, user, ok := splitUserRateLimitKey(key); ok {
		if limit, found := l.userLimits[client]; found {
			return limit
		}
		_ = user
		return l.defaultUserLimit
	}
	if strings.HasPrefix(key, "client:") {
		if limit, ok := l.clientLimits[strings.TrimPrefix(key, "client:")]; ok {
			return limit
		}
	}
	return l.defaultLimit
}

// splitUserRateLimitKey 拆解 "user:<client>/<user>" 桶 key。
func splitUserRateLimitKey(key string) (client, user string, ok bool) {
	if !strings.HasPrefix(key, userKeyPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(key, userKeyPrefix)
	client, user, found := strings.Cut(rest, "/")
	if !found || client == "" || user == "" {
		return "", "", false
	}
	return client, user, true
}

// SetLimits replaces the default, per-client and per-client-user limits, preserving live buckets.
func (l *RateLimiter) SetLimits(defaultLimit int, clientLimits map[string]int, defaultUserLimit int, userLimits map[string]int) {
	if l == nil {
		return
	}
	limits := make(map[string]int, len(clientLimits))
	for client, limit := range clientLimits {
		if client != "" {
			limits[client] = limit
		}
	}
	users := make(map[string]int, len(userLimits))
	for client, limit := range userLimits {
		if client != "" {
			users[client] = limit
		}
	}
	l.mu.Lock()
	l.defaultLimit = defaultLimit
	l.clientLimits = limits
	l.defaultUserLimit = defaultUserLimit
	l.userLimits = users
	l.mu.Unlock()
}
