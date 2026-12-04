-- ADR 0023 : applications en un clic (WordPress d'abord). Une application
-- compose des objets ordinaires (conteneurs, service MariaDB), marqués
-- managed_by = app/<modèle>/<id> : rien de nouveau n'est facturé.
CREATE TABLE IF NOT EXISTS project_apps (
    id               UUID PRIMARY KEY,
    project_id       UUID         NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    name             VARCHAR(63)  NOT NULL,
    template         VARCHAR(32)  NOT NULL,
    version          VARCHAR(32)  NOT NULL,
    size             VARCHAR(32)  NOT NULL,
    disk             VARCHAR(16)  NOT NULL,
    -- Objets créés : le conteneur web, la tâche planifiée et le service de base.
    web_workload_id  UUID REFERENCES workloads (id) ON DELETE SET NULL,
    cron_workload_id UUID REFERENCES workloads (id) ON DELETE SET NULL,
    addon_id         UUID REFERENCES project_addons (id) ON DELETE SET NULL,
    created_by       VARCHAR(255) NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_project_apps_name ON project_apps (project_id, name);

-- Service porté par une application : ni suppression ni changement de
-- version par la page Services (l'application s'en charge).
ALTER TABLE project_addons ADD COLUMN IF NOT EXISTS managed_by VARCHAR(80) NOT NULL DEFAULT '';
