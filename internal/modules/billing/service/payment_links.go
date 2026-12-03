package service

// ADR 0022, lot D : lien de paiement, choix de l'opérateur.

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
	"github.com/thekrauss/kubemanager/internal/modules/billing/xykpay"
)

// NetworkSource : pays et opérateurs ouverts chez l'agrégateur (xykpay.Client).
type NetworkSource interface {
	Network(ctx context.Context, currency string) (*xykpay.Network, error)
}

// PaymentLinkNotifier : reçu d'un paiement par lien, aux destinataires de
// facturation de l'organisation (owners, administrateurs, contacts).
type PaymentLinkNotifier interface {
	PaymentLinkPaid(ctx context.Context, org uuid.UUID, amount int64, currency, payer string)
}

// networkTTL : la liste des opérateurs est relue au plus toutes les 10 min.
const networkTTL = 10 * time.Minute

type cachedNetwork struct {
	at   time.Time
	view domain.OperatorsView
}

// linksShown : liens montrés à l'organisation.
const linksShown = 50

// operators : liste de l'agrégateur, gardée networkTTL ; injoignable, la
// dernière liste connue sert encore.
func (s *Service) operators(ctx context.Context, currency string) (*domain.OperatorsView, error) {
	if s.Network == nil {
		return nil, domain.ErrPaymentsDisabled
	}
	now := s.now()
	s.netMu.Lock()
	c, ok := s.netCache[currency]
	s.netMu.Unlock()
	if ok && now.Sub(c.at) < networkTTL {
		v := c.view
		return &v, nil
	}
	n, err := s.Network.Network(ctx, currency)
	if err != nil {
		if ok {
			v := c.view
			return &v, nil
		}
		return nil, err
	}
	view := domain.OperatorsView{Currency: currency, Countries: make([]domain.CountryView, 0, len(n.Countries))}
	for _, ct := range n.Countries {
		if len(ct.Operators) == 0 {
			continue
		}
		cv := domain.CountryView{ISO2: ct.ISO2, DialCode: ct.DialCode, Operators: make([]domain.OperatorView, 0, len(ct.Operators))}
		for _, op := range ct.Operators {
			if domain.ValidOperator(op.Code) {
				cv.Operators = append(cv.Operators, domain.OperatorView{Code: op.Code, Name: op.Name})
			}
		}
		if len(cv.Operators) > 0 {
			view.Countries = append(view.Countries, cv)
		}
	}
	s.netMu.Lock()
	if s.netCache == nil {
		s.netCache = map[string]cachedNetwork{}
	}
	s.netCache[currency] = cachedNetwork{at: now, view: view}
	s.netMu.Unlock()
	return &view, nil
}

// Operators : pays et opérateurs proposés pour recharger le wallet.
func (s *Service) Operators(ctx context.Context, org uuid.UUID) (*domain.OperatorsView, error) {
	if s.Payments == nil {
		return nil, domain.ErrPaymentsDisabled
	}
	c, err := s.catalog(ctx, org)
	if err != nil {
		return nil, err
	}
	return s.operators(ctx, c.Currency)
}

// ── Côté organisation ───────────────────────────────────────────────────

func (s *Service) linksReady() error {
	if s.Payments == nil || s.Links == nil || s.ConsoleURL == "" {
		return domain.ErrPaymentsDisabled
	}
	return nil
}

