package runtimeowner

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"encore.app/internal/runtimeowner/model"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Exercise the projection's ownership and replay decisions without a database.
// GORM builds SQL in dry-run mode. Inject the locked device rows in read order
// and observe all device, config and reservation writes.
type pluginProjectionTx struct {
	gorm.ConnPool
	gorm.TxCommitter
}

type projectionFixture struct {
	db      *gorm.DB
	created []model.Device
	writes  int
	update  map[string]any
}

func newProjectionFixture(t *testing.T, rows ...model.Device) *projectionFixture {
	t.Helper()
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pluginProjectionTx{}}), &gorm.Config{
		DryRun: true, DisableAutomaticPing: true, DisableNestedTransaction: true, Logger: logger.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	f := &projectionFixture{db: db}
	if err := db.Callback().Query().Replace("gorm:query", func(q *gorm.DB) {
		if len(rows) == 0 {
			q.AddError(gorm.ErrRecordNotFound)
			return
		}
		*q.Statement.Dest.(*model.Device) = rows[0]
		rows = rows[1:]
		q.RowsAffected = 1
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Create().Before("gorm:create").Register("observe:create", func(q *gorm.DB) {
		f.writes++
		if d, ok := q.Statement.Dest.(*model.Device); ok {
			f.created = append(f.created, *d)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Update().Before("gorm:update").Register("observe:update", func(q *gorm.DB) {
		f.writes++
		f.update, _ = q.Statement.Dest.(map[string]any)
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestPluginProjectionRequiresCompleteOwnedReplay(t *testing.T) {
	root := PluginTarget{ID: "gateway-1", Number: "GW1", Kind: "gateway", Protocol: "MODBUS_TCP", Generation: 4, Event: "event-1", Digest: "digest-1"}
	child := PluginTarget{ID: "meter-1", Number: "M1", Kind: "subdevice", Protocol: root.Protocol, Parent: root.ID, Address: "7", Generation: 2, Event: "event-2", Digest: "digest-2"}
	ctx := context.Background()
	apply := func(f *projectionFixture, targets ...PluginTarget) error {
		return ApplyPluginTargets(ctx, f.db, "tenant-a", "deployment-a", targets)
	}
	fresh := newProjectionFixture(t)
	if err := apply(fresh, root, child); err != nil {
		t.Fatal(err)
	}
	if len(fresh.created) != 2 {
		t.Fatalf("created %d devices", len(fresh.created))
	}
	for i, target := range []PluginTarget{root, child} {
		d := fresh.created[i]
		var marker pluginMarker
		if d.ID != target.ID || d.IsEnabled != "enabled" || d.ActivateFlag != "active" || d.AdditionalInfo == nil ||
			json.Unmarshal([]byte(*d.AdditionalInfo), &marker) != nil || marker != (pluginMarker{"deployment-a", target.Generation, target.Event, target.Digest}) {
			t.Fatalf("incorrect activation marker or state for %s", target.ID)
		}
	}
	gateway, meter := fresh.created[0], fresh.created[1]
	if meter.ParentID == nil || *meter.ParentID != root.ID || meter.SubDeviceAddr == nil || *meter.SubDeviceAddr != "7" {
		t.Fatal("missing route to station 7")
	}

	root.Replay, child.Replay = true, true
	replay := newProjectionFixture(t, gateway, meter)
	if err := apply(replay, root, child); err != nil || replay.writes != 0 {
		t.Fatalf("replay wrote %d rows: %v", replay.writes, err)
	}
	cases := []struct {
		name   string
		change func(*PluginTarget, *model.Device)
		want   error
	}{
		{"stale generation", func(c *PluginTarget, _ *model.Device) { c.Generation--; c.Replay = false }, ErrNativeRegistrationConflict},
		{"changed digest", func(c *PluginTarget, _ *model.Device) { c.Digest = "other" }, ErrNativeRegistrationConflict},
		{"changed event", func(c *PluginTarget, _ *model.Device) { c.Event = "other" }, ErrNativeRegistrationConflict},
		{"wrong gateway", func(c *PluginTarget, _ *model.Device) { c.Parent = "other" }, ErrNativeRegistrationInvalid},
		{"mixed protocols", func(c *PluginTarget, _ *model.Device) { c.Protocol = "MODBUS_RTU" }, ErrNativeRegistrationInvalid},
		{"different address", func(c *PluginTarget, _ *model.Device) { c.Address = "8" }, ErrNativeRegistrationConflict},
		{"foreign tenant", func(_ *PluginTarget, d *model.Device) { d.TenantID = "tenant-b" }, ErrNativeRegistrationConflict},
		{"unowned", func(_ *PluginTarget, d *model.Device) { d.AdditionalInfo = nil }, ErrNativeRegistrationConflict},
		{"disabled", func(_ *PluginTarget, d *model.Device) { d.IsEnabled = "disabled" }, ErrNativeRegistrationConflict},
		{"inactive", func(_ *PluginTarget, d *model.Device) { d.ActivateFlag = "inactive" }, ErrNativeRegistrationConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, d := child, meter
			tc.change(&c, &d)
			f := newProjectionFixture(t, gateway, d)
			if err := apply(f, root, c); !errors.Is(err, tc.want) || f.writes != 0 {
				t.Fatalf("writes=%d, got %v, want %v", f.writes, err, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		rows    []model.Device
		targets []PluginTarget
		want    error
	}{
		{nil, []PluginTarget{child}, ErrNativeRegistrationInvalid},
		{[]model.Device{gateway}, []PluginTarget{root, child}, ErrNativeRegistrationConflict},
	} {
		f := newProjectionFixture(t, tc.rows...)
		if err := apply(f, tc.targets...); !errors.Is(err, tc.want) || f.writes != 0 {
			t.Fatalf("invalid replay wrote %d rows: %v", f.writes, err)
		}
	}

	foreign := newProjectionFixture(t, gateway)
	if err := DisablePluginTarget(ctx, foreign.db, "tenant-a", "deployment-b", root.ID); !errors.Is(err, ErrNativeRegistrationConflict) || foreign.writes != 0 {
		t.Fatalf("foreign deployment disabled projection: %v", err)
	}
	owned := newProjectionFixture(t, gateway)
	if err := DisablePluginTarget(ctx, owned.db, "tenant-a", "deployment-a", root.ID); err != nil || owned.writes != 1 || owned.update["is_enabled"] != "disabled" || owned.update["is_online"] != 0 {
		t.Fatalf("disable writes=%d, err=%v", owned.writes, err)
	}
}
