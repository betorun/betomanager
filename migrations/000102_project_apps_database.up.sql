-- ADR 0023 : base PostgreSQL gérée d'une application (Odoo), distincte
-- d'un service du catalogue (addon_id).
ALTER TABLE project_apps ADD COLUMN IF NOT EXISTS database_id UUID REFERENCES databases (id) ON DELETE SET NULL;
