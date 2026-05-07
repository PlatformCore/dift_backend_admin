package retry

import (
	"context"
	"time"

	engretry "github.com/PlatformCore/libpackage/resilience/retry"
)

type Config struct {
	Attempts            int
	BaseDelay, MaxDelay time.Duration
}

func Do(ctx context.Context, cfg Config, fn func(context.Context) error) error {
	if cfg.Attempts <= 0 {
		cfg.Attempts = 3
	}
	if cfg.BaseDelay <= 0 {
		cfg.BaseDelay = 50 * time.Millisecond
	}
	if cfg.MaxDelay <= 0 {
		cfg.MaxDelay = 2 * time.Second
	}
	r := engretry.ExponentialRetryer(cfg.Attempts, cfg.BaseDelay, cfg.MaxDelay)
	_, err := r.Do(ctx, func(c context.Context, _ int) error { return fn(c) })
	return err
}
