-- ADR 0027 : ports publics TCP et UDP des conteneurs.
-- Une ligne par port publié. Le port public (NodePort) est unique par
-- cluster tant que la publication existe ; une fois rendu (released_at), il
-- n'est pas réattribué pendant 7 jours (vérifié à l'allocation).
CREATE TABLE IF NOT EXISTS public_ports (
    id             UUID PRIMARY KEY,
    cluster_key    VARCHAR(64) NOT NULL,
    node_port      INT NOT NULL CHECK (node_port BETWEEN 30000 AND 32767),
    protocol       VARCHAR(3) NOT NULL CHECK (protocol IN ('tcp', 'udp')),
    container_port INT NOT NULL CHECK (container_port BETWEEN 1 AND 65535),
    -- Supprimer le conteneur ou le projet rend le port (déclencheur).
    project_id     UUID REFERENCES projects (id) ON DELETE SET NULL,
    workload_id    UUID REFERENCES workloads (id) ON DELETE SET NULL,
    created_by     VARCHAR(255) NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    released_at    TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS public_ports_active_node_port
    ON public_ports (cluster_key, node_port) WHERE released_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS public_ports_active_container_port
    ON public_ports (workload_id, protocol, container_port) WHERE released_at IS NULL;
CREATE INDEX IF NOT EXISTS public_ports_project ON public_ports (project_id) WHERE released_at IS NULL;
CREATE INDEX IF NOT EXISTS public_ports_recent ON public_ports (cluster_key, released_at) WHERE released_at IS NOT NULL;

-- Conteneur ou projet supprimé : la publication est rendue à ce moment-là.
CREATE OR REPLACE FUNCTION public_ports_release_orphan() RETURNS trigger AS $$
BEGIN
    IF NEW.released_at IS NULL AND (NEW.workload_id IS NULL OR NEW.project_id IS NULL) THEN
        NEW.released_at := now();
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS public_ports_release_orphan ON public_ports;
CREATE TRIGGER public_ports_release_orphan BEFORE UPDATE OF workload_id, project_id ON public_ports
    FOR EACH ROW EXECUTE FUNCTION public_ports_release_orphan();

-- Autorisation par organisation, donnée par l'équipe sur demande.
ALTER TABLE organizations ADD COLUMN IF NOT EXISTS public_ports_enabled BOOLEAN NOT NULL DEFAULT false;
-- Plafond par projet (réglable par l'équipe).
ALTER TABLE projects ADD COLUMN IF NOT EXISTS max_public_ports INT NOT NULL DEFAULT 10;
