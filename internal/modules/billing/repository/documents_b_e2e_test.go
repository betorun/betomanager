package repository_test

// Avoirs, relevés mensuels, pro forma et export CSV (ADR 0022, lot B) sur
// un vrai Postgres (IAM_E2E=1 ; voir phase4_e2e_test.go).

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
	"github.com/thekrauss/kubemanager/internal/modules/billing/repository"
)

func TestE2E_CreditNotesStatementsProformasExport(t *testing.T) {
	db, org, project := e2e(t)
	ctx := context.Background()
	now := time.Date(2031, 5, 20, 9, 10, 0, 0, time.UTC)
	s := walletService(db, &now, &fakePayments{status: "succeeded"})
	s.Docs = repository.NewDocuments(db)
	s.Issuer = domain.Issuer{Name: "betorun SAS", Address: "Brazzaville, Congo", TaxID: "M2031", Country: "CG",
		VATRateBP: 1890, InvoicePrefix: "TST" + uuid.NewString()[:4], ReceiptPrefix: "RTS" + uuid.NewString()[:4]}

	p, err := s.SetProfile(ctx, org, domain.ProfileRequest{LegalName: "Bomba SARL", TaxID: "42", Address: "Dakar", Country: "sn"})
	require.NoError(t, err)
	assert.Equal(t, "NINEA", p.TaxIDLabel)

	// Mai : recharge, crédit d'essai, consommation.
	_, err = s.SetCharging(ctx, org, true, "e2e")
	require.NoError(t, err)
	v, err := s.CreateTopup(ctx, org, domain.TopupRequest{Amount: 50000, Phone: fmt.Sprintf("+24206%07d", rand.IntN(10_000_000)), Operator: "cg_mtn"}, "e2e")
	require.NoError(t, err)
	require.NoError(t, signed(t, s, "pay-"+v.ID, now))
	now = now.Add(2 * time.Hour)
	usageAt(t, db, org, project, now.Truncate(time.Hour).Add(-time.Hour), 10000)
	_, err = s.Charge(ctx)
	require.NoError(t, err)
	cash, credit, err := s.Ledger.Balances(ctx, org)
	require.NoError(t, err)

	// Juin : facture, reçu et relevé de mai (une seule fois).
	now = time.Date(2031, 6, 1, 3, 0, 0, 0, time.UTC)
	s.IssueDocuments(ctx)
	s.IssueDocuments(ctx)
	docs, err := s.Documents(ctx, org)
	require.NoError(t, err)
	byKind := map[string][]domain.DocumentView{}
	for _, d := range docs.Documents {
		byKind[d.Kind] = append(byKind[d.Kind], d)
	}
	require.Len(t, byKind[domain.DocInvoice], 1)
	require.Len(t, byKind[domain.DocReceipt], 1)
	require.Len(t, byKind[domain.DocStatement], 1, "un relevé par mois, idempotent")
	invoice, receipt, statement := byKind[domain.DocInvoice][0], byKind[domain.DocReceipt][0], byKind[domain.DocStatement][0]
	assert.Equal(t, "2031-05", statement.Period)
	assert.Regexp(t, `^REL-2031-\d{6}$`, statement.Number)
	assert.Equal(t, (cash + credit).Units(), statement.Total, "solde de fin de mois : argent + crédits")
	assert.Equal(t, int64(3500), invoice.Total)
	assert.Equal(t, int64(556), invoice.VAT)
	stPDF, err := s.DocumentPDF(ctx, org, uuid.MustParse(statement.ID))
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(stPDF.PDF, []byte("%PDF")))

	// Avoirs : sur une facture de l'organisation, avec un motif, jamais
	// plus que ce qui reste à corriger.
	req := func(id string, amount int64, reason string) domain.CreditNoteRequest {
		return domain.CreditNoteRequest{InvoiceID: id, Amount: amount, Reason: reason}
	}
	_, err = s.IssueCreditNote(ctx, org, req(invoice.ID, 1000, " "), "e2e")
	assert.ErrorIs(t, err, domain.ErrReasonRequired)
	_, err = s.IssueCreditNote(ctx, org, req(receipt.ID, 1000, "geste"), "e2e")
	assert.ErrorIs(t, err, domain.ErrCreditNoteInvoice, "un reçu ne se corrige pas par avoir")
	_, err = s.IssueCreditNote(ctx, uuid.New(), req(invoice.ID, 1000, "geste"), "e2e")
	assert.ErrorIs(t, err, domain.ErrCreditNoteInvoice, "la facture d'une autre organisation")
	_, err = s.IssueCreditNote(ctx, org, req(invoice.ID, 3501, "geste"), "e2e")
	assert.ErrorIs(t, err, domain.ErrCreditNoteAmount)

	note, err := s.IssueCreditNote(ctx, org, req(invoice.ID, 1000, "panne du 12 mai"), "e2e")
	require.NoError(t, err)
	assert.Equal(t, domain.DocCreditNote, note.Kind)
	assert.Regexp(t, `^AV-2031-\d{6}$`, note.Number)
	assert.Equal(t, invoice.ID, note.SourceID)
	assert.Equal(t, int64(159), note.VAT, "TVA au prorata : 1 000 × 556 / 3 500")
	cash2, _, err := s.Ledger.Balances(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, cash+domain.FromUnits(1000), cash2, "l'argent revient au solde")
	_, err = s.IssueCreditNote(ctx, org, req(invoice.ID, 2501, "geste"), "e2e")
	assert.ErrorIs(t, err, domain.ErrCreditNoteAmount, "il ne reste que 2 500 à corriger")
	_, err = s.IssueCreditNote(ctx, org, req(invoice.ID, 2500, "solde"), "e2e")
	require.NoError(t, err)
	var invoiceTotal int64
	require.NoError(t, db.Raw(`SELECT total FROM billing_documents WHERE id = ?`, invoice.ID).Scan(&invoiceTotal).Error)
	assert.Equal(t, domain.FromUnits(3500), domain.Milli(invoiceTotal), "la facture ne change pas")
	require.Error(t, db.Exec(`INSERT INTO billing_documents (id, organization_id, kind, number, currency, total, vat, vat_rate_bp, data, pdf, issued_at)
		VALUES (?, ?, 'credit_note', 'X', 'XAF', 1, 0, 0, '{}', '', NOW())`, uuid.New(), org).Error, "un avoir porte toujours sur une facture")

	// Pro forma : bornes de la recharge, 20 par jour.
	_, err = s.IssueProforma(ctx, org, domain.ProformaRequest{Amount: 0})
	assert.ErrorIs(t, err, domain.ErrProformaAmount)
	pf, err := s.IssueProforma(ctx, org, domain.ProformaRequest{Amount: 25000})
	require.NoError(t, err)
	assert.Equal(t, domain.DocProforma, pf.Kind)
	assert.Regexp(t, `^PF-2031-\d{6}$`, pf.Number)
	assert.Zero(t, pf.VAT)
	for range domain.ProformaPerDay - 1 {
		_, err = s.IssueProforma(ctx, org, domain.ProformaRequest{Amount: 1000})
		require.NoError(t, err)
	}
	_, err = s.IssueProforma(ctx, org, domain.ProformaRequest{Amount: 1000})
	assert.ErrorIs(t, err, domain.ErrProformaTooMany)
	cash3, _, err := s.Ledger.Balances(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, cash2+domain.FromUnits(2500), cash3, "un pro forma ne touche pas au solde")

	// Export CSV : mai et juin, une ligne par mouvement.
	_, _, err = s.ExportCSV(ctx, org, domain.ExportRequest{From: "2031-06-02", To: "2031-06-01"})
	assert.ErrorIs(t, err, domain.ErrExportRange)
	_, _, err = s.ExportCSV(ctx, org, domain.ExportRequest{From: "2029-01-01", To: "2031-06-01"})
	assert.ErrorIs(t, err, domain.ErrExportRange, "un an au plus")
	raw, name, err := s.ExportCSV(ctx, org, domain.ExportRequest{From: "2031-05-01", To: "2031-06-01"})
	require.NoError(t, err)
	assert.Equal(t, "bisorun-mouvements-2031-05-01-2031-06-01.csv", name)
	require.True(t, bytes.HasPrefix(raw, []byte("\xEF\xBB\xBF")))
	rows, err := csv.NewReader(bytes.NewReader(raw[3:])).ReadAll()
	require.NoError(t, err)
	require.Greater(t, len(rows), 3)
	assert.Equal(t, []string{"date_utc", "nature", "libelle_nature", "reference", "description", "argent", "credits", "total", "monnaie"}, rows[0])
	kinds := map[string]bool{}
	for _, r := range rows[1:] {
		kinds[r[1]] = true
	}
	assert.True(t, kinds[domain.TxTopup])
	assert.True(t, kinds[domain.TxUsage])
	assert.True(t, kinds[domain.TxCreditNote])
}
