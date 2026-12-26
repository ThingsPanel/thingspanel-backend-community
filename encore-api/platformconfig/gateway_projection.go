package platformconfig

import (
	"context"
	"encore.app/internal/authcore"
	"encore.app/platformconfig/store"
	"encore.dev/beta/errs"
	"errors"
	"os"
)

type GatewayProjection struct {
	Tenant string              `json:"tenant"`
	Moves  []store.GatewayMove `json:"moves"`
}

//encore:api private
func (s *Service) ProjectGatewayMemberships(ctx context.Context, req *GatewayProjection) error {
	unavailable := &errs.Error{Code: errs.Unavailable, Message: "gateway projection unavailable"}
	if s.login == nil || req == nil {
		return unavailable
	}
	// A legacy JWT deployment owns its sessions in the community backend.
	// Only this private projection needs its device cache, never a user session.
	cache := s.gatewayCache
	if os.Getenv("TP_AUTH_MODE") != "legacy-jwt" {
		runtime, err := authcore.Load()
		if err != nil || runtime == nil || runtime.Core == nil {
			return unavailable
		}
		cache = runtime.Core.Redis
	}
	if cache == nil || cache.Ping(ctx).Err() != nil {
		return unavailable
	}
	err := s.login.ApplyGatewayMoves(ctx, req.Tenant, req.Moves)
	if errors.Is(err, store.ErrGatewayProjection) {
		return &errs.Error{Code: errs.FailedPrecondition, Message: "gateway projection refused"}
	}
	if err != nil {
		return unavailable
	}
	var keys []string
	for _, move := range req.Moves {
		keys = append(keys, move.Child)
		if move.Previous != "" {
			keys = append(keys, move.Previous)
		}
		if move.Parent != "" {
			keys = append(keys, move.Parent)
		}
	}
	if cache.Del(ctx, keys...).Err() != nil {
		return unavailable
	}
	return nil
}
