-- Base PostgreSQL gérée créée par une application (ADR 0023) : « app/odoo/<id> ».
-- Vide : base créée par le client. Une base d'application ne se supprime que par l'application.
ALTER TABLE databases ADD COLUMN IF NOT EXISTS managed_by VARCHAR(80) NOT NULL DEFAULT '';
