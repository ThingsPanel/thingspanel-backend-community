package devicemetadata

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"encore.app/internal/communityclient"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	ca "project/pkg/controladmission"
	dc "project/pkg/devicecontrol"
)

var admissionDB = sync.OnceValues(func() (*gorm.DB, error) {
	dsn := os.Getenv("TP_CONTROL_POSTGRES_DSN")
	if dsn == "" {
		return nil, errors.New("command storage not configured")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.ConnectTimeout = 3 * time.Second
	conn := stdlib.OpenDB(*cfg)
	conn.SetMaxOpenConns(8)
	conn.SetMaxIdleConns(2)
	return gorm.Open(postgres.New(postgres.Config{Conn: conn}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), DisableAutomaticPing: true})
})

func commandStore() (*gorm.DB, error) {
	if os.Getenv("TP_MQTT_INPUT_PROFILE") != "ingress_v1" {
		return nil, dc.ErrTelemetryEvidenceUnsupported
	}
	return admissionDB()
}
func submitImmediate(ctx context.Context, identity nativeDeviceWriteIdentity, c *nativeCommandAccepted) (string, error) {
	tenant, err := mustRawTenantID()
	if err != nil || normalizePrincipalID(tenant) != identity.tenantID {
		return "", communityclient.ErrRejected
	}
	db, err := commandStore()
	if err != nil {
		return "", err
	}
	req := ca.Command{DeviceID: c.runtimeID, Identify: c.identifier, IdempotencyKey: c.executionID, AckTimeoutSeconds: &c.timeoutSeconds}
	if params := runtimeParametersText(c.parameters); params != "" {
		req.Value = &params
	}
	id, err := ca.SubmitValidated(ctx, db, dc.Subject{TenantID: tenant, UserID: identity.subjectID}, req)
	if errors.Is(err, ca.ErrInvalid) || errors.Is(err, ca.ErrFenced) || errors.Is(err, ca.ErrRejected) || errors.Is(err, ca.ErrNotFound) || errors.Is(err, ca.ErrConflict) {
		return "", communityclient.ErrRejected
	}
	return id, err
}
