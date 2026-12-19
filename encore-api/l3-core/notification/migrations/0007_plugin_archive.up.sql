-- History references immutable registration/config revisions. Only live registrations must be unique.
ALTER TABLE notification_plugin_registrations ADD COLUMN archived_at timestamptz,
  ADD CONSTRAINT archived_plugin_disabled CHECK (archived_at IS NULL OR NOT enabled);
ALTER TABLE notification_instances ADD COLUMN archived_at timestamptz,
  ADD CONSTRAINT archived_instance_disabled CHECK (archived_at IS NULL OR NOT enabled);
DO $$
DECLARE orig_name text;
BEGIN
  SELECT conname INTO STRICT orig_name FROM pg_constraint
  WHERE conrelid='notification_plugin_registrations'::regclass
    AND contype='u' AND pg_get_constraintdef(oid)='UNIQUE (plugin_id, plugin_version)';
  EXECUTE format('ALTER TABLE notification_plugin_registrations DROP CONSTRAINT %I',orig_name);
END $$;
CREATE UNIQUE INDEX notification_live_plugin_release ON notification_plugin_registrations(plugin_id,plugin_version) WHERE archived_at IS NULL;
