package repository

// ADR 0022, lot B : avoirs, relevés mensuels, pro forma et export CSV.

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

// Documents : avoirs, relevés, pro forma et export des mouvements.
type Documents interface {
	// IssueCreditNote : avoir sur une facture de l'organisation, numéroté
	// et écrit avec son écriture au grand livre dans une seule transaction.
	// build reçoit la facture et ce qui en a déjà été corrigé ; il rend le
	// document (sans numéro), son rendu PDF et l'écriture à poster.
	IssueCreditNote(ctx context.Context, org, invoice uuid.UUID, amount domain.Milli, prefix string,
		build func(inv *domain.Document, credited domain.Milli) (*domain.Document, func(number string) ([]byte, error), *domain.Transaction, error)) (*domain.Document, error)
	// StatementOrgs : organisations ayant au moins un mouvement sur [from, to).
	StatementOrgs(ctx context.Context, from, to time.Time) ([]uuid.UUID, error)
	// StatementExists : relevé déjà émis pour la période.
	StatementExists(ctx context.Context, org uuid.UUID, period string) (bool, error)
	// Balance : argent + crédits de l'organisation avant at.
	Balance(ctx context.Context, org uuid.UUID, at time.Time) (domain.Milli, error)
	// MovementsByKind : mouvements de l'organisation sur [from, to), par
	// nature de transaction (argent et crédits, signés).
	MovementsByKind(ctx context.Context, org uuid.UUID, from, to time.Time) ([]KindAmount, error)
	// ProformasSince : pro forma émis depuis since.
	ProformasSince(ctx context.Context, org uuid.UUID, since time.Time) (int64, error)
	// ExportRows : mouvements de l'organisation sur [from, to), du plus
	// ancien au plus récent, au plus limit.
	ExportRows(ctx context.Context, org uuid.UUID, from, to time.Time, limit int) ([]domain.ExportRow, error)
}

// KindAmount : total d'une nature de transaction.
type KindAmount struct {
	Kind   string
	Amount domain.Milli
}

type documentsStore struct{ db *gorm.DB }

// NewDocuments : stockage du lot B.
func NewDocuments(db *gorm.DB) Documents { return &documentsStore{db: db} }

// writeDocument : prend le numéro suivant (sans trou) et écrit le document.
// Compteur pris sous verrou de ligne : la transaction annulée rend le
// numéro, il n'y a jamais de trou.
func writeDocument(tx *gorm.DB, d *domain.Document, prefix string, render func(number string) ([]byte, error)) error {
	var n int
	year := d.IssuedAt.UTC().Year()
	if err := tx.Raw(`INSERT INTO billing_number_counters (prefix, year, last) VALUES (?, ?, 1)
		ON CONFLICT (prefix, year) DO UPDATE SET last = billing_number_counters.last + 1 RETURNING last`, prefix, year).
		Scan(&n).Error; err != nil {
		return err
	}
	d.Number = domain.DocumentNumber(prefix, year, n)
	pdf, err := render(d.Number)
	if err != nil {
		return err
	}
	d.PDF = pdf
	return tx.Create(d).Error
}

func (s *documentsStore) IssueCreditNote(ctx context.Context, org, invoice uuid.UUID, amount domain.Milli, prefix string,
	build func(inv *domain.Document, credited domain.Milli) (*domain.Document, func(number string) ([]byte, error), *domain.Transaction, error)) (*domain.Document, error) {
	var out *domain.Document
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOrg(tx, org); err != nil {
			return err
		}
		var inv domain.Document
		err := tx.Omit("pdf").Where("organization_id = ? AND id = ? AND kind = ?", org, invoice, domain.DocInvoice).First(&inv).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrCreditNoteInvoice
		}
		if err != nil {
			return err
		}
		var credited int64
		if err := tx.Raw(`SELECT COALESCE(SUM(total), 0) FROM billing_documents WHERE kind = ? AND source_document_id = ?`,
			domain.DocCreditNote, inv.ID).Scan(&credited).Error; err != nil {
			return err
		}
		if amount <= 0 || amount > inv.Total-domain.Milli(credited) {
			return domain.ErrCreditNoteAmount
		}
		d, render, entry, err := build(&inv, domain.Milli(credited))
		if err != nil {
			return err
		}
		if err := writeDocument(tx, d, prefix, render); err != nil {
			return err
		}
		if entry != nil {
			if _, err := post(tx, entry); err != nil {
				return err
			}
		}
		out = d
		return nil
	})
	return out, err
}

