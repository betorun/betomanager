-- ADR 0022, lot D : lien de paiement. La personne qui paie (patron, client
-- d'une agence, parent) recharge le wallet sans compte Bisorun.
CREATE TABLE IF NOT EXISTS billing_payment_links (
    id              UUID PRIMARY KEY,
    organization_id UUID        NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    -- Empreinte du jeton de l'URL (jamais en clair).
    token_hash      BYTEA       NOT NULL,
    -- amount : montant fixe en millièmes ; NULL : libre, dans les bornes.
    amount          BIGINT CHECK (amount IS NULL OR amount > 0),
    currency        VARCHAR(3)  NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL,
    -- attempts : demandes de paiement poussées par ce lien (bornées).
    attempts        INT         NOT NULL DEFAULT 0,
    created_by      TEXT        NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revoked_at      TIMESTAMPTZ,
    revoked_by      TEXT        NOT NULL DEFAULT '',
    -- Usage unique : payé par la recharge topup_id.
    paid_at         TIMESTAMPTZ,
    topup_id        UUID
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_billing_payment_links_token ON billing_payment_links (token_hash);
CREATE INDEX IF NOT EXISTS idx_billing_payment_links_org ON billing_payment_links (organization_id, created_at DESC);

ALTER TABLE billing_topups ADD COLUMN IF NOT EXISTS payment_link_id UUID
    REFERENCES billing_payment_links (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS idx_billing_topups_link ON billing_topups (payment_link_id)
    WHERE payment_link_id IS NOT NULL;
