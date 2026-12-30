package uplink

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/viper"
	"gorm.io/gorm"
	"project/internal/brokercommands"
	"project/internal/brokerledger"
	"project/internal/model"
)

func TestNativeAutomationResponses(t *testing.T) {
	db, closeDB := statusActivityDB(t)
	defer closeDB()
	ctx := context.Background()
	if err := db.Create(&model.Device{ID: "gateway", TenantID: "tenant", DeviceNumber: "gw", IsEnabled: "enabled", ActivateFlag: "active", Voucher: "{}"}).Error; err != nil {
		t.Fatal(err)
	}
	parent := "gateway"
	if err := db.Create(&model.Device{ID: "meter", ParentID: &parent, TenantID: "tenant", DeviceNumber: "meter", IsEnabled: "enabled", ActivateFlag: "active", Voucher: "{}"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`
 INSERT INTO broker_transport_bindings VALUES ('tenant','gateway','cell',1,'active');
 CREATE TABLE device_id_reservations(id text PRIMARY KEY,tenant_id text,state text,deleted_at timestamptz);
 INSERT INTO device_id_reservations VALUES ('gateway','tenant','active',NULL),('meter','tenant','active',NULL);
 CREATE TABLE attribute_set_logs(device_id text,message_id text,status text,error_message text,rsp_data text);
 CREATE TABLE command_set_logs (LIKE attribute_set_logs)`).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, kind, stream, body, cell, want string }{
		{"attribute success", "attribute", MessageTypeGatewayAttributeSetResponse, `{"result":0}`, "cell", "3"},
		{"attribute failure", "attribute", MessageTypeGatewayAttributeSetResponse, `{"result":1}`, "cell", "4"},
		{"command success", "command", MessageTypeGatewayCommandResponse, `{"result":0,"method":"power","device_id":"meter"}`, "cell", "3"},
		{"wrong device", "command", MessageTypeGatewayCommandResponse, `{"result":0,"device_id":"other"}`, "cell", ""},
		{"wrong method", "command", MessageTypeGatewayCommandResponse, `{"result":0,"method":"reset"}`, "cell", ""},
		{"wrong message", "command", MessageTypeGatewayCommandResponse, `{"result":0,"message_id":"other"}`, "cell", ""},
		{"wrong cell", "command", MessageTypeGatewayCommandResponse, `{"result":0}`, "other", ""},
		{"retired route", "command", MessageTypeGatewayCommandResponse, `{"result":0}`, "cell", ""},
		{"disabled child", "attribute", MessageTypeGatewayAttributeSetResponse, `{"result":0}`, "cell", ""},
		{"duplicate result", "command", MessageTypeGatewayCommandResponse, `{"result":1,"result":0}`, "cell", ""},
		{"ambiguous result", "command", MessageTypeGatewayCommandResponse, `{"result":1,"Result":0}`, "cell", ""},
		{"wrong family", "attribute", MessageTypeGatewayCommandResponse, `{"result":0}`, "cell", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := uuid.NewString()
			raw := []byte(`{"Identifier":"power"}`)
			sum := sha256.Sum256(raw)
			row := brokercommands.Row{ID: id, TenantID: "tenant", DeviceID: "meter", TargetDeviceID: "gateway", Intent: "native_automation." + tc.kind, CallerID: "native-automation:test", IdempotencyKey: id, RouteCell: "cell", RouteEpoch: 1, CanonicalRequest: raw, CanonicalSHA256: sum[:], Payload: []byte("{}"), ExpiresAt: time.Now().Add(time.Minute), State: brokercommands.StateBrokerAccepted}
			if err := db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			table := tc.kind + "_set_logs"
			if err := db.Exec("INSERT INTO "+table+" (device_id,message_id,status) VALUES ('meter',?,'1')", id).Error; err != nil {
				t.Fatal(err)
			}
			msg := brokerledger.Message{DeviceID: "gateway", TenantID: "tenant", BrokerCell: tc.cell, RouteEpoch: 1, Stream: tc.stream, Payload: []byte(tc.body), Metadata: map[string]any{"message_id": id}}
			apply := func(tx *gorm.DB) error {
				switch tc.name {
				case "retired route":
					if err := tx.Exec("UPDATE broker_transport_bindings SET route_epoch=2").Error; err != nil {
						t.Fatal(err)
					}
				case "disabled child":
					if err := tx.Exec("UPDATE devices SET is_enabled='disabled' WHERE id='meter'").Error; err != nil {
						t.Fatal(err)
					}
				}
				return (&ReliableProcessor{}).Process(ctx, tx, msg)
			}
			wantState, wantLog := brokercommands.StateBrokerAccepted, "1"
			if tc.want != "" {
				wantLog = tc.want
				wantState = brokercommands.StateDeviceReportedSuccess
				if tc.want == "4" {
					wantState = brokercommands.StateDeviceReportedFailure
				}
			}
			for i := 0; i < 2; i++ {
				err := db.Transaction(apply)
				if (err == nil) != (tc.want != "") {
					t.Errorf("attempt %d: unexpected receipt outcome: %v", i, err)
				}
				current, err := brokercommands.New(db).GetScoped(ctx, "tenant", id)
				if err != nil || current.State != wantState {
					t.Fatalf("state=%s want %s: %v", current.State, wantState, err)
				}
				var status string
				if err := db.Raw("SELECT status FROM "+table+" WHERE message_id=?", id).Scan(&status).Error; err != nil || status != wantLog {
					t.Fatalf("log=%s want %s: %v", status, wantLog, err)
				}
			}
			if tc.want != "" {
				msg.Payload = []byte(`{"result":1}`)
				if tc.want == "4" {
					msg.Payload = []byte(`{"result":0}`)
				}
				if err := db.Transaction(apply); err == nil {
					t.Fatal("conflicting receipt accepted")
				}
				got, err := brokercommands.New(db).GetScoped(ctx, "tenant", id)
				if err != nil || got.State != wantState {
					t.Fatal("terminal receipt changed")
				}
			}
		})
	}
	t.Run("attribute timeout and late success", func(t *testing.T) {
		id := uuid.NewString()
		if err := db.Exec(`INSERT INTO broker_command_requests
		(id,tenant_id,device_id,target_device_id,caller_id,intent,idempotency_key,route_cell,route_epoch,
		canonical_request,canonical_sha256,payload,expires_at,state,updated_at)
		VALUES (?,'tenant','meter','gateway','native-automation:test','native_automation.attribute','late','cell',1,
		'{}',sha256('{}'::bytea),'{}',now()+interval '1 minute','broker_acknowledged',now()-interval '20 seconds')`, id).Error; err != nil {
			t.Fatal(err)
		}
		for _, table := range []string{"command_set_logs", "attribute_set_logs"} {
			if err := db.Exec("INSERT INTO "+table+" (device_id,message_id,status) VALUES ('meter',?,'1'),('other',?,'1')", id, id).Error; err != nil {
				t.Fatal(err)
			}
		}
		store := brokercommands.New(db)
		msg := brokerledger.Message{DeviceID: "gateway", TenantID: "tenant", BrokerCell: "cell", RouteEpoch: 1, Stream: MessageTypeGatewayAttributeSetResponse, Payload: []byte(`{"result":0}`), Metadata: map[string]any{"message_id": id}}
		old := viper.Get("mqtt.command_ack_timeout")
		viper.Set("mqtt.command_ack_timeout", "10s")
		t.Cleanup(func() { viper.Set("mqtt.command_ack_timeout", old) })
		if err := db.Transaction(func(tx *gorm.DB) error { return (&ReliableProcessor{}).Process(ctx, tx, msg) }); err == nil {
			t.Fatal("late receipt won before timeout sweep")
		}
		if _, err := store.MarkStaleDispatches(ctx, time.Minute, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		if err := db.Transaction(func(tx *gorm.DB) error { return (&ReliableProcessor{}).Process(ctx, tx, msg) }); err != nil {
			t.Fatal(err)
		}
		got, err := store.GetScoped(ctx, "tenant", id)
		if err != nil || got.State != brokercommands.StateFailed || got.LastError != "device acknowledgement timed out" {
			t.Fatal("lost timeout")
		}
		for _, table := range []string{"command_set_logs", "attribute_set_logs"} {
			var statuses []string
			if err := db.Table(table).Where("message_id=?", id).Order("device_id").Pluck("status", &statuses).Error; err != nil {
				t.Fatal(err)
			}
			want := "1"
			if table == "attribute_set_logs" {
				want = "2"
			}
			if len(statuses) != 2 || statuses[0] != want || statuses[1] != "1" {
				t.Errorf("%s statuses %v want [%s 1]", table, statuses, want)
			}
		}
	})
}
