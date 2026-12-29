package brokercommands

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"os"
	"path/filepath"
	downlink "project/internal/downlink/message"
	"project/internal/pluginidentity"
	"strings"
	"sync"
	"testing"
	"time"
)

func pluginFixture(t *testing.T) (*Store, *gorm.DB, pluginidentity.Identity, PluginExecutionRequest) {
	t.Helper()
	return pluginFixtureFor(t, "http-poll")
}
func pluginFixtureFor(t *testing.T, service string) (*Store, *gorm.DB, pluginidentity.Identity, PluginExecutionRequest) {
	t.Helper()
	store, db := postgresStore(t)
	sql := []string{
		"ALTER TABLE devices ADD COLUMN activate_flag text DEFAULT 'active', ADD COLUMN device_number text, ADD COLUMN service_access_id text, ADD COLUMN access_way text",
		"CREATE TABLE service_access (id text PRIMARY KEY, tenant_id text NOT NULL, service_plugin_id text NOT NULL)",
		"CREATE TABLE service_plugins (id text PRIMARY KEY, service_type int, service_identifier text, service_config text)",
	}
	for _, s := range sql {
		if e := db.Exec(s).Error; e != nil {
			t.Fatal(e)
		}
	}
	if e := db.AutoMigrate(&pluginidentity.Record{}); e != nil {
		t.Fatal(e)
	}
	m, e := os.ReadFile(filepath.Join("..", "..", "sql", "broker", "028_plugin_command_executions.sql"))
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Exec(strings.ReplaceAll(string(m), "public.", "")).Error; e != nil {
		t.Fatal(e)
	}
	tenant, device, access, plug := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, x := range []struct {
		s string
		a []any
	}{
		{"INSERT INTO service_plugins(id,service_type,service_identifier,service_config) VALUES (?,2,?,?)", []any{plug, service, `{"sub_topic_prefix":"plugin/` + service + `/"}`}},
		{"INSERT INTO service_access(id,tenant_id,service_plugin_id) VALUES (?,?,?)", []any{access, tenant, plug}},
		{"INSERT INTO devices(id,tenant_id,is_enabled,device_number,service_access_id,access_way) VALUES (?,?,'enabled','fixture',?,'B')", []any{device, tenant, access}},
		{"INSERT INTO broker_transport_bindings(tenant_id,device_id,broker_cell,route_epoch,phase) VALUES (?,?,'test-cell',1,'active')", []any{tenant, device}},
	} {
		if e := db.Exec(x.s, x.a...).Error; e != nil {
			t.Fatal(e)
		}
	}
	id := pluginidentity.Identity{InstanceID: uuid.NewString(), PluginInstance: service, ServiceIdentifier: service, TenantID: tenant, Generation: 1}
	live := pluginidentity.Record{InstanceID: id.InstanceID, PluginInstance: id.PluginInstance, ServiceIdentifier: id.ServiceIdentifier, TenantID: id.TenantID, Generation: 1, SecretSHA256: strings.Repeat("a", 64), CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	if e := db.Create(&live).Error; e != nil {
		t.Fatal(e)
	}
	wire := []byte(`{"method":"set_power","params":{"on":true}}`)
	p := PreparedCommand{Message: downlink.Message{DeviceID: device, DeviceNumber: "fixture", DeviceType: "1", Type: "command", TopicPrefix: "plugin/" + service + "/"}, Encoded: wire, MappingVersion: "standard-v1"}
	body, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	row := Row{ID: uuid.NewString(), TenantID: tenant, DeviceID: device, TargetDeviceID: device, CallerID: "owner", Intent: "manual.command", IdempotencyKey: "fixture", RouteCell: "test-cell", RouteEpoch: 1, CanonicalRequest: wire, CanonicalSHA256: make([]byte, 32), Payload: body, ExpiresAt: time.Now().Add(time.Minute), State: StateBrokerAccepted, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if e := db.Create(&row).Error; e != nil {
		t.Fatal(e)
	}
	return store, db, id, PluginExecutionRequest{CommandID: row.ID, DeviceID: device, WireSHA256: pluginDigest(string(wire))}
}
func TestPostgresPluginExecutionClaimConcurrentAndComplete(t *testing.T) {
	s, db, id, req := pluginFixture(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	var wins []string
	var mu sync.Mutex
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := s.PluginClaim(ctx, id, req)
			if e != nil {
				t.Error(e)
				return
			}
			if r.State == "execute" {
				mu.Lock()
				wins = append(wins, r.ClaimToken)
				mu.Unlock()
			} else if r.State != "claimed" || r.ClaimToken != "" {
				t.Error("unexpected duplicate")
			}
		}()
	}
	wg.Wait()
	if len(wins) != 1 {
		t.Fatalf("expected 1 claimant, got %d", len(wins))
	}
	s = New(db)
	r, e := s.PluginClaim(ctx, id, req)
	if e != nil || r.State != "claimed" || r.ClaimToken != "" {
		t.Fatal("restart replay", e, r.State)
	}
	req.ClaimToken = strings.Repeat("a", 64)
	req.Result = "verified"
	if _, e = s.PluginComplete(ctx, id, req); e == nil {
		t.Fatal("wrong claim accepted")
	}
	req.ClaimToken = wins[0]
	r, e = s.PluginComplete(ctx, id, req)
	if e != nil || r.State != "verified" {
		t.Fatal("complete", e, r.State)
	}
	r, e = s.PluginComplete(ctx, id, req)
	if e != nil || r.State != "verified" {
		t.Fatal("duplicate complete", e, r.State)
	}
	req.Result = "failed"
	if _, e = s.PluginComplete(ctx, id, req); e == nil {
		t.Fatal("changed completion accepted")
	}
	var stored PluginExecution
	if e = db.Where("command_id=?", req.CommandID).Take(&stored).Error; e != nil || stored.ClaimSHA256 == wins[0] {
		t.Fatal("secret stored directly")
	}
}
func TestPostgresPluginExecutionRejectsStaleOrForeign(t *testing.T) {
	for _, test := range []string{"tenant", "service", "device", "wire", "expired", "epoch", "revoked", "generation", "terminal", "unbind"} {
		t.Run(test, func(t *testing.T) {
			s, db, id, req := pluginFixture(t)
			switch test {
			case "tenant":
				id.TenantID = uuid.NewString()
			case "service":
				id.ServiceIdentifier = "other"
			case "device":
				req.DeviceID = uuid.NewString()
			case "wire":
				req.WireSHA256 = strings.Repeat("f", 64)
			case "expired":
				if e := db.Model(&Row{}).Where("id=?", req.CommandID).Update("expires_at", time.Now().Add(-time.Second)).Error; e != nil {
					t.Fatal(e)
				}
			case "epoch":
				if e := db.Exec("UPDATE broker_transport_bindings SET route_epoch=2").Error; e != nil {
					t.Fatal(e)
				}
			case "revoked":
				if e := db.Model(&pluginidentity.Record{}).Where("instance_id=?", id.InstanceID).Update("revoked_at", time.Now()).Error; e != nil {
					t.Fatal(e)
				}
			case "generation":
				id.Generation = 2
			case "terminal":
				if e := db.Model(&Row{}).Where("id=?", req.CommandID).Update("state", StateDeviceReportedSuccess).Error; e != nil {
					t.Fatal(e)
				}
			case "unbind":
				if e := db.Exec("UPDATE devices SET service_access_id=NULL").Error; e != nil {
					t.Fatal(e)
				}
			}
			if _, e := s.PluginClaim(context.Background(), id, req); e == nil {
				t.Fatal("unauthorized claim accepted")
			}
			var count int64
			if e := db.Model(&PluginExecution{}).Count(&count).Error; e != nil || count != 0 {
				t.Fatal("unexpected execution row", e, count)
			}
		})
	}
}

func TestPostgresPluginExecutionECHONETExactScoped(t *testing.T) {
	s, db, id, req := pluginFixtureFor(t, "echonet-lite")
	for _, mutate := range []func(pluginidentity.Identity) pluginidentity.Identity{
		func(i pluginidentity.Identity) pluginidentity.Identity {
			i.ServiceIdentifier = "http-poll"
			i.PluginInstance = "http-poll"
			return i
		},
		func(i pluginidentity.Identity) pluginidentity.Identity { i.PluginInstance = "http-poll"; return i },
		func(i pluginidentity.Identity) pluginidentity.Identity {
			i.ServiceIdentifier = "broadlink-local"
			i.PluginInstance = "broadlink-local"
			return i
		},
	} {
		if _, e := s.PluginClaim(context.Background(), mutate(id), req); e == nil {
			t.Fatal("foreign connector allowed")
		}
	}
	var token string
	for i := 0; i < 2; i++ {
		r, e := s.PluginClaim(context.Background(), id, req)
		if e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			if r.State != "execute" || r.ClaimToken == "" {
				t.Fatal(r.State)
			}
			token = r.ClaimToken
		} else if r.State != "claimed" || r.ClaimToken != "" {
			t.Fatal("duplicate execution")
		}
	}
	req.ClaimToken = token
	req.Result = "verified"
	if e := db.Exec("UPDATE service_plugins SET service_config=?", `{"sub_topic_prefix":"plugin/http-poll/"}`).Error; e != nil {
		t.Fatal(e)
	}
	if _, e := s.PluginComplete(context.Background(), id, req); e == nil {
		t.Fatal("changed routing permitted")
	}
	if e := db.Exec("UPDATE service_plugins SET service_config=?", `{"sub_topic_prefix":"plugin/echonet-lite/"}`).Error; e != nil {
		t.Fatal(e)
	}
	r, e := s.PluginComplete(context.Background(), id, req)
	if e != nil || r.State != "verified" {
		t.Fatal("authorized completion", e, r.State)
	}
}

