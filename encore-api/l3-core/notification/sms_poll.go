package notification

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encore.app/l3-core/notification/contract"
	"errors"
	"net/http"
	"os"
	"time"
)

type smsReceiptQuery struct {
	GenericConfig     map[string]json.RawMessage `json:"-"`
	APIVersion        string                     `json:"api_version,omitempty"`
	Recipient         *contract.Recipient        `json:"recipient,omitempty"`
	DeliveryID        string                     `json:"delivery_id"`
	ProviderMessageID string                     `json:"provider_message_id"`
	Phone             string                     `json:"phone,omitempty"`
	SentAt            time.Time                  `json:"sent_at"`
	Config            map[string]string          `json:"config"`
}

// Only accepted deliveries can be polled. They never enter the send queue.
// next_attempt_at doubles as a short durable query lease in that state.
// A crash or provider failure only retries the read, never the paid send.
func (s *Store) claimSMSQuery(ctx context.Context) (ReceiptPrincipal, int64, smsReceiptQuery, error) {
	var p ReceiptPrincipal
	var q smsReceiptQuery
	var version int64
	var generic bool
	db, err := s.database()
	if err != nil {
		return p, 0, q, err
	}
	var legacyReady bool
	if err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_deliveries d JOIN notification_instance_configs c ON (c.tenant_id,c.instance_id,c.config_version)=(d.tenant_id,d.instance_id,d.config_version) JOIN notification_plugin_registrations p ON p.id=c.plugin_registration_id WHERE d.dispatch_status='accepted' AND d.delivery_status='pending' AND d.provider_message_id IS NOT NULL AND (d.next_attempt_at IS NULL OR d.next_attempt_at<=$1) AND p.plugin_id='thingspanel.aliyunsms' AND p.plugin_version='1.0.2' AND c.channel='sms')`, s.now()).Scan(&legacyReady); err != nil {
		return p, 0, q, err
	}
	var genericPending bool
	if err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM notification_deliveries d JOIN notification_instance_configs c ON (c.tenant_id,c.instance_id,c.config_version)=(d.tenant_id,d.instance_id,d.config_version) JOIN notification_plugin_registrations p ON p.id=c.plugin_registration_id WHERE d.dispatch_status='accepted' AND d.delivery_status='pending' AND (p.origin=$1 OR ($2 AND p.origin='http://127.0.0.1:45930')))`, genericPluginOrigin, os.Getenv("TP_INSTALL_TEST_LOOPBACK") == "1").Scan(&genericPending); err != nil {
		return p, 0, q, err
	}
	var entries []genericCatalogEntry
	if genericPending && !legacyReady {
		_, entries, _ = fetchGenericCatalog(ctx)
	}
	allowed := make([]map[string]string, 0)
	for _, entry := range entries {
		if entry.UI.QueryReceipt {
			allowed = append(allowed, map[string]string{"id": entry.PluginID, "version": entry.PluginVersion})
		}
	}
	allowedRaw, _ := json.Marshal(allowed)
	testOrigin := ""
	if os.Getenv("TP_INSTALL_TEST_LOOPBACK") == "1" {
		testOrigin = "http://127.0.0.1:45930"
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return p, 0, q, err
	}
	defer tx.Rollback()
	var snap ProtectedSnapshot
	now := s.now()
	err = tx.QueryRowContext(ctx, `SELECT d.tenant_id,d.instance_id,d.config_version,d.id,d.provider_message_id,d.updated_at,
 d.recipient_key_ref,d.recipient_ciphertext,d.recipient_aad_version,p.plugin_id <> 'thingspanel.aliyunsms'
 FROM notification_deliveries d
 JOIN notification_instance_configs c ON (c.tenant_id,c.instance_id,c.config_version)=(d.tenant_id,d.instance_id,d.config_version)
 JOIN notification_plugin_registrations p ON p.id=c.plugin_registration_id
 WHERE d.dispatch_status='accepted' AND d.delivery_status='pending' AND d.provider_message_id IS NOT NULL
 AND (d.next_attempt_at IS NULL OR d.next_attempt_at<=$1)
 AND ((p.plugin_id='thingspanel.aliyunsms' AND p.plugin_version='1.0.2' AND c.channel='sms') OR (p.origin IN ($3,$4) AND EXISTS (SELECT 1 FROM jsonb_to_recordset($2::jsonb) AS a(id text,version text) WHERE a.id=p.plugin_id AND a.version=p.plugin_version)))
 ORDER BY d.next_attempt_at NULLS FIRST,d.updated_at,d.id LIMIT 1 FOR UPDATE OF d SKIP LOCKED`, now, string(allowedRaw), genericPluginOrigin, testOrigin).Scan(&p.TenantID, &p.InstanceID, &version, &q.DeliveryID, &q.ProviderMessageID, &q.SentAt, &snap.KeyRef, &snap.Ciphertext, &snap.AADVersion, &generic)
	if err != nil {
		return p, 0, q, err
	}
	age := now.Sub(q.SentAt)
	if age >= 24*time.Hour {
		_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET delivery_status='unknown',next_attempt_at=NULL,updated_at=$3 WHERE tenant_id=$1 AND id=$2`, p.TenantID, q.DeliveryID, now)
		if err != nil {
			return p, 0, q, err
		}
		if err = tx.Commit(); err != nil {
			return p, 0, q, err
		}
		return p, 0, q, sql.ErrNoRows
	}
	delay := 15 * time.Second
	if age > time.Hour {
		delay = 15 * time.Minute
	} else if age > 5*time.Minute {
		delay = 2 * time.Minute
	}
	_, err = tx.ExecContext(ctx, `UPDATE notification_deliveries SET next_attempt_at=$3 WHERE tenant_id=$1 AND id=$2`, p.TenantID, q.DeliveryID, now.Add(delay))
	if err != nil {
		return p, 0, q, err
	}
	if err = tx.Commit(); err != nil {
		return p, 0, q, err
	}
	raw, err := s.open(ctx, SnapshotAAD{ScopeKind: "tenant", TenantID: p.TenantID, ResourceID: q.DeliveryID, Version: 1, Purpose: "delivery-recipient", Slot: "recipient"}, snap)
	if err != nil {
		return p, 0, q, err
	}
	var recipient contract.Recipient
	if json.Unmarshal(raw, &recipient) != nil || (!generic && recipient.Kind != "phone") || recipient.Address == "" {
		return p, 0, q, ErrPluginManifest
	}
	if generic {
		q.APIVersion = "1.0"
		q.Recipient = &recipient
	} else {
		q.Phone = recipient.Address
	}
	tx, err = db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return p, 0, q, err
	}
	defer tx.Rollback()
	q.Config, err = s.readInstanceSecretsTx(ctx, tx, p.TenantID, p.InstanceID, version)
	if err == nil && generic {
		var raw []byte
		err = tx.QueryRowContext(ctx, `SELECT config FROM notification_instance_configs WHERE tenant_id=$1 AND instance_id=$2 AND config_version=$3`, p.TenantID, p.InstanceID, version).Scan(&raw)
		if err == nil {
			err = json.Unmarshal(raw, &q.GenericConfig)
		}
		for key, value := range q.Config {
			encoded, _ := json.Marshal(value)
			if q.GenericConfig == nil {
				q.GenericConfig = make(map[string]json.RawMessage)
			}
			q.GenericConfig[key] = encoded
		}
	}
	return p, version, q, err
}

func (s *Store) pollSMS(ctx context.Context, c *SafePluginClient) error {
	p, v, q, err := s.claimSMSQuery(ctx)
	if err != nil {
		return err
	}
	runtime, err := s.ResolvePluginRuntime(ctx, p.TenantID, p.InstanceID, v)
	if err != nil {
		return err
	}
	event, err := c.querySMS(ctx, runtime, q)
	if err != nil || event == nil {
		return err
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = s.AcceptReceipt(ctx, p, *event, SnapshotDigest(raw))
	if err != nil || event.Status != "failed" {
		return err
	}
	// Never copy arbitrary provider text or recipient data into public errors.
	code := "sms_delivery_failed"
	if event.ProviderCode != nil && *event.ProviderCode == "UNDELIV" {
		code = "UNDELIV"
	}
	db, err := s.database()
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE notification_deliveries SET error_code=$5
 WHERE tenant_id=$1 AND instance_id=$2 AND id=$3 AND provider_message_id=$4
 AND dispatch_status='accepted' AND delivery_status='failed'`, p.TenantID, p.InstanceID, q.DeliveryID, q.ProviderMessageID, code)
	return err
}

