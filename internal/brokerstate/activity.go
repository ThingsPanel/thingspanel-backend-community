package brokerstate

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"project/internal/brokercontract"
	"project/internal/brokerdelegate"
	"project/internal/brokerledger"
	"project/internal/brokerroute"
	"project/internal/model"
)

type activityRow struct {
	DelegatedRoute                                               json.RawMessage
	TenantID, DeviceID, TransportDeviceID, BrokerCell, ReceiptID string
	RouteEpoch                                                   uint64
	ObservedAt                                                   time.Time
	NextCheckAt                                                  time.Time
}

func (activityRow) TableName() string { return "broker_telemetry_activity" }

// ProjectCurrent is the ingress_v1 state owner, including database-backed
// heartbeat/inactivity deadlines. Redis expiry notifications are only hints.
func (s *Store) ProjectCurrent(ctx context.Context, tenant, device string) (Projection, error) {
	return s.project(ctx, tenant, device, true)
}
func (s *Store) OwnsDevice(ctx context.Context, tenant, device string) (bool, error) {
	var count int64
	e := s.db.WithContext(ctx).Raw(`SELECT (SELECT count(*) FROM broker_transport_bindings WHERE tenant_id=? AND device_id=?)+(SELECT count(*) FROM broker_telemetry_activity WHERE tenant_id=? AND device_id=?)`, tenant, device, tenant, device).Scan(&count).Error
	return count > 0, e
}

// A deadline or a dirty key can outlive a device or its gateway path. Only
// schedule work that can run now. Keep the evidence and dirty key intact so a
// restored binding, re-enabled device or new activity can make it eligible again.
// ProjectCurrent still rechecks the device and route under lock before writing.
const currentProjectionEligibility = `
 JOIN broker_transport_bindings b ON b.tenant_id=d.tenant_id
   AND b.device_id=COALESCE(a.transport_device_id,d.id)
 WHERE d.is_enabled='enabled' AND d.activate_flag='active'
   AND b.phase='active' AND b.broker_cell<>'' AND b.route_epoch>0
   AND CASE WHEN a.transport_device_id IS NULL OR a.transport_device_id=d.id THEN true
   ELSE EXISTS (
     WITH RECURSIVE path(id,parent_id,depth) AS (
       SELECT d.id,d.parent_id,0
       UNION ALL
       SELECT p.id,p.parent_id,path.depth+1 FROM path
       JOIN devices p ON p.tenant_id=d.tenant_id AND p.id=path.parent_id
       WHERE path.depth < ? AND path.parent_id<>'' AND p.is_enabled='enabled' AND p.activate_flag='active'
     )
     SELECT 1 FROM path WHERE id=a.transport_device_id AND COALESCE(parent_id,'')=''
   ) END`

const maxProjectionHops = 7

func (s *Store) PendingCurrent(ctx context.Context, limit int) ([]PendingKey, error) {
	if limit <= 0 || limit > 256 {
		limit = 256
	}
	db := s.db.WithContext(ctx)
	// Exclude already queued deadlines before LIMIT so they cannot monopolize a page.
	if err := db.Exec(`INSERT INTO broker_state_projection_queue(tenant_id,device_id,updated_at)
 SELECT a.tenant_id,a.device_id,now() FROM broker_telemetry_activity a
 JOIN devices d ON d.tenant_id=a.tenant_id AND d.id=a.device_id`+currentProjectionEligibility+`
   AND a.next_check_at<=now()
   AND NOT EXISTS (SELECT 1 FROM broker_state_projection_queue q
                   WHERE q.tenant_id=a.tenant_id AND q.device_id=a.device_id)
 ORDER BY a.next_check_at,a.tenant_id,a.device_id LIMIT 256 ON CONFLICT DO NOTHING`, maxProjectionHops).Error; err != nil {
		return nil, err
	}
	var rows []PendingKey
	err := db.Raw(`SELECT q.tenant_id,q.device_id FROM broker_state_projection_queue q
 JOIN devices d ON d.tenant_id=q.tenant_id AND d.id=q.device_id
 LEFT JOIN broker_telemetry_activity a ON a.tenant_id=q.tenant_id AND a.device_id=q.device_id`+currentProjectionEligibility+`
 ORDER BY q.updated_at,q.tenant_id,q.device_id LIMIT ?`, maxProjectionHops, limit).Scan(&rows).Error
	return rows, err
}
func lockCurrentRoute(tx *gorm.DB, tenant, device string) (routeRow, string, error) {
	var activity activityRow
	e := tx.Where("tenant_id=? AND device_id=?", tenant, device).Take(&activity).Error
	if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
		return routeRow{}, "", e
	}
	root := device
	if e == nil {
		root = activity.TransportDeviceID
	}
	route, e := lockRoute(tx, tenant, root)
	return route, root, e
}
func currentDecision(tx *gorm.DB, device model.Device, root string, route routeRow) (Decision, error) {
	return evaluateCurrent(tx, device, root, route, true)
}

