package store

import "context"

func (s *Store) ActiveAlarmCounts(ctx context.Context, tenant string, ids []string) (map[string]int64, error) {
	return s.episodesStore().ActiveAlarmCounts(ctx, tenant, ids)
}
