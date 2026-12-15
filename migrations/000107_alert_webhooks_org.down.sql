DELETE FROM alert_webhooks WHERE organization_id IS NOT NULL;
DROP INDEX IF EXISTS idx_alert_webhooks_org;
ALTER TABLE alert_webhooks DROP CONSTRAINT IF EXISTS alert_webhooks_scope;
ALTER TABLE alert_webhooks DROP COLUMN events;
ALTER TABLE alert_webhooks DROP COLUMN organization_id;
ALTER TABLE alert_webhooks ALTER COLUMN project_id SET NOT NULL;
