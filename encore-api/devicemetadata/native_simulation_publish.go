package devicemetadata

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"encore.app/l1-access/authn"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errSimulationRejected = errors.New("simulation rejected")

var simulationDB = sync.OnceValues(func() (*pgxpool.Pool, error) {
	dsn := os.Getenv("TP_SIMULATOR_POSTGRES_DSN")
	if dsn == "" {
		return nil, errors.New("simulator storage not configured")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 4
	return pgxpool.NewWithConfig(context.Background(), cfg)
})

type nativeSimulationPublisher struct{}

func (nativeSimulationPublisher) Send(ctx context.Context, tenantID, deviceID, kind, dataJSON string) error {
	raw, err := mustRawTenantID()
	caller := authn.CurrentData()
	if err != nil || normalizePrincipalID(raw) != tenantID || caller == nil {
		return errSimulationRejected
	}
	runtimeID, err := lookupRuntimeDeviceID(ctx, tenantID, deviceID)
	if err != nil {
		return err
	}
	pool, err := simulationDB()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var username, password string
	err = pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if err := checkSimulationPolicy(ctx, tx, raw, caller.UserID, "api/v1/telemetry/datas/simulation/send"); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT COALESCE(voucher::jsonb->>'username',''),COALESCE(voucher::jsonb->>'password','')
 FROM public.devices WHERE id=$1 AND tenant_id=$2`, runtimeID, raw).Scan(&username, &password)
	})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && username == "" {
		return errSimulationRejected
	}
	if err != nil {
		return errors.New("simulator identity unavailable")
	}
	return publishSimulation(ctx, kind, username, password, dataJSON)
}

func simulationTopic(kind string) (string, error) {
	switch kind {
	case "attribute":
		return "devices/attributes/" + newID(), nil
	case "event":
		return "devices/event/" + newID(), nil
	case "telemetry":
		topic := os.Getenv("TP_SIMULATOR_TELEMETRY_TOPIC")
		if topic == "" {
			topic = "devices/telemetry"
		}
		if strings.ContainsAny(topic, "#+\x00") {
			return "", errors.New("invalid simulator topic")
		}
		return topic, nil
	default:
		return "", errSimulationRejected
	}
}

// Both destination and topic are operator-owned. The profile controls only the JSON payload.
func publishSimulation(ctx context.Context, kind, username, password, data string) error {
	broker := os.Getenv("TP_SIMULATOR_MQTT_BROKER")
	u, err := url.Parse(broker)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Path != "" || u.Fragment != "" || (u.Scheme != "ssl" && u.Scheme != "tcp") {
		return errors.New("invalid simulator broker")
	}
	topic, err := simulationTopic(kind)
	if err != nil {
		return err
	}
	opts := mqtt.NewClientOptions().AddBroker(broker).SetUsername(username).SetPassword(password).SetClientID("sim-" + newID()).SetAutoReconnect(false).SetConnectTimeout(3 * time.Second).SetWriteTimeout(3 * time.Second)
	client := mqtt.NewClient(opts)
	defer client.Disconnect(100)
	wait := func(token mqtt.Token) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-token.Done():
			if token.Error() != nil {
				return errors.New("simulator transport failed")
			}
			return nil
		}
	}
	if err := wait(client.Connect()); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return wait(client.Publish(topic, 1, false, []byte(data)))
}

// Match the existing Community user and object hierarchies. Never infer a
// user's tenant from input or let a missing policy table authorize a write.
func checkSimulationPolicy(ctx context.Context, tx pgx.Tx, tenant, subject, resource string) error {
	var ok bool
	err := tx.QueryRow(ctx, `WITH RECURSIVE
 subjects(id,depth) AS (SELECT $1::text,0 UNION SELECT c.v1::text,s.depth+1 FROM subjects s JOIN public.casbin_rule c ON c.ptype='g' AND c.v0=s.id WHERE s.depth<10),
 objects(id,depth) AS (SELECT $3::text,0 UNION SELECT c.v1::text,o.depth+1 FROM objects o JOIN public.casbin_rule c ON c.ptype='g2' AND c.v0=o.id WHERE o.depth<10)
 SELECT EXISTS(SELECT FROM public.users WHERE id=$1 AND tenant_id=$2 AND status='N') AND
 (NOT EXISTS(SELECT FROM objects WHERE depth=1) OR
 EXISTS(SELECT FROM public.casbin_rule p JOIN subjects s ON s.id=p.v0 JOIN objects o ON o.id=p.v1 WHERE p.ptype='p' AND p.v2='allow'))`, subject, tenant, resource).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return errSimulationRejected
	}
	return nil
}
