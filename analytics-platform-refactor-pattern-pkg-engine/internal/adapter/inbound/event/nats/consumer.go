package nats

import "context"

type Pipeline interface {
	Ingest(ctx context.Context, data []byte) error
}

type Consumer struct{ pipeline Pipeline }

func NewConsumer(pipeline Pipeline) *Consumer { return &Consumer{pipeline: pipeline} }
func (c *Consumer) Handle(ctx context.Context, data []byte) error {
	return c.pipeline.Ingest(ctx, data)
}
