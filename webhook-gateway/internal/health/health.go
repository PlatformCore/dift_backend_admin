// Package health provides /healthz and /readyz handlers.
package health

import (
	"encoding/json"
	"net/http"
	"time"

	"webhook-gateway/internal/publisher"
)

var startTime = time.Now()

// LiveHandler returns 200 OK as long as the process is alive.
func LiveHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"uptime": time.Since(startTime).String(),
		})
	}
}

// ReadyHandler returns 200 only if the NATS publisher is connected.
func ReadyHandler(pub publisher.Publisher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !pub.Ready() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"status": "unavailable",
				"reason": "nats not connected",
			})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ready"})
	}
}