// CreatePaymentLink : lien à envoyer à la personne qui paie ; l'URL n'est
// montrée qu'ici.
func (s *Service) CreatePaymentLink(ctx context.Context, org uuid.UUID, req domain.PaymentLinkRequest, by string) (*domain.PaymentLinkView, error) {
	if err := s.linksReady(); err != nil {
		return nil, err
	}
	c, err := s.topupCatalog(ctx, org)
	if err != nil {
		return nil, err
	}
	days := req.ExpiresInDays
	if days == 0 {
		days = domain.PaymentLinkDefaultDays
	}
	if days < 1 || days > domain.PaymentLinkMaxDays {
		return nil, domain.ErrPaymentLinkExpiry
	}
	var amount *domain.Milli
	if req.Amount != 0 {
		a := domain.FromUnits(req.Amount)
		if a < c.TopupMin || a > c.TopupMax {
			return nil, &domain.TopupAmountError{Min: c.TopupMin.Units(), Max: c.TopupMax.Units(), Currency: c.Currency}
		}
		amount = &a
	}
	token, hash, err := domain.NewPaymentLinkToken()
	if err != nil {
		return nil, err
	}
	now := s.now()
	l := &domain.PaymentLink{ID: uuid.New(), OrganizationID: org, TokenHash: hash, Amount: amount, Currency: c.Currency,
		ExpiresAt: now.Add(time.Duration(days) * 24 * time.Hour), CreatedBy: by, CreatedAt: now}
	if err := s.Links.CreateLink(ctx, l, now.Add(-24*time.Hour), now); err != nil {
		return nil, err
	}
	s.log().Infow("billing: payment link created", "organization", org, "link", l.ID, "by", by)
	v := l.View(now, false, nil)
	v.URL = strings.TrimRight(s.ConsoleURL, "/") + "/payer/" + token
	return &v, nil
}

// PaymentLinks : liens récents de l'organisation, avec leur état.
func (s *Service) PaymentLinks(ctx context.Context, org uuid.UUID) (*domain.PaymentLinksResponse, error) {
	if s.Links == nil {
		return nil, domain.ErrPaymentsDisabled
	}
	links, err := s.Links.Links(ctx, org, linksShown)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(links))
	for _, l := range links {
		ids = append(ids, l.ID)
	}
	topups, err := s.Links.LinkTopups(ctx, ids)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := &domain.PaymentLinksResponse{Links: make([]domain.PaymentLinkView, 0, len(links))}
	for _, l := range links {
		t, ok := topups[l.ID]
		var paid *domain.Topup
		if ok && t.Status == domain.TopupSucceeded {
			paid = &t
		}
		out.Links = append(out.Links, l.View(now, ok && linkTopupPending(t, now), paid))
	}
	return out, nil
}

// linkTopupPending : demande encore en attente sur le téléphone.
func linkTopupPending(t domain.Topup, now time.Time) bool {
	return t.Status == domain.TopupPending && now.Sub(t.CreatedAt) < domain.TopupExpiry
}

// RevokePaymentLink : le lien ne peut plus servir (un lien payé reste payé).
func (s *Service) RevokePaymentLink(ctx context.Context, org, id uuid.UUID, by string) (*domain.PaymentLinksResponse, error) {
	if s.Links == nil {
		return nil, domain.ErrPaymentsDisabled
	}
	if err := s.Links.RevokeLink(ctx, org, id, by, s.now()); err != nil {
		return nil, err
	}
	s.log().Infow("billing: payment link revoked", "organization", org, "link", id, "by", by)
	return s.PaymentLinks(ctx, org)
}

// ── Côté personne qui paie (sans session) ───────────────────────────────

