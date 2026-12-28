-- Draft command execution owner. Apply through the official broker schema
-- migration pipeline before enabling the managed runtime API.
CREATE TABLE IF NOT EXISTS public.broker_plugin_command_executions (
 command_id uuid PRIMARY KEY REFERENCES public.broker_command_requests(id) ON DELETE CASCADE,
 tenant_id varchar(36) NOT NULL,
 device_id varchar(36) NOT NULL,
 instance_id varchar(64) NOT NULL,
 generation bigint NOT NULL CHECK (generation > 0),
 route_epoch bigint NOT NULL CHECK (route_epoch > 0),
 wire_sha256 char(64) NOT NULL,
 claim_sha256 char(64) NOT NULL,
 state varchar(16) NOT NULL CHECK(state IN ('claimed','verified','failed','uncertain')),
 claimed_at timestamptz NOT NULL,
 completed_at timestamptz
);
