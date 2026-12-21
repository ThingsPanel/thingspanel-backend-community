-- The caller provides a transaction and psql variables derived from the verified tenant.
INSERT INTO device_access_templates(id,tenant_id,name,created_by,updated_by,configuration)
VALUES (:'cfg',:'native','水文站模板','clean143','clean143',jsonb_set(
'{"deviceKind":"standalone","model":null,"access":{"mode":"direct","protocol":"mqtt","providerId":null,"parameters":{},"credentialPolicy":{"kind":"none","autoRegister":false},"onlinePolicy":{"mode":"transport","timeoutSeconds":60},"connectionDirection":"device_to_platform","serviceInstanceId":null},"topicMappings":[],"processingScripts":[],"customFieldDefinitions":[]}'::jsonb,
'{model}',jsonb_build_object('modelId',:'model'::text,'publishedRevision',1))) ON CONFLICT DO NOTHING;
SELECT 1 / count(*) FROM device_access_templates WHERE tenant_id=:'native' AND id=:'cfg'
 AND created_by='clean143' AND thing_model_id=:'model' AND thing_model_snapshot_id=:'snap';
INSERT INTO devices(id,tenant_id,device_number,name,device_kind,activation_time_source,activation_state,created_by,updated_by)
SELECT id::uuid,:'native',:'prefix'||suffix,title,'standalone','not_activated','inactive','clean143','clean143'
 FROM (VALUES (:'a','-A','一号水文站'),(:'b','-B','二号水文站')) AS x(id,suffix,title) ON CONFLICT DO NOTHING;
INSERT INTO device_access_bindings(tenant_id,device_id,template_id,updated_by,runtime_provider_id,runtime_namespace,runtime_external_id)
SELECT tenant_id,id,:'cfg','clean143',:'provider','community',id::text
FROM devices WHERE tenant_id=:'native' AND id IN (:'a',:'b') AND created_by='clean143' ON CONFLICT DO NOTHING;
SELECT 1 / (count(*)=2)::int FROM device_access_bindings WHERE tenant_id=:'native' AND device_id IN (:'a',:'b')
 AND template_id=:'cfg' AND runtime_namespace='community' AND runtime_external_id=device_id::text AND updated_by='clean143';
