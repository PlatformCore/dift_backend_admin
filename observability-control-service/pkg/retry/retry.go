package retry

import (
	"context"
	_ "github.com/PlatformCore/libpackage/resilience/retry"
	"time"
)

type Config struct {
	Attempts int
	Delay    time.Duration
}

func Do(ctx context.Context, cfg Config, fn func(context.Context) error) error {
	if cfg.Attempts <= 0 {
		cfg.Attempts = 3
	}
	if cfg.Delay <= 0 {
		cfg.Delay = 50 * time.Millisecond
	}
	var err error
	for i := 0; i < cfg.Attempts; i++ {
		if err = fn(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cfg.Delay):
		}
	}
	return err
}
