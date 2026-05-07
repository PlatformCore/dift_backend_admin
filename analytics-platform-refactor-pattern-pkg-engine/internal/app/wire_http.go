package app

import (
	"net/http"

	adminadapter "analytics/internal/adapter/inbound/http/admin"
	publicadapter "analytics/internal/adapter/inbound/http/public"
	"analytics/internal/analytics"
	"analytics/internal/ingestion"
	"analytics/internal/integration/httpserver"
)

func wirePublicHTTP(pipeline *ingestion.Pipeline) http.Handler {
	return publicadapter.NewHandler(pipeline)
}

func wireAdminHTTP(engine *analytics.EngineObservability, pipeline *ingestion.Pipeline, cfg Config) http.Handler {
	return adminadapter.NewAdminServer(engine, pipeline, cfg.AdminAPIKey)
}

func wireHTTPServer(addr string, handler http.Handler, admin bool) *http.Server {
	wrapped := wireHTTPMiddleware(handler, admin)
	return httpserver.New(addr, wrapped, defaultTimeouts.Read, defaultTimeouts.Write)
}
