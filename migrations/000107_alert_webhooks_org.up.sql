-- Webhooks d'alertes d'une organisation (ADR 0029 de Bisonet, lot 4) : les
-- alertes du réseau Bisonet partent aussi vers Slack, Telegram, Discord,
-- Mattermost ou un JSON signé. Un webhook appartient à un projet OU à une
-- organisation. events : alertes choisies (webhooks d'organisation) ; NULL
-- pour ceux d'un projet (toutes les alertes du projet).
ALTER TABLE alert_webhooks ALTER COLUMN project_id DROP NOT NULL;
ALTER TABLE alert_webhooks ADD COLUMN organization_id UUID REFERENCES organizations(id) ON DELETE CASCADE;
ALTER TABLE alert_webhooks ADD COLUMN events TEXT[];
ALTER TABLE alert_webhooks ADD CONSTRAINT alert_webhooks_scope CHECK ((project_id IS NULL) <> (organization_id IS NULL));
CREATE INDEX idx_alert_webhooks_org ON alert_webhooks (organization_id, created_at) WHERE organization_id IS NOT NULL;
