package service

// ADR 0022, lot B : avoirs, relevés mensuels, pro forma et export CSV.

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
	"github.com/thekrauss/kubemanager/internal/modules/billing/pdf"
)

// exportMaxRows : lignes d'un export CSV, au plus.
const exportMaxRows = 50_000

// proformaValidity : durée de validité d'un pro forma.
const proformaValidity = 30 * 24 * time.Hour

// ── Avoirs ──────────────────────────────────────────────────────────────

// IssueCreditNote : l'équipe corrige une facture par un avoir (la facture
// émise ne change jamais). Le montant revient au solde du client ; le
// revenu et la TVA collectée diminuent d'autant, au prorata de la facture.
func (s *Service) IssueCreditNote(ctx context.Context, org uuid.UUID, req domain.CreditNoteRequest, by string) (*domain.DocumentView, error) {
	if s.Docs == nil || !s.Issuer.Configured() {
		return nil, domain.ErrIssuerMissing
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return nil, domain.ErrReasonRequired
	}
	if len(reason) > 300 {
		reason = reason[:300]
	}
	invoice, err := uuid.Parse(req.InvoiceID)
	if err != nil {
		return nil, domain.ErrCreditNoteInvoice
	}
	if req.Amount <= 0 {
		return nil, domain.ErrCreditNoteAmount
	}
	amount := domain.FromUnits(req.Amount)
	acc, err := s.Ledger.Account(ctx, org)
	if err != nil {
		return nil, err
	}
	orgName := s.orgName(ctx, org)
	now := s.now()
	doc, err := s.Docs.IssueCreditNote(ctx, org, invoice, amount, domain.CreditNotePrefix,
		func(inv *domain.Document, _ domain.Milli) (*domain.Document, func(string) ([]byte, error), *domain.Transaction, error) {
			vat := domain.CreditNoteVAT(amount, inv.Total, inv.VAT)
			data := domain.DocData{Issuer: s.Issuer, Customer: acc.Profile, OrgName: orgName, SourceNumber: inv.Number, Reason: reason,
				Lines: []domain.DocLine{{Label: "Avoir sur la facture " + inv.Number, Detail: reason, Amount: amount}}}
			raw, err := json.Marshal(data)
			if err != nil {
				return nil, nil, nil, err
			}
			src := inv.ID
			d := &domain.Document{ID: uuid.New(), OrganizationID: org, Kind: domain.DocCreditNote, Period: inv.Period,
				Currency: inv.Currency, Total: amount, VAT: vat, VATRateBP: inv.VATRateBP, Data: raw, IssuedAt: now, SourceDocumentID: &src}
			entry, err := domain.NewTransaction(org, domain.TxCreditNote, domain.CreditNoteReference(d.ID), inv.Currency,
				"Avoir sur la facture "+inv.Number+" : "+reason, by, domain.CreditNoteEntries(org, amount, vat), now)
			if err != nil {
				return nil, nil, nil, err
			}
			entry.Period = inv.Period
			render := func(number string) ([]byte, error) {
				return pdf.Render(pdf.Doc{Kind: domain.DocCreditNote, Number: number, Period: inv.Period, Currency: inv.Currency,
					IssuedAt: now, Data: data, Total: amount, VAT: vat, VATRateBP: inv.VATRateBP})
			}
			return d, render, entry, nil
		})
	if err != nil {
		return nil, err
	}
	s.log().Infow("billing: credit note issued", "organization", org, "number", doc.Number, "by", by)
	// L'argent revenu peut solder une dette, finir une grâce ou une suspension.
	if err := s.settleAccount(ctx, org); err != nil {
		s.log().Warnw("billing: settle after credit note failed", "organization", org, "error", err)
	}
	v := doc.View()
	return &v, nil
}

// ── Relevés mensuels ────────────────────────────────────────────────────

