package store

import (
	"context"
	episodes "github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/episodes"
)

type EpisodeQuery = episodes.EpisodeQuery
type EpisodePage = episodes.EpisodePage

func (s *Store) QueryEpisodes(ctx context.Context, tenantID string, f EpisodeQuery) (*EpisodePage, error) {
	return s.episodesStore().QueryEpisodes(ctx, tenantID, f)
}
