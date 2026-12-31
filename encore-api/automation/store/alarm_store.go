package store

import (
	"context"
	"database/sql"
	"encore.app/automation/domain"
	episodes "github.com/ThingsPanel/thingspanel-common-components/pkg/alarmnotification/episodes"
	"time"
)

type Episode = episodes.Episode
type Transition = episodes.Transition
type AlarmStats = episodes.AlarmStats

const ClearApplied = episodes.ClearApplied
const ClearAlreadyDone = episodes.ClearAlreadyDone
const ClearOutOfOrder = episodes.ClearOutOfOrder
const ClearStaleRev = episodes.ClearStaleRev
const ClearNotActive = episodes.ClearNotActive

const episodeColumns = episodes.Columns

func scanEpisode(row interface{ Scan(...any) error }) (*Episode, error) {
	return episodes.ScanEpisode(row)
}
func (s *Store) episodesStore() *episodes.Store {
	return &episodes.Store{DB: s.DB, NotFound: ErrNotFound, WithTx: s.WithTx, Exec: s.exec, Row: s.row, Query: s.query, Placeholders: placeholders}
}
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [8]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
func (s *Store) GetActiveEpisode(ctx context.Context, tenantID, policyKey, subjectID, dimension string) (*Episode, error) {
	return s.episodesStore().GetActiveEpisode(ctx, tenantID, policyKey, subjectID, dimension)
}
func (s *Store) OpenEpisode(ctx context.Context, e *Episode) error {
	return s.episodesStore().OpenEpisode(ctx, e)
}
func (s *Store) TouchEpisode(ctx context.Context, episodeID string, seq int64) error {
	return s.episodesStore().TouchEpisode(ctx, episodeID, seq)
}
func (s *Store) RefreshEpisode(ctx context.Context, tx *sql.Tx, episodeID string, seq int64, evidence []byte) (bool, error) {
	return s.episodesStore().RefreshEpisode(ctx, tx, episodeID, seq, evidence)
}
func (s *Store) AdvanceEpisodeRevision(ctx context.Context, tx *sql.Tx, episodeID string, revision int, seq int64, evidence []byte) (bool, error) {
	return s.episodesStore().AdvanceEpisodeRevision(ctx, tx, episodeID, revision, seq, evidence)
}
func (s *Store) ClearEpisode(ctx context.Context, tx *sql.Tx, episodeID string, seq int64, revision int) (string, error) {
	return s.episodesStore().ClearEpisode(ctx, tx, episodeID, seq, revision)
}
func (s *Store) AckEpisode(ctx context.Context, tenantID, episodeID, actor string, seq int64, transitionID string) (bool, error) {
	return s.episodesStore().AckEpisode(ctx, tenantID, episodeID, actor, seq, transitionID)
}
func (s *Store) AddTransition(ctx context.Context, tx *sql.Tx, t *Transition) (bool, error) {
	return s.episodesStore().AddTransition(ctx, tx, t)
}
func (s *Store) ListEpisodes(ctx context.Context, tenantID, policyID, subjectID, state string, limit int) ([]*Episode, error) {
	return s.episodesStore().ListEpisodes(ctx, tenantID, policyID, subjectID, state, limit)
}
func (s *Store) ListTransitions(ctx context.Context, episodeID string) ([]*Transition, error) {
	return s.episodesStore().ListTransitions(ctx, episodeID)
}
func (s *Store) ListActiveEpisodes(ctx context.Context, limit int) ([]*Episode, error) {
	return s.episodesStore().ListActiveEpisodes(ctx, limit)
}
func (s *Store) LastTransition(ctx context.Context, episodeID string) (*Transition, error) {
	return s.episodesStore().LastTransition(ctx, episodeID)
}
func (s *Store) LatestObservedAt(ctx context.Context, deviceID string, signal domain.SignalKind, keys []string) (time.Time, bool, error) {
	return s.episodesStore().LatestObservedAt(ctx, deviceID, string(signal), keys)
}
func (s *Store) GetActiveEpisodeTx(ctx context.Context, tx *sql.Tx, tenantID, policyKey, subjectID, dimension string) (*Episode, error) {
	return s.episodesStore().GetActiveEpisodeTx(ctx, tx, tenantID, policyKey, subjectID, dimension)
}
func (s *Store) OpenEpisodeTx(ctx context.Context, tx *sql.Tx, e *Episode) error {
	return s.episodesStore().OpenEpisodeTx(ctx, tx, e)
}
func (s *Store) AlarmStatsOf(ctx context.Context, tenantID string) (*AlarmStats, error) {
	return s.episodesStore().AlarmStatsOf(ctx, tenantID)
}