// issueStatements : relevé du mois précédent pour chaque organisation qui
// a eu un mouvement, une fois les factures parties. Idempotent.
func (s *Service) issueStatements(ctx context.Context) {
	if s.Docs == nil || s.Phase4 == nil || !s.Issuer.Configured() {
		return
	}
	now := s.now()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if now.Sub(monthStart) < invoiceDelay {
		return
	}
	prev := monthStart.AddDate(0, -1, 0)
	orgs, err := s.Docs.StatementOrgs(ctx, prev, monthStart)
	if err != nil {
		s.log().Warnw("billing: statement organizations lookup failed", "error", err)
		return
	}
	for _, org := range orgs {
		if err := s.issueStatement(ctx, org, prev); err != nil {
			s.log().Warnw("billing: statement not issued", "organization", org, "period", prev.Format("2006-01"), "error", err)
		}
	}
}

func (s *Service) issueStatement(ctx context.Context, org uuid.UUID, month time.Time) error {
	period := month.Format("2006-01")
	if exists, err := s.Docs.StatementExists(ctx, org, period); err != nil || exists {
		return err
	}
	end := month.AddDate(0, 1, 0)
	acc, err := s.Ledger.Account(ctx, org)
	if err != nil {
		return err
	}
	c, err := s.catalog(ctx, org)
	if err != nil {
		return err
	}
	opening, err := s.Docs.Balance(ctx, org, month)
	if err != nil {
		return err
	}
	closing, err := s.Docs.Balance(ctx, org, end)
	if err != nil {
		return err
	}
	kinds, err := s.Docs.MovementsByKind(ctx, org, month, end)
	if err != nil {
		return err
	}
	var movements []domain.DocLine
	byLabel := map[string]int{}
	for _, k := range kinds {
		label := domain.StatementKindLabel(k.Kind)
		if i, ok := byLabel[label]; ok {
			movements[i].Amount += k.Amount
			continue
		}
		byLabel[label] = len(movements)
		movements = append(movements, domain.DocLine{Label: label, Amount: k.Amount})
	}
	projects, err := s.statementProjects(ctx, org, month, end)
	if err != nil {
		return err
	}
	data := domain.StatementData{Issuer: s.Issuer, Customer: acc.Profile, OrgName: s.orgName(ctx, org),
		Opening: opening, Closing: closing, Movements: movements, Projects: projects}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	now := s.now()
	doc := &domain.Document{ID: uuid.New(), OrganizationID: org, Kind: domain.DocStatement, Period: period, Currency: c.Currency,
		Total: closing, Data: raw, IssuedAt: now}
	issued, err := s.Phase4.IssueDocument(ctx, doc, domain.StatementPrefix, func(number string) ([]byte, error) {
		return pdf.Render(pdf.Doc{Kind: domain.DocStatement, Number: number, Period: period, Currency: c.Currency, IssuedAt: now,
			Statement: &data, Data: domain.DocData{Issuer: s.Issuer, Customer: acc.Profile, OrgName: data.OrgName}, Total: closing})
	}, nil)
	if issued {
		s.log().Infow("billing: statement issued", "organization", org, "period", period, "number", doc.Number)
	}
	return err
}

// statementProjects : consommation mesurée par projet sur le mois, avant
// offre gratuite et crédits (la plus forte d'abord).
func (s *Service) statementProjects(ctx context.Context, org uuid.UUID, from, to time.Time) ([]domain.DocLine, error) {
	totals, err := s.Store.Totals(ctx, org, from, to)
	if err != nil {
		return nil, err
	}
	sums := map[uuid.UUID]domain.Milli{}
	var ids []uuid.UUID
	for _, t := range totals {
		if _, ok := sums[t.ProjectID]; !ok {
			ids = append(ids, t.ProjectID)
		}
		sums[t.ProjectID] += t.Cost()
	}
	names := map[uuid.UUID]string{}
	if s.Inventory != nil && len(ids) > 0 {
		if names, err = s.Inventory.ProjectNames(ctx, ids); err != nil {
			return nil, err
		}
	}
	out := make([]domain.DocLine, 0, len(ids))
	for _, id := range ids {
		if sums[id] <= 0 {
			continue
		}
		name := names[id]
		if name == "" {
			name = "Projet " + id.String()[:8]
		}
		out = append(out, domain.DocLine{Label: name, Amount: sums[id]})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Amount > out[j].Amount })
	return out, nil
}

