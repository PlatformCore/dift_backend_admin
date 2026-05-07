package adminserviceport

import "context"

type RuntimeService interface {
	StartService(ctx context.Context) error
}
