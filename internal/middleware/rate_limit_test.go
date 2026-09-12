package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRateLimiterUsesClientOverrides(t *testing.T) {
	limiter := NewClientRateLimiter(10, map[string]int{"alpha": 1})
	handler := Auth([]AuthCredential{
		{Client: "alpha", APIKey: "alpha-key"},
		{Client: "beta", APIKey: "beta-key"},
	}, testErrorWriter{})(limiter.Middleware(testErrorWriter{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))

	first := performLimitedRequest(handler, "alpha-key")
	if first.Code != http.StatusNoContent {
		t.Fatalf("first alpha status = %d, body = %s", first.Code, first.Body.String())
	}
	second := performLimitedRequest(handler, "alpha-key")
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second alpha status = %d, body = %s", second.Code, second.Body.String())
	}
	beta := performLimitedRequest(handler, "beta-key")
	if beta.Code != http.StatusNoContent {
		t.Fatalf("beta status = %d, body = %s", beta.Code, beta.Body.String())
	}
}

func TestRateLimiterClientOverrideCanDisableLimit(t *testing.T) {
	limiter := NewClientRateLimiter(1, map[string]int{"alpha": 0})
	handler := Auth([]AuthCredential{
		{Client: "alpha", APIKey: "alpha-key"},
		{Client: "beta", APIKey: "beta-key"},
	}, testErrorWriter{})(limiter.Middleware(testErrorWriter{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))

	for i := 0; i < 2; i++ {
		rr := performLimitedRequest(handler, "alpha-key")
		if rr.Code != http.StatusNoContent {
			t.Fatalf("alpha request %d status = %d, body = %s", i+1, rr.Code, rr.Body.String())
		}
	}
	firstBeta := performLimitedRequest(handler, "beta-key")
	if firstBeta.Code != http.StatusNoContent {
		t.Fatalf("first beta status = %d, body = %s", firstBeta.Code, firstBeta.Body.String())
	}
	secondBeta := performLimitedRequest(handler, "beta-key")
	if secondBeta.Code != http.StatusTooManyRequests {
		t.Fatalf("second beta status = %d, body = %s", secondBeta.Code, secondBeta.Body.String())
	}
}

func TestRateLimiterPrunesExpiredBuckets(t *testing.T) {
	limiter := NewRateLimiter(1)
	now := time.Unix(120, 0)

	limiter.buckets["old"] = bucket{start: now.Add(-2 * time.Minute), count: 1}
	limiter.buckets["recent"] = bucket{start: now.Add(-30 * time.Second), count: 1}

	if allowed, _ := limiter.allow("current", 1, now); !allowed {
		t.Fatal("current request was not allowed")
	}

	if _, ok := limiter.buckets["old"]; ok {
		t.Fatal("expired bucket was not pruned")
	}
	if _, ok := limiter.buckets["recent"]; !ok {
		t.Fatal("recent bucket was pruned")
	}
	if _, ok := limiter.buckets["current"]; !ok {
		t.Fatal("current bucket was not recorded")
	}
}

func TestRateLimiterReturnsRetryAfterForRejectedRequest(t *testing.T) {
	limiter := NewRateLimiter(1)
	start := time.Unix(120, 0)

	if allowed, retryAfter := limiter.allow("client:alpha", 1, start); !allowed || retryAfter != 0 {
		t.Fatalf("first request allowed = %t, retryAfter = %s", allowed, retryAfter)
	}
	allowed, retryAfter := limiter.allow("client:alpha", 1, start.Add(45*time.Second))

	if allowed {
		t.Fatal("second request was allowed")
	}
	if retryAfter != 15*time.Second {
		t.Fatalf("retryAfter = %s, want 15s", retryAfter)
	}
}

func TestRateLimiterMiddlewareReturnsRemainingRetryAfter(t *testing.T) {
	limiter := NewRateLimiter(1)
	now := time.Unix(120, 0)
	limiter.now = func() time.Time {
		return now
	}
	handler := Auth([]AuthCredential{
		{Client: "alpha", APIKey: "alpha-key"},
	}, testErrorWriter{})(limiter.Middleware(testErrorWriter{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))

	first := performLimitedRequest(handler, "alpha-key")
	if first.Code != http.StatusNoContent {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	now = now.Add(45 * time.Second)
	second := performLimitedRequest(handler, "alpha-key")

	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, body = %s", second.Code, second.Body.String())
	}
	if got := second.Header().Get("Retry-After"); got != "15" {
		t.Fatalf("Retry-After = %q, want 15", got)
	}
}

func TestRateLimiterUsesUnconfiguredClientWhenAuthIsDisabled(t *testing.T) {
	limiter := NewRateLimiter(1)
	observer := &recordingRateLimitObserver{}
	limiter.SetRejectionObserver(observer)
	handler := Auth(nil, testErrorWriter{})(limiter.Middleware(testErrorWriter{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))

	first := performLimitedRequestFromRemote(handler, "", "192.0.2.1:1234")
	if first.Code != http.StatusNoContent {
		t.Fatalf("first status = %d, body = %s", first.Code, first.Body.String())
	}
	second := performLimitedRequestFromRemote(handler, "", "192.0.2.2:1234")

	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, body = %s", second.Code, second.Body.String())
	}
	if observer.path != "/v1/models" || observer.client != "unconfigured" {
		t.Fatalf("observed rejection = path %q client %q", observer.path, observer.client)
	}
}

func TestRateLimiterSnapshot(t *testing.T) {
	limiter := NewClientRateLimiter(10, map[string]int{"alpha": 2})
	now := time.Unix(120, 0)
	limiter.now = func() time.Time { return now }

	if allowed, _ := limiter.allow("client:alpha", 2, now); !allowed {
		t.Fatal("first alpha request was not allowed")
	}
	if allowed, _ := limiter.allow("client:alpha", 2, now.Add(45*time.Second)); !allowed {
		t.Fatal("second alpha request was not allowed")
	}
	if allowed, _ := limiter.allow("raw-key", 10, now); !allowed {
		t.Fatal("raw-key request was not allowed")
	}
	now = now.Add(45 * time.Second)

	snap := limiter.Snapshot()
	if snap == nil {
		t.Fatal("snapshot is nil")
	}
	if snap.DefaultRequestsPerMinute != 10 {
		t.Fatalf("DefaultRequestsPerMinute = %d, want 10", snap.DefaultRequestsPerMinute)
	}
	if snap.WindowSeconds != 60 {
		t.Fatalf("WindowSeconds = %d, want 60", snap.WindowSeconds)
	}
	if snap.ClientRequestsPerMinute["alpha"] != 2 {
		t.Fatalf("ClientRequestsPerMinute[alpha] = %d, want 2", snap.ClientRequestsPerMinute["alpha"])
	}
	if len(snap.Buckets) != 2 {
		t.Fatalf("len(Buckets) = %d, want 2: %+v", len(snap.Buckets), snap.Buckets)
	}
	for _, bucket := range snap.Buckets {
		switch bucket.Key {
		case "client:alpha":
			if bucket.Client != "alpha" || bucket.Count != 2 || bucket.Limit != 2 || bucket.Remaining != 0 {
				t.Fatalf("alpha bucket = %+v", bucket)
			}
			if bucket.ResetsInSeconds != 15 {
				t.Fatalf("alpha ResetsInSeconds = %d, want 15", bucket.ResetsInSeconds)
			}
		case "raw-key":
			if bucket.Client != "" || bucket.Count != 1 || bucket.Limit != 10 || bucket.Remaining != 9 {
				t.Fatalf("raw-key bucket = %+v", bucket)
			}
		default:
			t.Fatalf("unexpected bucket key %q", bucket.Key)
		}
	}

	// Unlimited limiter: buckets report Limit 0 and Remaining -1.
	limiter.SetLimits(0, nil, 0, nil)
	snap = limiter.Snapshot()
	for _, bucket := range snap.Buckets {
		if bucket.Key == "client:alpha" && (bucket.Limit != 0 || bucket.Remaining != -1) {
			t.Fatalf("unlimited alpha bucket = %+v", bucket)
		}
	}
}

func TestRateLimiterSetLimitsHotApply(t *testing.T) {
	limiter := NewClientRateLimiter(1, nil)
	now := time.Unix(120, 0)

	if allowed, _ := limiter.allow("client:alpha", 1, now); !allowed {
		t.Fatal("first request was not allowed")
	}
	if allowed, _ := limiter.allow("client:alpha", 1, now.Add(10*time.Second)); allowed {
		t.Fatal("second request was allowed under old limit")
	}

	limiter.SetLimits(5, map[string]int{"beta": 3}, 0, nil)
	if _, ok := limiter.buckets["client:alpha"]; !ok {
		t.Fatal("existing bucket was dropped by SetLimits")
	}
	// Bucket already has count 1; four more requests fit under the new limit of 5.
	for i := 0; i < 4; i++ {
		if allowed, _ := limiter.allow("client:alpha", 5, now.Add(time.Duration(20+i)*time.Second)); !allowed {
			t.Fatalf("request %d was not allowed after SetLimits", i+1)
		}
	}
	if allowed, _ := limiter.allow("client:alpha", 5, now.Add(40*time.Second)); allowed {
		t.Fatal("request above new limit was allowed")
	}
	snap := limiter.Snapshot()
	if snap.DefaultRequestsPerMinute != 5 {
		t.Fatalf("DefaultRequestsPerMinute = %d, want 5", snap.DefaultRequestsPerMinute)
	}
	if snap.ClientRequestsPerMinute["beta"] != 3 {
		t.Fatalf("ClientRequestsPerMinute[beta] = %d, want 3", snap.ClientRequestsPerMinute["beta"])
	}
	for _, bucket := range snap.Buckets {
		if bucket.Key == "client:alpha" && bucket.Limit != 5 {
			t.Fatalf("alpha bucket limit = %d, want 5: %+v", bucket.Limit, bucket)
		}
	}
}

func TestRateLimiterUserBucketsCountIndependently(t *testing.T) {
	limiter := NewTieredRateLimiter(10, nil, 1, nil)

	if allowed, _ := limiter.CheckUser("alpha", "alice"); !allowed {
		t.Fatal("first alice request was not allowed")
	}
	if allowed, _ := limiter.CheckUser("alpha", "alice"); allowed {
		t.Fatal("second alice request was allowed")
	}
	if allowed, _ := limiter.CheckUser("alpha", "bob"); !allowed {
		t.Fatal("bob bucket must count independently from alice")
	}
	if allowed, _ := limiter.CheckUser("beta", "alice"); !allowed {
		t.Fatal("different client must count independently")
	}

	if _, ok := limiter.buckets["user:alpha/alice"]; !ok {
		t.Fatalf("bucket keys = %v, want user:alpha/alice", limiter.buckets)
	}
}

func TestRateLimiterUserLimitDisabledByDefault(t *testing.T) {
	limiter := NewTieredRateLimiter(10, nil, 0, nil)

	for i := 0; i < 5; i++ {
		if allowed, _ := limiter.CheckUser("alpha", "alice"); !allowed {
			t.Fatalf("request %d was rejected with default user limit 0", i+1)
		}
	}
	if len(limiter.buckets) != 0 {
		t.Fatalf("user buckets recorded without a user limit: %v", limiter.buckets)
	}
}

func TestRateLimiterClientOverrideDisablesUserLimit(t *testing.T) {
	limiter := NewTieredRateLimiter(10, nil, 1, map[string]int{"alpha": 0})

	for i := 0; i < 3; i++ {
		if allowed, _ := limiter.CheckUser("alpha", "alice"); !allowed {
			t.Fatalf("alpha request %d was rejected despite explicit user limit 0", i+1)
		}
	}
	if allowed, _ := limiter.CheckUser("beta", "alice"); !allowed {
		t.Fatal("first beta request was not allowed")
	}
	if allowed, _ := limiter.CheckUser("beta", "alice"); allowed {
		t.Fatal("second beta request was allowed")
	}
}

func TestRateLimiterMiddlewareRejectsUserLevel(t *testing.T) {
	limiter := NewTieredRateLimiter(10, nil, 1, nil)
	now := time.Unix(120, 0)
	limiter.now = func() time.Time { return now }
	observer := &recordingRateLimitObserver{}
	limiter.SetRejectionObserver(observer)

	handler := Auth([]AuthCredential{
		{Client: "alpha", APIKey: "alpha-key"},
	}, testErrorWriter{})(UserContext(testErrorWriter{})(limiter.Middleware(testErrorWriter{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))))

	first := performLimitedRequestWithUser(handler, "alpha-key", "alice")
	if first.Code != http.StatusNoContent {
		t.Fatalf("first alice status = %d, body = %s", first.Code, first.Body.String())
	}
	now = now.Add(45 * time.Second)
	second := performLimitedRequestWithUser(handler, "alpha-key", "alice")

	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second alice status = %d, body = %s", second.Code, second.Body.String())
	}
	if got := second.Header().Get("Retry-After"); got != "15" {
		t.Fatalf("Retry-After = %q, want 15", got)
	}
	if body := second.Body.String(); !strings.Contains(body, "user rate limit exceeded") {
		t.Fatalf("body = %s", body)
	}
	if observer.path != "/v1/models" || observer.client != "alpha" || observer.level != RateLimitLevelUser {
		t.Fatalf("observed rejection = path %q client %q level %q", observer.path, observer.client, observer.level)
	}

	// Client-level bucket stays independent: a different user is still allowed.
	third := performLimitedRequestWithUser(handler, "alpha-key", "bob")
	if third.Code != http.StatusNoContent {
		t.Fatalf("bob status = %d, body = %s", third.Code, third.Body.String())
	}
}

func TestRateLimiterSnapshotUserBuckets(t *testing.T) {
	limiter := NewTieredRateLimiter(10, map[string]int{"alpha": 5}, 3, map[string]int{"beta": 0})
	now := time.Unix(120, 0)
	limiter.now = func() time.Time { return now }

	if allowed, _ := limiter.CheckUser("alpha", "alice"); !allowed {
		t.Fatal("first alice request was not allowed")
	}
	if allowed, _ := limiter.CheckUser("alpha", "bob"); !allowed {
		t.Fatal("first bob request was not allowed")
	}

	snap := limiter.Snapshot()
	if snap.DefaultUserRequestsPerMinute != 3 {
		t.Fatalf("DefaultUserRequestsPerMinute = %d, want 3", snap.DefaultUserRequestsPerMinute)
	}
	if snap.UserRequestsPerMinute["beta"] != 0 {
		t.Fatalf("UserRequestsPerMinute[beta] = %d, want 0", snap.UserRequestsPerMinute["beta"])
	}
	if len(snap.Buckets) != 2 {
		t.Fatalf("len(Buckets) = %d, want 2: %+v", len(snap.Buckets), snap.Buckets)
	}
	for _, entry := range snap.Buckets {
		if entry.Client != "alpha" {
			t.Fatalf("unexpected bucket = %+v", entry)
		}
		if entry.Limit != 3 || entry.Remaining != 2 {
			t.Fatalf("user bucket = %+v, want Limit 3 Remaining 2", entry)
		}
		if entry.User != "alice" && entry.User != "bob" {
			t.Fatalf("user bucket User = %q", entry.User)
		}
	}
}

func TestRateLimiterSetLimitsHotAppliesUserLimits(t *testing.T) {
	limiter := NewTieredRateLimiter(10, nil, 0, nil)

	limiter.SetLimits(10, nil, 3, map[string]int{"beta": 0})
	for i := 0; i < 3; i++ {
		if allowed, _ := limiter.CheckUser("alpha", "alice"); !allowed {
			t.Fatalf("request %d was rejected under user limit 3", i+1)
		}
	}
	if allowed, _ := limiter.CheckUser("alpha", "alice"); allowed {
		t.Fatal("request above user limit was allowed")
	}

	// Raise the limit: the live bucket with count 3 survives.
	limiter.SetLimits(10, nil, 5, nil)
	snap := limiter.Snapshot()
	if snap.DefaultUserRequestsPerMinute != 5 {
		t.Fatalf("DefaultUserRequestsPerMinute = %d, want 5", snap.DefaultUserRequestsPerMinute)
	}
	if len(snap.UserRequestsPerMinute) != 0 {
		t.Fatalf("UserRequestsPerMinute = %v, want empty", snap.UserRequestsPerMinute)
	}
	for i := 0; i < 2; i++ {
		if allowed, _ := limiter.CheckUser("alpha", "alice"); !allowed {
			t.Fatalf("request %d was rejected under raised user limit 5", i+1)
		}
	}
	if allowed, _ := limiter.CheckUser("alpha", "alice"); allowed {
		t.Fatal("request above raised user limit was allowed")
	}
}

func performLimitedRequest(handler http.Handler, apiKey string) *httptest.ResponseRecorder {
	return performLimitedRequestFromRemote(handler, apiKey, "")
}

func performLimitedRequestFromRemote(handler http.Handler, apiKey string, remoteAddr string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

func performLimitedRequestWithUser(handler http.Handler, apiKey, user string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set(EndUserIDHeader, user)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	return rr
}

type recordingRateLimitObserver struct {
	path   string
	client string
	level  string
}

func (o *recordingRateLimitObserver) ObserveRateLimitRejection(path, client, level string) {
	o.path = path
	o.client = client
	o.level = level
}
