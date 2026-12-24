package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"encore.app/internal/tenantidentity"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrGatewayProjection = errors.New("runtime gateway membership not confirmed")

type GatewayChildRegistration struct {
	Mode       string  `json:"mode,omitempty"`
	Timeout    int     `json:"timeout,omitempty"`
	ModelID    *string `json:"modelId,omitempty"`
	SnapshotID *string `json:"snapshotId,omitempty"`
	Revision   *uint64 `json:"revision,omitempty"`
	Name       string  `json:"name"`
	Number     string  `json:"number"`
}
type GatewayMove struct {
	Registration *GatewayChildRegistration `json:"registration,omitempty"`
	Child        string                    `json:"child"`
	Previous     string                    `json:"previous"`
	OldAddress   string                    `json:"oldAddress"`
	Parent       string                    `json:"parent"`
	Address      string                    `json:"address"`
}

type gatewayRuntimeDevice struct {
	ID, TenantID, ParentID, SubDeviceAddr, DeviceConfigID string
}

// ApplyGatewayMoves preserves external device identities. A previous snapshot
// must still match, or already equal the target after a lost acknowledgement.
func (s *LoginStore) ApplyGatewayMoves(ctx context.Context, tenant string, moves []GatewayMove) error {
	if tenant == "" || len(moves) == 0 || len(moves) > 100 {
		return ErrGatewayProjection
	}
	roles := map[string]string{}
	for _, m := range moves {
		if m.Child == "" || roles[m.Child] != "" || m.Parent == "" && m.Previous == "" || (m.Parent == "") != (m.Address == "") || (m.Previous == "") != (m.OldAddress == "") || utf8.RuneCountInString(m.Address) > 36 || strings.TrimSpace(m.Address) != m.Address {
			return ErrGatewayProjection
		}
		roles[m.Child] = "3"
		for _, id := range []string{m.Previous, m.Parent} {
			if id == "" {
				continue
			}
			if roles[id] == "3" {
				return ErrGatewayProjection
			}
			roles[id] = "2"
		}
	}
	ids := make([]string, 0, len(roles))
	for id := range roles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		for _, m := range moves {
			if m.Registration != nil {
				if err := provisionGatewayChild(tx, tenant, m); err != nil {
					return err
				}
			}
		}
		var devices []gatewayRuntimeDevice
		if err := tx.Table("devices").Select("id,tenant_id,parent_id,sub_device_addr,device_config_id").Where("id IN ?", ids).Order("id").Clauses(lock).Find(&devices).Error; err != nil {
			return err
		}
		if len(devices) != len(ids) {
			return ErrGatewayProjection
		}
		source := devices[0].TenantID
		if source == "" || tenantidentity.NormalizePrincipalID(source) != tenant {
			return ErrGatewayProjection
		}
		var owners []string
		if err := tx.Table("users").Distinct("tenant_id").Where("tenant_id IS NOT NULL").Pluck("tenant_id", &owners).Error; err != nil {
			return err
		}
		matches := 0
		for _, id := range owners {
			if tenantidentity.NormalizePrincipalID(id) == tenant {
				if id != source {
					return ErrGatewayProjection
				}
				matches++
			}
		}
		if matches != 1 {
			return ErrGatewayProjection
		}
		byID := map[string]gatewayRuntimeDevice{}
		configIDs := []string{}
		for _, d := range devices {
			if d.TenantID != source || d.DeviceConfigID == "" {
				return ErrGatewayProjection
			}
			byID[d.ID] = d
			configIDs = append(configIDs, d.DeviceConfigID)
		}
		var configs []struct{ ID, DeviceType, ProtocolType string }
		if err := tx.Table("device_configs").Select("id,device_type,protocol_type").Where("tenant_id=? AND id IN ?", source, configIDs).Order("id").Clauses(lock).Find(&configs).Error; err != nil {
			return err
		}
		kinds := map[string]string{}
		for _, cfg := range configs {
			// Other protocol owners require an explicit disconnect and reload.
			if cfg.ProtocolType != "MQTT" {
				return ErrGatewayProjection
			}
			kinds[cfg.ID] = cfg.DeviceType
		}
		for id, d := range byID {
			if kinds[d.DeviceConfigID] != roles[id] {
				return ErrGatewayProjection
			}
		}
		for _, m := range moves {
			d := byID[m.Child]
			if m.Parent != "" {
				var n int64
				if err := tx.Table("devices").Where("parent_id=? AND sub_device_addr=? AND id<>?", m.Parent, m.Address, m.Child).Count(&n).Error; err != nil {
					return err
				}
				if n != 0 {
					return ErrGatewayProjection
				}
			}
			if d.ParentID == m.Parent && d.SubDeviceAddr == m.Address {
				continue
			}
			if d.ParentID != m.Previous || d.SubDeviceAddr != m.OldAddress {
				return ErrGatewayProjection
			}
			changes := map[string]any{"parent_id": nil, "sub_device_addr": nil}
			if m.Parent != "" {
				changes["parent_id"] = m.Parent
				changes["sub_device_addr"] = m.Address
			}
			result := tx.Table("devices").Where("id=? AND tenant_id=?", d.ID, source).Updates(changes)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrGatewayProjection
			}
		}
		return nil
	})
}

