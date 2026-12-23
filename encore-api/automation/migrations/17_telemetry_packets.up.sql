-- Only fully evaluated, unsubscribed telemetry can be packed. Raw ingress,
-- pending work and alarm receipts stay in auto_inbox. Both writers contend
-- on the same small event key so a retry after a rule change cannot fire.
CREATE TABLE IF NOT EXISTS auto_telemetry_keys (
 event_id text PRIMARY KEY, seq bigint NOT NULL, packed boolean NOT NULL
);
CREATE TABLE IF NOT EXISTS auto_telemetry_packets (
 packet_id text PRIMARY KEY, tenant_id text NOT NULL, device_id text NOT NULL,
 observed_at timestamptz NOT NULL, received_at timestamptz NOT NULL DEFAULT now(),
 source text NOT NULL, samples jsonb NOT NULL CHECK(jsonb_typeof(samples)='array' AND jsonb_array_length(samples)>0)
);
CREATE INDEX IF NOT EXISTS auto_packets_device_time ON auto_telemetry_packets(tenant_id,device_id,observed_at DESC);
CREATE OR REPLACE FUNCTION auto_reserve_raw_telemetry() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO auto_telemetry_keys(event_id,seq,packed) VALUES(NEW.event_id,NEW.seq,false)
 ON CONFLICT DO NOTHING;
 IF NOT FOUND THEN RETURN NULL; END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS auto_raw_telemetry_key ON auto_inbox;
CREATE TRIGGER auto_raw_telemetry_key BEFORE INSERT ON auto_inbox FOR EACH ROW
 WHEN (NEW.signal='telemetry') EXECUTE FUNCTION auto_reserve_raw_telemetry();

CREATE OR REPLACE VIEW auto_inbox_points AS
SELECT event_id,tenant_id,device_id,signal,key,value,unit,quality,observed_at,received_at,seq,source,
 params,processed_at,input_class,gateway_id,causal_root,causal_hop FROM auto_inbox
UNION ALL
SELECT p.item->>0,m.tenant_id,m.device_id,'telemetry',p.item->>1,p.item->2,NULL,p.item->>3,
 m.observed_at,m.received_at,(p.item->>4)::bigint,m.source,NULL,m.received_at,'telemetry',NULL,NULL,0
 FROM auto_telemetry_packets m CROSS JOIN LATERAL jsonb_array_elements(m.samples) p(item);
