-- A plugin applies this intent itself. The MQTT dispatcher must never acknowledge it.
ALTER TABLE device_runtime_outbox DROP CONSTRAINT device_runtime_outbox_kind_valid;
ALTER TABLE device_runtime_outbox ADD CONSTRAINT device_runtime_outbox_kind_valid
    CHECK (kind IN ('administrative_state','template_binding','gateway_binding','device_deletion',
                    'credential_change','device_renumber','device_activation'));
CREATE UNIQUE INDEX uq_runtime_device_activation_generation
    ON device_runtime_outbox (tenant_id,device_id,generation) WHERE kind='device_activation';
