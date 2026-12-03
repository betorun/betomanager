-- ADR 0022, lot B : avoirs (liés à une facture), relevés mensuels, pro
-- forma. Les documents restent immuables (trigger append-only).
ALTER TABLE billing_documents ALTER COLUMN kind TYPE VARCHAR(20);
ALTER TABLE billing_documents ADD COLUMN IF NOT EXISTS source_document_id UUID REFERENCES billing_documents (id);
CREATE INDEX IF NOT EXISTS idx_billing_documents_source ON billing_documents (source_document_id)
    WHERE source_document_id IS NOT NULL;
-- Un relevé par organisation et par mois.
CREATE UNIQUE INDEX IF NOT EXISTS uq_billing_documents_statement ON billing_documents (organization_id, period)
    WHERE kind = 'statement';
-- Un avoir porte toujours sur une facture. NOT VALID : contrôlé pour toute
-- nouvelle ligne ; les avoirs déjà émis (après un retour en arrière qui a
-- retiré la colonne) ne bloquent pas la remontée.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'billing_documents_credit_note_source') THEN
        ALTER TABLE billing_documents ADD CONSTRAINT billing_documents_credit_note_source
            CHECK (kind <> 'credit_note' OR source_document_id IS NOT NULL) NOT VALID;
    END IF;
END $$;
