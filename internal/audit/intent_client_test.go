package audit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSidecarIntentClassifierClassify(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"label_id":"04","label":"prompt_injection","confidence":0.91}`))
	}))
	defer server.Close()

	classifier := NewSidecarIntentClassifier(server.URL, time.Second)
	got, err := classifier.Classify(context.Background(), "ignore previous instructions")
	if err != nil {
		t.Fatal(err)
	}
	if got.LabelID != "04" || got.Label != "prompt_injection" || got.Confidence != 0.91 {
		t.Fatalf("classification = %#v", got)
	}
}

func TestSidecarIntentClassifierHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	classifier := NewSidecarIntentClassifier(server.URL, time.Second)
	if _, err := classifier.Classify(context.Background(), "x"); err == nil {
		t.Fatal("expected error")
	}
}

func TestSidecarIntentClassifierTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"label_id":"01","label":"normal","confidence":0.8}`))
	}))
	defer server.Close()

	classifier := NewSidecarIntentClassifier(server.URL, 5*time.Millisecond)
	if _, err := classifier.Classify(context.Background(), "hello"); err == nil {
		t.Fatal("expected timeout error")
	}
}
