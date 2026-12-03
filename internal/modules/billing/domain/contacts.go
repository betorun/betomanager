package domain

// ADR 0022, lot C : seuil d'alerte réglable et contacts de facturation.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Seuil d'alerte réglable, en plus des alertes fixes (7 jours, 2 jours, zéro).
const (
	AlertKindDays   = "days"   // jours restants au rythme de consommation
	AlertKindAmount = "amount" // solde (argent + crédits)
	AlertDaysMax    = 60
	AlertAmountMax  = 50_000_000
)

// Contacts de facturation externes.
const (
	MaxContacts       = 3
	ContactsPerDay    = 10 // ajouts par organisation et par jour (e-mails de confirmation)
	ContactConfirmTTL = 7 * 24 * time.Hour
	// ContactRemovedByLink : retiré par la personne elle-même (lien d'arrêt).
	ContactRemovedByLink = "contact"
)

var (
	ErrAlertSettings     = errors.New("invalid alert threshold: days from 1 to 60, or an amount from 1 to 50,000,000")
	ErrContactEmail      = errors.New("invalid email address")
	ErrContactExists     = errors.New("this address is already a billing contact")
	ErrContactsFull      = errors.New("at most 3 billing contacts: remove one first")
	ErrContactsTooMany   = errors.New("too many contacts added today: try again tomorrow")
	ErrContactNotFound   = errors.New("billing contact not found")
	ErrContactToken      = errors.New("this link is invalid or has expired")
	ErrContactsNoMailing = errors.New("billing contacts are not available: e-mail is not configured")
)

// ValidAlert : seuil valide (kind vide : aucun seuil réglé).
func ValidAlert(kind string, value int64) bool {
	switch kind {
	case "":
		return value == 0
	case AlertKindDays:
		return value >= 1 && value <= AlertDaysMax
	case AlertKindAmount:
		return value >= 1 && value <= AlertAmountMax
	}
	return false
}

// AlertCrossed : le solde est passé sous le seuil réglé. daysLeft nil : pas
// de consommation, aucun jour à compter. value : jours, ou montant en unités.
func AlertCrossed(kind string, value int64, balance Milli, daysLeft *int64) bool {
	switch kind {
	case AlertKindDays:
		return daysLeft != nil && *daysLeft < value
	case AlertKindAmount:
		return balance < FromUnits(value)
	}
	return false
}

// NormalizeContactEmail : adresse simple (sans nom affiché), en minuscules.
func NormalizeContactEmail(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	addr, err := mail.ParseAddress(raw)
	if err != nil || addr.Name != "" || addr.Address != raw || len(raw) > 254 || !strings.Contains(raw, ".") {
		return "", ErrContactEmail
	}
	return strings.ToLower(addr.Address), nil
}

// NewContactToken : jeton de confirmation (montré une fois, dans l'e-mail)
// et son empreinte (seule gardée).
func NewContactToken() (token string, hash []byte, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, ContactTokenHash(token), nil
}

// ContactTokenHash : empreinte d'un jeton de confirmation.
func ContactTokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return sum[:]
}

// ContactStopToken : jeton signé du lien d'arrêt d'un contact, sans date :
// il ne fait que retirer l'adresse, et doit marcher longtemps.
func ContactStopToken(key []byte, contact uuid.UUID) string {
	id := contact.String()
	return base64.RawURLEncoding.EncodeToString([]byte(id)) + "." + base64.RawURLEncoding.EncodeToString(contactSign(key, id))
}

// ParseContactStopToken : contact d'un jeton d'arrêt valide.
func ParseContactStopToken(key []byte, token string) (uuid.UUID, error) {
	if len(key) == 0 {
		return uuid.Nil, ErrContactToken
	}
	p, s, ok := strings.Cut(strings.TrimSpace(token), ".")
	if !ok {
		return uuid.Nil, ErrContactToken
	}
	raw, err1 := base64.RawURLEncoding.DecodeString(p)
	mac, err2 := base64.RawURLEncoding.DecodeString(s)
	if err1 != nil || err2 != nil || !hmac.Equal(mac, contactSign(key, string(raw))) {
		return uuid.Nil, ErrContactToken
	}
	id, err := uuid.Parse(string(raw))
	if err != nil {
		return uuid.Nil, ErrContactToken
	}
	return id, nil
}

