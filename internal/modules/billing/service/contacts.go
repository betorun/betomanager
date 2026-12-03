package service

// ADR 0022, lot C : seuil d'alerte réglable et contacts de facturation.

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

// ContactMailer : e-mail de confirmation à un contact de facturation (le
// lien vaut 7 jours ; rien d'autre ne part avant sa confirmation).
type ContactMailer interface {
	ContactInvite(ctx context.Context, org uuid.UUID, email, locale, link string) error
}

// StatusCustom : statut passé à BalanceAlert pour le seuil réglé.
const StatusCustom = "custom"

// Alerts : seuil réglé et contacts de facturation.
func (s *Service) BillingAlerts(ctx context.Context, org uuid.UUID) (*domain.AlertsView, error) {
	if s.Contacts == nil {
		return nil, domain.ErrContactsNoMailing
	}
	set, err := s.Contacts.AlertSettings(ctx, org)
	if err != nil {
		return nil, err
	}
	acc, err := s.Ledger.Account(ctx, org)
	if err != nil {
		return nil, err
	}
	list, err := s.Contacts.List(ctx, org)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := &domain.AlertsView{Kind: set.Kind, Value: set.Value, Currency: acc.Currency, MaxContacts: domain.MaxContacts,
		Contacts: make([]domain.ContactView, 0, len(list))}
	for _, c := range list {
		out.Contacts = append(out.Contacts, c.View(now))
	}
	return out, nil
}

// SetAlerts : règle (ou retire) le seuil ; il est réévalué au prochain débit.
func (s *Service) SetAlerts(ctx context.Context, org uuid.UUID, req domain.AlertsRequest, by string) (*domain.AlertsView, error) {
	if s.Contacts == nil {
		return nil, domain.ErrContactsNoMailing
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		req.Value = 0
	}
	if !domain.ValidAlert(kind, req.Value) {
		return nil, domain.ErrAlertSettings
	}
	if err := s.Contacts.SetAlertSettings(ctx, org, kind, req.Value, by); err != nil {
		return nil, err
	}
	return s.BillingAlerts(ctx, org)
}

// AddContact : ajoute une adresse externe (comptable…) et lui envoie le lien
// de confirmation.
func (s *Service) AddContact(ctx context.Context, org uuid.UUID, req domain.ContactRequest, by string) (*domain.AlertsView, error) {
	if s.Contacts == nil || s.ContactMail == nil || s.ConsoleURL == "" {
		return nil, domain.ErrContactsNoMailing
	}
	email, err := domain.NormalizeContactEmail(req.Email)
	if err != nil {
		return nil, err
	}
	locale := "fr"
	if strings.EqualFold(strings.TrimSpace(req.Locale), "en") {
		locale = "en"
	}
	token, hash, err := domain.NewContactToken()
	if err != nil {
		return nil, err
	}
	now := s.now()
	expires := now.Add(domain.ContactConfirmTTL)
	c := &domain.Contact{ID: uuid.New(), OrganizationID: org, Email: email, Locale: locale, ConfirmHash: hash,
		ConfirmExpiresAt: &expires, CreatedBy: by, CreatedAt: now}
	if err := s.Contacts.Add(ctx, c, now.Add(-24*time.Hour)); err != nil {
		return nil, err
	}
	link := strings.TrimRight(s.ConsoleURL, "/") + "/billing-contact?action=confirm&token=" + url.QueryEscape(token)
	if err := s.ContactMail.ContactInvite(ctx, org, email, locale, link); err != nil {
		// Sans e-mail, le contact ne peut pas confirmer : il est retiré.
		_ = s.Contacts.Remove(ctx, org, c.ID, "system", now)
		return nil, domain.ErrContactsNoMailing
	}
	s.log().Infow("billing: contact added", "organization", org, "contact", c.ID, "by", by)
	return s.BillingAlerts(ctx, org)
}

// RemoveContact : retire un contact (il ne reçoit plus rien).
func (s *Service) RemoveContact(ctx context.Context, org, id uuid.UUID, by string) (*domain.AlertsView, error) {
	if s.Contacts == nil {
		return nil, domain.ErrContactsNoMailing
	}
	if err := s.Contacts.Remove(ctx, org, id, by, s.now()); err != nil {
		return nil, err
	}
	return s.BillingAlerts(ctx, org)
}

// ConfirmContact : le contact confirme par le lien reçu (sans session).
func (s *Service) ConfirmContact(ctx context.Context, token string) (*domain.ContactConfirmed, error) {
	if s.Contacts == nil || strings.TrimSpace(token) == "" {
		return nil, domain.ErrContactToken
	}
	c, err := s.Contacts.Confirm(ctx, domain.ContactTokenHash(token), s.now())
	if err != nil {
		return nil, err
	}
	s.log().Infow("billing: contact confirmed", "organization", c.OrganizationID, "contact", c.ID)
	return &domain.ContactConfirmed{Email: c.Email, Organization: s.orgName(ctx, c.OrganizationID)}, nil
}

// StopContact : le contact arrête les e-mails par le lien signé (sans session).
func (s *Service) StopContact(ctx context.Context, token string) (*domain.ContactConfirmed, error) {
	if s.Contacts == nil {
		return nil, domain.ErrContactToken
	}
	id, err := domain.ParseContactStopToken(s.ContactKey, token)
	if err != nil {
		return nil, err
	}
	c, err := s.Contacts.Stop(ctx, id, s.now())
	if err != nil {
		return nil, err
	}
	s.log().Infow("billing: contact stopped by link", "organization", c.OrganizationID, "contact", c.ID)
	return &domain.ContactConfirmed{Email: c.Email, Organization: s.orgName(ctx, c.OrganizationID)}, nil
}

// checkCustomAlert : seuil réglé franchi (une alerte, réarmée quand le solde
// remonte). fixedSent : une alerte fixe vient de partir, pas de doublon.
func (s *Service) checkCustomAlert(ctx context.Context, org uuid.UUID, w *domain.Wallet, fixedSent bool) {
	if s.Contacts == nil || w.Status == domain.WalletEstimate {
		return
	}
	set, err := s.Contacts.AlertSettings(ctx, org)
	if err != nil || set.Kind == "" {
		return
	}
	crossed := domain.AlertCrossed(set.Kind, set.Value, domain.FromUnits(w.Balance), w.DaysLeft)
	if crossed == set.Alerted {
		return
	}
	if err := s.Contacts.SetAlerted(ctx, org, crossed); err != nil {
		s.log().Warnw("billing: custom alert state not recorded", "organization", org, "error", err)
		return
	}
	if crossed && !fixedSent && s.Alerts != nil {
		s.Alerts.BalanceAlert(ctx, org, StatusCustom, w.Balance, w.DaysLeft, w.Currency)
	}
}
