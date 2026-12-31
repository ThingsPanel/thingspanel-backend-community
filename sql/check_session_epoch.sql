-- Required before startup. psql -X -v ON_ERROR_STOP=1 -f sql/check_session_epoch.sql
DO $check$
BEGIN
 IF NOT EXISTS (SELECT FROM information_schema.columns WHERE table_schema='public'
     AND table_name='users' AND column_name='auth_version' AND data_type='bigint'
     AND is_nullable='NO' AND column_default IN ('0','0::bigint'))
 OR NOT EXISTS (SELECT FROM pg_trigger WHERE tgrelid='public.users'::regclass
     AND tgname='tp_user_session_epoch' AND tgenabled IN ('O','A') AND NOT tgisinternal
     AND tgfoid=to_regprocedure('public.tp_user_session_epoch()')
     AND tgtype=19 AND (SELECT count(*) FROM pg_attribute a WHERE a.attrelid=tgrelid
       AND a.attnum=ANY(tgattr) AND a.attname IN ('status','authority','tenant_id','password','auth_version'))=5)
 THEN RAISE EXCEPTION 'session revocation schema unavailable; apply sql/session_epoch.sql before starting the service';
 END IF;
END;
$check$;
