-- Export du journal Bisonet en continu (ADR 0031 de Bisonet, lot 2) : une
-- destination par ligne (webhook JSON signé ou stockage S3), lue par
-- l'envoyeur du worker. after_seq : dernier numéro du journal envoyé ; il
-- n'avance qu'après un envoi réussi. secrets_sealed : adresse du webhook et
-- secret de signature, ou clés S3 (chiffrés, jamais relus par l'API).
CREATE TABLE bisonet_log_streams (
    id               UUID PRIMARY KEY,
    organization_id  UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    kind             TEXT NOT NULL CHECK (kind IN ('configuration', 'network')),
    destination_type TEXT NOT NULL CHECK (destination_type IN ('webhook', 's3')),
    name             TEXT NOT NULL,
    enabled          BOOLEAN NOT NULL DEFAULT TRUE,
    settings         JSONB NOT NULL DEFAULT '{}',
    secrets_sealed   BYTEA NOT NULL,
    after_seq        BIGINT NOT NULL DEFAULT 0,
    last_event_at    TIMESTAMPTZ,
    pending_since    TIMESTAMPTZ, -- date du plus ancien événement en attente (lot en échec)
    caught_up        BOOLEAN NOT NULL DEFAULT FALSE,
    attempts         INTEGER NOT NULL DEFAULT 0,
    next_attempt_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    failing_since    TIMESTAMPTZ,
    paused_reason    TEXT NOT NULL DEFAULT '',
    last_success_at  TIMESTAMPTZ,
    last_error_at    TIMESTAMPTZ,
    last_error       TEXT NOT NULL DEFAULT '',
    created_by       TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL,
    updated_at       TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_bisonet_log_streams_org ON bisonet_log_streams (organization_id, created_at);
CREATE INDEX idx_bisonet_log_streams_due ON bisonet_log_streams (next_attempt_at) WHERE enabled AND paused_reason = '';

-- Lots envoyés (50 derniers par destination, pour la console).
CREATE TABLE bisonet_log_deliveries (
    id         BIGSERIAL PRIMARY KEY,
    stream_id  UUID NOT NULL REFERENCES bisonet_log_streams(id) ON DELETE CASCADE,
    at         TIMESTAMPTZ NOT NULL,
    events     INTEGER NOT NULL,
    first_seq  BIGINT NOT NULL,
    last_seq   BIGINT NOT NULL,
    status     TEXT NOT NULL,
    error      TEXT NOT NULL DEFAULT '',
    gap        BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE INDEX idx_bisonet_log_deliveries_stream ON bisonet_log_deliveries (stream_id, id DESC);