// A new child has no direct MQTT credential. Only an already active gateway
// can own it. All inserts roll back if any later membership check fails.
func provisionGatewayChild(tx *gorm.DB, tenant string, m GatewayMove) error {
	r := m.Registration
	if r.Name == "" || r.Number == "" || m.Parent == "" || m.Previous != "" || len(m.Child) != 36 || uuid.Validate(m.Child) != nil {
		return ErrGatewayProjection
	}
	var source string
	if err := tx.Raw(`SELECT tenant_id FROM devices WHERE id=? AND is_enabled='enabled' AND activate_flag='active' FOR UPDATE`, m.Parent).Row().Scan(&source); err != nil || source == "" || tenantidentity.NormalizePrincipalID(source) != tenant {
		return ErrGatewayProjection
	}
	cfg := uuid.NewSHA1(uuid.NameSpaceOID, []byte("native-gateway-child/"+m.Child)).String()
	var count int64
	if err := tx.Table("devices").Where("tenant_id=? AND device_number=? AND id<>?", source, r.Number, m.Child).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrGatewayProjection
	}
	// The historical schema requires a unique non-null voucher. This marker
	// contains no username, password or token and is never a login credential.
	marker := `{"gatewayChild":"` + m.Child + `"}`
	reservation := tx.Exec(`INSERT INTO device_id_reservations(id,tenant_id,state,created_at) VALUES (?,?,'active',now()) ON CONFLICT(id) DO NOTHING`, m.Child, source)
	if reservation.Error != nil {
		return reservation.Error
	}
	if reservation.RowsAffected == 0 {
		// A retry may acknowledge this exact previously committed child. Never
		// revive a tombstone or claim an unrelated device or stale reservation.
		var id string
		if err := tx.Raw(`SELECT r.id FROM device_id_reservations r JOIN devices d ON d.id=r.id AND d.tenant_id=r.tenant_id
 WHERE r.id=? AND r.tenant_id=? AND r.state='active' AND r.deleted_at IS NULL
 AND d.activate_flag='active' AND d.activate_at IS NOT NULL AND d.device_config_id=? AND d.device_number=? AND d.voucher=? AND d.parent_id=? AND d.sub_device_addr=? FOR UPDATE OF r,d`, m.Child, source, cfg, r.Number, marker, m.Parent, m.Address).Row().Scan(&id); err != nil {
			return ErrGatewayProjection
		}
		return nil
	}
	heartbeat, timeout := 0, 0
	if r.Mode != "" && (r.Timeout < 1 || r.Timeout > 86400) {
		return ErrGatewayProjection
	}
	switch r.Mode {
	case "heartbeat":
		heartbeat = r.Timeout
	case "activity":
		timeout = r.Timeout
	case "", "transport":
	default:
		return ErrGatewayProjection
	}
	other, _ := json.Marshal(map[string]int{"heartbeat": heartbeat, "online_timeout": timeout})
	if err := tx.Exec(`INSERT INTO device_configs(id,tenant_id,name,device_type,protocol_type,native_binding_revision,created_at,updated_at,other_config,native_thing_model_id,native_thing_model_snapshot_id,native_thing_model_revision) VALUES (?,?,?,'3','MQTT',0,now(),now(),?,?,?,?)`, cfg, source, "native-child-"+m.Child, string(other), r.ModelID, r.SnapshotID, r.Revision).Error; err != nil {
		return err
	}
	if err := tx.Exec(`INSERT INTO devices(id,tenant_id,name,device_number,device_config_id,is_enabled,activate_flag,activate_at,is_online,voucher,created_at,update_at) VALUES (?,?,?,?,?,'enabled','active',clock_timestamp(),0,?,now(),now())`, m.Child, source, r.Name, r.Number, cfg, marker).Error; err != nil {
		return err
	}
	return nil
}
