-- Personnel de l'exploitant (ADR 0021 §8, lot 3) : l'annuaire de l'équipe
-- Bisorun et ses invitations. Les accès eux-mêmes restent des liaisons IAM
-- (iam_bindings) sur des ressources de l'exploitant (platform/…).

-- Une ligne par personne de l'équipe (un compte Bisorun ordinaire).
-- source : config (propriétaires et support déclarés dans la configuration,
-- jamais modifiés depuis le back-office) ou backoffice (invités).
CREATE TABLE IF NOT EXISTS platform_staff (
    user_id         UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    state           TEXT NOT NULL CHECK (state IN ('active', 'suspended')),
    source          TEXT NOT NULL CHECK (source IN ('config', 'backoffice')),
    invited_by      TEXT NOT NULL DEFAULT '',
    joined_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    suspended_at    TIMESTAMPTZ,
    suspended_by    TEXT NOT NULL DEFAULT '',
    suspend_reason  TEXT NOT NULL DEFAULT '',
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT platform_staff_suspended_check CHECK ((state = 'suspended') = (suspended_at IS NOT NULL))
);

-- Invitations : le lien (jeton, dont seule l'empreinte est gardée) vaut
-- 72 h. Les rôles proposés ne deviennent des liaisons qu'à l'acceptation,
-- par la personne invitée, connectée, avec un second facteur récent.
CREATE TABLE IF NOT EXISTS platform_staff_invitations (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email           TEXT NOT NULL,
    token_hash      BYTEA NOT NULL UNIQUE,
    bindings        JSONB NOT NULL,
    note            TEXT NOT NULL DEFAULT '',
    invited_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at      TIMESTAMPTZ NOT NULL,
    accepted_at     TIMESTAMPTZ,
    accepted_by     UUID REFERENCES users(id) ON DELETE SET NULL,
    revoked_at      TIMESTAMPTZ,
    revoked_by      TEXT NOT NULL DEFAULT '',
    CONSTRAINT platform_staff_invitations_email_check CHECK (email = lower(email) AND email <> ''),
    CONSTRAINT platform_staff_invitations_closed_check CHECK (accepted_at IS NULL OR revoked_at IS NULL)
);
-- Une seule invitation ouverte par adresse (une nouvelle retire l'ancienne).
CREATE UNIQUE INDEX IF NOT EXISTS uq_platform_staff_invitations_open
    ON platform_staff_invitations (email) WHERE accepted_at IS NULL AND revoked_at IS NULL;
