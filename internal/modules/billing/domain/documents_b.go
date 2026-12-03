package domain

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ADR 0022, lot B : avoirs, relevés mensuels, pro forma, export CSV et
// libellé de l'identifiant fiscal.

// Natures de document ajoutées au lot B.
const (
	DocCreditNote = "credit_note" // avoir : corrige une facture (immuable)
	DocStatement  = "statement"   // relevé mensuel du wallet (pas une facture)
	DocProforma   = "proforma"    // pro forma d'une recharge par virement (pas une facture)
)

// Préfixes de numérotation (une séquence sans trou par préfixe et par année).
const (
	CreditNotePrefix = "AV"
	StatementPrefix  = "REL"
	ProformaPrefix   = "PF"
)

// Natures de transaction ajoutées au lot B.
const (
	TxCreditNote = "credit_note" // avoir : l'argent revient au wallet
)

// CreditNoteReference : clé d'idempotence de l'écriture d'un avoir.
func CreditNoteReference(doc uuid.UUID) string { return "credit-note:" + doc.String() }

var (
	ErrCreditNoteAmount  = errors.New("the credit note amount must be positive and at most what remains on the invoice")
	ErrCreditNoteInvoice = errors.New("a credit note applies to an invoice of this organization")
	ErrIssuerMissing     = errors.New("billing documents are not configured yet")
	ErrProformaAmount    = errors.New("invalid pro forma amount")
	ErrProformaTooMany   = errors.New("too many pro forma invoices today: try again tomorrow")
	ErrExportRange       = errors.New("invalid export period: at most one year, start before end")
)

// ProformaPerDay : pro forma par organisation et par jour, au plus.
const ProformaPerDay = 20

// ProformaMax : montant maximal d'un pro forma quand la grille n'a pas de
// borne de recharge (unités de la monnaie).
const ProformaMax = 50_000_000

// ExportMaxDays : période maximale d'un export CSV.
const ExportMaxDays = 366

// CreditNoteVAT : part de TVA d'un avoir, au prorata de la facture.
func CreditNoteVAT(amount, invoiceTotal, invoiceVAT Milli) Milli {
	if invoiceTotal <= 0 || invoiceVAT <= 0 || amount <= 0 {
		return 0
	}
	return Milli((int64(amount)*int64(invoiceVAT) + int64(invoiceTotal)/2) / int64(invoiceTotal))
}

// CreditNoteEntries : l'argent revient au wallet ; le revenu et la TVA
// collectée sont diminués d'autant.
func CreditNoteEntries(org uuid.UUID, amount, vat Milli) map[string]Milli {
	return map[string]Milli{
		CashAccount(org): amount,
		AccountRevenue:   -(amount - vat),
		AccountVAT:       -vat,
	}
}

// ── Identifiant fiscal ──────────────────────────────────────────────────

// taxIDLabels : nom de l'identifiant fiscal selon le pays (CEMAC, UEMOA).
var taxIDLabels = map[string]string{
	"CM": "NIU", "CG": "NIU", "GA": "NIF", "TD": "NIF", "CF": "NIF", "GQ": "NIF",
	"SN": "NINEA", "CI": "NCC", "BJ": "IFU", "BF": "IFU", "ML": "NIF", "NE": "NIF", "TG": "NIF", "GW": "NIF",
}

// TaxIDLabel : « NIU », « NINEA »… ; « N° fiscal » pour un pays inconnu.
func TaxIDLabel(country string) string {
	if l, ok := taxIDLabels[strings.ToUpper(strings.TrimSpace(country))]; ok {
		return l
	}
	return "N° fiscal"
}

// ── Avoirs ──────────────────────────────────────────────────────────────

// CreditNoteRequest : avoir sur une facture (équipe).
type CreditNoteRequest struct {
	OrganizationID string `path:"id" json:"-" description:"Identifiant de l'organisation"`
	InvoiceID      string `json:"invoice_id" binding:"required" description:"Facture corrigée"`
	Amount         int64  `json:"amount" binding:"required" description:"Montant TTC de l'avoir, en unités de la monnaie"`
	Reason         string `json:"reason" binding:"required" description:"Motif (figure sur l'avoir)"`
}

// ── Relevé mensuel ──────────────────────────────────────────────────────

// StatementData : contenu figé d'un relevé (repris à l'identique dans le PDF).
type StatementData struct {
	Issuer   Issuer  `json:"issuer"`
	Customer Profile `json:"customer"`
	OrgName  string  `json:"org_name"`
	Opening  Milli   `json:"opening"`
	Closing  Milli   `json:"closing"`
	// Movements : mouvements du mois par nature (signés, argent et crédits).
	Movements []DocLine `json:"movements"`
	// Projects : consommation brute par projet (avant offre gratuite).
	Projects []DocLine `json:"projects"`
}

// StatementKinds : libellé d'une nature de transaction sur le relevé.
func StatementKindLabel(kind string) string {
	switch kind {
	case TxTopup:
		return "Recharges"
	case TxCreditGrant:
		return "Crédits offerts"
	case TxCreditExpiry:
		return "Crédits expirés"
	case TxUsage:
		return "Consommation"
	case TxAdjustment:
		return "Ajustements"
	case TxDomain:
		return "Noms de domaine"
	case TxDomainRefund:
		return "Remboursements de noms de domaine"
	case TxCompute:
		return "VPS"
	case TxComputeRefund:
		return "Remboursements de VPS"
	case TxCreditNote:
		return "Avoirs"
	default:
		return "Autres mouvements"
	}
}

// ── Pro forma ───────────────────────────────────────────────────────────

// ProformaRequest : pro forma d'une recharge à payer par virement.
type ProformaRequest struct {
	OrganizationID string `path:"id" json:"-" description:"Identifiant de l'organisation"`
	Amount         int64  `json:"amount" binding:"required" description:"Montant de la recharge, en unités de la monnaie"`
}

// ── Export CSV ──────────────────────────────────────────────────────────

// ExportRequest : période de l'export (dates UTC, AAAA-MM-JJ, fin incluse).
type ExportRequest struct {
	OrganizationID string `path:"id" description:"Identifiant de l'organisation"`
	From           string `query:"from" description:"Premier jour (AAAA-MM-JJ, UTC) ; défaut : il y a 30 jours"`
	To             string `query:"to" description:"Dernier jour inclus (AAAA-MM-JJ, UTC) ; défaut : aujourd'hui"`
}

// ExportRow : un mouvement exporté (montants en unités de la monnaie).
type ExportRow struct {
	At          time.Time
	Kind        string
	Reference   string
	Description string
	Cash        Milli
	Credit      Milli
	Currency    string
}

// ExportRange : bornes [from, to) d'un export, validées.
func ExportRange(from, to string, now time.Time) (time.Time, time.Time, error) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	end := today.AddDate(0, 0, 1)
	start := today.AddDate(0, 0, -29)
	if to != "" {
		t, err := time.Parse("2006-01-02", to)
		if err != nil {
			return time.Time{}, time.Time{}, ErrExportRange
		}
		end = t.AddDate(0, 0, 1)
	}
	if from != "" {
		f, err := time.Parse("2006-01-02", from)
		if err != nil {
			return time.Time{}, time.Time{}, ErrExportRange
		}
		start = f
	}
	if !start.Before(end) || end.Sub(start) > ExportMaxDays*24*time.Hour {
		return time.Time{}, time.Time{}, ErrExportRange
	}
	return start, end, nil
}