// ── Pro forma ───────────────────────────────────────────────────────────

// IssueProforma : pro forma d'une recharge, pour un paiement par virement
// (service achats). Ce n'est pas une facture : ni TVA, ni écriture.
func (s *Service) IssueProforma(ctx context.Context, org uuid.UUID, req domain.ProformaRequest) (*domain.DocumentView, error) {
	if s.Docs == nil || s.Phase4 == nil || !s.Issuer.Configured() {
		return nil, domain.ErrIssuerMissing
	}
	c, err := s.catalog(ctx, org)
	if err != nil {
		return nil, err
	}
	amount := domain.FromUnits(req.Amount)
	lo, hi := domain.FromUnits(1), domain.FromUnits(domain.ProformaMax)
	if c.TopupMax > 0 {
		lo, hi = c.TopupMin, c.TopupMax
	}
	if req.Amount <= 0 || amount < lo || amount > hi {
		return nil, domain.ErrProformaAmount
	}
	now := s.now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if n, err := s.Docs.ProformasSince(ctx, org, day); err != nil {
		return nil, err
	} else if n >= domain.ProformaPerDay {
		return nil, domain.ErrProformaTooMany
	}
	acc, err := s.Ledger.Account(ctx, org)
	if err != nil {
		return nil, err
	}
	data := domain.DocData{Issuer: s.Issuer, Customer: acc.Profile, OrgName: s.orgName(ctx, org),
		Lines: []domain.DocLine{{Label: "Recharge du solde prépayé", Amount: amount}}}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	valid := now.Add(proformaValidity)
	doc := &domain.Document{ID: uuid.New(), OrganizationID: org, Kind: domain.DocProforma, Currency: c.Currency,
		Total: amount, Data: raw, IssuedAt: now, DueAt: &valid}
	if _, err := s.Phase4.IssueDocument(ctx, doc, domain.ProformaPrefix, func(number string) ([]byte, error) {
		return pdf.Render(pdf.Doc{Kind: domain.DocProforma, Number: number, Currency: c.Currency, IssuedAt: now, Data: data,
			Total: amount, DueAt: &valid})
	}, nil); err != nil {
		return nil, err
	}
	v := doc.View()
	return &v, nil
}

// ── Export CSV ──────────────────────────────────────────────────────────

// ExportCSV : mouvements du wallet sur une période (UTF-8 avec BOM, pour
// que les tableurs gardent les accents). Montants en unités de la monnaie.
func (s *Service) ExportCSV(ctx context.Context, org uuid.UUID, req domain.ExportRequest) ([]byte, string, error) {
	if s.Docs == nil {
		return nil, "", domain.ErrExportRange
	}
	from, to, err := domain.ExportRange(req.From, req.To, s.now())
	if err != nil {
		return nil, "", err
	}
	rows, err := s.Docs.ExportRows(ctx, org, from, to, exportMaxRows)
	if err != nil {
		return nil, "", err
	}
	var buf bytes.Buffer
	buf.WriteString("\uFEFF")
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"date_utc", "nature", "libelle_nature", "reference", "description", "argent", "credits", "total", "monnaie"})
	for _, r := range rows {
		_ = w.Write([]string{r.At.UTC().Format(time.RFC3339), r.Kind, domain.StatementKindLabel(r.Kind), safeCell(r.Reference),
			safeCell(r.Description), fmt.Sprint(r.Cash.Units()), fmt.Sprint(r.Credit.Units()), fmt.Sprint((r.Cash + r.Credit).Units()), r.Currency})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, "", err
	}
	name := fmt.Sprintf("bisorun-mouvements-%s-%s.csv", from.Format("2006-01-02"), to.AddDate(0, 0, -1).Format("2006-01-02"))
	return buf.Bytes(), name, nil
}

// safeCell : un texte qui commencerait comme une formule de tableur est
// préfixé d'une apostrophe (injection de formule).
func safeCell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}