func (s *documentsStore) StatementOrgs(ctx context.Context, from, to time.Time) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := s.db.WithContext(ctx).Raw(`SELECT DISTINCT organization_id FROM billing_transactions
		WHERE organization_id IS NOT NULL AND created_at >= ? AND created_at < ? ORDER BY organization_id`, from, to).Scan(&ids).Error
	return ids, err
}

func (s *documentsStore) StatementExists(ctx context.Context, org uuid.UUID, period string) (bool, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&domain.Document{}).
		Where("organization_id = ? AND kind = ? AND period = ?", org, domain.DocStatement, period).Count(&n).Error
	return n > 0, err
}

func (s *documentsStore) Balance(ctx context.Context, org uuid.UUID, at time.Time) (domain.Milli, error) {
	var v int64
	err := s.db.WithContext(ctx).Raw(`SELECT COALESCE(SUM(e.amount), 0)
		FROM billing_ledger_entries e JOIN billing_transactions t ON t.id = e.transaction_id
		WHERE e.account IN (?, ?) AND t.created_at < ?`,
		domain.CashAccount(org), domain.CreditAccount(org), at).Scan(&v).Error
	return domain.Milli(v), err
}

func (s *documentsStore) MovementsByKind(ctx context.Context, org uuid.UUID, from, to time.Time) ([]KindAmount, error) {
	var rows []struct {
		Kind   string
		Amount int64
	}
	err := s.db.WithContext(ctx).Raw(`SELECT t.kind, SUM(e.amount) AS amount
		FROM billing_ledger_entries e JOIN billing_transactions t ON t.id = e.transaction_id
		WHERE e.account IN (?, ?) AND t.created_at >= ? AND t.created_at < ?
		GROUP BY t.kind HAVING SUM(e.amount) <> 0 ORDER BY t.kind`,
		domain.CashAccount(org), domain.CreditAccount(org), from, to).Scan(&rows).Error
	out := make([]KindAmount, 0, len(rows))
	for _, r := range rows {
		out = append(out, KindAmount{Kind: r.Kind, Amount: domain.Milli(r.Amount)})
	}
	return out, err
}

func (s *documentsStore) ProformasSince(ctx context.Context, org uuid.UUID, since time.Time) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&domain.Document{}).
		Where("organization_id = ? AND kind = ? AND issued_at >= ?", org, domain.DocProforma, since).Count(&n).Error
	return n, err
}

func (s *documentsStore) ExportRows(ctx context.Context, org uuid.UUID, from, to time.Time, limit int) ([]domain.ExportRow, error) {
	var rows []struct {
		CreatedAt   time.Time
		Kind        string
		Reference   string
		Description string
		Currency    string
		Cash        int64
		Credit      int64
	}
	err := s.db.WithContext(ctx).Raw(`SELECT t.created_at, t.kind, t.reference, t.description, t.currency,
			COALESCE(SUM(e.amount) FILTER (WHERE e.account = ?), 0) AS cash,
			COALESCE(SUM(e.amount) FILTER (WHERE e.account = ?), 0) AS credit
		FROM billing_transactions t JOIN billing_ledger_entries e ON e.transaction_id = t.id
		WHERE e.account IN (?, ?) AND t.created_at >= ? AND t.created_at < ?
		GROUP BY t.id ORDER BY t.created_at, t.id LIMIT ?`,
		domain.CashAccount(org), domain.CreditAccount(org), domain.CashAccount(org), domain.CreditAccount(org),
		from, to, limit).Scan(&rows).Error
	out := make([]domain.ExportRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.ExportRow{At: r.CreatedAt, Kind: r.Kind, Reference: r.Reference, Description: r.Description,
			Cash: domain.Milli(r.Cash), Credit: domain.Milli(r.Credit), Currency: r.Currency})
	}
	return out, err
}
