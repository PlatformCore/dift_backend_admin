package broker

import "context"

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

type CompositePublisher struct {
	publishers []EventPublisher
}

func NewCompositePublisher(publishers ...EventPublisher) *CompositePublisher {
	filtered := make([]EventPublisher, 0, len(publishers))
	for _, p := range publishers {
		if p != nil {
			filtered = append(filtered, p)
		}
	}
	return &CompositePublisher{publishers: filtered}
}

func (p *CompositePublisher) Publish(ctx context.Context, topic string, event any) error {
	var firstErr error
	for _, pub := range p.publishers {
		if err := pub.Publish(ctx, topic, event); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