func contactSign(key []byte, payload string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("billing-contact-stop\x00" + payload))
	return m.Sum(nil)[:16]
}

// Contact : contact de facturation externe.
type Contact struct {
	ID               uuid.UUID `gorm:"type:uuid;primaryKey"`
	OrganizationID   uuid.UUID `gorm:"type:uuid;not null"`
	Email            string    `gorm:"not null"`
	Locale           string    `gorm:"not null;default:''"`
	ConfirmHash      []byte    `gorm:"type:bytea"`
	ConfirmExpiresAt *time.Time
	ConfirmedAt      *time.Time
	CreatedBy        string `gorm:"not null;default:''"`
	CreatedAt        time.Time
	RemovedAt        *time.Time
	RemovedBy        string `gorm:"not null;default:''"`
}

func (Contact) TableName() string { return "billing_contacts" }

// ContactView : un contact vu par l'organisation.
type ContactView struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	// Status : pending (lien envoyé), expired (lien expiré, à rajouter) ou
	// confirmed (reçoit les e-mails de facturation).
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// View : vue de l'organisation.
func (c Contact) View(now time.Time) ContactView {
	status := "confirmed"
	if c.ConfirmedAt == nil {
		status = "pending"
		if c.ConfirmExpiresAt == nil || !now.Before(*c.ConfirmExpiresAt) {
			status = "expired"
		}
	}
	return ContactView{ID: c.ID.String(), Email: c.Email, Status: status, CreatedAt: c.CreatedAt}
}

// AlertSettings : seuil réglé d'une organisation (Kind vide : aucun).
type AlertSettings struct {
	Kind    string
	Value   int64
	Alerted bool
}

// AlertsView : seuil réglé et contacts de facturation.
type AlertsView struct {
	// Kind : days, amount, ou vide (seules les alertes fixes) ; Value :
	// jours, ou montant en unités de la monnaie.
	Kind     string        `json:"kind"`
	Value    int64         `json:"value"`
	Currency string        `json:"currency"`
	Contacts []ContactView `json:"contacts"`
	// MaxContacts : contacts externes au plus.
	MaxContacts int `json:"max_contacts"`
}

// AlertsRequest : régler (ou retirer, kind vide) le seuil d'alerte.
type AlertsRequest struct {
	OrganizationID string `path:"id" json:"-" description:"Identifiant de l'organisation"`
	Kind           string `json:"kind" description:"days (jours restants), amount (solde, en unités de la monnaie) ; vide : retirer le seuil"`
	Value          int64  `json:"value" description:"Nombre de jours (1 à 60) ou montant (1 à 50 000 000)"`
}

// ContactRequest : ajouter un contact de facturation.
type ContactRequest struct {
	OrganizationID string `path:"id" json:"-" description:"Identifiant de l'organisation"`
	Email          string `json:"email" binding:"required" description:"Adresse du contact (comptable…) ; un lien de confirmation lui est envoyé"`
	Locale         string `json:"locale" description:"Langue des e-mails : fr ou en (défaut : fr)"`
}

// ContactPath : un contact.
type ContactPath struct {
	OrganizationID string `path:"id" description:"Identifiant de l'organisation"`
	ContactID      string `path:"contactID" description:"Identifiant du contact"`
}

// ContactTokenRequest : jeton reçu par e-mail.
type ContactTokenRequest struct {
	Token string `json:"token" binding:"required" description:"Jeton du lien reçu par e-mail"`
}

// ContactConfirmed : contact confirmé ou retiré, et son organisation.
type ContactConfirmed struct {
	Email        string `json:"email"`
	Organization string `json:"organization"`
}
