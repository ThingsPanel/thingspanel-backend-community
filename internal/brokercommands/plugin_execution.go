package brokercommands

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"project/internal/brokerplugin"
	"project/internal/model"
	"project/internal/pluginidentity"
)

// PluginExecution is an irreversible permission to attempt exactly one physical
// command, never a permission to retry a possibly-applied command.
type PluginExecution struct {
	CommandID   string     `gorm:"column:command_id;primaryKey"`
	TenantID    string     `gorm:"column:tenant_id"`
	DeviceID    string     `gorm:"column:device_id"`
	InstanceID  string     `gorm:"column:instance_id"`
	Generation  int64      `gorm:"column:generation"`
	RouteEpoch  int64      `gorm:"column:route_epoch"`
	WireSHA256  string     `gorm:"column:wire_sha256"`
	ClaimSHA256 string     `gorm:"column:claim_sha256"`
	State       string     `gorm:"column:state"`
	ClaimedAt   time.Time  `gorm:"column:claimed_at"`
	CompletedAt *time.Time `gorm:"column:completed_at"`
}

func (PluginExecution) TableName() string { return "broker_plugin_command_executions" }

type PluginExecutionRequest struct {
	CommandID  string `json:"command_id"`
	DeviceID   string `json:"device_id"`
	WireSHA256 string `json:"wire_sha256"`
	ClaimToken string `json:"claim_token,omitempty"`
	Result     string `json:"result,omitempty"`
}
type PluginExecutionResult struct {
	State      string `json:"state"`
	ClaimToken string `json:"claim_token,omitempty"`
	ExpiresAt  int64  `json:"expires_at,omitempty"`
}

func pluginDigest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func validPluginHash(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == s
}
func pluginUUID(s string) bool { u, e := uuid.Parse(s); return e == nil && u.String() == s }

// Only exact standard wire bytes for an enabled direct reviewed service device
// are eligible; no native MQTT, gateway, custom mapping or legacy fallback.
// Caller must use authenticated runtime middleware, not arbitrary user claims.
func pluginExecutionScope(tx *gorm.DB, id pluginidentity.Identity, req PluginExecutionRequest) (Row, error) {
	var row Row
	if (id.ServiceIdentifier != "http-poll" && id.ServiceIdentifier != "echonet-lite" && id.ServiceIdentifier != "broadlink-local") || id.PluginInstance != id.ServiceIdentifier || id.Generation <= 0 || !pluginUUID(req.CommandID) || !pluginUUID(req.DeviceID) || !validPluginHash(req.WireSHA256) {
		return row, ErrRejected
	}
	if e := tx.Where("id=?", req.CommandID).Take(&row).Error; e != nil {
		return row, ErrRejected
	}
	if row.DeviceID != req.DeviceID || row.TargetDeviceID != req.DeviceID || row.TenantID == "" || (id.TenantID != "" && id.TenantID != row.TenantID) {
		return row, ErrRejected
	}
	candidate := row
	if e := lockPreparedRoute(tx, row.TenantID, row.DeviceID, row.Payload); e != nil {
		return row, e
	}
	b, e := activeBinding(tx, row.TenantID, row.DeviceID)
	if e != nil || b.BrokerCell != row.RouteCell || b.RouteEpoch != row.RouteEpoch {
		return row, ErrFenced
	}
	if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", req.CommandID).Take(&row).Error; e != nil {
		return row, ErrRejected
	}
	if candidate.TenantID != row.TenantID || candidate.DeviceID != row.DeviceID || candidate.TargetDeviceID != row.TargetDeviceID || candidate.RouteCell != row.RouteCell || candidate.RouteEpoch != row.RouteEpoch || pluginDigest(string(candidate.Payload)) != pluginDigest(string(row.Payload)) {
		return row, ErrFenced
	}
	var now time.Time
	if e := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error; e != nil {
		return row, e
	}
	if !row.ExpiresAt.After(now) || (row.State != StateDispatching && row.State != StateBrokerAccepted) {
		return row, ErrFenced
	}
	var live pluginidentity.Record
	if e := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("instance_id=? AND plugin_instance=? AND service_identifier=? AND tenant_id=? AND generation=? AND revoked_at IS NULL AND expires_at>?", id.InstanceID, id.PluginInstance, id.ServiceIdentifier, id.TenantID, id.Generation, now).Take(&live).Error; e != nil {
		return row, ErrRejected
	}
	var newer int64
	if e := tx.Model(&pluginidentity.Record{}).Where("tenant_id=? AND plugin_instance=? AND generation>?", id.TenantID, id.PluginInstance, id.Generation).Count(&newer).Error; e != nil || newer != 0 {
		return row, ErrRejected
	}
	if e := lockCommandIdentities(tx, row.TenantID, row.DeviceID); e != nil {
		return row, e
	}
	var d model.Device
	if e := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=? AND tenant_id=? AND is_enabled='enabled' AND activate_flag='active'", row.DeviceID, row.TenantID).Take(&d).Error; e != nil {
		return row, ErrRejected
	}
	if d.ParentID != nil && *d.ParentID != "" {
		return row, ErrRejected
	}
	route, e := brokerplugin.Resolve(tx, &d)
	if e != nil || route == nil || route.AccessID == "" || route.ServiceType != 2 || route.Identifier != id.ServiceIdentifier || route.TopicPrefix != "plugin/"+id.ServiceIdentifier+"/" {
		return row, ErrRejected
	}
	// PreparedCommand rejects unknown fields, including retired routing flags.
	var p PreparedCommand
	if json.Unmarshal(row.Payload, &p) != nil || p.Message.DeviceID != d.ID || p.Message.DeviceNumber != d.DeviceNumber || p.Message.DeviceType != "1" || p.Message.TopicPrefix != route.TopicPrefix || p.Message.Type != "command" || (p.MappingVersion != "" && p.MappingVersion != "standard-v1") || len(p.Encoded) == 0 || pluginDigest(string(p.Encoded)) != req.WireSHA256 {
		return row, ErrRejected
	}
	return row, nil
}

