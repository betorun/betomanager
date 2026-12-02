-- Validation à deux de l'équipe (ADR 0021 §7.2, lot 6). Un geste « 2 »
-- d'une personne crée une demande ; une autre personne, qui détient
-- iam.approvals.approve et le geste lui-même sur la même ressource,
-- l'approuve. La personne refait alors le geste à l'identique : il passe une
-- seule fois.
--
-- Le corps de la requête n'est jamais gardé (il peut porter un kubeconfig) :
-- seulement son empreinte, et un résumé où les champs secrets sont masqués.
CREATE TABLE IF NOT EXISTS platform_approvals (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    requester_id   UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    permission     TEXT NOT NULL,
    resource       TEXT NOT NULL,
    method         TEXT NOT NULL,
    path           TEXT NOT NULL,
    -- Cible de l'équipe (organisation d'un client…), si la route en a une.
    target         TEXT NOT NULL DEFAULT '',
    -- sha256(méthode, adresse, corps canonique), en hexadécimal.
    fingerprint    TEXT NOT NULL,
    summary        JSONB NOT NULL DEFAULT '{}'::jsonb,
    -- Le résumé ne masque rien : la console peut rejouer le geste elle-même.
    replayable     BOOLEAN NOT NULL DEFAULT FALSE,
    amount         BIGINT,
    currency       TEXT NOT NULL DEFAULT '',
    reason         TEXT NOT NULL,
    state          TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'rejected', 'cancelled', 'expired', 'executing', 'executed', 'failed')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at     TIMESTAMPTZ NOT NULL,
    decided_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    decided_at     TIMESTAMPTZ,
    decision_note  TEXT NOT NULL DEFAULT '',
    executed_at    TIMESTAMPTZ,
    result_status  INT,
    CONSTRAINT platform_approvals_window_check CHECK (expires_at > created_at),
    CONSTRAINT platform_approvals_self_check CHECK (decided_by IS NULL OR decided_by <> requester_id),
    CONSTRAINT platform_approvals_decided_check CHECK ((state IN ('pending', 'cancelled', 'expired')) OR decided_at IS NOT NULL)
);

-- Demandes à traiter, et celles d'une personne.
CREATE INDEX IF NOT EXISTS platform_approvals_state_idx ON platform_approvals (state, created_at DESC);
CREATE INDEX IF NOT EXISTS platform_approvals_requester_idx ON platform_approvals (requester_id, created_at DESC);
-- Une seule demande ouverte par geste identique d'une personne.
CREATE UNIQUE INDEX IF NOT EXISTS platform_approvals_open_idx
    ON platform_approvals (requester_id, fingerprint) WHERE state IN ('pending', 'approved', 'executing');
