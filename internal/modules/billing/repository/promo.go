package repository

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

// Promos : codes d'invitation (ADR 0022, décision 1).
type Promos interface {
	CreatePromo(ctx context.Context, p *domain.PromoCode) error
	ListPromos(ctx context.Context) ([]domain.PromoCode, error)
	// DisablePromo : le code ne sert plus (domain.ErrPromoNotFound s'il n'existe pas).
	DisablePromo(ctx context.Context, id uuid.UUID, now time.Time) (domain.PromoCode, error)
	// RecordAttempt : note un essai et rend le nombre d'essais de la dernière
	// heure, pour l'organisation et pour toutes.
	RecordAttempt(ctx context.Context, org uuid.UUID, now time.Time) (orgTries, allTries int64, err error)
	// Redeem : vérifie le code et écrit le crédit offert, l'utilisation et le
	// compteur dans une seule transaction.
	Redeem(ctx context.Context, hash []byte, org uuid.UUID, principal, currency string, now time.Time) (*domain.CreditGrant, *domain.PromoCode, error)
}

type promoStore struct{ db *gorm.DB }

// NewPromos : codes d'invitation en base.
func NewPromos(db *gorm.DB) Promos { return &promoStore{db: db} }

func (s *promoStore) CreatePromo(ctx context.Context, p *domain.PromoCode) error {
	return s.db.WithContext(ctx).Create(p).Error
}

func (s *promoStore) ListPromos(ctx context.Context) ([]domain.PromoCode, error) {
	var out []domain.PromoCode
	err := s.db.WithContext(ctx).Order("created_at DESC").Limit(500).Find(&out).Error
	return out, err
}

func (s *promoStore) DisablePromo(ctx context.Context, id uuid.UUID, now time.Time) (domain.PromoCode, error) {
	var p domain.PromoCode
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&p, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return domain.ErrPromoNotFound
			}
			return err
		}
		if p.DisabledAt != nil {
			return nil
		}
		p.DisabledAt = &now
		return tx.Model(&domain.PromoCode{}).Where("id = ?", id).Update("disabled_at", now).Error
	})
	return p, err
}

func (s *promoStore) RecordAttempt(ctx context.Context, org uuid.UUID, now time.Time) (int64, int64, error) {
	var orgTries, allTries int64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`DELETE FROM billing_promo_attempts WHERE at < ?`, now.Add(-24*time.Hour)).Error; err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO billing_promo_attempts (organization_id, at) VALUES (?, ?)`, org, now).Error; err != nil {
			return err
		}
		since := now.Add(-time.Hour)
		return tx.Raw(`SELECT COUNT(*) FILTER (WHERE organization_id = ?), COUNT(*)
			FROM billing_promo_attempts WHERE at > ?`, org, since).Row().Scan(&orgTries, &allTries)
	})
	return orgTries, allTries, err
}

func (s *promoStore) Redeem(ctx context.Context, hash []byte, org uuid.UUID, principal, currency string, now time.Time) (*domain.CreditGrant, *domain.PromoCode, error) {
	var (
		g *domain.CreditGrant
		p domain.PromoCode
	)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOrg(tx, org); err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&p, "code_hash = ?", hash).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return domain.ErrPromoInvalid
			}
			return err
		}
		if !p.Usable(now) {
			return domain.ErrPromoInvalid
		}
		if p.Currency != currency {
			return domain.ErrPromoCurrency
		}
		var used, person int64
		if err := tx.Raw(`SELECT
				COUNT(*) FILTER (WHERE code_id = ? AND organization_id = ?),
				COUNT(*) FILTER (WHERE principal = ?)
			FROM billing_promo_redemptions WHERE (code_id = ? AND organization_id = ?) OR principal = ?`,
			p.ID, org, principal, p.ID, org, principal).Row().Scan(&used, &person); err != nil {
			return err
		}
		if used > 0 {
			return domain.ErrPromoUsed
		}
		if person > 0 {
			return domain.ErrPromoAlreadyOwner
		}
		g = &domain.CreditGrant{ID: uuid.New(), OrganizationID: org, Amount: p.Amount, Currency: p.Currency,
			ExpiresAt: now.Add(time.Duration(p.CreditDays) * 24 * time.Hour), Reason: domain.PromoReason(p.ID)}
		written, err := grantCredit(tx, g, domain.PromoReference(p.ID, org), principal, now)
		if err != nil {
			return err
		}
		if !written {
			return domain.ErrPromoUsed
		}
		r := domain.PromoRedemption{ID: uuid.New(), CodeID: p.ID, OrganizationID: org, Principal: principal, GrantID: g.ID, CreatedAt: now}
		if err := tx.Create(&r).Error; err != nil {
			return err
		}
		p.Uses++
		return tx.Model(&domain.PromoCode{}).Where("id = ?", p.ID).Update("uses", gorm.Expr("uses + 1")).Error
	})
	if err != nil {
		return nil, nil, err
	}
	return g, &p, nil
}
