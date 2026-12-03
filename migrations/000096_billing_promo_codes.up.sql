-- Codes d'invitation (ADR 0022, décision 1) : crédit de bienvenue sans
-- agrégateur. Le code n'est jamais stocké en clair (empreinte HMAC).
CREATE TABLE billing_promo_codes (
    id          uuid PRIMARY KEY,
    code_hash   bytea NOT NULL UNIQUE,
    hint        text NOT NULL DEFAULT '',
    label       text NOT NULL,
    currency    text NOT NULL,
    amount      bigint NOT NULL CHECK (amount > 0),
    credit_days integer NOT NULL CHECK (credit_days > 0),
    ends_at     timestamptz NOT NULL,
    max_uses    integer NOT NULL CHECK (max_uses > 0),
    uses        integer NOT NULL DEFAULT 0 CHECK (uses >= 0 AND uses <= max_uses),
    disabled_at timestamptz,
    created_by  text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- Un code ne sert qu'une fois par organisation ; une personne ne reçoit
-- qu'un seul crédit de bienvenue, quelle que soit l'organisation.
CREATE TABLE billing_promo_redemptions (
    id              uuid PRIMARY KEY,
    code_id         uuid NOT NULL REFERENCES billing_promo_codes (id),
    organization_id uuid NOT NULL,
    principal       text NOT NULL,
    grant_id        uuid NOT NULL REFERENCES billing_credit_grants (id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (code_id, organization_id),
    UNIQUE (principal)
);
CREATE INDEX billing_promo_redemptions_org ON billing_promo_redemptions (organization_id);

-- Essais (réussis ou non), pour freiner la recherche d'un code par force
-- brute. Purgés au-delà d'un jour.
CREATE TABLE billing_promo_attempts (
    id              bigserial PRIMARY KEY,
    organization_id uuid NOT NULL,
    at              timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX billing_promo_attempts_org_at ON billing_promo_attempts (organization_id, at);
CREATE INDEX billing_promo_attempts_at ON billing_promo_attempts (at);
