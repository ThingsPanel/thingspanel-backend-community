CREATE TABLE IF NOT EXISTS public.expected_admissions (
 request_id uuid PRIMARY KEY, body_digest bytea NOT NULL CHECK(octet_length(body_digest)=32),
 created_at timestamptz NOT NULL DEFAULT now()
);
