package domain

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Codes d'invitation (ADR 0022, décision 1) : un crédit de bienvenue qui
// marche sans agrégateur de paiement. Le code n'est jamais stocké en clair :
// seule son empreinte (HMAC) est en base, il n'est montré qu'à sa création.

// PromoAlphabet : sans caractères ambigus (ni 0/O, ni 1/I/L).
const PromoAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

const (
	promoPrefix   = "BISO"
	promoGroupLen = 4
	promoGroups   = 2
)

// Limites des codes et des essais.
const (
	PromoMaxDays      = 366   // validité maximale du crédit
	PromoMaxUses      = 10000 // utilisations maximales d'un code
	PromoMaxLabelLen  = 80
	PromoTriesPerHour = 5   // essais par organisation et par heure
	PromoGlobalTries  = 300 // essais par heure, toutes organisations
)

var (
	ErrPromoInvalid      = errors.New("this invitation code is not valid")
	ErrPromoUsed         = errors.New("this invitation code has already been used by this organization")
	ErrPromoAlreadyOwner = errors.New("you have already received a welcome credit")
	ErrPromoNotCharging  = errors.New("invitation codes work once billing is active for this organization")
	ErrPromoTooMany      = errors.New("too many attempts: try again in an hour")
	ErrPromoCurrency     = errors.New("this invitation code is for another currency")
	ErrPromoPerson       = errors.New("an invitation code is used by a person, not an API key")
	ErrPromoBadRequest   = errors.New("invalid invitation code settings")
	ErrPromoNotFound     = errors.New("invitation code not found")
)

// PromoCode : un code d'invitation (empreinte seulement).
type PromoCode struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	CodeHash   []byte    `gorm:"not null"`
	Hint       string    `gorm:"not null"`
	Label      string    `gorm:"not null"`
	Currency   string    `gorm:"not null"`
	Amount     Milli     `gorm:"not null"`
	CreditDays int       `gorm:"not null"`
	EndsAt     time.Time `gorm:"not null"`
	MaxUses    int       `gorm:"not null"`
	Uses       int       `gorm:"not null;default:0"`
	DisabledAt *time.Time
	CreatedBy  string `gorm:"not null;default:''"`
	CreatedAt  time.Time
}

func (PromoCode) TableName() string { return "billing_promo_codes" }

// PromoRedemption : utilisation d'un code par une organisation.
type PromoRedemption struct {
	ID             uuid.UUID `gorm:"type:uuid;primaryKey"`
	CodeID         uuid.UUID `gorm:"type:uuid;not null"`
	OrganizationID uuid.UUID `gorm:"type:uuid;not null"`
	Principal      string    `gorm:"not null"`
	GrantID        uuid.UUID `gorm:"type:uuid;not null"`
	CreatedAt      time.Time
}

func (PromoRedemption) TableName() string { return "billing_promo_redemptions" }

// Usable : le code peut encore servir.
func (p PromoCode) Usable(now time.Time) bool {
	return p.DisabledAt == nil && now.Before(p.EndsAt) && p.Uses < p.MaxUses
}

// NewPromoCode : code aléatoire BISO-XXXX-XXXX.
func NewPromoCode() (string, error) {
	var b strings.Builder
	b.WriteString(promoPrefix)
	max := big.NewInt(int64(len(PromoAlphabet)))
	for range promoGroups {
		b.WriteByte('-')
		for range promoGroupLen {
			n, err := rand.Int(rand.Reader, max)
			if err != nil {
				return "", err
			}
			b.WriteByte(PromoAlphabet[n.Int64()])
		}
	}
	return b.String(), nil
}

// NormalizePromoCode : majuscules, sans espaces ni tirets, préfixe facultatif.
// Renvoie "" si la saisie ne peut pas être un code.
func NormalizePromoCode(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(raw) {
		if r == '-' || r == ' ' || r == '\t' || r == '_' {
			continue
		}
		b.WriteRune(r)
	}
	s := strings.TrimPrefix(b.String(), promoPrefix)
	if len(s) != promoGroups*promoGroupLen {
		return ""
	}
	for _, r := range s {
		if !strings.ContainsRune(PromoAlphabet, r) {
			return ""
		}
	}
	return s
}

// PromoHash : empreinte d'un code normalisé. La clé vient d'un secret du
// serveur : la table seule ne permet pas de retrouver les codes.
func PromoHash(key []byte, normalized string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("bisorun-promo-code:"))
	m.Write([]byte(normalized))
	return m.Sum(nil)
}

