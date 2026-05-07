package httpadapter

import (
	"context"

	httpserver "github.com/yourorg/ride-admin-service/internal/adapter/inbound/http"
)

type ServerAdapter struct {
	server *httpserver.Server
}

func NewServerAdapter(server *httpserver.Server) *ServerAdapter {
	return &ServerAdapter{server: server}
}

func (a *ServerAdapter) Start(ctx context.Context) error {
	_ = ctx
	return a.server.Start()
}

func (a *ServerAdapter) Shutdown(ctx context.Context) error {
	return a.server.Shutdown(ctx)
}
