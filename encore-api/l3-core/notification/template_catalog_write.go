package notification

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encore.app/l3-core/notification/contract"
	"fmt"
	"strings"
)

type templateEdit struct {
	TemplateContent
	Name            string `json:"name"`
	ExpectedVersion *int64 `json:"expectedVersion,omitempty"`
}

func (s *Store) writeTemplate(ctx context.Context, p UserPrincipal, key, id, action string, raw []byte) (any, error) {
	if !validIdempotencyKey(key) {
		return nil, coreFailure(400, "invalid_request")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(action+"\x00"+id+"\x00"+string(raw))))
	args := []any{p.TenantID, p.UserID, key, digest}
	// The unique constraint serializes simultaneous retries before locking the draft.
	result, err := tx.ExecContext(ctx, `INSERT INTO notification_template_replays(tenant_id,actor_id,request_key,digest)
 VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, args...)
	if err != nil {
		return nil, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		var old string
		var response json.RawMessage
		err = tx.QueryRowContext(ctx, `SELECT digest,response FROM notification_template_replays WHERE tenant_id=$1 AND actor_id=$2 AND request_key=$3`, args[:3]...).Scan(&old, &response)
		if err != nil {
			return nil, err
		}
		if old != digest {
			return nil, coreFailure(409, "idempotency_conflict")
		}
		return response, nil
	}
	value, err := mutateTemplate(ctx, tx, p.TenantID, id, action, raw)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE notification_template_replays SET response=$4 WHERE tenant_id=$1 AND actor_id=$2 AND request_key=$3`, p.TenantID, p.UserID, key, string(data))
	if err != nil {
		return nil, err
	}
	return value, tx.Commit()
}

func mutateTemplate(ctx context.Context, tx *sql.Tx, tenant, id, action string, raw []byte) (any, error) {
	bad := coreFailure(400, "invalid_request")
	conflict := coreFailure(409, "version_conflict")
	var d templateDraft
	if action != "create" {
		var err error
		d, err = scanTemplate(tx.QueryRowContext(ctx, "SELECT "+templateColumns+" FROM notification_templates WHERE tenant_id=$1 AND id=$2 FOR UPDATE", tenant, id))
		if err != nil {
			return nil, err
		}
		if d.State == "archived" {
			return nil, conflict
		}
	}
	switch action {
	case "create", "edit":
		var in templateEdit
		if contract.DecodeStrictJSON(raw, &in) != nil || (action == "create") != (in.ExpectedVersion == nil) {
			return nil, bad
		}
		in.Name = strings.TrimSpace(in.Name)
		if in.Name == "" || len(in.Name) > 256 {
			return nil, bad
		}
		if in.ExpectedVersion != nil && *in.ExpectedVersion != d.Version {
			return nil, conflict
		}
		if _, _, err := (TemplateVersion{TemplateContent: in.TemplateContent}).Render(in.Channel, templateSample(in.EventType)); err != nil {
			return nil, err
		}
		if action == "create" {
			id = newStableID()
			if id == "" {
				return nil, coreFailure(503, "notification_unavailable")
			}
			return scanTemplate(tx.QueryRowContext(ctx, `INSERT INTO notification_templates(tenant_id,id,name,event_type,channel,title,body)
   VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING `+templateColumns, tenant, id, in.Name, in.EventType, in.Channel, in.Title, in.Text))
		}
		return scanTemplate(tx.QueryRowContext(ctx, `UPDATE notification_templates SET name=$3,event_type=$4,channel=$5,title=$6,body=$7,
  state='draft',version=version+1,updated_at=now() WHERE tenant_id=$1 AND id=$2 RETURNING `+templateColumns, tenant, id, in.Name, in.EventType, in.Channel, in.Title, in.Text))
	case "archive":
		var in struct {
			ExpectedVersion int64 `json:"expectedVersion"`
		}
		if contract.DecodeStrictJSON(raw, &in) != nil || in.ExpectedVersion <= 0 {
			return nil, bad
		}
		if in.ExpectedVersion != d.Version {
			return nil, conflict
		}
		return scanTemplate(tx.QueryRowContext(ctx, `UPDATE notification_templates SET state='archived',version=version+1,updated_at=now()
   WHERE tenant_id=$1 AND id=$2 RETURNING `+templateColumns, tenant, id))
	case "versions":
		var in struct {
			ExpectedVersion int64            `json:"expectedVersion"`
			Channel         contract.Channel `json:"channel"`
		}
		if contract.DecodeStrictJSON(raw, &in) != nil || in.ExpectedVersion <= 0 || in.Channel == "" {
			return nil, bad
		}
		if in.ExpectedVersion != d.Version || d.State != "draft" {
			return nil, conflict
		}
		if _, _, err := (TemplateVersion{TemplateContent: d.TemplateContent}).Render(in.Channel, templateSample(d.EventType)); err != nil {
			return nil, err
		}
		vid := newStableID()
		if vid == "" {
			return nil, coreFailure(503, "notification_unavailable")
		}
		return scanTemplateVersion(tx.QueryRowContext(ctx, `WITH published AS (
   UPDATE notification_templates SET state='published',version=version+1,revision=revision+1,updated_at=now()
   WHERE tenant_id=$1 AND id=$2 RETURNING *)
   INSERT INTO notification_template_versions(tenant_id,id,template_id,name,event_type,channel,title,body,version,revision)
   SELECT tenant_id,$3,id,name,event_type,channel,title,body,version,revision FROM published RETURNING `+versionColumns, tenant, id, vid))
	}
	return nil, bad
}
