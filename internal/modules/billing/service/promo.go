package service

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

// Codes d'invitation (ADR 0022, décision 1).

// devPromoKey : clé des empreintes hors production (sans pepper configuré).
var devPromoKey = []byte("bisorun-dev-promo-key")

const promoMaxHorizon = 2 * 366 * 24 * time.Hour

func (s *Service) promoKey() []byte {
	if len(s.PromoKey) > 0 {
		return s.PromoKey
	}
	return devPromoKey
}

// RedeemPromo : un membre de l'organisation saisit un code ; le crédit offert
// est écrit au grand livre, consommé avant l'argent payé.
func (s *Service) RedeemPromo(ctx context.Context, org uuid.UUID, raw, principal string) (*domain.RedeemPromoResponse, error) {
	if s.Promos == nil {
		return nil, domain.ErrPromoInvalid
	}
	if !strings.HasPrefix(principal, "user:") {
		return nil, domain.ErrPromoPerson
	}
	now := s.now()
	// Chaque essai compte, réussi ou non : on ne devine pas un code.
	orgTries, allTries, err := s.Promos.RecordAttempt(ctx, org, now)
	if err != nil {
		return nil, err
	}
	if orgTries > domain.PromoTriesPerHour || allTries > domain.PromoGlobalTries {
		s.log().Warnw("billing: promo attempts limited", "organization", org, "org_tries", orgTries, "all_tries", allTries)
		return nil, domain.ErrPromoTooMany
	}
	code := domain.NormalizePromoCode(raw)
	if code == "" {
		return nil, domain.ErrPromoInvalid
	}
	acc, err := s.Ledger.Account(ctx, org)
	if err != nil {
		return nil, err
	}
	// Sans facturation active, le crédit expirerait sans servir.
	if !acc.Charging {
		return nil, domain.ErrPromoNotCharging
	}
	g, p, err := s.Promos.Redeem(ctx, domain.PromoHash(s.promoKey(), code), org, principal, acc.Currency, now)
	if err != nil {
		return nil, err
	}
	audit.Annotate(ctx, "promo_code", p.ID.String())
	audit.Annotate(ctx, "promo_campaign", p.Label)
	audit.Annotate(ctx, "credit", g.Amount.Units())
	s.log().Infow("billing: promo code redeemed", "organization", org, "code", p.ID, "amount", g.Amount.Units())
	if err := s.settleAccount(ctx, org); err != nil {
		return nil, err
	}
	w, err := s.Wallet(ctx, org)
	if err != nil {
		return nil, err
	}
	return &domain.RedeemPromoResponse{Amount: g.Amount.Units(), Currency: g.Currency, ExpiresAt: g.ExpiresAt, Wallet: w}, nil
}

// CreatePromo : nouveau code ; le code en clair n'est rendu qu'ici.
func (s *Service) CreatePromo(ctx context.Context, req domain.CreatePromoRequest, by string) (*domain.PromoCreated, error) {
	if s.Promos == nil {
		return nil, domain.ErrPromoBadRequest
	}
	now := s.now()
	label := strings.TrimSpace(req.Label)
	if label == "" || len(label) > domain.PromoMaxLabelLen || !domain.SupportedCurrency(req.Currency) ||
		req.Amount <= 0 || req.CreditDays <= 0 || req.CreditDays > domain.PromoMaxDays ||
		req.MaxUses <= 0 || req.MaxUses > domain.PromoMaxUses ||
		!req.EndsAt.After(now) || req.EndsAt.After(now.Add(promoMaxHorizon)) {
		return nil, domain.ErrPromoBadRequest
	}
	// Collision d'empreinte : quasi impossible, mais on retente plutôt que
	// d'échouer.
	var lastErr error
	for range 3 {
		code, err := domain.NewPromoCode()
		if err != nil {
			return nil, err
		}
		norm := domain.NormalizePromoCode(code)
		p := &domain.PromoCode{ID: uuid.New(), CodeHash: domain.PromoHash(s.promoKey(), norm), Hint: domain.PromoHint(norm),
			Label: label, Currency: req.Currency, Amount: domain.FromUnits(req.Amount), CreditDays: req.CreditDays,
			EndsAt: req.EndsAt.UTC(), MaxUses: req.MaxUses, CreatedBy: by, CreatedAt: now}
		if lastErr = s.Promos.CreatePromo(ctx, p); lastErr == nil {
			audit.Annotate(ctx, "promo_code", p.ID.String())
			audit.Annotate(ctx, "promo_campaign", label)
			s.log().Infow("billing: promo code created", "code", p.ID, "label", label, "amount", req.Amount,
				"currency", req.Currency, "max_uses", req.MaxUses, "by", by)
			return &domain.PromoCreated{PromoView: p.View(), Code: code}, nil
		}
	}
	return nil, lastErr
}

// ListPromos : codes, du plus récent au plus ancien (jamais en clair).
func (s *Service) ListPromos(ctx context.Context) (*domain.PromoListResponse, error) {
	out := &domain.PromoListResponse{Items: []domain.PromoView{}}
	if s.Promos == nil {
		return out, nil
	}
	codes, err := s.Promos.ListPromos(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range codes {
		out.Items = append(out.Items, p.View())
	}
	return out, nil
}

// DisablePromo : le code ne sert plus ; les crédits déjà donnés restent.
func (s *Service) DisablePromo(ctx context.Context, id uuid.UUID, rawReason, by string) (*domain.PromoView, error) {
	if s.Promos == nil {
		return nil, domain.ErrPromoNotFound
	}
	why, err := reason(rawReason)
	if err != nil {
		return nil, err
	}
	p, err := s.Promos.DisablePromo(ctx, id, s.now())
	if err != nil {
		return nil, err
	}
	audit.Annotate(ctx, "promo_code", id.String())
	audit.Annotate(ctx, "reason", why)
	s.log().Infow("billing: promo code disabled", "code", id, "by", by, "reason", why)
	v := p.View()
	return &v, nil
}
