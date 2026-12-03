package pdf

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

// PDF_OUT=/chemin/facture.pdf : écrit l'exemple pour le regarder.
func TestRender(t *testing.T) {
	issuer := domain.Issuer{Name: "betorun SAS", Address: "12 avenue de l'Indépendance, Brazzaville", TaxID: "M2026000042", Country: "CG", VATRateBP: 1890}
	data := domain.DocData{Issuer: issuer, OrgName: "bomba",
		Customer: domain.Profile{LegalName: "Bomba SARL", TaxID: "NIU-42", Address: "Pointe-Noire", Country: "CG"},
		Lines: []domain.DocLine{
			{Label: "Conteneurs", Amount: domain.FromUnits(18000)},
			{Label: "Bases de données", Amount: domain.FromUnits(3500)},
			{Label: "Offre gratuite du mois", Amount: -domain.FromUnits(3800)},
		},
		PaidByCredits: domain.FromUnits(5000), PaidByCash: domain.FromUnits(12700)}
	cash := domain.FromUnits(12700)
	out, err := Render(Doc{Kind: domain.DocInvoice, Number: "BTR-2026-000042", Period: "2026-11", Currency: "XAF",
		IssuedAt: time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC), Data: data, Total: cash, VAT: domain.SplitVAT(cash, 1890), VATRateBP: 1890})
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(out, []byte("%PDF")))
	if p := os.Getenv("PDF_OUT"); p != "" {
		require.NoError(t, os.WriteFile(p, out, 0o600))
	}

	receipt, err := Render(Doc{Kind: domain.DocReceipt, Number: "REC-2026-000007", Currency: "XAF", IssuedAt: time.Now(),
		Data: domain.DocData{Issuer: issuer, OrgName: "bomba", Payment: "MTN Mobile Money +242 •••• 4567",
			Lines: []domain.DocLine{{Label: "Recharge du solde prépayé", Amount: domain.FromUnits(20000)}}}, Total: domain.FromUnits(20000)})
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(receipt, []byte("%PDF")))
}

func TestSplitVAT(t *testing.T) {
	assert.Equal(t, domain.Milli(556350), domain.SplitVAT(domain.FromUnits(3500), 1890))
	assert.Zero(t, domain.SplitVAT(domain.FromUnits(3500), 0))
}

func TestRender_LotB(t *testing.T) {
	issuer := domain.Issuer{Name: "betorun SAS", Address: "Brazzaville", TaxID: "M2026000042", Country: "CG", VATRateBP: 1890,
		PaymentInstructions: "Virement : IBAN CG00 0000"}
	cust := domain.Profile{LegalName: "Teranga SARL", TaxID: "0042", Address: "Dakar", Country: "SN"}
	at := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	note, err := Render(Doc{Kind: domain.DocCreditNote, Number: "AV-2026-000001", Period: "2026-11", Currency: "XOF", IssuedAt: at,
		Data: domain.DocData{Issuer: issuer, Customer: cust, SourceNumber: "BTR-2026-000042", Reason: "panne",
			Lines: []domain.DocLine{{Label: "Avoir sur la facture BTR-2026-000042", Amount: domain.FromUnits(1000)}}},
		Total: domain.FromUnits(1000), VAT: domain.FromUnits(159), VATRateBP: 1890})
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(note, []byte("%PDF")))
	valid := at.Add(30 * 24 * time.Hour)
	pf, err := Render(Doc{Kind: domain.DocProforma, Number: "PF-2026-000001", Currency: "XOF", IssuedAt: at, DueAt: &valid,
		Data:  domain.DocData{Issuer: issuer, Customer: cust, Lines: []domain.DocLine{{Label: "Recharge du solde prépayé", Amount: domain.FromUnits(25000)}}},
		Total: domain.FromUnits(25000)})
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(pf, []byte("%PDF")))
	st := domain.StatementData{Opening: domain.FromUnits(1000), Closing: domain.FromUnits(-200),
		Movements: []domain.DocLine{{Label: "Recharges", Amount: domain.FromUnits(5000)}, {Label: "Consommation", Amount: -domain.FromUnits(6200)}},
		Projects:  []domain.DocLine{{Label: "boutique", Amount: domain.FromUnits(6200)}}}
	rel, err := Render(Doc{Kind: domain.DocStatement, Number: "REL-2026-000001", Period: "2026-11", Currency: "XOF", IssuedAt: at,
		Statement: &st, Data: domain.DocData{Issuer: issuer, Customer: cust}, Total: st.Closing})
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(rel, []byte("%PDF")))
	if p := os.Getenv("PDF_OUT_B"); p != "" {
		require.NoError(t, os.WriteFile(p+"-avoir.pdf", note, 0o600))
		require.NoError(t, os.WriteFile(p+"-proforma.pdf", pf, 0o600))
		require.NoError(t, os.WriteFile(p+"-releve.pdf", rel, 0o600))
	}
}
