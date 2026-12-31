package thingmodel

import (
	"context"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/app"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/core"

	"encore.dev/storage/sqldb"
	"github.com/ThingsPanel/thingspanel-common-components/pkg/devicemanagement/thingmodel/store"
)

type modelTx struct{ *sqldb.Tx }

func modelStore() store.Repository {
	return store.Repository{Begin: func(ctx context.Context) (store.Tx, error) {
		tx, err := db.Begin(ctx)
		if err != nil {
			return nil, err
		}
		return modelTx{tx}, nil
	}}
}

func (t modelTx) Exec(ctx context.Context, query string, args ...any) (store.Result, error) {
	return t.Tx.Exec(ctx, query, args...)
}
func (t modelTx) Query(ctx context.Context, query string, args ...any) (store.Rows, error) {
	return t.Tx.Query(ctx, query, args...)
}
func (t modelTx) QueryRow(ctx context.Context, query string, args ...any) store.Row {
	return t.Tx.QueryRow(ctx, query, args...)
}

type postgresRepository struct{}

func newPostgresRepository() postgresRepository { return postgresRepository{} }

// The host owns the connection. All model operations share the same store transaction.
type postgresTransaction struct {
	app.Transaction
	tx store.Tx
}

func (postgresRepository) Execute(ctx context.Context, scope app.ReceiptScope, fn func(app.Transaction) (app.Result, error)) (app.Result, error) {
	if fn == nil {
		return app.Result{}, app.ErrInvalid
	}
	return modelStore().Execute(ctx, scope, func(t app.Transaction) (app.Result, error) {
		current, ok := t.(*store.Transaction)
		if !ok {
			return app.Result{}, app.ErrInvalid
		}
		return fn(&postgresTransaction{Transaction: t, tx: current.Tx})
	})
}
func beginTenantReadTx(ctx context.Context, tenant core.TenantID) (store.Tx, core.TenantID, error) {
	return modelStore().BeginTenantReadTx(ctx, tenant)
}
func (postgresRepository) Get(ctx context.Context, tenantID core.TenantID, modelID core.ModelID) (app.Record, error) {
	return modelStore().Get(ctx, tenantID, modelID)
}
func (postgresRepository) List(ctx context.Context, tenantID core.TenantID, limit, offset int, keyword string) ([]app.Record, int, error) {
	return modelStore().List(ctx, tenantID, limit, offset, keyword)
}
func (postgresRepository) Versions(ctx context.Context, tenantID core.TenantID, modelID core.ModelID) ([]app.Publication, error) {
	return modelStore().Versions(ctx, tenantID, modelID)
}
func (postgresRepository) Version(ctx context.Context, tenantID core.TenantID, modelID core.ModelID, revision uint64) (app.Publication, error) {
	return modelStore().Version(ctx, tenantID, modelID, revision)
}
func (postgresRepository) Resources(ctx context.Context, tenantID core.TenantID, modelID core.ModelID) (app.ResourcesRecord, error) {
	return modelStore().Resources(ctx, tenantID, modelID)
}
