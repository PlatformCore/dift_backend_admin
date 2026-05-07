package admin

import (
	"context"
	"errors"
	"time"

	adminserviceport "github.com/yourorg/ride-admin-service/internal/interface/service/admin"
)

type transport interface {
	Start(ctx context.Context) error
	Shutdown(ctx context.Context) error
}

type RuntimeService struct {
	http transport
}

var _ adminserviceport.RuntimeService = (*RuntimeService)(nil)

func NewRuntimeService(http transport) *RuntimeService {
	return &RuntimeService{http: http}
}

func (s *RuntimeService) StartService(ctx context.Context) error {
	if s.http == nil {
		return errors.New("http transport not initialized")
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.http.Start(ctx)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.http.Shutdown(shutdownCtx)
		return nil
	case err := <-errCh:
		return err
	}
}
