package domain

// ADR 0022, lot D : lien de paiement, choix de l'opérateur, montants
// suggérés.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Lien de paiement : envoyé par WhatsApp ou e-mail à la personne qui paie,
// sans compte Bisorun.
const (
	PaymentLinkDefaultDays = 7
	PaymentLinkMaxDays     = 30
	PaymentLinksActiveMax  = 10 // liens ouverts par organisation
	PaymentLinksPerDay     = 30 // créations par organisation et par jour
	PaymentLinkAttempts    = 5  // demandes de paiement par lien (numéros essayés)
	// PaymentLinkCreatedBy : auteur des recharges payées par un lien (la
	// personne qui paie n'a pas de compte).
	PaymentLinkCreatedBy = "payment-link"
)

// États d'un lien vus par l'organisation et par la personne qui paie.
const (
	LinkOpen     = "open"      // payable
	LinkPending  = "pending"   // une demande attend la confirmation sur un téléphone
	LinkPaid     = "paid"      // payé (usage unique)
	LinkExpired  = "expired"   // date dépassée
	LinkRevoked  = "revoked"   // retiré par l'organisation
	LinkAttempts = "exhausted" // trop de demandes refusées
)

var (
	ErrPaymentLinkInvalid  = errors.New("this payment link is invalid")
	ErrPaymentLinkClosed   = errors.New("this payment link can no longer be used")
	ErrPaymentLinkNotFound = errors.New("payment link not found")
	ErrPaymentLinkExpiry   = errors.New("invalid expiry: from 1 to 30 days")
	ErrPaymentLinksFull    = errors.New("at most 10 open payment links: revoke one first")
	ErrPaymentLinksTooMany = errors.New("too many payment links created today: try again tomorrow")
	ErrPaymentLinkAmount   = errors.New("an amount is required for this link")
)

// NewPaymentLinkToken : jeton de l'URL (32 octets, montré une fois) et son
// empreinte (seule gardée).
func NewPaymentLinkToken() (token string, hash []byte, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, PaymentLinkHash(token), nil
}

// PaymentLinkHash : empreinte d'un jeton de lien de paiement.
func PaymentLinkHash(token string) []byte {
	sum := sha256.Sum256([]byte("payment-link\x00" + strings.TrimSpace(token)))
	return sum[:]
}

// PaymentLink : lien de paiement d'une organisation.
type PaymentLink struct {
	ID             uuid.UUID `gorm:"type:uuid;primaryKey"`
	OrganizationID uuid.UUID `gorm:"type:uuid;not null"`
	TokenHash      []byte    `gorm:"type:bytea;not null"`
	// Amount : montant fixe ; nil : libre, dans les bornes de recharge.
	Amount    *Milli
	Currency  string `gorm:"not null"`
	ExpiresAt time.Time
	Attempts  int    `gorm:"not null;default:0"`
	CreatedBy string `gorm:"not null;default:''"`
	CreatedAt time.Time
	RevokedAt *time.Time
	RevokedBy string `gorm:"not null;default:''"`
	PaidAt    *time.Time
	TopupID   *uuid.UUID `gorm:"type:uuid"`
}

func (PaymentLink) TableName() string { return "billing_payment_links" }

// State : état du lien. pending : une demande de la personne qui paie attend.
func (l PaymentLink) State(now time.Time, pending bool) string {
	switch {
	case l.PaidAt != nil:
		return LinkPaid
	case l.RevokedAt != nil:
		return LinkRevoked
	case pending:
		return LinkPending
	case !now.Before(l.ExpiresAt):
		return LinkExpired
	case l.Attempts >= PaymentLinkAttempts:
		return LinkAttempts
	}
	return LinkOpen
}

