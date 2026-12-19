CREATE TABLE notification_templates (
 tenant_id text NOT NULL, id text NOT NULL,
 name text NOT NULL, event_type text NOT NULL CHECK (event_type IN ('alarm','direct')),
 channel text NOT NULL CHECK (channel IN ('email','sms')),
 title text NOT NULL, body text NOT NULL,
 version bigint NOT NULL DEFAULT 1 CHECK(version>0),
 revision bigint NOT NULL DEFAULT 0 CHECK(revision>=0),
 state text NOT NULL DEFAULT 'draft' CHECK(state IN ('draft','published','archived')),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(tenant_id,id)
);
CREATE INDEX notification_templates_by_time ON notification_templates(tenant_id,updated_at DESC,id);

CREATE TABLE notification_template_versions (
 tenant_id text NOT NULL, id text NOT NULL, template_id text NOT NULL,
 name text NOT NULL, event_type text NOT NULL, channel text NOT NULL,
 title text NOT NULL, body text NOT NULL,
 version bigint NOT NULL, revision bigint NOT NULL CHECK(revision>0),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(tenant_id,id), UNIQUE(tenant_id,template_id,revision),
 FOREIGN KEY(tenant_id,template_id) REFERENCES notification_templates(tenant_id,id)
);

CREATE TABLE notification_template_replays (
 tenant_id text NOT NULL, actor_id text NOT NULL, request_key text NOT NULL,
 digest text NOT NULL, response jsonb, created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(tenant_id,actor_id,request_key)
);
