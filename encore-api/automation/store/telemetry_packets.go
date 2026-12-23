package store

import (
	"context"
	"encoding/json"
	"encore.app/automation/domain"
	"errors"
)

// ProjectPackets is only used by the trusted direct adapter after checking
// every field against both trigger and recovery subscriptions.
func (s *Store) ProjectPackets(ctx context.Context, packets [][]IngestEvent) error {
	if len(packets) == 0 {
		return nil
	}
	rows := make([][5]any, 0, len(packets))
	for _, packet := range packets {
		if len(packet) == 0 {
			return errors.New("empty telemetry packet")
		}
		head := packet[0]
		samples := make([][4]any, len(packet))
		for i, e := range packet {
			if e.EventID == "" || e.TenantID != head.TenantID || e.DeviceID != head.DeviceID || e.Source != head.Source || !e.ObservedAt.Equal(head.ObservedAt) || e.Signal != domain.SignalTelemetry || e.InputClass != "telemetry" || e.Unit != "" || e.GatewayID != "" || e.CausalRoot != "" || e.CausalHop != 0 || len(e.Params) != 0 {
				return errors.New("non-direct packet")
			}
			samples[i] = [4]any{e.EventID, e.Key, e.Value, e.Quality}
		}
		rows = append(rows, [5]any{head.TenantID, head.DeviceID, head.ObservedAt, head.Source, samples})
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `
 WITH samples AS MATERIALIZED (
 SELECT DISTINCT ON (p->>0) p->>0 id,m->>0 tenant,m->>1 device,(m->>2)::timestamptz observed,
 m->>3 source,p->>1 key,p->2 value,p->>3 quality,mi,pi
 FROM jsonb_array_elements($1::jsonb) WITH ORDINALITY a(m,mi)
 CROSS JOIN LATERAL jsonb_array_elements(m->4) WITH ORDINALITY b(p,pi)
 ORDER BY p->>0,mi,pi
 ), reserved AS (
 INSERT INTO auto_telemetry_keys(event_id,seq,packed)
 SELECT s.id,nextval('auto_seq'),true FROM samples s
 WHERE NOT EXISTS(SELECT 1 FROM auto_inbox i WHERE i.event_id=s.id)
 ORDER BY mi,pi ON CONFLICT DO NOTHING RETURNING event_id,seq
 ), fresh AS MATERIALIZED (
 SELECT s.*,r.seq FROM samples s JOIN reserved r ON s.id=r.event_id
 ), saved AS (
 INSERT INTO auto_telemetry_packets(packet_id,tenant_id,device_id,observed_at,source,samples)
 SELECT min(id),tenant,device,observed,source,jsonb_agg(jsonb_build_array(id,key,value,quality,seq) ORDER BY pi)
 FROM fresh GROUP BY mi,tenant,device,observed,source
 )
 INSERT INTO auto_state(device_id,signal,key,tenant_id,value,quality,observed_at,seq)
 SELECT DISTINCT ON(device,key) device,'telemetry',key,tenant,value,quality,observed,seq
 FROM fresh ORDER BY device,key,observed DESC,seq DESC
 ON CONFLICT(device_id,signal,key) DO UPDATE SET value=excluded.value,quality=excluded.quality,
 unit=NULL,observed_at=excluded.observed_at,seq=excluded.seq,updated_at=now()
 WHERE auto_state.tenant_id=excluded.tenant_id AND (auto_state.observed_at,auto_state.seq)<=(excluded.observed_at,excluded.seq)`, string(data))
	return err
}
