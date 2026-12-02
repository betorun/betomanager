package repository_test

// Monnaie déduite du pays, figée au premier mouvement (vrai Postgres,
// IAM_E2E=1 ; voir phase4_e2e_test.go).

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

func TestE2E_CurrencyFromCountry(t *testing.T) {
	db, org, _ := e2e(t)
	ctx := context.Background()
	now := time.Date(2030, 6, 1, 9, 0, 0, 0, time.UTC)
	s := walletService(db, &now, &fakePayments{status: "succeeded"})

	// Sans mouvement : le pays fixe la monnaie, dans les deux sens.
	p, err := s.SetProfile(ctx, org, domain.ProfileRequest{LegalName: "Teranga SARL", Country: "sn"})
	require.NoError(t, err)
	assert.Equal(t, "XOF", p.Currency)
	assert.False(t, p.CurrencyLocked)
	p, err = s.SetProfile(ctx, org, domain.ProfileRequest{LegalName: "Teranga SARL", Country: "CM"})
	require.NoError(t, err)
	assert.Equal(t, "XAF", p.Currency)
	// Hors des deux zones : la monnaie ne bouge pas.
	p, err = s.SetProfile(ctx, org, domain.ProfileRequest{LegalName: "Teranga SARL", Country: "FR"})
	require.NoError(t, err)
	assert.Equal(t, "XAF", p.Currency)

	// L'équipe corrige (motif obligatoire, monnaie connue).
	_, err = s.AdminSetCurrency(ctx, org, domain.CurrencyRequest{Currency: "EUR", Reason: "test"}, "e2e")
	assert.ErrorIs(t, err, domain.ErrInvalidCurrency)
	_, err = s.AdminSetCurrency(ctx, org, domain.CurrencyRequest{Currency: "XOF"}, "e2e")
	assert.ErrorIs(t, err, domain.ErrInvalidCurrency)
	w, err := s.AdminSetCurrency(ctx, org, domain.CurrencyRequest{Currency: "xof", Reason: "client à Dakar"}, "e2e")
	require.NoError(t, err)
	assert.Equal(t, "XOF", w.Currency)

	// Premier mouvement (un crédit offert) : la monnaie est figée.
	_, err = s.GrantCredit(ctx, org, domain.CreditRequest{Amount: 1000, Days: 30, Reason: "pilote"}, "e2e")
	require.NoError(t, err)
	p, err = s.SetProfile(ctx, org, domain.ProfileRequest{LegalName: "Teranga SARL", Country: "CG"})
	require.NoError(t, err)
	assert.Equal(t, "XOF", p.Currency, "figée : le pays ne la change plus")
	assert.True(t, p.CurrencyLocked)
	_, err = s.AdminSetCurrency(ctx, org, domain.CurrencyRequest{Currency: "XAF", Reason: "test"}, "e2e")
	assert.ErrorIs(t, err, domain.ErrCurrencyLocked)
	// Même monnaie : pas d'erreur.
	_, err = s.AdminSetCurrency(ctx, org, domain.CurrencyRequest{Currency: "XOF", Reason: "test"}, "e2e")
	require.NoError(t, err)
}
