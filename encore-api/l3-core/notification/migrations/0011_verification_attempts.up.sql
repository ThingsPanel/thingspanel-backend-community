-- Short-lived replay protection only. Never persist email, code or SMTP config.
CREATE TABLE notification_verification_attempts (
    request_id UUID PRIMARY KEY,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX notification_verification_expiry ON notification_verification_attempts (expires_at);
