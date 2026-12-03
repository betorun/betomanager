package repository_test

// Lien de paiement et choix de l'opérateur (ADR 0022, lot D) sur un vrai
// Postgres (IAM_E2E=1 ; voir phase4_e2e_test.go).

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
	"github.com/thekrauss/kubemanager/internal/modules/billing/repository"
	"github.com/thekrauss/kubemanager/internal/modules/billing/xykpay"
)

type fakeNetwork struct{ calls int }

func (f *fakeNetwork) Network(_ context.Context, currency string) (*xykpay.Network, error) {
	f.calls++
	return &xykpay.Network{Countries: []xykpay.Country{{ISO2: "CG", DialCode: "+242",
		Operators: []xykpay.Operator{{Code: "cg_mtn", Name: "MTN"}, {Code: "cg_airtel", Name: "Airtel"}}}}}, nil
}

type linkReceipts struct{ payers []string }

func (r *linkReceipts) PaymentLinkPaid(_ context.Context, _ uuid.UUID, amount int64, currency, payer string) {
	r.payers = append(r.payers, fmt.Sprintf("%d %s %s", amount, currency, payer))
}

func congoPhone() string { return fmt.Sprintf("+24206%07d", rand.IntN(10_000_000)) }

func TestE2E_PaymentLinks(t *testing.T) {
	db, org, _ := e2e(t)
	ctx := context.Background()
	now := time.Date(2032, 4, 2, 10, 0, 0, 0, time.UTC)
	pay := &fakePayments{status: "pending"}
	s := walletService(db, &now, pay)
	net, receipts := &fakeNetwork{}, &linkReceipts{}
	s.Links, s.Network, s.LinkMail, s.ConsoleURL = repository.NewPaymentLinks(db), net, receipts, "https://console.test"
	_, err := s.SetCharging(ctx, org, true, "e2e")
	require.NoError(t, err)
	// Les tests de suspension et de purge parcourent toutes les organisations.
	t.Cleanup(func() { _, _ = s.SetCharging(ctx, org, false, "e2e") })

	// Opérateurs : liste de l'agrégateur, gardée en cache.
	ops, err := s.Operators(ctx, org)
	require.NoError(t, err)
	require.Len(t, ops.Countries, 1)
	assert.Equal(t, "+242", ops.Countries[0].DialCode)
	_, err = s.Operators(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, 1, net.calls, "liste gardée 10 minutes")
	_, err = s.CreateTopup(ctx, org, domain.TopupRequest{Amount: 5000, Phone: congoPhone(), Operator: "sn_orange"}, "e2e")
	assert.ErrorIs(t, err, domain.ErrInvalidOperator, "opérateur absent de la liste")
	_, err = s.CreateTopup(ctx, org, domain.TopupRequest{Amount: 5000, Phone: "+221771234567", Operator: "cg_mtn"}, "e2e")
	assert.ErrorIs(t, err, domain.ErrPhoneCountry)

	// Création : validité et montant dans les bornes.
	_, err = s.CreatePaymentLink(ctx, org, domain.PaymentLinkRequest{ExpiresInDays: 31}, "e2e")
	assert.ErrorIs(t, err, domain.ErrPaymentLinkExpiry)
	_, err = s.CreatePaymentLink(ctx, org, domain.PaymentLinkRequest{Amount: 10}, "e2e")
	assert.ErrorIs(t, err, domain.ErrTopupAmount)
	link, err := s.CreatePaymentLink(ctx, org, domain.PaymentLinkRequest{Amount: 10000}, "e2e")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(link.URL, "https://console.test/payer/"))
	token := strings.TrimPrefix(link.URL, "https://console.test/payer/")
	assert.Equal(t, now.Add(7*24*time.Hour), link.ExpiresAt.UTC(), "7 jours par défaut")

	// Ce que voit la personne qui paie.
	_, err = s.PayerLink(ctx, "faux")
	assert.ErrorIs(t, err, domain.ErrPaymentLinkInvalid)
	v, err := s.PayerLink(ctx, token)
	require.NoError(t, err)
	assert.Equal(t, domain.LinkOpen, v.Status)
	assert.EqualValues(t, 10000, *v.Amount)
	assert.Equal(t, "e2e", v.Organization)
	require.Len(t, v.Countries, 1)

	// Paiement : une demande à la fois, numéro du payeur masqué.
	_, err = s.PayLink(ctx, domain.PayRequest{Token: token, Phone: congoPhone(), Operator: "sn_orange"})
	assert.ErrorIs(t, err, domain.ErrInvalidOperator)
	phone := congoPhone()
	v, err = s.PayLink(ctx, domain.PayRequest{Token: token, Amount: 999999, Phone: phone, Operator: "cg_mtn"})
	require.NoError(t, err, "le montant fixe du lien l'emporte")
	assert.Equal(t, domain.LinkPending, v.Status)
	require.NotNil(t, v.Payment)
	assert.EqualValues(t, 10000, v.Payment.Amount)
	assert.Equal(t, domain.MaskPhone(phone), v.Payment.Phone)
	_, err = s.PayLink(ctx, domain.PayRequest{Token: token, Phone: congoPhone(), Operator: "cg_mtn"})
	assert.ErrorIs(t, err, domain.ErrTopupPending)

	// Confirmé : crédité, lien payé, reçu ; pas de crédit d'essai.
	topups, err := s.Topups(ctx, org)
	require.NoError(t, err)
	require.Len(t, topups.Topups, 1)
	assert.True(t, topups.Topups[0].ByLink)
	pay.status = "succeeded"
	require.NoError(t, signed(t, s, "pay-"+topups.Topups[0].ID, now))
	v, err = s.PayerLink(ctx, token)
	require.NoError(t, err)
	assert.Equal(t, domain.LinkPaid, v.Status)
	assert.Empty(t, v.Countries, "plus de choix d'opérateur une fois payé")
	assert.Equal(t, []string{"10000 XAF " + domain.MaskPhone(phone)}, receipts.payers)
	w, err := s.Wallet(ctx, org)
	require.NoError(t, err)
	assert.EqualValues(t, 10000, w.Cash)
	assert.Zero(t, w.Credit, "pas de crédit d'essai pour un paiement par lien")
	_, err = s.PayLink(ctx, domain.PayRequest{Token: token, Phone: congoPhone(), Operator: "cg_mtn"})
	assert.ErrorIs(t, err, domain.ErrPaymentLinkClosed, "usage unique")
	list, err := s.PaymentLinks(ctx, org)
	require.NoError(t, err)
	require.Len(t, list.Links, 1)
	assert.Equal(t, domain.LinkPaid, list.Links[0].Status)
	assert.EqualValues(t, 10000, *list.Links[0].PaidAmount)
	assert.Equal(t, domain.MaskPhone(phone), list.Links[0].Payer)
	assert.Empty(t, list.Links[0].URL, "l'URL n'est montrée qu'à la création")
	_, err = s.RevokePaymentLink(ctx, org, uuid.MustParse(link.ID), "e2e")
	assert.ErrorIs(t, err, domain.ErrPaymentLinkClosed, "un lien payé reste payé")

	// Montant libre ; demandes refusées comptées, puis lien épuisé.
	free, err := s.CreatePaymentLink(ctx, org, domain.PaymentLinkRequest{ExpiresInDays: 2}, "e2e")
	require.NoError(t, err)
	assert.Nil(t, free.Amount)
	ftoken := strings.TrimPrefix(free.URL, "https://console.test/payer/")
	_, err = s.PayLink(ctx, domain.PayRequest{Token: ftoken, Phone: congoPhone(), Operator: "cg_mtn"})
	assert.ErrorIs(t, err, domain.ErrPaymentLinkAmount)
	pay.status = "failed"
	for i := 0; i < domain.PaymentLinkAttempts; i++ {
		now = now.Add(time.Minute)
		_, err = s.PayLink(ctx, domain.PayRequest{Token: ftoken, Amount: 5000, Phone: congoPhone(), Operator: "cg_airtel"})
		require.NoError(t, err, "tentative %d", i+1)
		v, err = s.PayerLink(ctx, ftoken) // relit la demande : refusée
		require.NoError(t, err)
		assert.Equal(t, domain.TopupFailed, v.Payment.Status)
	}
	assert.Equal(t, domain.LinkAttempts, v.Status)
	_, err = s.PayLink(ctx, domain.PayRequest{Token: ftoken, Amount: 5000, Phone: congoPhone(), Operator: "cg_airtel"})
	assert.ErrorIs(t, err, domain.ErrPaymentLinkClosed)

	// Retrait, autre organisation, expiration.
	open, err := s.CreatePaymentLink(ctx, org, domain.PaymentLinkRequest{Amount: 2000, ExpiresInDays: 1}, "e2e")
	require.NoError(t, err)
	_, err = s.RevokePaymentLink(ctx, uuid.New(), uuid.MustParse(open.ID), "e2e")
	assert.ErrorIs(t, err, domain.ErrPaymentLinkNotFound)
	exp, err := s.CreatePaymentLink(ctx, org, domain.PaymentLinkRequest{Amount: 2000, ExpiresInDays: 1}, "e2e")
	require.NoError(t, err)
	list, err = s.RevokePaymentLink(ctx, org, uuid.MustParse(open.ID), "e2e")
	require.NoError(t, err)
	_, err = s.RevokePaymentLink(ctx, org, uuid.MustParse(open.ID), "e2e")
	require.NoError(t, err, "retirer deux fois est sans effet")
	_, err = s.PayLink(ctx, domain.PayRequest{Token: strings.TrimPrefix(open.URL, "https://console.test/payer/"), Phone: congoPhone(), Operator: "cg_mtn"})
	assert.ErrorIs(t, err, domain.ErrPaymentLinkClosed)
	now = now.Add(25 * time.Hour)
	v, err = s.PayerLink(ctx, strings.TrimPrefix(exp.URL, "https://console.test/payer/"))
	require.NoError(t, err)
	assert.Equal(t, domain.LinkExpired, v.Status)
	states := map[string]string{}
	for _, l := range list.Links {
		states[l.ID] = l.Status
	}
	assert.Equal(t, domain.LinkRevoked, states[open.ID])
}