// PayerLink : ce que voit la personne qui paie. Une demande en attente est
// relue chez le prestataire.
func (s *Service) PayerLink(ctx context.Context, token string) (*domain.PayerView, error) {
	if s.Links == nil || strings.TrimSpace(token) == "" {
		return nil, domain.ErrPaymentLinkInvalid
	}
	l, err := s.Links.LinkByToken(ctx, domain.PaymentLinkHash(token))
	if err != nil {
		return nil, err
	}
	topups, err := s.Links.LinkTopups(ctx, []uuid.UUID{l.ID})
	if err != nil {
		return nil, err
	}
	var last *domain.Topup
	if t, ok := topups[l.ID]; ok {
		last = &t
		if !t.Done() && t.PaymentID != nil && s.Payments != nil {
			if synced, err := s.syncTopup(ctx, &t); err == nil {
				last = synced
				if synced.Status == domain.TopupSucceeded {
					// Payé : relu pour l'état du lien.
					if l, err = s.Links.LinkByToken(ctx, domain.PaymentLinkHash(token)); err != nil {
						return nil, err
					}
				}
			} else {
				s.log().Warnw("billing: link top-up sync failed", "topup", t.ID, "error", err)
			}
		}
	}
	now := s.now()
	v := &domain.PayerView{Organization: s.billingName(ctx, l.OrganizationID), Currency: l.Currency, ExpiresAt: l.ExpiresAt,
		Status: l.State(now, last != nil && linkTopupPending(*last, now)), Countries: []domain.CountryView{}}
	if l.Amount != nil {
		a := l.Amount.Units()
		v.Amount = &a
	}
	if c, err := s.catalog(ctx, l.OrganizationID); err == nil {
		v.Min, v.Max = c.TopupMin.Units(), c.TopupMax.Units()
	}
	if last != nil {
		v.Payment = &domain.PayerPayment{Status: last.Status, FailureCode: last.FailureCode, Amount: last.Amount.Units(),
			Phone: domain.MaskPhone(last.Phone), Operator: last.Operator, Test: last.Environment == "sandbox"}
	}
	if v.Status == domain.LinkOpen {
		if ops, err := s.operators(ctx, l.Currency); err == nil {
			v.Countries = ops.Countries
		}
	}
	return v, nil
}

// PayLink : la personne qui paie reçoit la demande sur son téléphone. Pas de
// crédit d'essai : le numéro n'est pas celui du client.
func (s *Service) PayLink(ctx context.Context, req domain.PayRequest) (*domain.PayerView, error) {
	if s.Links == nil || s.Payments == nil {
		return nil, domain.ErrPaymentsDisabled
	}
	hash := domain.PaymentLinkHash(req.Token)
	l, err := s.Links.LinkByToken(ctx, hash)
	if err != nil {
		return nil, err
	}
	c, err := s.topupCatalog(ctx, l.OrganizationID)
	if err != nil || c.Currency != l.Currency {
		return nil, domain.ErrPaymentLinkClosed
	}
	amount := domain.FromUnits(req.Amount)
	if l.Amount != nil {
		amount = *l.Amount
	} else if req.Amount == 0 {
		return nil, domain.ErrPaymentLinkAmount
	}
	if amount < c.TopupMin || amount > c.TopupMax {
		return nil, &domain.TopupAmountError{Min: c.TopupMin.Units(), Max: c.TopupMax.Units(), Currency: c.Currency}
	}
	phone, err := s.checkPayer(ctx, c.Currency, req.Phone, req.Operator)
	if err != nil {
		return nil, err
	}
	now := s.now()
	t := &domain.Topup{ID: uuid.New(), Amount: amount, Phone: phone, Operator: req.Operator, Status: domain.TopupPending,
		CreatedBy: domain.PaymentLinkCreatedBy, CreatedAt: now, UpdatedAt: now}
	if _, err := s.Links.StartLinkTopup(ctx, hash, t, now); err != nil {
		return nil, err
	}
	if _, err := s.pushTopup(ctx, t, "Recharge Bisorun (lien de paiement)"); err != nil {
		return nil, err
	}
	s.log().Infow("billing: payment link used", "organization", t.OrganizationID, "link", *t.PaymentLinkID, "topup", t.ID)
	return s.PayerLink(ctx, req.Token)
}

// billingName : nom porté sur les factures, sinon nom de l'organisation.
func (s *Service) billingName(ctx context.Context, org uuid.UUID) string {
	if acc, err := s.Ledger.Account(ctx, org); err == nil && strings.TrimSpace(acc.Profile.LegalName) != "" {
		return acc.Profile.LegalName
	}
	return s.orgName(ctx, org)
}

// linkPaid : reçu d'un paiement par lien.
func (s *Service) linkPaid(ctx context.Context, t *domain.Topup) {
	if t.PaymentLinkID == nil || s.LinkMail == nil {
		return
	}
	s.LinkMail.PaymentLinkPaid(ctx, t.OrganizationID, t.Amount.Units(), t.Currency, domain.MaskPhone(t.Phone))
}
