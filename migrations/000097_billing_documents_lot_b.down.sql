ALTER TABLE billing_documents DROP CONSTRAINT IF EXISTS billing_documents_credit_note_source;
DROP INDEX IF EXISTS uq_billing_documents_statement;
DROP INDEX IF EXISTS idx_billing_documents_source;
ALTER TABLE billing_documents DROP COLUMN IF EXISTS source_document_id;
-- kind reste en VARCHAR(20) : des avoirs ou relevés déjà émis ne tiendraient
-- plus en 10 caractères, et un document émis ne se supprime pas.
