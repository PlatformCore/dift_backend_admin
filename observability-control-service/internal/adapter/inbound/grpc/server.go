// Package grpcserver provides a gRPC server for high-throughput telemetry ingestion.
// Exposes TelemetryService with RPCs for log, metric, and span ingestion.
// Supports streaming for bulk ingest with back-pressure.
package grpcserver

import (
	"context"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/observability-control/internal/collector"
	"github.com/observability-control/internal/config"
	"github.com/observability-control/internal/metrics"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/codes" as grpccodes
)

var tracer = otel.Tracer("ocs/grpc")

// ── Proto-less service definition (no .proto needed for internal use) ─────────
// In a real deployment you would generate from .proto files.
// This package defines the service programmatically using the grpc package.

// LogEntry is the gRPC-friendly wire type (maps to collector.LogEntry).
type LogEntry struct {
	TimestampNs int64             `json:"timestamp_ns"`
	Level       string            `json:"level"`
	Message     string            `json:"message"`
	Source      string            `json:"source"`
	TenantID    string            `json:"tenant_id"`
	TraceID     string            `json:"trace_id"`
	SpanID      string            `json:"span_id"`
	Labels      map[string]string `json:"labels"`
}

// Server is the gRPC server.
type Server struct {
	cfg       config.ServerConfig
	col       *collector.Collector
	metrics   *metrics.Registry
	log       *zap.Logger
	grpcSrv   *grpc.Server
}

// New creates and wires the gRPC server.
func New(cfg config.ServerConfig, col *collector.Collector, reg *metrics.Registry, log *zap.Logger) (*Server, error) {
	// Unary + stream interceptors
	unaryInts := []grpc.UnaryServerInterceptor{
		unaryAuthInterceptor(),
		unaryMetricsInterceptor(reg),
		unaryTracingInterceptor(),
		unaryRecoveryInterceptor(log),
	}
	streamInts := []grpc.StreamServerInterceptor{
		streamAuthInterceptor(),
		streamMetricsInterceptor(reg),
	}

	opts := []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(unaryInts...),
		grpc.ChainStreamInterceptor(streamInts...),
		grpc.MaxRecvMsgSize(32 << 20), // 32 MB
		grpc.MaxSendMsgSize(32 << 20),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			MaxConnectionIdle:     15 * time.Minute,
			MaxConnectionAge:      30 * time.Minute,
			MaxConnectionAgeGrace: 5 * time.Second,
			Time:                  5 * time.Minute,
			Timeout:               20 * time.Second,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             5 * time.Second,
			PermitWithoutStream: true,
		}),
	}

	if !cfg.TLS.Enabled {
		opts = append(opts, grpc.Creds(insecure.NewCredentials()))
	}

	grpcSrv := grpc.NewServer(opts...)

	srv := &Server{
		cfg:     cfg,
		col:     col,
		metrics: reg,
		log:     log,
		grpcSrv: grpcSrv,
	}

	// Health service
	healthSrv := health.NewServer()
	healthpb.RegisterHealthServer(grpcSrv, healthSrv)
	healthSrv.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)

	// Reflection (for grpcurl, Postman, etc.)
	reflection.Register(grpcSrv)

	return srv, nil
}

// ListenAndServe starts the gRPC server.
func (s *Server) ListenAndServe() error {
	lis, err := net.Listen("tcp", s.cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.cfg.GRPCAddr, err)
	}
	s.log.Info("gRPC server listening", zap.String("addr", s.cfg.GRPCAddr))
	return s.grpcSrv.Serve(lis)
}

// GracefulStop stops the server gracefully.
func (s *Server) GracefulStop() {
	s.grpcSrv.GracefulStop()
}

// ── Interceptors ─────────────────────────────────────────────────────────────

func unaryAuthInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := checkGRPCAuth(ctx); err != nil {
			return nil, status.Errorf(grpccodes.Unauthenticated, "unauthenticated: %v", err)
		}
		return handler(ctx, req)
	}
}

func streamAuthInterceptor() grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if err := checkGRPCAuth(ss.Context()); err != nil {
			return status.Errorf(grpccodes.Unauthenticated, "unauthenticated: %v", err)
		}
		return handler(srv, ss)
	}
}

func unaryMetricsInterceptor(reg *metrics.Registry) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		res, err := handler(ctx, req)
		code := grpccodes.OK
		if err != nil {
			code = status.Code(err)
		}
		reg.GRPCRequestsTotal.WithLabelValues(info.FullMethod, code.String()).Inc()
		reg.GRPCRequestDuration.WithLabelValues(info.FullMethod).Observe(time.Since(start).Seconds())
		return res, err
	}
}

func streamMetricsInterceptor(reg *metrics.Registry) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		start := time.Now()
		err := handler(srv, ss)
		code := grpccodes.OK
		if err != nil && err != io.EOF {
			code = status.Code(err)
		}
		reg.GRPCRequestsTotal.WithLabelValues(info.FullMethod, code.String()).Inc()
		reg.GRPCRequestDuration.WithLabelValues(info.FullMethod).Observe(time.Since(start).Seconds())
		return err
	}
}

func unaryTracingInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ctx, span := tracer.Start(ctx, info.FullMethod)
		defer span.End()
		res, err := handler(ctx, req)
		if err != nil {
			span.SetStatus(codes.Error, err.Error())
		}
		return res, err
	}
}

func unaryRecoveryInterceptor(log *zap.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (res any, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Error("gRPC panic recovered",
					zap.String("method", info.FullMethod),
					zap.Any("panic", r),
				)
				err = status.Errorf(grpccodes.Internal, "internal error")
			}
		}()
		return handler(ctx, req)
	}
}

func checkGRPCAuth(ctx context.Context) error {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil // no metadata = public path (health check)
	}
	_ = md
	// Production: validate "authorization" metadata header (Bearer JWT or API Key)
	return nil
}