// evaluateCurrent is also used by the read-only evidence API. Only the state
// projector may lock devices or reschedule work.
func evaluateCurrent(tx *gorm.DB, device model.Device, root string, route routeRow, project bool) (Decision, error) {
	read := func() *gorm.DB {
		query := tx.Session(&gorm.Session{})
		if project {
			query = query.Clauses(clause.Locking{Strength: "SHARE"})
		}
		return query
	}
	if root != device.ID {
		var transport model.Device
		if e := read().Where("tenant_id=? AND id=? AND is_enabled='enabled' AND activate_flag='active'", device.TenantID, root).Take(&transport).Error; e != nil {
			if errors.Is(e, gorm.ErrRecordNotFound) {
				return Decision{}, ErrFenced
			}
			return Decision{}, e
		}
		if transport.ParentID != nil && *transport.ParentID != "" {
			return Decision{}, ErrFenced
		}
	}
	// Validate the logical device's CURRENT path while holding its transport fence.
	id := device.ID
	for depth := 0; id != root; depth++ {
		if depth >= maxProjectionHops {
			return Decision{}, ErrFenced
		}
		var child model.Device
		if e := read().Where("tenant_id=? AND id=? AND is_enabled='enabled' AND activate_flag='active'", device.TenantID, id).Take(&child).Error; e != nil {
			if errors.Is(e, gorm.ErrRecordNotFound) {
				return Decision{}, ErrFenced
			}
			return Decision{}, e
		}
		if child.ParentID == nil || *child.ParentID == "" {
			return Decision{}, ErrFenced
		}
		id = *child.ParentID
	}
	var cfg struct {
		Heartbeat int `json:"heartbeat"`
		Timeout   int `json:"online_timeout"`
	}
	if device.DeviceConfigID != nil && *device.DeviceConfigID != "" {
		var config model.DeviceConfig
		if e := read().Where("id=? AND tenant_id=?", *device.DeviceConfigID, device.TenantID).Take(&config).Error; e != nil {
			return Decision{}, e
		}
		if config.OtherConfig != nil && *config.OtherConfig != "" {
			if e := json.Unmarshal([]byte(*config.OtherConfig), &cfg); e != nil {
				return Decision{}, errors.New("invalid state heartbeat configuration")
			}
		}
	}
	if cfg.Heartbeat < 0 || cfg.Timeout < 0 || cfg.Heartbeat > 31536000 || cfg.Timeout > 31536000 {
		return Decision{}, errors.New("state heartbeat duration outside supported range")
	}
	var activity activityRow
	e := tx.Where("tenant_id=? AND device_id=?", device.TenantID, device.ID).Take(&activity).Error
	hasActivity := e == nil
	if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
		return Decision{}, e
	}

	now := time.Now().UTC()
	next := now.Add(time.Minute)
	if hasActivity && project {
		if e := tx.Model(&activityRow{}).Where("tenant_id=? AND device_id=?", device.TenantID, device.ID).Update("next_check_at", next).Error; e != nil {
			return Decision{}, e
		}
	}
	if hasActivity && len(activity.DelegatedRoute) > 0 && string(activity.DelegatedRoute) != "null" {
		var proof brokercontract.Delegation
		if json.Unmarshal(activity.DelegatedRoute, &proof) != nil || proof.TransportDeviceID != root || proof.TransportRouteEpoch != route.RouteEpoch || proof.BrokerCell != route.BrokerCell || proof.ObservedAt.UnixMilli() != activity.ObservedAt.UnixMilli() {
			return Decision{Status: "unknown"}, nil
		}
		var err error
		if project {
			err = brokerdelegate.Lock(tx, device.TenantID, &proof, false)
		} else {
			err = brokerdelegate.Check(tx, device.TenantID, &proof, false)
		}
		if errors.Is(err, brokerroute.ErrFenced) || errors.Is(err, brokerroute.ErrConnecting) {
			return Decision{Status: "unknown"}, nil
		}
		if err != nil {
			return Decision{}, err
		}
	}
	if cfg.Heartbeat == 0 && cfg.Timeout == 0 {
		// A gateway socket proves transport reachability, not a child's liveness.
		// Historical direct-device observations cannot establish that either.
		if root != device.ID {
			return Decision{Status: "unknown"}, nil
		}
		if !project {
			tx = tx.Set("delegated_read_only", true)
		}
		return snapshotTx(tx, device.TenantID, device.ID, route.BrokerCell, route.RouteEpoch)
	}
	if !hasActivity || activity.TransportDeviceID != root || activity.BrokerCell != route.BrokerCell || activity.RouteEpoch != route.RouteEpoch || activity.ObservedAt.After(now.Add(5*time.Second)) {
		return Decision{Status: "unknown"}, nil
	}
	interval := cfg.Heartbeat
	if interval == 0 {
		interval = cfg.Timeout
	}
	deadline := activity.ObservedAt.Add(time.Duration(interval) * time.Second)
	result := Decision{Status: "offline", Fresh: true}
	if now.Before(deadline) {
		result.Status = "online"
		result.Connections = 1
		if deadline.Before(next) {
			next = deadline
		}
	}
	if project {
		if e := tx.Model(&activityRow{}).Where("tenant_id=? AND device_id=?", device.TenantID, device.ID).Update("next_check_at", next).Error; e != nil {
			return Decision{}, e
		}
	}
	return result, nil
}
func recordStateAutomation(tx *gorm.DB, device model.Device, root string, route routeRow, status int16) error {
	login := "OFF-LINE"
	if status == 1 {
		login = "ON-LINE"
	}
	payload, e := json.Marshal(map[string]interface{}{"login": login})
	if e != nil {
		return e
	}
	proof, e := stateDelegation(tx, device, root, route)
	if e != nil {
		return e
	}
	metadata := map[string]interface{}{}
	if proof != nil {
		root = proof.TransportDeviceID
		route.RouteEpoch = proof.TransportRouteEpoch
		metadata["delegated_route"] = proof
	}
	meta, e := json.Marshal(metadata)
	if e != nil {
		return e
	}
	digest := sha256.Sum256(payload)
	receipt := uuid.NewString()
	intent := uuid.NewSHA1(uuid.NameSpaceOID, []byte(receipt+"/"+device.ID+"/automation")).String()
	if e := tx.Exec(`INSERT INTO broker_ingress_receipts(id,tenant_id,device_id,stream,broker_cell,route_epoch,payload,metadata,canonical_sha256,state,processed_at) VALUES(?,?,?,'state_transition',?,?,?,?::jsonb,?,'processed',now())`, receipt, device.TenantID, root, route.BrokerCell, route.RouteEpoch, payload, string(meta), digest[:]).Error; e != nil {
		return e
	}
	trigger := map[string]interface{}{"trigger_param_type": model.TRIGGER_PARAM_TYPE_STATUS, "trigger_values": map[string]interface{}{"login": login}, "route_epoch": route.RouteEpoch, "broker_cell": route.BrokerCell}
	if proof != nil {
		trigger["delegated_route"] = proof
	}
	data, e := json.Marshal(trigger)
	if e != nil {
		return e
	}
	if e := tx.Exec(`INSERT INTO broker_ingress_effects(id,receipt_id,tenant_id,device_id,effect_kind,payload) VALUES(?,?,?,?,'automation',?::jsonb)`, intent, receipt, device.TenantID, device.ID, string(data)).Error; e != nil {
		return e
	}
	return brokerledger.CheckEffectCapacity(tx, device.TenantID)
}

