-- ADR 0023 : Valkey d'une application (Chatwoot : files Sidekiq, sessions),
-- service du catalogue marqué par l'application.
ALTER TABLE project_apps ADD COLUMN IF NOT EXISTS cache_addon_id UUID REFERENCES project_addons (id) ON DELETE SET NULL;
