package grpcoutbound

import (
	"context"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"

	"github.com/yourorg/ride-admin-service/pkg/events"
)

// NotificationAdapter is an outbound adapter for notification-service integration.
type NotificationAdapter struct {
	conn    *grpc.ClientConn
	timeout time.Duration
	log     *zap.Logger
}

func NewNotificationAdapter(conn *grpc.ClientConn, log *zap.Logger) *NotificationAdapter {
	return &NotificationAdapter{
		conn:    conn,
		timeout: 5 * time.Second,
		log:     log,
	}
}

func (a *NotificationAdapter) Dispatch(ctx context.Context, evt events.NotificationSendEvent) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	_ = ctx

	a.log.Info("notification-service dispatch request",
		zap.String("template_id", evt.TemplateID),
		zap.Int("channels", len(evt.Channels)),
		zap.Bool("connected", a.conn != nil),
	)
	return nil
}
