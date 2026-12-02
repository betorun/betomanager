package domain

import (
	"errors"
	"strings"
)

// Monnaies des zones franc CFA (même arrimage à l'euro, 655,957).
const (
	CurrencyXAF = "XAF" // CEMAC
	CurrencyXOF = "XOF" // UEMOA
)

// Pays des deux zones (codes ISO à deux lettres).
var currencyByCountry = map[string]string{
	// CEMAC : Cameroun, Centrafrique, Congo, Gabon, Guinée équatoriale, Tchad.
	"CM": CurrencyXAF, "CF": CurrencyXAF, "CG": CurrencyXAF, "GA": CurrencyXAF, "GQ": CurrencyXAF, "TD": CurrencyXAF,
	// UEMOA : Bénin, Burkina Faso, Côte d'Ivoire, Guinée-Bissau, Mali, Niger,
	// Sénégal, Togo.
	"BJ": CurrencyXOF, "BF": CurrencyXOF, "CI": CurrencyXOF, "GW": CurrencyXOF, "ML": CurrencyXOF, "NE": CurrencyXOF,
	"SN": CurrencyXOF, "TG": CurrencyXOF,
}

// CurrencyForCountry : monnaie de facturation d'un pays ; "" hors des deux
// zones (la monnaie du compte ne change pas).
func CurrencyForCountry(country string) string {
	return currencyByCountry[strings.ToUpper(strings.TrimSpace(country))]
}

// SupportedCurrency : monnaie qu'un compte peut porter.
func SupportedCurrency(c string) bool { return c == CurrencyXAF || c == CurrencyXOF }

// ErrCurrencyLocked : le wallet a déjà des mouvements (recharge, crédit,
// paiement, document) : on ne convertit pas un grand livre.
var ErrCurrencyLocked = errors.New("billing currency is locked: the wallet already has movements")

// ErrInvalidCurrency : monnaie inconnue ou motif absent.
var ErrInvalidCurrency = errors.New("invalid billing currency: XAF or XOF, with a reason")

// CurrencyRequest : l'équipe corrige la monnaie d'un compte sans mouvement.
type CurrencyRequest struct {
	OrganizationID string `path:"id" json:"-" description:"Identifiant de l'organisation"`
	Currency       string `json:"currency" binding:"required" description:"XAF (CEMAC) ou XOF (UEMOA)"`
	Reason         string `json:"reason" binding:"required" description:"Motif (journal d'audit)"`
}
