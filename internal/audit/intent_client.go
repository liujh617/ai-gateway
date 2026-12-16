package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type IntentClassification struct {
	LabelID    string  `json:"label_id"`
	Label      string  `json:"label"`
	Confidence float64 `json:"confidence"`
}

type IntentClassifier interface {
	Classify(ctx context.Context, text string) (IntentClassification, error)
}

type SidecarIntentClassifier struct {
	endpoint string
	client   *http.Client
}

type intentClassifyRequest struct {
	Text string `json:"text"`
}

type IntentHTTPError struct {
	StatusCode int
}

func (e *IntentHTTPError) Error() string {
	return fmt.Sprintf("intent classifier returned status %d", e.StatusCode)
}

func NewSidecarIntentClassifier(endpoint string, timeout time.Duration) *SidecarIntentClassifier {
	if timeout <= 0 {
		timeout = 300 * time.Millisecond
	}
	return &SidecarIntentClassifier{
		endpoint: endpoint,
		client:   &http.Client{Timeout: timeout},
	}
}

func (c *SidecarIntentClassifier) Classify(ctx context.Context, text string) (IntentClassification, error) {
	if c == nil || strings.TrimSpace(c.endpoint) == "" {
		return IntentClassification{}, fmt.Errorf("intent classifier endpoint is empty")
	}
	payload, err := json.Marshal(intentClassifyRequest{Text: text})
	if err != nil {
		return IntentClassification{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(payload))
	if err != nil {
		return IntentClassification{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return IntentClassification{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return IntentClassification{}, &IntentHTTPError{StatusCode: resp.StatusCode}
	}
	var result IntentClassification
	decoder := json.NewDecoder(resp.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return IntentClassification{}, err
	}
	if strings.TrimSpace(result.Label) == "" {
		return IntentClassification{}, fmt.Errorf("intent classifier returned empty label")
	}
	return result, nil
}
