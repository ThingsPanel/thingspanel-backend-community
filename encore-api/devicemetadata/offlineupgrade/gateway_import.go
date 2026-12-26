package offlineupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"encore.app/internal/tenantidentity"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// GatewayImport is scoped to two existing source identities and two existing
// native access templates. Runtime identity remains with the original owner.
// No tenant-wide import, group changes or credential ownership transfers.
type GatewayImport struct {
	SourceDeployment string
	SourceTenant     string
	Tenant           string
	Devices          []json.RawMessage
	Configs          []json.RawMessage
	Targets          map[string]struct{ Name, TemplateID string }
}

func ApplyGatewayImportPG(ctx context.Context, db *gorm.DB, in GatewayImport) (string, error) {
	if db == nil || db.Dialector.Name() != "postgres" || len(in.Devices) != 2 || len(in.Configs) != 2 || len(in.Targets) != 2 || in.SourceDeployment != "community" || strings.TrimSpace(in.SourceTenant) == "" || in.Tenant != tenantidentity.CanonicalIdentity("tenant", in.SourceTenant) {
		return "", fmt.Errorf("invalid owner, tenant or pair size")
	}
	digest := importDigest(in)
	plan, err := planDeviceIdentityRows(DeviceIdentityInput{SourceArchiveSHA256: digest, Devices: in.Devices, Templates: in.Configs})
	if err != nil {
		return "", err
	}
	at := time.Now().UTC().Truncate(time.Microsecond)
	var links []SourceGateway
	configs := map[string]json.RawMessage{}
	for _, raw := range in.Configs {
		var c sourceTemplateKind
		if json.Unmarshal(raw, &c) != nil || c.TenantID != in.SourceTenant || uuid.Validate(c.ID) != nil {
			return "", fmt.Errorf("invalid source configuration")
		}
		configs[c.ID] = raw
	}
	origins := map[string]ImportedOrigin{}
	for _, raw := range in.Devices {
		var d sourceDevice
		if json.Unmarshal(raw, &d) != nil || d.TenantID != in.SourceTenant || uuid.Validate(d.ID) != nil || d.ConfigID == nil {
			return "", fmt.Errorf("invalid source identity")
		}
		if text(d.ParentID) != "" {
			links = append(links, SourceGateway{TenantID: d.TenantID, DeviceID: d.ID, ParentID: *d.ParentID, Address: text(d.SubdeviceAddress)})
		}
		config := configs[*d.ConfigID]
		var c struct {
			Name     string
			Protocol string `json:"protocol_type"`
		}
		if json.Unmarshal(config, &c) != nil || c.Protocol != "MQTT" {
			return "", fmt.Errorf("MQTT pair required")
		}
		hash := rawHash(config)
		origins[d.ID] = ImportedOrigin{TenantID: in.Tenant, DeviceID: d.ID, SourceOwner: "community", SourceDatabase: "ThingsPanel", SourceDeploymentID: in.SourceDeployment, SourceTenantID: d.TenantID, SourceDeviceID: d.ID, SourceTemplateID: d.ConfigID, SourceTemplateName: &c.Name, SourceProtocol: &c.Protocol, SourceRowSHA256: rawHash(raw), SourceTemplateSHA256: &hash, SourceArchiveSHA256: digest, ImportedAt: at, ImportedBy: plan.Actor}
	}
	if len(links) != 1 || links[0].DeviceID == links[0].ParentID {
		return "", fmt.Errorf("one parent link required")
	}
	relations, err := planRelationRows(RelationsInput{SourceArchiveSHA256: digest, RecordedAt: at, Gateways: links})
	if err != nil {
		return "", err
	}
	receipt := tenantidentity.CanonicalIdentity("gateway-import", in.Tenant+"/"+links[0].DeviceID)
	status := "imported"
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var valid bool
		if e := tx.Raw("SELECT current_database()='device_metadata' AND version=41 AND NOT dirty FROM schema_migrations").Scan(&valid).Error; e != nil || !valid {
			return fmt.Errorf("clean device_metadata v41 required")
		}
		if e := tx.Exec("SET LOCAL lock_timeout='5s'").Error; e != nil {
			return e
		}
		if e := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,41112026))", "tenant-metadata-import:"+in.Tenant).Error; e != nil {
			return e
		}
		var prev auditEvent
		e := tx.Table("metadata_audit_events").Where("id=?", receipt).Take(&prev).Error
		if e == nil {
			if prev.TenantID != in.Tenant || prev.RequestID != "gateway-import:"+digest || prev.Outcome != "succeeded" || prev.OperationName != "offline.gateway.import" {
				return fmt.Errorf("changed pair; review before reimport")
			}
			status = "already-imported"
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		for _, item := range plan.Devices {
			d := item.Row
			t, ok := in.Targets[d.ID]
			if !ok || d.TenantID != in.Tenant || strings.TrimSpace(t.Name) == "" || uuid.Validate(t.TemplateID) != nil || (d.ID == links[0].DeviceID && d.DeviceKind != "subdevice") || (d.ID == links[0].ParentID && d.DeviceKind != "gateway") {
				return fmt.Errorf("invalid device destination")
			}
			var count int64
			if e := tx.Table("device_access_templates").Where("tenant_id=? AND id=? AND deleted_at IS NULL AND administrative_state='enabled' AND configuration->>'deviceKind'=? AND lower(configuration->'access'->>'protocol')='mqtt'", in.Tenant, t.TemplateID, d.DeviceKind).Count(&count).Error; e != nil || count != 1 {
				return fmt.Errorf("template ownership or protocol mismatch for %s", d.DeviceKind)
			}
			d.Name = t.Name
			if e := tx.Table("devices").Create(&d).Error; e != nil {
				return e
			}
			if e := tx.Exec(`INSERT INTO device_access_bindings (tenant_id,device_id,template_id,device_parameters,configuration_generation,runtime_provider_id,runtime_namespace,runtime_external_id,created_at,updated_at,updated_by)
      VALUES (?::uuid,?::uuid,?::uuid,'{}'::jsonb,1,?::uuid,'community',?,?,?,?)`, in.Tenant, d.ID, t.TemplateID, importedCommunityRuntimeProviderID, d.ID, at, at, plan.Actor).Error; e != nil {
				return e
			}
			o := origins[d.ID]
			if e := tx.Table("imported_device_origins").Create(&o).Error; e != nil {
				return e
			}
		}
		if e := tx.Table("gateway_memberships").Create(&relations.Gateways).Error; e != nil {
			return e
		}
		changes, _ := json.Marshal(map[string]any{"digest": digest, "devices": 2, "runtimeOwnershipChanged": false})
		event := auditEvent{ID: receipt, TenantID: in.Tenant, CreatedAt: at, CreatedBy: plan.Actor, RequestID: "gateway-import:" + digest, OperationName: "offline.gateway.import", ResourceKind: "device", ResourceID: links[0].DeviceID, AfterVersion: 1, Outcome: "succeeded", RedactedChanges: string(changes)}
		return tx.Table("metadata_audit_events").Create(&event).Error
	})
	return status, err
}
