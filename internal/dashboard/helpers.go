package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// writeJSON writes JSON response
func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// writeError writes a JSON error response, optionally appending the error detail
func writeError(w http.ResponseWriter, status int, message string, errs ...error) {
	if len(errs) > 0 && errs[0] != nil {
		message = fmt.Sprintf("%s: %v", message, errs[0])
	}
	writeJSON(w, status, map[string]string{
		"error": message,
	})
}

// writeError writes error response
// getCurrentTimestamp returns current timestamp in ISO 8601 format
func getCurrentTimestamp() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// ParsePIIViolationFilter parses query parameters into PIIViolationFilter
func ParsePIIViolationFilter(r *http.Request) *PIIViolationFilter {
	// TODO: Parse from http.Request query parameters
	return &PIIViolationFilter{
		Page: 1,
		Size: 50,
	}
}

// ParseContentSafetyViolationFilter parses query parameters into ContentSafetyViolationFilter
func ParseContentSafetyViolationFilter(r *http.Request) *ContentSafetyViolationFilter {
	// TODO: Parse from http.Request query parameters
	return &ContentSafetyViolationFilter{
		Page: 1,
		Size: 50,
	}
}

// ParseAlertFilter parses query parameters into AlertFilter
func ParseAlertFilter(r *http.Request) *AlertFilter {
	// TODO: Parse from http.Request query parameters
	return &AlertFilter{
		Page: 1,
		Size: 50,
	}
}
