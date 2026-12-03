DROP INDEX IF EXISTS idx_billing_topups_link;
ALTER TABLE billing_topups DROP COLUMN IF EXISTS payment_link_id;
DROP TABLE IF EXISTS billing_payment_links;
