// Package controlstore keeps the device's control declaration separate from
// editable protocol options. All reads use tenant-scoped authoritative rows.
package controlstore

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	cb "project/internal/controlbinding"
)

var (
	ErrMissing  = errors.New("device control unavailable")
	ErrConflict = errors.New("control binding changed or execution already reserved")
	ErrOffline  = errors.New("device offline")
)
var number = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,160}$")

type device struct {
	ConfigID, TemplateID, DeviceNumber, Declaration string
	Online                                          bool
}
type stored struct {
	Nonce    string      `json:"nonce"`
	Scope    string      `json:"scope"`
	Bindings cb.Bindings `json:"bindings"`
}
type Target struct {
	Number  string
	Payload []byte
	LogID   string
}
type snapshot struct {
	device
	doc    cb.Document
	fields []cb.Field
	scope  string
}

func digest(v any) string { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }

func load(tx *gorm.DB, tenant, id string) (snapshot, error) {
	var s snapshot
	const query = `SELECT c.id AS config_id,t.id AS template_id,d.device_number,
 (d.is_online=1) AS online,coalesce((d.protocol_config->'controlBindings')::text,'') AS declaration
 FROM devices d JOIN device_configs c ON c.id=d.device_config_id AND c.tenant_id=d.tenant_id
 JOIN device_templates t ON t.id=c.device_template_id AND t.tenant_id=d.tenant_id
 WHERE d.id=? AND d.tenant_id=? AND d.parent_id IS NULL AND d.access_way='A'
 AND d.service_access_id IS NULL AND d.activate_flag='active' AND COALESCE(d.is_enabled,'') IN ('','enabled')
 AND c.device_type='1' AND c.protocol_type='MQTT'
 AND (to_jsonb(c)->>'native_thing_model_id') IS NULL AND (to_jsonb(c)->>'native_thing_model_snapshot_id') IS NULL
 AND (d.protocol_config IS NULL OR jsonb_typeof(d.protocol_config::jsonb)='object')
 AND NOT EXISTS (SELECT 1 FROM data_scripts x WHERE x.device_config_id::text=c.id::text)
 AND NOT EXISTS (SELECT 1 FROM device_topic_mappings x WHERE x.device_config_id::text=c.id::text)
 FOR UPDATE OF d FOR SHARE OF c,t`
	if err := tx.Raw(query, id, tenant).Scan(&s.device).Error; err != nil {
		return s, err
	}
	if !number.MatchString(s.DeviceNumber) || tenant == "" || id == "" {
		return s, ErrMissing
	}
	if err := tx.Raw(`SELECT data_identifier AS identifier,read_write_flag AS access,data_type AS value_type
 FROM device_model_telemetry WHERE device_template_id=? AND tenant_id=? ORDER BY id FOR SHARE`, s.TemplateID, tenant).Scan(&s.fields).Error; err != nil {
		return s, err
	}
	s.scope = digest([]any{tenant, id, s.DeviceNumber, s.ConfigID, s.TemplateID, s.fields})
	s.doc = cb.Document{Revision: digest([]string{s.scope, s.Declaration}), ControlBindings: cb.Bindings{Version: 1, DeviceID: id, ConfigID: s.ConfigID, TemplateID: s.TemplateID, Items: []cb.Item{}}}
	if s.Declaration != "" {
		var a stored
		if cb.Decode([]byte(s.Declaration), &a) == nil && a.Scope == s.scope && a.Nonce != "" && a.Bindings.Validate(id, s.ConfigID, s.TemplateID, s.fields) == nil {
			s.doc.ControlBindings = a.Bindings
		}
	}
	return s, nil
}

// Configure locks the device, checks the observed revision and replaces only
// the protected JSON member. An empty list revokes the prior declaration.
func Configure(db *gorm.DB, tenant, id string, change *cb.Document) (cb.Document, error) {
	var doc cb.Document
	err := db.Transaction(func(tx *gorm.DB) error {
		s, err := load(tx, tenant, id)
		if err != nil {
			return err
		}
		doc = s.doc
		if change == nil {
			return nil
		}
		if change.Revision != doc.Revision {
			return ErrConflict
		}
		if err = change.ControlBindings.Validate(id, s.ConfigID, s.TemplateID, s.fields); err != nil {
			return err
		}
		data, err := json.Marshal(stored{uuid.NewString(), s.scope, change.ControlBindings})
		if err != nil {
			return err
		}
		result := tx.Exec(`UPDATE devices SET protocol_config=jsonb_set(coalesce(protocol_config::jsonb,'{}'::jsonb),'{controlBindings}',?::jsonb),update_at=now() WHERE id=? AND tenant_id=?`, string(data), id, tenant)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		current, err := load(tx, tenant, id)
		if err != nil {
			return err
		}
		doc = current.doc
		if len(doc.ControlBindings.Items) != len(change.ControlBindings.Items) {
			return cb.ErrInvalid
		}
		return nil
	})
	return doc, err
}

// Reserve commits a unique receipt before any asynchronous delivery. A crash
// between reservation and delivery leaves an uncertain outcome, never a retry.
func Reserve(db *gorm.DB, tenant, id, actor, key string, request cb.Execution) (Target, error) {
	var target Target
	err := db.Transaction(func(tx *gorm.DB) error {
		s, err := load(tx, tenant, id)
		if err != nil {
			return err
		}
		if request.Revision != s.doc.Revision {
			return ErrConflict
		}
		payload, err := s.doc.Payload(request)
		if err != nil {
			return err
		}
		if !s.Online {
			return ErrOffline
		}
		logID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("device-control-v1:"+digest([]string{tenant, id, actor, key}))).String()
		result := tx.Exec(`INSERT INTO telemetry_set_logs(id,device_id,operation_type,data,created_at,user_id,description)
    VALUES (?,?,'1',?::json,?,?,?) ON CONFLICT(id) DO NOTHING`, logID, id, string(payload), time.Now().UTC(), actor, "device-control:"+request.ControlID)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrConflict
		}
		target = Target{s.DeviceNumber, payload, logID}
		return nil
	})
	return target, err
}
