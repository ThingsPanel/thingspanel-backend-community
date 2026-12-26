-- Keep the credential opaque and preserve the original NOT NULL constraint.
-- @@
ALTER TABLE service_access MODIFY COLUMN voucher TEXT NOT NULL