// PaymentLinkView : un lien vu par l'organisation (jamais le jeton, sauf à
// la création).
type PaymentLinkView struct {
	ID string `json:"id"`
	// Amount : montant fixe, absent si libre.
	Amount    *int64     `json:"amount,omitempty"`
	Currency  string     `json:"currency"`
	Status    string     `json:"status"`
	ExpiresAt time.Time  `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
	PaidAt    *time.Time `json:"paid_at,omitempty"`
	// PaidAmount, Payer : montant payé et numéro masqué de la personne qui
	// a payé (+242 •••• 4567).
	PaidAmount *int64 `json:"paid_amount,omitempty"`
	Payer      string `json:"payer,omitempty"`
	// URL : seulement à la création ; elle n'est plus jamais montrée.
	URL string `json:"url,omitempty"`
}

// View : vue de l'organisation ; paid : recharge réglée par le lien.
func (l PaymentLink) View(now time.Time, pending bool, paid *Topup) PaymentLinkView {
	v := PaymentLinkView{ID: l.ID.String(), Currency: l.Currency, Status: l.State(now, pending), ExpiresAt: l.ExpiresAt,
		CreatedAt: l.CreatedAt, PaidAt: l.PaidAt}
	if l.Amount != nil {
		a := l.Amount.Units()
		v.Amount = &a
	}
	if paid != nil {
		a := paid.Amount.Units()
		v.PaidAmount, v.Payer = &a, MaskPhone(paid.Phone)
	}
	return v
}

// PaymentLinksResponse : liens récents.
type PaymentLinksResponse struct {
	Links []PaymentLinkView `json:"links"`
}

// OperatorView / CountryView : pays ouverts et opérateurs actifs, selon
// l'agrégateur.
type OperatorView struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type CountryView struct {
	ISO2      string         `json:"iso2"`
	DialCode  string         `json:"dial_code"`
	Operators []OperatorView `json:"operators"`
}

// OperatorsView : choix proposés pour une recharge.
type OperatorsView struct {
	Currency  string        `json:"currency"`
	Countries []CountryView `json:"countries"`
}

// OperatorCountry : pays de l'opérateur (nil : inconnu de la liste).
func (o *OperatorsView) OperatorCountry(code string) *CountryView {
	for i := range o.Countries {
		for _, op := range o.Countries[i].Operators {
			if op.Code == code {
				return &o.Countries[i]
			}
		}
	}
	return nil
}

// PayerPayment : dernière demande faite par la personne qui paie.
type PayerPayment struct {
	Status      string `json:"status"`
	FailureCode string `json:"failure_code,omitempty"`
	Amount      int64  `json:"amount"`
	Phone       string `json:"phone"`
	Operator    string `json:"operator"`
	Test        bool   `json:"test,omitempty"`
}

// PayerView : ce que voit la personne qui paie. Jamais le solde, les
// projets, les ressources ni les membres.
type PayerView struct {
	// Organization : nom de facturation de l'organisation.
	Organization string `json:"organization"`
	Status       string `json:"status"`
	// Amount : montant fixe ; absent : libre entre Min et Max.
	Amount    *int64        `json:"amount,omitempty"`
	Min       int64         `json:"min"`
	Max       int64         `json:"max"`
	Currency  string        `json:"currency"`
	ExpiresAt time.Time     `json:"expires_at"`
	Payment   *PayerPayment `json:"payment,omitempty"`
	Countries []CountryView `json:"countries"`
}

// SuggestedAmount : recharge pour tenir N mois au rythme actuel.
type SuggestedAmount struct {
	Months int   `json:"months"`
	Amount int64 `json:"amount"`
}

// suggestStep : montants suggérés arrondis au-dessus (unités).
const suggestStep = 500

// SuggestedAmounts : 1 mois et 3 mois au rythme actuel, arrondis au-dessus
// et ramenés dans les bornes (sans consommation : aucun).
func SuggestedAmounts(perDay, min, max Milli) []SuggestedAmount {
	if perDay <= 0 || max <= 0 {
		return nil
	}
	out := []SuggestedAmount{}
	for _, months := range []int{1, 3} {
		units := int64((perDay*Milli(30*months) + MilliPerUnit - 1) / MilliPerUnit)
		if r := units % suggestStep; r != 0 || units == 0 {
			units += suggestStep - r
		}
		a := FromUnits(units)
		if a < min {
			a = min
		}
		if a > max {
			a = max
		}
		if n := len(out); n > 0 && out[n-1].Amount == a.Units() {
			continue
		}
		out = append(out, SuggestedAmount{Months: months, Amount: a.Units()})
	}
	return out
}

// ── Requêtes ────────────────────────────────────────────────────────────

// PaymentLinkRequest : créer un lien de paiement.
type PaymentLinkRequest struct {
	OrganizationID string `path:"id" json:"-" description:"Identifiant de l'organisation"`
	Amount         int64  `json:"amount" description:"Montant fixe, en unités de la monnaie ; 0 : la personne qui paie choisit, dans les bornes de recharge"`
	ExpiresInDays  int    `json:"expires_in_days" description:"Validité du lien en jours (1 à 30, défaut : 7)"`
}

// PaymentLinkPath : un lien de paiement.
type PaymentLinkPath struct {
	OrganizationID string `path:"id" description:"Identifiant de l'organisation"`
	LinkID         string `path:"linkID" description:"Identifiant du lien"`
}

// PayerRequest : jeton du lien de paiement.
type PayerRequest struct {
	Token string `json:"token" binding:"required" description:"Jeton de l'URL du lien de paiement"`
}

// PayRequest : payer par un lien.
type PayRequest struct {
	Token    string `json:"token" binding:"required" description:"Jeton de l'URL du lien de paiement"`
	Amount   int64  `json:"amount" description:"Montant, si le lien n'en fixe pas"`
	Phone    string `json:"phone" binding:"required" description:"Numéro Mobile Money de la personne qui paie, au format international (+242…)"`
	Operator string `json:"operator" binding:"required" description:"Opérateur Mobile Money (liste du lien)"`
}
