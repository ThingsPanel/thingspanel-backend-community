ALTER TABLE notification_deliveries ADD COLUMN simulated BOOLEAN NOT NULL DEFAULT FALSE;
-- Historical voice deliveries retain the immutable account version used at intake.
UPDATE notification_deliveries d SET simulated=TRUE
FROM notification_instance_configs c JOIN notification_plugin_registrations p ON p.id=c.plugin_registration_id
WHERE (d.tenant_id,d.instance_id,d.config_version)=(c.tenant_id,c.instance_id,c.config_version)
AND p.plugin_id='thingspanel.aliyunvoice' AND p.plugin_version='1.0.0' AND c.config->>'mode'='simulate';
