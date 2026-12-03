package repository

// ADR 0022, lot D : liens de paiement.

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

// PaymentLinks : liens de paiement d'une organisation.
type PaymentLinks interface {
	// CreateLink : sous le verrou de l'organisation, au plus
	// PaymentLinksActiveMax liens ouverts et PaymentLinksPerDay créations
	// depuis since.
	CreateLink(ctx context.Context, l *domain.PaymentLink, since, now time.Time) error
	// Links : liens récents, du plus récent au plus ancien.
	Links(ctx context.Context, org uuid.UUID, limit int) ([]domain.PaymentLink, error)
	// LinkTopups : par lien, sa recharge réussie, sinon la plus récente.
	LinkTopups(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]domain.Topup, error)
	// RevokeLink : retire un lien ouvert (sans effet s'il l'est déjà).
	RevokeLink(ctx context.Context, org, id uuid.UUID, by string, at time.Time) error
	LinkByToken(ctx context.Context, hash []byte) (*domain.PaymentLink, error)
	// StartLinkTopup : sous le verrou du lien, vérifie qu'il est payable
	// (aucune demande en attente), compte la tentative et enregistre la
	// recharge t (organisation, monnaie et lien remplis ici).
	StartLinkTopup(ctx context.Context, hash []byte, t *domain.Topup, now time.Time) (*domain.PaymentLink, error)
}

type paymentLinksStore struct{ db *gorm.DB }

// NewPaymentLinks : stockage du lot D.
func NewPaymentLinks(db *gorm.DB) PaymentLinks { return &paymentLinksStore{db: db} }

func (s *paymentLinksStore) CreateLink(ctx context.Context, l *domain.PaymentLink, since, now time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOrg(tx, l.OrganizationID); err != nil {
			return err
		}
		var r struct{ Active, Recent int64 }
		if err := tx.Raw(`SELECT
				COUNT(*) FILTER (WHERE revoked_at IS NULL AND paid_at IS NULL AND expires_at > ?) AS active,
				COUNT(*) FILTER (WHERE created_at >= ?) AS recent
			FROM billing_payment_links WHERE organization_id = ?`, now, since, l.OrganizationID).Scan(&r).Error; err != nil {
			return err
		}
		switch {
		case r.Active >= domain.PaymentLinksActiveMax:
			return domain.ErrPaymentLinksFull
		case r.Recent >= domain.PaymentLinksPerDay:
			return domain.ErrPaymentLinksTooMany
		}
		return tx.Create(l).Error
	})
}

func (s *paymentLinksStore) Links(ctx context.Context, org uuid.UUID, limit int) ([]domain.PaymentLink, error) {
	out := []domain.PaymentLink{}
	err := s.db.WithContext(ctx).Where("organization_id = ?", org).Order("created_at DESC, id").Limit(limit).Find(&out).Error
	return out, err
}

func (s *paymentLinksStore) LinkTopups(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]domain.Topup, error) {
	out := map[uuid.UUID]domain.Topup{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []domain.Topup
	err := s.db.WithContext(ctx).Raw(`SELECT DISTINCT ON (payment_link_id) * FROM billing_topups
		WHERE payment_link_id IN ? ORDER BY payment_link_id, (status = ?) DESC, created_at DESC, (status = ?) DESC`, ids, domain.TopupSucceeded, domain.TopupPending).
		Scan(&rows).Error
	for _, t := range rows {
		out[*t.PaymentLinkID] = t
	}
	return out, err
}

func (s *paymentLinksStore) RevokeLink(ctx context.Context, org, id uuid.UUID, by string, at time.Time) error {
	var l domain.PaymentLink
	err := s.db.WithContext(ctx).Where("organization_id = ? AND id = ?", org, id).First(&l).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.ErrPaymentLinkNotFound
	}
	if err != nil || l.RevokedAt != nil {
		return err
	}
	res := s.db.WithContext(ctx).Exec(`UPDATE billing_payment_links SET revoked_at = ?, revoked_by = ?
		WHERE id = ? AND revoked_at IS NULL AND paid_at IS NULL`, at, by, id)
	if res.Error == nil && res.RowsAffected == 0 {
		return domain.ErrPaymentLinkClosed // payé entre-temps
	}
	return res.Error
}

func (s *paymentLinksStore) LinkByToken(ctx context.Context, hash []byte) (*domain.PaymentLink, error) {
	var l domain.PaymentLink
	err := s.db.WithContext(ctx).Where("token_hash = ?", hash).First(&l).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrPaymentLinkInvalid
	}
	return &l, err
}

func (s *paymentLinksStore) StartLinkTopup(ctx context.Context, hash []byte, t *domain.Topup, now time.Time) (*domain.PaymentLink, error) {
	var out domain.PaymentLink
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var l domain.PaymentLink
		if err := tx.Where("token_hash = ?", hash).First(&l).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return domain.ErrPaymentLinkInvalid
			}
			return err
		}
		// Même ordre que le règlement d'une recharge : organisation, puis ligne.
		if err := lockOrg(tx, l.OrganizationID); err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&l, "id = ?", l.ID).Error; err != nil {
			return err
		}
		var pending int64
		if err := tx.Model(&domain.Topup{}).Where("payment_link_id = ? AND status = ? AND created_at > ?",
			l.ID, domain.TopupPending, now.Add(-domain.TopupExpiry)).Count(&pending).Error; err != nil {
			return err
		}
		switch l.State(now, pending > 0) {
		case domain.LinkOpen:
		case domain.LinkPending:
			return domain.ErrTopupPending
		default:
			return domain.ErrPaymentLinkClosed
		}
		if err := tx.Exec(`UPDATE billing_payment_links SET attempts = attempts + 1 WHERE id = ?`, l.ID).Error; err != nil {
			return err
		}
		id := l.ID
		t.OrganizationID, t.Currency, t.PaymentLinkID = l.OrganizationID, l.Currency, &id
		if err := tx.Create(t).Error; err != nil {
			return err
		}
		l.Attempts++
		out = l
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}
