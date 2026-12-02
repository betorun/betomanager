-- Élévation temporaire de l'équipe (ADR 0021 §7.1, lot 5). Une permission
-- marquée « élévation » n'est jamais utilisable en continu : la personne qui
-- la détient par ses rôles y est éligible, et l'active pour 15 min, 1 h ou
-- 4 h avec un motif. L'élévation ne donne aucun droit : elle déverrouille,
-- pour un temps, des permissions que les rôles accordent déjà.
CREATE TABLE IF NOT EXISTS platform_elevations (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- Ressource de l'exploitant (platform, une région, un cluster…) : couvre
    -- aussi ses descendantes.
    resource     TEXT NOT NULL,
    -- Permissions déverrouillées, figées à l'activation.
    permissions  TEXT[] NOT NULL,
    reason       TEXT NOT NULL,
    ticket       TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at   TIMESTAMPTZ NOT NULL,
    -- Fin avant le terme : rendue par la personne, remplacée, ou suspension.
    ended_at     TIMESTAMPTZ,
    ended_by     TEXT NOT NULL DEFAULT '',
    end_reason   TEXT NOT NULL DEFAULT '',
    CONSTRAINT platform_elevations_resource_check CHECK (resource = 'platform' OR resource LIKE 'platform/%'),
    CONSTRAINT platform_elevations_permissions_check CHECK (cardinality(permissions) > 0),
    CONSTRAINT platform_elevations_window_check CHECK (expires_at > created_at AND expires_at <= created_at + INTERVAL '4 hours'),
    CONSTRAINT platform_elevations_end_check CHECK ((ended_at IS NULL) = (end_reason = ''))
);

-- Contrôle à chaque geste : élévations en cours d'une personne.
CREATE INDEX IF NOT EXISTS platform_elevations_open_idx
    ON platform_elevations (user_id, expires_at) WHERE ended_at IS NULL;
-- Historique de « Mon accès ».
CREATE INDEX IF NOT EXISTS platform_elevations_user_idx
    ON platform_elevations (user_id, created_at DESC);
