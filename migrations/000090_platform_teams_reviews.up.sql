-- Équipes et revues périodiques de l'exploitant (ADR 0021 §7.4 et §8, lot 7).

-- Équipes : groupes de personnes de l'équipe Bisorun. Une équipe est un
-- principal "group:{id}" : ses rôles sont des liaisons IAM ordinaires sous
-- platform, et le moteur les donne à chacun de ses membres (comme les groupes
-- d'une organisation, qui vivent dans iam_groups).
CREATE TABLE IF NOT EXISTS platform_teams (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    team_id      VARCHAR(63)  NOT NULL UNIQUE,
    display_name VARCHAR(100) NOT NULL,
    description  TEXT         NOT NULL DEFAULT '',
    created_by   TEXT         NOT NULL,
    created_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

-- Membres : des personnes de l'annuaire (platform_staff), retirées de toutes
-- leurs équipes à la suspension.
CREATE TABLE IF NOT EXISTS platform_team_members (
    team_id   UUID        NOT NULL REFERENCES platform_teams(id) ON DELETE CASCADE,
    user_id   UUID        NOT NULL REFERENCES platform_staff(user_id) ON DELETE CASCADE,
    added_by  TEXT        NOT NULL,
    added_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (team_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_platform_team_members_user ON platform_team_members(user_id);

-- Revue : chaque liaison d'exploitant donnée depuis le back-office (personne
-- ou équipe) est confirmée tous les 90 jours. Sans ligne, la période part de
-- la création de la liaison ; la ligne disparaît avec la liaison.
CREATE TABLE IF NOT EXISTS platform_access_reviews (
    binding_id   UUID PRIMARY KEY REFERENCES iam_bindings(id) ON DELETE CASCADE,
    -- Début de la période en cours (dernière confirmation).
    period_start TIMESTAMPTZ NOT NULL,
    confirmed_by TEXT        NOT NULL DEFAULT '',
    confirmed_at TIMESTAMPTZ,
    note         TEXT        NOT NULL DEFAULT '',
    -- Rappel envoyé pour la période en cours (14 jours avant l'échéance).
    reminded_at  TIMESTAMPTZ,
    -- Échéance passée sans décision, signalée (mode warn : liaison gardée).
    lapsed_at    TIMESTAMPTZ,
    CONSTRAINT platform_access_reviews_confirmed CHECK ((confirmed_at IS NULL) = (confirmed_by = ''))
);

-- Liaisons déjà en place : une première période de 90 jours à partir
-- d'aujourd'hui, pour qu'aucune n'échoie au déploiement.
INSERT INTO platform_access_reviews (binding_id, period_start)
SELECT b.id, NOW() FROM iam_bindings b
WHERE (b.resource_name = 'platform' OR b.resource_name LIKE 'platform/%')
  AND (b.principal LIKE 'user:%' OR b.principal LIKE 'group:%')
  AND b.created_by <> 'system:config'
ON CONFLICT (binding_id) DO NOTHING;