func (c *SafePluginClient) querySMS(ctx context.Context, runtime PluginRuntime, q smsReceiptQuery) (*contract.PluginReceiptV1, error) {
	endpoint, err := pluginEndpoint(runtime.Origin, "/v1/query-receipt", c.options)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(q)
	if q.APIVersion != "" {
		body, err = json.Marshal(struct {
			APIVersion        string                     `json:"api_version"`
			DeliveryID        string                     `json:"delivery_id"`
			ProviderMessageID string                     `json:"provider_message_id"`
			SentAt            time.Time                  `json:"sent_at"`
			Recipient         *contract.Recipient        `json:"recipient"`
			Config            map[string]json.RawMessage `json:"config"`
		}{q.APIVersion, q.DeliveryID, q.ProviderMessageID, q.SentAt, q.Recipient, q.GenericConfig})
	}
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil || setPluginBearer(req, runtime.AuthSecret) != nil {
		return nil, ErrPluginEndpoint
	}
	req.Header.Set("Content-Type", "application/json")
	client := c.client(endpoint)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrPluginEndpoint
	}
	defer resp.Body.Close()
	if resp.StatusCode == 204 {
		return nil, nil
	}
	if resp.StatusCode != 200 || !contentTypeJSON(resp.Header.Get("Content-Type")) {
		return nil, ErrPluginEndpoint
	}
	raw, err := readBounded(resp.Body, 64<<10)
	var event contract.PluginReceiptV1
	if err != nil || contract.DecodeStrictJSON(raw, &event) != nil || event.DeliveryID == nil || *event.DeliveryID != q.DeliveryID || event.ProviderMessageID != q.ProviderMessageID || len(event.EventID) != 64 || (event.Status != "delivered" && event.Status != "failed") {
		return nil, ErrPluginManifest
	}
	return &event, nil
}

func (s *Store) smsLoop(ctx context.Context, client *SafePluginClient, done chan struct{}) {
	defer close(done)
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			call, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := s.pollSMS(call, client)
			cancel()
			delay := 250 * time.Millisecond
			if errors.Is(err, sql.ErrNoRows) {
				delay = 3 * time.Second
			} else if err != nil {
				delay = time.Second
			}
			timer.Reset(delay)
		}
	}
}