// PromoHint : fin du code, pour le reconnaître dans le back-office.
func PromoHint(normalized string) string {
	if len(normalized) < 4 {
		return ""
	}
	return "…" + normalized[len(normalized)-4:]
}

// PromoReason : motif du crédit offert par un code.
func PromoReason(code uuid.UUID) string { return "promo:" + code.String() }

// PromoReference : clé d'idempotence de l'écriture au grand livre.
func PromoReference(code, org uuid.UUID) string { return "promo:" + code.String() + ":" + org.String() }

// Nature d'un crédit offert, pour l'affichage.
const (
	CreditKindTrial = "trial" // première recharge
	CreditKindPromo = "promo" // code d'invitation
	CreditKindGift  = "gift"  // geste de l'équipe
)

// CreditKind : nature d'un crédit selon son motif.
func CreditKind(reason string) string {
	switch {
	case reason == "trial":
		return CreditKindTrial
	case strings.HasPrefix(reason, "promo:"):
		return CreditKindPromo
	default:
		return CreditKindGift
	}
}

// ── Requêtes et vues ────────────────────────────────────────────────────

// RedeemPromoRequest : utiliser un code (console).
type RedeemPromoRequest struct {
	OrganizationID string `path:"id" json:"-" description:"Identifiant de l'organisation"`
	Code           string `json:"code" binding:"required" description:"Code d'invitation (BISO-XXXX-XXXX, majuscules ou minuscules)"`
}

// RedeemPromoResponse : crédit obtenu et nouveau solde.
type RedeemPromoResponse struct {
	Amount    int64     `json:"amount" description:"Crédit offert, en unités de la monnaie"`
	Currency  string    `json:"currency"`
	ExpiresAt time.Time `json:"expires_at" description:"Fin de validité du crédit"`
	Wallet    *Wallet   `json:"wallet"`
}

// CreatePromoRequest : nouveau code (back-office).
type CreatePromoRequest struct {
	Label      string    `json:"label" binding:"required" description:"Campagne (pilote, partenaire…)"`
	Currency   string    `json:"currency" binding:"required" description:"XAF ou XOF"`
	Amount     int64     `json:"amount" binding:"required" description:"Crédit offert, en unités de la monnaie"`
	CreditDays int       `json:"credit_days" binding:"required" description:"Validité du crédit, en jours"`
	EndsAt     time.Time `json:"ends_at" binding:"required" description:"Date après laquelle le code ne sert plus"`
	MaxUses    int       `json:"max_uses" binding:"required" description:"Nombre maximal d'utilisations"`
}

// PromoView : un code vu par l'équipe (jamais le code en clair, sauf à la
// création dans PromoCreated).
type PromoView struct {
	ID         uuid.UUID  `json:"id"`
	Hint       string     `json:"hint"`
	Label      string     `json:"label"`
	Currency   string     `json:"currency"`
	Amount     int64      `json:"amount"`
	CreditDays int        `json:"credit_days"`
	EndsAt     time.Time  `json:"ends_at"`
	MaxUses    int        `json:"max_uses"`
	Uses       int        `json:"uses"`
	DisabledAt *time.Time `json:"disabled_at,omitempty"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
}

// PromoCreated : le code en clair, montré une seule fois.
type PromoCreated struct {
	PromoView
	Code string `json:"code"`
}

// PromoListResponse : codes, du plus récent au plus ancien.
type PromoListResponse struct {
	Items []PromoView `json:"items"`
}

// PromoPath : un code.
type PromoPath struct {
	CodeID string `path:"codeID" description:"Identifiant du code"`
}

// DisablePromoRequest : désactiver un code, avec un motif.
type DisablePromoRequest struct {
	CodeID string `path:"codeID" json:"-" description:"Identifiant du code"`
	Reason string `json:"reason" binding:"required" description:"Motif"`
}

// View : vue d'un code.
func (p PromoCode) View() PromoView {
	return PromoView{ID: p.ID, Hint: p.Hint, Label: p.Label, Currency: p.Currency, Amount: p.Amount.Units(),
		CreditDays: p.CreditDays, EndsAt: p.EndsAt, MaxUses: p.MaxUses, Uses: p.Uses, DisabledAt: p.DisabledAt,
		CreatedBy: p.CreatedBy, CreatedAt: p.CreatedAt}
}
