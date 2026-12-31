package store

import (
	"context"
	"encore.app/automation/executor"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/sceneautomation/storage"
	"time"
)

type Executor = storage.Executor
type ExecutorMessage = storage.ExecutorMessage

func (s *Store) executorStorage() storage.ExecutorStore {
	return storage.ExecutorStore{Store: s.sceneStorage(), ExecOnce: s.execOnce}
}
func (s *Store) CreateExecutor(ctx context.Context, e *Executor) error {
	return s.executorStorage().CreateExecutor(ctx, e)
}

func (s *Store) GetExecutor(ctx context.Context, tenantID, id string) (*Executor, error) {
	return s.executorStorage().GetExecutor(ctx, tenantID, id)
}

func (s *Store) ListExecutors(ctx context.Context, tenantID string, limit, offset int) ([]*Executor, int, error) {
	return s.executorStorage().ListExecutors(ctx, tenantID, limit, offset)
}

func (s *Store) TouchExecutor(ctx context.Context, tenantID, id string, at time.Time) error {
	return s.executorStorage().TouchExecutor(ctx, tenantID, id, at)
}

func (s *Store) SetExecutorEnabled(ctx context.Context, tenantID, id string, enabled bool) error {
	return s.executorStorage().SetExecutorEnabled(ctx, tenantID, id, enabled)
}

func (s *Store) AdvanceExecutorSeq(ctx context.Context, tenantID, id string, epoch int, seq int64) (bool, error) {
	return s.executorStorage().AdvanceExecutorSeq(ctx, tenantID, id, epoch, seq)
}

func (s *Store) RebindExecutorContract(ctx context.Context, tenantID, id string, c executor.Contract, hash string) (*Executor, error) {
	return s.executorStorage().RebindExecutorContract(ctx, tenantID, id, c, hash)
}

func (s *Store) RecordExecutorMessage(ctx context.Context, m *ExecutorMessage) (bool, error) {
	return s.executorStorage().RecordExecutorMessage(ctx, m)
}

func (s *Store) LookupExecutorMessage(ctx context.Context, tenantID, executorID, key string) (*ExecutorMessage, error) {
	return s.executorStorage().LookupExecutorMessage(ctx, tenantID, executorID, key)
}

func (s *Store) ListExecutorMessages(ctx context.Context, tenantID, executorID string, limit, offset int) ([]*ExecutorMessage, int, error) {
	return s.executorStorage().ListExecutorMessages(ctx, tenantID, executorID, limit, offset)
}
