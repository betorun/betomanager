ALTER TABLE projects DROP COLUMN IF EXISTS max_public_ports;
ALTER TABLE organizations DROP COLUMN IF EXISTS public_ports_enabled;
DROP TRIGGER IF EXISTS public_ports_release_orphan ON public_ports;
DROP FUNCTION IF EXISTS public_ports_release_orphan();
DROP TABLE IF EXISTS public_ports;
