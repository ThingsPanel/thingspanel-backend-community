package mqttadapter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	bc "project/internal/brokercontract"
	"project/internal/brokercontrol"
	"project/internal/brokerledger"
	"project/pkg/global"
)

type pluginRejectStore struct {
	quarantineTestAcceptor
	store *brokerledger.Store
}

func (s *pluginRejectStore) Reject(ctx context.Context, r brokerledger.Rejection) error {
	if err := s.quarantineTestAcceptor.Reject(ctx, r); err != nil {
		return err
	}
	_, _, err := s.store.RecordRejection(ctx, r)
	return err
}

func TestPluginQuarantinePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_BROKER_DATABASE_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	root, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal("open isolated PostgreSQL")
	}
	conn, err := root.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	db := root.Begin()
	defer db.Rollback()
	schema := "plugin_scope_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := db.Exec("CREATE SCHEMA " + schema + "; SET LOCAL search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	for _, migration := range []string{"008_quarantine.sql", "016_plugin_context.sql"} {
		sql, err := os.ReadFile(filepath.Join("..", "..", "..", "sql", "broker", migration))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(strings.ReplaceAll(string(sql), "public.", "")).Error; err != nil {
			t.Fatal(err)
		}
	}
	previous := global.DB
	global.DB = db
	defer func() { global.DB = previous }()
	ctx := context.Background()
	observed := time.Now().UTC().Add(-24 * time.Hour)
	p := bc.Principal{Kind: bc.PrincipalService, TenantID: "tenant-a", DeviceID: "http-service"}
	targets := []bc.PluginTarget{pluginTarget("allowed", "101", "plugin/HTTP/", bc.PrincipalDevice)}
	id, err := bc.PluginContextID(p, "cell", "instance", "connection", targets)
	if err != nil {
		t.Fatal(err)
	}
	grant := brokercontrol.PluginContext{ID: id, Principal: p, Targets: targets, BrokerCell: "cell",
		BrokerInstance: "instance", ConnectionID: "connection", IssuedAt: observed.Add(-time.Second), ExpiresAt: observed.Add(time.Minute)}
	if err := (&brokercontrol.GormRepository{DB: db}).StorePluginContext(ctx, grant); err != nil {
		t.Fatal(err)
	}
	wire := []byte("devices/telemetry")
	topic, err := bc.IngressTopic(p.TenantID, p.DeviceID, wire)
	if err != nil {
		t.Fatal(err)
	}
	meta := bc.Metadata{ContractVersion: bc.ContractVersion, TenantID: p.TenantID, PrincipalKind: p.Kind,
		PluginContextID: id, BrokerCell: "cell", BrokerInstance: "instance", ConnectionID: "connection",
		OriginalTopicB64: bc.EncodeOriginalTopic(wire), PolicyVersion: "policy", MappingVersion: "standard-v1",
		ObservedAt: observed, RouteEpoch: 1}
	packet := func(m bc.Metadata, target string) []byte {
		body, err := bc.EncodeEnvelope(p, m, []byte(`{"device_id":"`+target+`","values":"e30="}`))
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	a := NewAdapter(nil, nil, nil)
	a.inputProfile = "ingress_v1"
	a.ingressTrust = bc.TrustedMetadata{BrokerCell: "cell", BrokerInstance: "instance"}
	s := &pluginRejectStore{store: brokerledger.New(db)}
	a.SetIngressAcceptor(s)
	for _, change := range []func(*bc.Metadata){
		func(m *bc.Metadata) { m.ConnectionID = "other" },
		func(m *bc.Metadata) { m.ObservedAt = observed.Add(time.Hour) },
		func(m *bc.Metadata) { m.PluginContextID = strings.Repeat("0", 64) },
	} {
		bad := meta
		change(&bad)
		if err := a.HandleIngressMessage(topic, packet(bad, "foreign"), false); err == nil || s.rejectCalls != 0 {
			t.Fatal("invalid or missing grant must not authorize quarantine")
		}
	}
	body := packet(meta, "foreign")
	s.firstErr = errors.New("quarantine unavailable")
	if err := a.HandleIngressMessage(topic, body, false); !errors.Is(err, errPluginTargetOutsideScope) {
		t.Fatalf("failed persistence should prevent ACK: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := a.HandleIngressMessage(topic, body, false); err != nil {
			t.Fatal(err)
		}
	}
	var count int64
	if err := db.Table("broker_ingress_quarantine").Where("tenant_id=? AND device_id=? AND reason=? AND occurrences=2 AND body=?",
		p.TenantID, p.DeviceID, brokerledger.PluginTargetOutsideScope, body).Count(&count).Error; err != nil || count != 1 || s.acceptCalls != 0 {
		t.Fatalf("quarantined=%d accepted=%d err=%v", count, s.acceptCalls, err)
	}
	for _, hint := range []string{"allowed", "101"} {
		r := s.records[0]
		r.Body = packet(meta, hint)
		env, err := bc.ParseIngress(topic, r.Body, a.ingressTrust)
		if err != nil {
			t.Fatal(err)
		}
		if got, _, _, err := a.normalizePluginIngress(env); err != nil || got.DeviceID != "allowed" {
			t.Fatalf("authorized delivery: %v", err)
		}
		if _, _, err := s.store.RecordRejection(ctx, r); !errors.Is(err, brokerledger.ErrQuarantineFenced) {
			t.Fatalf("scope denial without proof: %v", err)
		}
	}
}
