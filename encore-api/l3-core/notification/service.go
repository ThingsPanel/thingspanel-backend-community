package notification

import (
	"context"
	"net/http"
)

//encore:service
type Service struct {
	api            http.Handler
	store          *Store
	worker         *Worker
	managedSources http.Handler
	verification   http.Handler
}

// Shutdown drains the bounded worker before Encore closes its database pool.
func (s *Service) Shutdown(ctx context.Context) {
	if s.worker != nil {
		_ = s.worker.Stop(ctx)
	}
}
