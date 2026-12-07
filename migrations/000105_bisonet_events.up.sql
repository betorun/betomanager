-- Lecture du flux d'événements de Bisonet (CloudSyncService.WatchEvents,
-- ADR 0001 de Bisonet). Le curseur dit où reprendre ; les event_id vus évitent
-- de traiter deux fois un événement livré « au moins une fois ».
CREATE TABLE IF NOT EXISTS bisonet_event_cursors (
    consumer   VARCHAR(64) PRIMARY KEY,
    cursor     TEXT        NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS bisonet_events_seen (
    event_id    VARCHAR(128) PRIMARY KEY,
    event_type  VARCHAR(128) NOT NULL DEFAULT '',
    tenant_id   VARCHAR(64)  NOT NULL DEFAULT '',
    status      VARCHAR(16)  NOT NULL CHECK (status IN ('handled', 'ignored', 'failed')),
    occurred_at TIMESTAMPTZ,
    seen_at     TIMESTAMPTZ  NOT NULL DEFAULT now()
);
-- Purge des événements vus après 30 jours.
CREATE INDEX IF NOT EXISTS bisonet_events_seen_seen_at ON bisonet_events_seen (seen_at);
-- Suivi des échecs.
CREATE INDEX IF NOT EXISTS bisonet_events_seen_failed ON bisonet_events_seen (seen_at) WHERE status = 'failed';
