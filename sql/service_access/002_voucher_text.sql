-- An inline certificate chain can exceed the historical 999-character limit.
-- Widen the column in place, preserving the original serialized credential and NOT NULL.
ALTER TABLE public.service_access ALTER COLUMN voucher TYPE text;
