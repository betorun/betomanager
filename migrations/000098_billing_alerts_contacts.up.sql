-- ADR 0022, lot C : seuil d'alerte réglable par organisation et contacts de
-- facturation externes (confirmés par un lien avant de recevoir quoi que ce soit).
CREATE TABLE IF NOT EXISTS billing_alert_settings (
    organization_id UUID PRIMARY KEY REFERENCES organizations (id) ON DELETE CASCADE,
    -- kind : days (jours restants) ou amount (solde, en millièmes).
    kind            VARCHAR(10) NOT NULL CHECK (kind IN ('days', 'amount')),
    value           BIGINT      NOT NULL CHECK (value > 0),
    -- alerted : seuil franchi et prévenu ; réarmé quand le solde remonte.
    alerted         BOOLEAN     NOT NULL DEFAULT FALSE,
    updated_by      TEXT        NOT NULL DEFAULT '',
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS billing_contacts (
    id                 UUID PRIMARY KEY,
    organization_id    UUID        NOT NULL REFERENCES organizations (id) ON DELETE CASCADE,
    email              TEXT        NOT NULL,
    locale             VARCHAR(5)  NOT NULL DEFAULT '',
    -- Empreinte du jeton de confirmation (jamais en clair), valable 7 jours.
    confirm_hash       BYTEA,
    confirm_expires_at TIMESTAMPTZ,
    confirmed_at       TIMESTAMPTZ,
    created_by         TEXT        NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- removed_by : la personne de l'organisation, ou "contact" (lien d'arrêt).
    removed_at         TIMESTAMPTZ,
    removed_by         TEXT        NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_billing_contacts_email ON billing_contacts (organization_id, lower(email))
    WHERE removed_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_billing_contacts_confirm ON billing_contacts (confirm_hash)
    WHERE confirm_hash IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_billing_contacts_org ON billing_contacts (organization_id, created_at DESC);