func TestPostgresPluginExecutionBroadlinkExactScoped(t *testing.T) {
	s, db, id, req := pluginFixtureFor(t, "broadlink-local")
	for _, mutate := range []func(pluginidentity.Identity) pluginidentity.Identity{
		func(i pluginidentity.Identity) pluginidentity.Identity {
			i.ServiceIdentifier = "http-poll"
			i.PluginInstance = "http-poll"
			return i
		},
		func(i pluginidentity.Identity) pluginidentity.Identity { i.PluginInstance = "http-poll"; return i },
		func(i pluginidentity.Identity) pluginidentity.Identity {
			i.ServiceIdentifier = "echonet-lite"
			i.PluginInstance = "echonet-lite"
			return i
		},
	} {
		if _, e := s.PluginClaim(context.Background(), mutate(id), req); e == nil {
			t.Fatal("foreign connector allowed")
		}
	}
	var token string
	for i := 0; i < 2; i++ {
		r, e := s.PluginClaim(context.Background(), id, req)
		if e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			if r.State != "execute" || r.ClaimToken == "" {
				t.Fatal(r.State)
			}
			token = r.ClaimToken
		} else if r.State != "claimed" || r.ClaimToken != "" {
			t.Fatal("duplicate execution")
		}
	}
	req.ClaimToken = token
	req.Result = "verified"
	if e := db.Exec("UPDATE service_plugins SET service_config=?", `{"sub_topic_prefix":"plugin/http-poll/"}`).Error; e != nil {
		t.Fatal(e)
	}
	if _, e := s.PluginComplete(context.Background(), id, req); e == nil {
		t.Fatal("changed routing permitted")
	}
	if e := db.Exec("UPDATE service_plugins SET service_config=?", `{"sub_topic_prefix":"plugin/broadlink-local/"}`).Error; e != nil {
		t.Fatal(e)
	}
	r, e := s.PluginComplete(context.Background(), id, req)
	if e != nil || r.State != "verified" {
		t.Fatal("authorized completion", e, r.State)
	}
}
