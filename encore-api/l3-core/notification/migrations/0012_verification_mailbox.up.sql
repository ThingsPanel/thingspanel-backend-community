-- Singleton override only. Existing installations continue using their deployment SMTP config.
CREATE TABLE notification_verification_mailbox (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    version BIGINT NOT NULL CHECK (version > 0),
    key_ref TEXT NOT NULL,
    ciphertext BYTEA NOT NULL,
    aad_version INTEGER NOT NULL,
    updated_by TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