func TestE2E_PaymentLinksLimits(t *testing.T) {
	db, org, _ := e2e(t)
	ctx := context.Background()
	now := time.Date(2032, 4, 3, 10, 0, 0, 0, time.UTC)
	s := walletService(db, &now, &fakePayments{status: "pending"})
	s.Links, s.ConsoleURL = repository.NewPaymentLinks(db), "https://console.test"
	_, err := s.SetCharging(ctx, org, true, "e2e")
	require.NoError(t, err)
	// Les tests de suspension et de purge parcourent toutes les organisations.
	t.Cleanup(func() { _, _ = s.SetCharging(ctx, org, false, "e2e") })
	for i := 0; i < domain.PaymentLinksActiveMax; i++ {
		_, err = s.CreatePaymentLink(ctx, org, domain.PaymentLinkRequest{}, "e2e")
		require.NoError(t, err)
	}
	_, err = s.CreatePaymentLink(ctx, org, domain.PaymentLinkRequest{}, "e2e")
	assert.ErrorIs(t, err, domain.ErrPaymentLinksFull)
	// Sans liste d'opérateurs (agrégateur non branché) : forme seule.
	v, err := s.PaymentLinks(ctx, org)
	require.NoError(t, err)
	assert.Len(t, v.Links, domain.PaymentLinksActiveMax)
}