func (s *Store) PluginClaim(ctx context.Context, id pluginidentity.Identity, req PluginExecutionRequest) (PluginExecutionResult, error) {
	var out PluginExecutionResult
	if s == nil || s.db == nil || ctx == nil || req.Result != "" || req.ClaimToken != "" {
		return out, ErrInvalid
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, e := pluginExecutionScope(tx, id, req)
		if e != nil {
			return e
		}
		var old PluginExecution
		e = tx.Where("command_id=?", row.ID).Take(&old).Error
		if e == nil {
			if old.TenantID != row.TenantID || old.DeviceID != row.DeviceID || old.RouteEpoch != row.RouteEpoch || old.WireSHA256 != req.WireSHA256 || old.InstanceID != id.InstanceID || old.Generation != id.Generation {
				return ErrRejected
			}
			out.State = old.State
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var secret [32]byte
		if _, e = rand.Read(secret[:]); e != nil {
			return e
		}
		token := hex.EncodeToString(secret[:])
		rec := PluginExecution{CommandID: row.ID, TenantID: row.TenantID, DeviceID: row.DeviceID, InstanceID: id.InstanceID, Generation: id.Generation, RouteEpoch: row.RouteEpoch, WireSHA256: req.WireSHA256, ClaimSHA256: pluginDigest(token), State: "claimed", ClaimedAt: time.Now().UTC()}
		if e = tx.Create(&rec).Error; e != nil {
			return e
		}
		out = PluginExecutionResult{State: "execute", ClaimToken: token, ExpiresAt: row.ExpiresAt.UnixMilli()}
		return nil
	})
	if err != nil {
		return PluginExecutionResult{}, err
	}
	return out, nil
}
func (s *Store) PluginComplete(ctx context.Context, id pluginidentity.Identity, req PluginExecutionRequest) (PluginExecutionResult, error) {
	var out PluginExecutionResult
	if s == nil || s.db == nil || ctx == nil || !validPluginHash(req.ClaimToken) || (req.Result != "verified" && req.Result != "failed" && req.Result != "uncertain") {
		return out, ErrInvalid
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, e := pluginExecutionScope(tx, id, req)
		if e != nil {
			return e
		}
		var claim PluginExecution
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("command_id=?", row.ID).Take(&claim).Error; e != nil {
			return ErrRejected
		}
		if claim.TenantID != row.TenantID || claim.DeviceID != row.DeviceID || claim.RouteEpoch != row.RouteEpoch || claim.InstanceID != id.InstanceID || claim.Generation != id.Generation || claim.WireSHA256 != req.WireSHA256 || subtle.ConstantTimeCompare([]byte(claim.ClaimSHA256), []byte(pluginDigest(req.ClaimToken))) != 1 {
			return ErrRejected
		}
		if claim.State != "claimed" {
			if claim.State != req.Result {
				return ErrConflict
			}
			out.State = claim.State
			return nil
		}
		if e = tx.Model(&PluginExecution{}).Where("command_id=? AND state='claimed'", row.ID).Updates(map[string]any{"state": req.Result, "completed_at": time.Now().UTC()}).Error; e != nil {
			return e
		}
		out.State = req.Result
		return nil
	})
	if err != nil {
		return PluginExecutionResult{}, err
	}
	return out, nil
}
