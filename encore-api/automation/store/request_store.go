package store

import (
	"context"
	"encoding/json"
)

func (s *Store) LookupRequest(ctx context.Context, tenantID, key string) (json.RawMessage, bool, error) {
	return s.sceneStorage().LookupRequest(ctx, tenantID, key)
}

func (s *Store) SaveRequest(ctx context.Context, tenantID, key, endpoint string, response []byte) error {
	return s.sceneStorage().SaveRequest(ctx, tenantID, key, endpoint, response)
}

func (s *Store) PruneRequests(ctx context.Context, keepHours int) (int64, error) {
	return s.sceneStorage().PruneRequests(ctx, keepHours)
}
