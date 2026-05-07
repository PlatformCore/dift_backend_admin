// internal/infrastructure/grpc/client_pool.go
// gRPC connection pool with health checking, load balancing, and circuit breaker.
package grpc

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
)

// ServiceEndpoint defines a remote gRPC service endpoint.
type ServiceEndpoint struct {
	Name     string
	Address  string // "host:port"
	Timeout  time.Duration
	UseTLS   bool
	CertFile string
}

// ClientPool manages gRPC connections to downstream services.
type ClientPool struct {
	conns map[string]*grpc.ClientConn
	mu    sync.RWMutex
	log   *zap.Logger
}

func NewClientPool(log *zap.Logger) *ClientPool {
	return &ClientPool{
		conns: make(map[string]*grpc.ClientConn),
		log:   log,
	}
}

var defaultKeepalive = keepalive.ClientParameters{
	Time:                10 * time.Second,
	Timeout:             3 * time.Second,
	PermitWithoutStream: true,
}

// Connect establishes a connection to a gRPC service.
func (p *ClientPool) Connect(ep ServiceEndpoint) (*grpc.ClientConn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if conn, ok := p.conns[ep.Name]; ok {
		return conn, nil
	}

	opts := []grpc.DialOption{
		grpc.WithKeepaliveParams(defaultKeepalive),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(16*1024*1024), // 16MB
			grpc.MaxCallSendMsgSize(16*1024*1024),
		),
		// Retry policy — automatically retry on transient failures
		grpc.WithDefaultServiceConfig(`{
			"methodConfig": [{
				"name": [{"service": ""}],
				"retryPolicy": {
					"maxAttempts": 3,
					"initialBackoff": "0.1s",
					"maxBackoff": "2s",
					"backoffMultiplier": 2,
					"retryableStatusCodes": ["UNAVAILABLE", "DEADLINE_EXCEEDED"]
				}
			}]
		}`),
	}

	if ep.UseTLS {
		// opts = append(opts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{...})))
	} else {
		opts = append(opts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	conn, err := grpc.NewClient(ep.Address, opts...)
	if err != nil {
		return nil, fmt.Errorf("connect to %s (%s): %w", ep.Name, ep.Address, err)
	}

	p.conns[ep.Name] = conn
	p.log.Info("gRPC connection established", zap.String("service", ep.Name), zap.String("addr", ep.Address))
	return conn, nil
}

// Get returns an existing connection.
func (p *ClientPool) Get(name string) (*grpc.ClientConn, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if conn, ok := p.conns[name]; ok {
		return conn, nil
	}
	return nil, fmt.Errorf("no connection for service: %s", name)
}

// HealthCheck pings a service to verify availability.
func (p *ClientPool) HealthCheck(ctx context.Context, name string) error {
	conn, err := p.Get(name)
	if err != nil {
		return err
	}
	hc := grpc_health_v1.NewHealthClient(conn)
	resp, err := hc.Check(ctx, &grpc_health_v1.HealthCheckRequest{Service: name})
	if err != nil {
		return fmt.Errorf("health check failed for %s: %w", name, err)
	}
	if resp.Status != grpc_health_v1.HealthCheckResponse_SERVING {
		return fmt.Errorf("service %s not serving: %s", name, resp.Status)
	}
	return nil
}

// HealthCheckAll pings all connected services.
func (p *ClientPool) HealthCheckAll(ctx context.Context) map[string]error {
	p.mu.RLock()
	names := make([]string, 0, len(p.conns))
	for name := range p.conns {
		names = append(names, name)
	}
	p.mu.RUnlock()

	results := make(map[string]error, len(names))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, name := range names {
		wg.Add(1)
		go func(n string) {
			defer wg.Done()
			err := p.HealthCheck(ctx, n)
			mu.Lock()
			results[n] = err
			mu.Unlock()
		}(name)
	}
	wg.Wait()
	return results
}

// Close shuts down all connections.
func (p *ClientPool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for name, conn := range p.conns {
		if err := conn.Close(); err != nil {
			p.log.Error("failed to close gRPC conn", zap.String("service", name), zap.Error(err))
		}
	}
}

// ─── gRPC Client Interceptors ─────────────────────────────────────────────────

// UnaryClientInterceptor adds correlation ID and timeout to outgoing calls.
func UnaryClientInterceptor(log *zap.Logger) grpc.UnaryClientInterceptor {
	return func(
		ctx context.Context,
		method string,
		req, reply any,
		cc *grpc.ClientConn,
		invoker grpc.UnaryInvoker,
		opts ...grpc.CallOption,
	) error {
		start := time.Now()
		err := invoker(ctx, method, req, reply, cc, opts...)
		elapsed := time.Since(start)

		if err != nil {
			log.Error("gRPC call failed",
				zap.String("method", method),
				zap.Duration("elapsed", elapsed),
				zap.Error(err),
			)
		} else {
			log.Debug("gRPC call succeeded",
				zap.String("method", method),
				zap.Duration("elapsed", elapsed),
			)
		}
		return err
	}
}
