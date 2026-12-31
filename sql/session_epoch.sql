-- Run on the PostgreSQL platform database with ON_ERROR_STOP before startup.
BEGIN;
ALTER TABLE public.users ADD COLUMN IF NOT EXISTS auth_version bigint NOT NULL DEFAULT 0 CHECK (auth_version >= 0);
CREATE OR REPLACE FUNCTION public.tp_user_session_epoch() RETURNS trigger
LANGUAGE plpgsql AS $epoch$
BEGIN
 IF NEW.status IS DISTINCT FROM OLD.status OR NEW.authority IS DISTINCT FROM OLD.authority
    OR NEW.tenant_id IS DISTINCT FROM OLD.tenant_id OR NEW.password IS DISTINCT FROM OLD.password THEN
    -- Native owner may already have advanced the column in the same UPDATE.
    NEW.auth_version := GREATEST(OLD.auth_version + 1, NEW.auth_version);
 ELSE
    NEW.auth_version := GREATEST(OLD.auth_version, NEW.auth_version);
 END IF;
 RETURN NEW;
END;
$epoch$;
DO $setup$
BEGIN
 IF NOT EXISTS (SELECT FROM pg_trigger WHERE tgrelid='public.users'::regclass AND tgname='tp_user_session_epoch') THEN
    -- Existing sessions can predate both the claim and a prior freeze.
    UPDATE public.users SET auth_version=auth_version+1;
    CREATE TRIGGER tp_user_session_epoch BEFORE UPDATE OF status,authority,tenant_id,password,auth_version
    ON public.users FOR EACH ROW EXECUTE FUNCTION public.tp_user_session_epoch();
 END IF;
END;
$setup$;
COMMIT;
