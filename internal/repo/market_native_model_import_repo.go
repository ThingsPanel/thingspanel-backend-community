package repo

import (
	"context"
	"fmt"

	"github.com/ThingsPanel/thingspanel-backend-community/pkg/relational"
	"project/pkg/global"

	"gorm.io/gorm"
)

type MarketNativeModelImport struct {
	ID                  string  `gorm:"column:id"`
	TenantID            string  `gorm:"column:tenant_id"`
	MarketTemplateID    string  `gorm:"column:market_template_id"`
	MarketVersion       string  `gorm:"column:market_version"`
	SourceModelID       string  `gorm:"column:source_model_id"`
	SourceSnapshotID    string  `gorm:"column:source_snapshot_id"`
	SourceRevision      int     `gorm:"column:source_revision"`
	DependencyChecksum  string  `gorm:"column:dependency_checksum"`
	CreatedBy           string  `gorm:"column:created_by"`
	Status              string  `gorm:"column:status"`
	LocalModelID        *string `gorm:"column:local_model_id"`
	LocalSnapshotID     *string `gorm:"column:local_snapshot_id"`
	LocalRevision       *int    `gorm:"column:local_revision"`
	LocalDeviceConfigID *string `gorm:"column:local_device_config_id"`
}

func ReserveMarketNativeModelImport(ctx context.Context, candidate MarketNativeModelImport) (*MarketNativeModelImport, bool, error) {
	var current MarketNativeModelImport
	created := false
	err := global.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		statement := `
			INSERT INTO market_native_model_imports
				(tenant_id, market_template_id, market_version, source_model_id, source_snapshot_id,
				 source_revision, dependency_checksum, created_by, status)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'IMPORTING')
			ON CONFLICT (tenant_id, market_template_id, market_version) DO NOTHING`
		if tx.Dialector.Name() == "mysql" {
			statement = `INSERT INTO market_native_model_imports
				(tenant_id, market_template_id, market_version, source_model_id, source_snapshot_id,
				 source_revision, dependency_checksum, created_by, status)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'IMPORTING')`
		}
		result := tx.Exec(statement,
			candidate.TenantID, candidate.MarketTemplateID, candidate.MarketVersion,
			candidate.SourceModelID, candidate.SourceSnapshotID, candidate.SourceRevision,
			candidate.DependencyChecksum, candidate.CreatedBy)
		if result.Error != nil {
			if tx.Dialector.Name() == "mysql" && relational.Is(result.Error, relational.KindUnique) {
				created = false
			} else {
				return fmt.Errorf("reserve native model import: %w", result.Error)
			}
		} else {
			created = result.RowsAffected == 1
		}
		if err := tx.Raw(`SELECT * FROM market_native_model_imports
			WHERE tenant_id = ? AND market_template_id = ? AND market_version = ? FOR UPDATE`,
			candidate.TenantID, candidate.MarketTemplateID, candidate.MarketVersion).Scan(&current).Error; err != nil {
			return fmt.Errorf("read native model import identity: %w", err)
		}
		if current.ID == "" {
			return fmt.Errorf("native model import identity disappeared")
		}
		if current.SourceModelID != candidate.SourceModelID || current.SourceSnapshotID != candidate.SourceSnapshotID ||
			current.SourceRevision != candidate.SourceRevision || current.DependencyChecksum != candidate.DependencyChecksum {
			return fmt.Errorf("market template version is already mapped to a different immutable native dependency")
		}
		if current.Status == "IMPORTING" && current.CreatedBy != candidate.CreatedBy {
			return fmt.Errorf("native model import is in progress and can only be resumed by its original installer")
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &current, created, nil
}

func MarkMarketNativeModelReady(ctx context.Context, id, modelID, snapshotID string, revision int) error {
	result := global.DB.WithContext(ctx).Exec(`
		UPDATE market_native_model_imports
		SET status = 'NATIVE_READY', local_model_id = ?, local_snapshot_id = ?, local_revision = ?, updated_at = NOW()
		WHERE id = ? AND status <> 'COMPLETE'`, modelID, snapshotID, revision, id)
	if result.Error != nil {
		return fmt.Errorf("save imported native model mapping: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("native model import mapping is not updateable")
	}
	return nil
}

func MarkMarketNativeModelImportComplete(tx *gorm.DB, id, deviceConfigID string) error {
	result := tx.Exec(`
		UPDATE market_native_model_imports
		SET status = 'COMPLETE', local_device_config_id = ?, updated_at = NOW()
		WHERE id = ? AND status = 'NATIVE_READY'`, deviceConfigID, id)
	if result.Error != nil {
		return fmt.Errorf("complete native model import mapping: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("native model import mapping is not ready")
	}
	return nil
}

func LockMarketNativeModelImport(tx *gorm.DB, id string) (*MarketNativeModelImport, error) {
	var current MarketNativeModelImport
	if err := tx.Raw(`SELECT * FROM market_native_model_imports WHERE id = ? FOR UPDATE`, id).Scan(&current).Error; err != nil {
		return nil, fmt.Errorf("lock native model import mapping: %w", err)
	}
	if current.ID == "" {
		return nil, fmt.Errorf("native model import mapping not found")
	}
	return &current, nil
}

// FindCompleteNativeImportByConfig verifies the tenant-owned immutable import
// identity before an explicit portable service setup; neither a foreign config
// nor an arbitrary template metadata marker can become a market import.
func FindCompleteNativeImportByConfig(ctx context.Context, tenant, config string) (*MarketNativeModelImport, error) {
	var row MarketNativeModelImport
	err := global.DB.WithContext(ctx).Table("market_native_model_imports").
		Where("tenant_id = ? AND local_device_config_id = ? AND status = 'COMPLETE'", tenant, config).Take(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ConfigHasLinkedServicePlugin checks only actual registered tenant-local
// device/service relationships; it does not inspect a voucher or infer a
// connector from a template name. A disabled relationship still identifies
// an incomplete service-backed template that needs explicit publication input.
func ConfigHasLinkedServicePlugin(ctx context.Context, db *gorm.DB, tenant, config, identifier string) (bool, error) {
	if db == nil || tenant == "" || config == "" || identifier == "" {
		return false, fmt.Errorf("missing tenant service relation scope")
	}
	var linked bool
	err := db.WithContext(ctx).Raw(`SELECT EXISTS (
 SELECT 1 FROM devices d JOIN service_access a ON a.id=d.service_access_id AND a.tenant_id=d.tenant_id
 JOIN service_plugins p ON p.id=a.service_plugin_id
 WHERE d.tenant_id=? AND d.device_config_id=? AND p.service_identifier=? AND p.service_type=2
 )`, tenant, config, identifier).Scan(&linked).Error
	return linked, err
}
