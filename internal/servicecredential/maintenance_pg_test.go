package servicecredential

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCredentialMaintenancePG(t *testing.T) {
	dsn := os.Getenv("TP_CREDENTIAL_MAINTENANCE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("fresh isolated PG required")
	}
	if !strings.Contains(dsn, "host=127.0.0.1") || !strings.Contains(dsn, "dbname=credential_maintenance_fixture") {
		t.Fatal("fresh local fixture required")
	}
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	ctx := context.Background()
	var occupied bool
	if e = db.QueryRow("SELECT EXISTS(SELECT 1 FROM pg_tables WHERE schemaname='public')").Scan(&occupied); e != nil || occupied {
		t.Fatal("fresh database required")
	}
	for _, f := range []string{"official_service_access_prefix.sql", "private_credentials.candidate.sql", "official_runtime_identity.sql", "private_grants.candidate.sql", "official_owner_scope.sql"} {
		raw, e := os.ReadFile("testdata/" + f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(raw)); e != nil {
			t.Fatal(e)
		}
	}
	for _, q := range []string{"INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('p','fixture','netatmo-weather',2,now(),now())", "INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('a','fixture','p','ref','tenant-a',now(),now()),('b','fixture2','p','ref','tenant-b',now(),now()),('c','fixture3','p','ref','tenant-b',now(),now())", "INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_fixture','netatmo-weather','netatmo-weather','',1,repeat('a',64),now()+interval '10 minutes')"} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	seedOwnerFixture(t, db, "netatmo-weather")
	a := Scope{"tenant-a", "a", "p", "netatmo-weather", "netatmo_oauth_v1"}
	b := Scope{"tenant-b", "b", "p", "netatmo-weather", "netatmo_oauth_v1"}
	c := Scope{"tenant-b", "c", "p", "netatmo-weather", "netatmo_oauth_v1"}
	id := RuntimeIdentity{"pri_fixture", "netatmo-weather", "netatmo-weather", "", 1}
	old, _, keys := makeRing(t, 1, nil)
	next, _, _ := makeRing(t, 2, keys)
	raw, _ := json.Marshal(netatmoPair{"fixture-access-old", "fixture-refresh-old", time.Now().Add(time.Hour), []string{"read_station"}})
	s := NewStore(db, old)
	for _, p := range []Scope{a, b, c} {
		if e = s.Provision(ctx, p, 0, raw); e != nil {
			t.Fatal(e)
		}
	}
	g := NewGrantStore(db)
	issued, e := g.IssueForOwner(ctx, fixtureOwner(a.TenantID), a.AccessID, "read", 30*time.Second)
	grant := issued.raw
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []Scope{b, c} {
		if _, e = s.ClaimOAuth(ctx, p, 1); e != nil {
			t.Fatal(e)
		}
	}
	// Mark only fixture b's already committed provider operation abandoned.
	if _, e = db.Exec("UPDATE service_access_credentials SET claimed_at=clock_timestamp()-interval '5 minutes' WHERE access_id='b'"); e != nil {
		t.Fatal(e)
	}
	if _, e = RewrapReadyCredential(ctx, db, next, b, 1); !errors.Is(e, ErrConflict) {
		t.Fatal("refreshing key rotation allowed")
	}
	var wg sync.WaitGroup
	counts := make(chan int64, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); n, e := SweepAbandonedOAuth(ctx, db, time.Minute, 1); counts <- n; errs <- e }()
	}
	wg.Wait()
	close(counts)
	close(errs)
	var count int64
	for n := range counts {
		count += n
	}
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if count != 1 {
		t.Fatal("sweep double claim or fresh claim reset")
	}
	var state string
	var rev int64
	var blob []byte
	if e = db.QueryRow("SELECT state,revision,ciphertext FROM service_access_credentials WHERE access_id='b'").Scan(&state, &rev, &blob); e != nil || state != "reauthorize" || rev != 2 || blob != nil {
		t.Fatal("abandoned OAuth not fenced")
	}
	if _, e = s.ClaimOAuth(ctx, b, 1); e == nil {
		t.Fatal("old refresh retry permitted")
	}
	if e = s.CompleteOAuth(ctx, b, 1, "wrong", raw); e == nil {
		t.Fatal("late response permitted")
	}
	if e = db.QueryRow("SELECT state FROM service_access_credentials WHERE access_id='c'").Scan(&state); e != nil || state != "refreshing" {
		t.Fatal("fresh claim changed")
	}
	if rev, e = RewrapReadyCredential(ctx, db, next, a, 1); e != nil || rev != 2 {
		t.Fatal("rewrap failed", e)
	}
	actual, rev, e := NewStore(db, next).ReadReady(ctx, a)
	if e != nil || rev != 2 || string(actual) != string(raw) {
		t.Fatal("rotated ciphertext lost")
	}
	if _, _, e = s.ReadReady(ctx, a); e == nil {
		t.Fatal("old keyring could read new ciphertext")
	}
	// The single-use grant carries the old revision; rewrap must deny it.
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = consumeInTx(ctx, tx, grant, id, a, "read"); e == nil {
		t.Fatal("old grant survived rewrap")
	}
	_ = tx.Rollback()
	if _, e = RewrapReadyCredential(ctx, db, old, a, 2); e == nil {
		t.Fatal("key version downgrade permitted")
	}
	if rev, e = RewrapReadyCredential(ctx, db, next, a, 2); e != nil || rev != 2 {
		t.Fatal("idempotent current version rewrap")
	}
	if _, e = RewrapReadyCredential(ctx, db, next, a, 1); !errors.Is(e, ErrConflict) {
		t.Fatal("stale rewrap unexpectedly permitted")
	}
	t.Log("PASS real PG bounded concurrent abandoned-claim fencing, no retry/late resurrection, keyring version migration and old grant rejection")
	// Actual target-bound validated one-shot HomeKit result. Use only synthetic keys.
	for _, q := range []string{"INSERT INTO service_plugins(id,name,service_identifier,service_type,create_at,update_at) VALUES('hp','hap-fixture','homekit-controller',2,now(),now())", "INSERT INTO service_access(id,name,service_plugin_id,voucher,tenant_id,create_at,update_at) VALUES('ha','hap-fixture','hp','ref','tenant-a',now(),now())", "INSERT INTO plugin_runtime_identities(instance_id,plugin_instance,service_identifier,tenant_id,generation,secret_sha256,expires_at) VALUES('pri_hap','homekit-controller','homekit-controller','',1,repeat('b',64),now()+interval '10 minutes')"} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	seedInstallFixture(t, db, "homekit-controller")
	hs := Scope{"tenant-a", "ha", "hp", "homekit-controller", "hap_ip_v1"}
	hid := RuntimeIdentity{"pri_hap", "homekit-controller", "homekit-controller", "", 1}
	ap, _, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	ip := netip.MustParseAddr("192.168.12.3")
	const aid = "AA:BB:CC:DD:EE:FF"
	rec, _ := json.Marshal(map[string]any{"AccessoryIP": ip.String(), "AccessoryPort": 51239, "AccessoryPairingID": aid, "AccessoryLTPK": hex.EncodeToString(ap), "iOSPairingId": "e82fc6d5-50e0-4a84-b3e7-8a1470092f41", "iOSDeviceLTSK": hex.EncodeToString(priv.Seed()), "iOSDeviceLTPK": hex.EncodeToString(pub), "Connection": "IP"})
	defer clear(rec)
	if e = NewStore(db, next).Provision(ctx, hs, 0, rec); e != nil {
		t.Fatal(e)
	}
	target := HAPTarget{ip, 51239, aid, 2}
	sibling := HAPTarget{ip, 51239, aid, 3}
	owner := fixtureOwner("tenant-a")
	if _, e = g.IssueHAPForOwner(ctx, owner, hs.AccessID, target, time.Second); e == nil {
		t.Fatal("unapproved target issued")
	}
	if _, e = g.SetHAPTargetForOwner(ctx, next, fixtureOwner("tenant-b"), hs, 0, 1, target); e == nil {
		t.Fatal("foreign tenant approved target")
	}
	if _, e = g.SetHAPTargetForOwner(ctx, next, owner, hs, 0, 1, HAPTarget{netip.MustParseAddr("192.168.12.4"), 51239, aid, 2}); e == nil {
		t.Fatal("foreign endpoint approved")
	}
	if pr, e := g.SetHAPTargetForOwner(ctx, next, owner, hs, 0, 1, target); e != nil || pr != 1 {
		t.Fatal("approved owner target", e)
	}
	if _, e = g.SetHAPTargetForOwner(ctx, next, owner, hs, 0, 1, sibling); e == nil {
		t.Fatal("stale target revision")
	}
	if _, e = g.IssueHAPForOwner(ctx, owner, hs.AccessID, sibling, time.Second); e == nil {
		t.Fatal("foreign child grant")
	}
	issueHAP := func(target HAPTarget) string {
		t.Helper()
		issued, e := g.IssueHAPForOwner(ctx, owner, hs.AccessID, target, 30*time.Second)
		if e != nil {
			t.Fatal(e)
		}
		return issued.raw
	}
	deny := func(raw string, target HAPTarget) {
		t.Helper()
		if v, e := g.useHAPForAuthorizedTarget(ctx, next, raw, hid, hs, "read", target); e == nil || v != nil {
			t.Fatal("invalid target released record")
		}
	}
	legacy, e := g.IssueForOwner(ctx, owner, hs.AccessID, "read", 30*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	deny(legacy.raw, target)
	hg := issueHAP(target)
	deny(hg, HAPTarget{netip.MustParseAddr("192.168.12.4"), 51239, aid, 2})
	deny(hg, sibling)
	got, e := g.useHAPForAuthorizedTarget(ctx, next, hg, hid, hs, "read", target)
	if e != nil || string(got) != string(rec) {
		t.Fatal("authorized HAP child grant failed", e)
	}
	clear(got)
	deny(hg, target)
	// Target changes and changes back still invalidate pre-change handles.
	stale := issueHAP(target)
	if pr, e := g.SetHAPTargetForOwner(ctx, next, owner, hs, 1, 1, sibling); e != nil || pr != 2 {
		t.Fatal("rebind sibling", e)
	}
	deny(stale, target)
	deny(stale, sibling)
	siblingGrant := issueHAP(sibling)
	if pr, e := g.SetHAPTargetForOwner(ctx, next, owner, hs, 2, 1, target); e != nil || pr != 3 {
		t.Fatal("rebind original", e)
	}
	deny(stale, target)
	deny(siblingGrant, target)
	revoked := issueHAP(target)
	if e = g.RevokeHAPTargetForOwner(ctx, fixtureOwner("tenant-b"), hs, 3); e == nil {
		t.Fatal("foreign revoke")
	}
	if e = g.RevokeHAPTargetForOwner(ctx, owner, hs, 3); e != nil {
		t.Fatal("revoke", e)
	}
	deny(revoked, target)
	if _, e = g.IssueHAPForOwner(ctx, owner, hs.AccessID, target, time.Second); e == nil {
		t.Fatal("revoked child issued")
	}
	if pr, e := g.SetHAPTargetForOwner(ctx, next, owner, hs, 4, 1, target); e != nil || pr != 5 {
		t.Fatal("reapprove", e)
	}
	deny(revoked, target)
	oldRecord := issueHAP(target)
	if e = NewStore(db, next).Provision(ctx, hs, 1, rec); e != nil {
		t.Fatal("credential rotation", e)
	}
	deny(oldRecord, target)
	if _, e = g.IssueHAPForOwner(ctx, owner, hs.AccessID, target, time.Second); e == nil {
		t.Fatal("stale credential policy issued")
	}
	if pr, e := g.SetHAPTargetForOwner(ctx, next, owner, hs, 5, 2, target); e != nil || pr != 6 {
		t.Fatal("reapprove credential", e)
	}
	newGrant := issueHAP(target)
	var wins int
	var mu sync.Mutex
	var wait sync.WaitGroup
	for i := 0; i < 16; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			v, e := g.useHAPForAuthorizedTarget(ctx, next, newGrant, hid, hs, "read", target)
			if e == nil {
				clear(v)
				mu.Lock()
				wins++
				mu.Unlock()
			} else if v != nil {
				t.Error("denied returned plaintext")
			}
		}()
	}
	wait.Wait()
	if wins != 1 {
		t.Fatalf("target grant wins=%d", wins)
	}
	// Exercise trusted operation result fencing, not another key-release test.
	// Transport fixture runs outside the transaction; a concurrent owner
	// revoke must be able to commit before any result leaves the broker.
	reading := uint8(42)
	invoked := 0
	normal := func(ctx context.Context, approved HAPTarget, raw []byte) (hapLightReading, error) {
		invoked++
		if ctx.Err() != nil || approved != target || string(raw) != string(rec) {
			t.Fatal("transport received unapproved target")
		}
		return hapLightReading{On: true, Brightness: &reading}, nil
	}
	good := issueHAP(target)
	r, e := g.readHAPForAuthorizedTarget(ctx, next, good, hid, hs, target, normal)
	if e != nil || !r.On || r.Brightness == nil || *r.Brightness != 42 || invoked != 1 {
		t.Fatal("trusted read failed", e)
	}
	if r, e = g.readHAPForAuthorizedTarget(ctx, next, good, hid, hs, target, normal); e == nil || r.On || r.Brightness != nil || invoked != 1 {
		t.Fatal("trusted replay accepted")
	}
	if r, e = g.readHAPForAuthorizedTarget(ctx, next, issueHAP(target), hid, hs, sibling, normal); e == nil || r.On || r.Brightness != nil || invoked != 1 {
		t.Fatal("trusted sibling accepted")
	}
	pending := issueHAP(target)
	revokedDuring := func(ctx context.Context, approved HAPTarget, raw []byte) (hapLightReading, error) {
		r, e := normal(ctx, approved, raw)
		if e != nil {
			return r, e
		}
		// No database lock is held by the broker during the external read.
		if e = g.RevokeHAPTargetForOwner(ctx, owner, hs, 6); e != nil {
			t.Fatal("revoke during operation", e)
		}
		return r, nil
	}
	if r, e = g.readHAPForAuthorizedTarget(ctx, next, pending, hid, hs, target, revokedDuring); e == nil || r.On || r.Brightness != nil || invoked != 2 {
		t.Fatal("post-revoke data escaped")
	}
	if pr, e := g.SetHAPTargetForOwner(ctx, next, owner, hs, 7, 2, target); e != nil || pr != 8 {
		t.Fatal("new policy", e)
	}
	badReading := uint8(101)
	invalid := func(context.Context, HAPTarget, []byte) (hapLightReading, error) {
		return hapLightReading{On: true, Brightness: &badReading}, nil
	}
	if r, e = g.readHAPForAuthorizedTarget(ctx, next, issueHAP(target), hid, hs, target, invalid); e == nil || r.On || r.Brightness != nil {
		t.Fatal("invalid read escaped")
	}
	if r, e = g.readHAPForAuthorizedTarget(ctx, next, issueHAP(target), hid, hs, target, func(context.Context, HAPTarget, []byte) (hapLightReading, error) {
		return hapLightReading{}, errors.New("private synthetic transport detail")
	}); e != ErrUnavailable || r.On || r.Brightness != nil {
		t.Fatal("unsanitized transport failure")
	}
	// Credential replacement fences a late but otherwise valid transport result.
	rotateDuring := func(ctx context.Context, approved HAPTarget, raw []byte) (hapLightReading, error) {
		r, e := normal(ctx, approved, raw)
		if e != nil {
			return r, e
		}
		if e = NewStore(db, next).Provision(ctx, hs, 2, rec); e != nil {
			t.Fatal("rotate during operation", e)
		}
		return r, nil
	}
	if r, e = g.readHAPForAuthorizedTarget(ctx, next, issueHAP(target), hid, hs, target, rotateDuring); e == nil || r.On || r.Brightness != nil {
		t.Fatal("post-rotation data escaped")
	}
	t.Log("PASS actual PG trusted HAP result-only operation: replay/foreign child denied pre-transport, concurrent revoke/credential rotation fences result, invalid reading and private error denied")
	t.Log("PASS actual PG owner authorized target AID, wrong sibling, stale revision, legacy grant, rebind ABA, revoke and reapprove, credential replacement and 16-way single release")
	t.Log("PASS actual PG HAP current target validation before single-use grant commit; wrong target returns nothing and duplicate denies")

}