// DeferCurrentProjection retains failed child/root work under its current fence.
func (s *Store) DeferCurrentProjection(ctx context.Context, tenant, device string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, _, e := lockCurrentRoute(tx, tenant, device); e != nil {
			return e
		}
		return tx.Exec(`UPDATE broker_state_projection_queue SET updated_at=now() WHERE tenant_id=? AND device_id=?`, tenant, device).Error
	})
}

// stateDelegation retains the route proof used by a determinate plugin status
// when creating a delayed automation intent. Native state remains unchanged.
func stateDelegation(tx *gorm.DB, device model.Device, root string, route routeRow) (*brokercontract.Delegation, error) {
	var candidates []struct{ Proof json.RawMessage }
	// The existing heartbeat-only state owner does not depend on the socket
	// observation table. Inspect its presence before querying, rather than
	// causing a missing-relation error that would abort the whole transition.
	var hasObservations bool
	e := tx.Raw("SELECT to_regclass('broker_connection_observations') IS NOT NULL").Scan(&hasObservations).Error
	if e != nil {
		return nil, e
	}
	if hasObservations {
		e = tx.Raw(`SELECT NULLIF(to_jsonb(o)->'delegated_route','null'::jsonb) AS proof FROM broker_connection_observations o WHERE tenant_id=? AND device_id=? AND broker_cell=? AND route_epoch=? AND observed_at>=now()-interval '60 seconds' AND observed_at<=now()+interval '5 seconds' AND received_at>=now()-interval '60 seconds' AND NULLIF(to_jsonb(o)->'delegated_route','null'::jsonb) IS NOT NULL ORDER BY observed_at DESC LIMIT 257`, device.TenantID, device.ID, route.BrokerCell, route.RouteEpoch).Scan(&candidates).Error
		if e != nil {
			return nil, e
		}
	}
	if len(candidates) > 256 {
		return nil, ErrFenced
	}
	var activity activityRow
	e = tx.Where("tenant_id=? AND device_id=?", device.TenantID, device.ID).Take(&activity).Error
	if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
		return nil, e
	}
	if e == nil && len(activity.DelegatedRoute) > 0 && string(activity.DelegatedRoute) != "null" {
		candidates = append(candidates, struct{ Proof json.RawMessage }{activity.DelegatedRoute})
	}
	for _, candidate := range candidates {
		var proof brokercontract.Delegation
		if json.Unmarshal(candidate.Proof, &proof) != nil {
			continue
		}
		e := brokerdelegate.Lock(tx, device.TenantID, &proof, false)
		if errors.Is(e, brokerroute.ErrFenced) || errors.Is(e, brokerroute.ErrConnecting) {
			continue
		}
		if e != nil {
			return nil, e
		}
		return &proof, nil
	}
	return nil, nil
}
