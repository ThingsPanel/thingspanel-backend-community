-- Authentication and lease refresh check for gateway children even when
-- a device has no template. Some minimal broker fixtures have no device tree.
DO $$
BEGIN
 IF (SELECT count(*) FROM pg_attribute
     WHERE attrelid=to_regclass('devices') AND NOT attisdropped
       AND attname IN ('tenant_id','parent_id','device_number','id')) = 4 THEN
   CREATE INDEX IF NOT EXISTS broker_devices_children_lookup ON devices(tenant_id,parent_id,device_number,id);
 END IF;
END $$;
