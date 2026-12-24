package devicemetadata

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"encore.app/internal/communityclient"
	"github.com/jackc/pgx/v5"
)

func TestExpectedCommandAdmission(t *testing.T) {
	dsn := os.Getenv("TP_READINGS_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated PostgreSQL required")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `CREATE TABLE users(id text,tenant_id text,status text);
 CREATE TABLE devices(id varchar(36),tenant_id varchar(36),is_enabled text,activate_flag text);
 CREATE TABLE casbin_rule(ptype text,v0 text,v1 text,v2 text);
 CREATE TABLE expected_datas(id varchar(36) primary key,device_id varchar(36),tenant_id varchar(36),status text,payload jsonb,created_at timestamptz,send_type text,expiry_time timestamptz,label text);
 CREATE TABLE broker_expected_context(expected_id text primary key,tenant_id text,device_id text,caller_id text,send_type text,payload_sha256 text);
 INSERT INTO users VALUES('owner','t','N'),('denied','t','N'),('foreign','other','N');
 INSERT INTO devices VALUES ('d','t','enabled','active'), ('inactive','t','enabled','inactive'), ('disabled','t','disabled','active');
 INSERT INTO casbin_rule VALUES ('g2','api/v1/expected/data','schedule',null),('g','owner','role',null),('p','role','schedule','allow');`)
	if err != nil {
		t.Fatal(err)
	}
	c := &nativeCommandAccepted{runtimeID: "d", identifier: "switch", executionID: "exec", parameters: json.RawMessage(`{"enabled":false,"level":0}`), timeoutSeconds: 12}
	for _, user := range []string{"denied", "foreign"} {
		if !errors.Is(insertExpectedCommand(ctx, tx, "t", user, c), communityclient.ErrRejected) {
			t.Fatal("unauthorized", user)
		}
	}
	for _, id := range []string{"inactive", "disabled"} {
		c.runtimeID = id
		if !errors.Is(insertExpectedCommand(ctx, tx, "t", "owner", c), communityclient.ErrRejected) {
			t.Fatal(id)
		}
	}
	c.runtimeID = "d"
	expired := time.Now().Add(-time.Hour)
	c.expiresAt = &expired
	if !errors.Is(insertExpectedCommand(ctx, tx, "t", "owner", c), communityclient.ErrRejected) {
		t.Fatal("expired")
	}
	c.expiresAt = nil
	if err := insertExpectedCommand(ctx, tx, "t", "owner", c); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(insertExpectedCommand(ctx, tx, "t", "owner", c), communityclient.ErrRejected) {
		t.Fatal("duplicate")
	}
	var payload, digest string
	if err := tx.QueryRow(ctx, `SELECT e.payload::text,b.payload_sha256 FROM expected_datas e JOIN broker_expected_context b ON e.id=b.expected_id WHERE b.caller_id='owner' AND e.status='pending' AND e.payload->'params'='{"enabled":false,"level":0}'::jsonb`).Scan(&payload, &digest); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(payload))
	if digest != hex.EncodeToString(sum[:]) {
		t.Fatal("persisted payload mismatch")
	}
}
