INSERT INTO device_id_reservations(id,tenant_id,state) VALUES (:'a',:'tenant','active'),(:'b',:'tenant','active') ON CONFLICT DO NOTHING;
SELECT 1 / (count(*)=2)::int FROM device_id_reservations WHERE tenant_id=:'tenant' AND id IN (:'a',:'b') AND state='active';
INSERT INTO device_configs(id,name,tenant_id,created_at,updated_at,device_type,protocol_type,native_thing_model_id,native_thing_model_snapshot_id,native_thing_model_revision,native_binding_revision)
VALUES (:'cfg','水文站模板',:'tenant',now(),now(),'1','MQTT',:'model',:'snap',1,1) ON CONFLICT DO NOTHING;
SELECT 1 / count(*) FROM device_configs WHERE tenant_id=:'tenant' AND id=:'cfg' AND native_thing_model_id=:'model' AND native_thing_model_snapshot_id=:'snap';
INSERT INTO devices(id,name,tenant_id,device_config_id,device_number,voucher,is_enabled,activate_flag,is_online,access_way,created_at,update_at)
SELECT id,title,:'tenant',:'cfg',:'prefix'||suffix,gen_random_uuid()::text,'enabled','active',0,'A',now(),now()
 FROM (VALUES (:'a','-A','一号水文站'),(:'b','-B','二号水文站')) AS x(id,suffix,title) ON CONFLICT DO NOTHING;
SELECT 1 / (count(*)=2)::int FROM devices WHERE tenant_id=:'tenant' AND id IN (:'a',:'b') AND device_config_id=:'cfg';
