package repository_test

// Codes d'invitation (ADR 0022, lot A) sur un vrai Postgres (IAM_E2E=1 ;
// voir phase4_e2e_test.go).

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
	"github.com/thekrauss/kubemanager/internal/modules/billing/repository"
)

func TestE2E_PromoCodes(t *testing.T) {
	db, org, _ := e2e(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	s := walletService(db, &now, &fakePayments{status: "succeeded"})
	s.Promos = repository.NewPromos(db)
	s.PromoKey = []byte("e2e-promo-key")
	alice, bob := "user:"+uuid.NewString(), "user:"+uuid.NewString()

	// L'équipe crée un code : montré une fois, jamais en clair en base.
	_, err := s.CreatePromo(ctx, domain.CreatePromoRequest{Label: "pilote", Currency: "XAF", Amount: 5000,
		CreditDays: 30, EndsAt: now.Add(-time.Hour), MaxUses: 2}, "e2e")
	assert.ErrorIs(t, err, domain.ErrPromoBadRequest, "fin déjà passée")
	created, err := s.CreatePromo(ctx, domain.CreatePromoRequest{Label: "pilote", Currency: "XAF", Amount: 5000,
		CreditDays: 30, EndsAt: now.Add(30 * 24 * time.Hour), MaxUses: 2}, "e2e")
	require.NoError(t, err)
	require.Regexp(t, `^BISO-[2-9A-HJKMNP-Z]{4}-[2-9A-HJKMNP-Z]{4}$`, created.Code)
	var stored int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM billing_promo_codes WHERE hint LIKE ? AND id = ?`,
		"…"+created.Code[len(created.Code)-4:], created.ID).Scan(&stored).Error)
	assert.EqualValues(t, 1, stored)

	// Facturation inactive : refusé (le crédit expirerait sans servir).
	_, err = s.RedeemPromo(ctx, org, created.Code, alice)
	assert.ErrorIs(t, err, domain.ErrPromoNotCharging)
	_, err = s.SetCharging(ctx, org, true, "e2e")
	require.NoError(t, err)

	// Une clé API ne l'utilise pas ; un mauvais code est refusé.
	_, err = s.RedeemPromo(ctx, org, created.Code, "serviceAccount:ci")
	assert.ErrorIs(t, err, domain.ErrPromoPerson)
	_, err = s.RedeemPromo(ctx, org, "BISO-2222-2222", alice)
	assert.ErrorIs(t, err, domain.ErrPromoInvalid)

	// Saisie libre : minuscules, sans tirets.
	before, err := s.Wallet(ctx, org)
	require.NoError(t, err)
	res, err := s.RedeemPromo(ctx, org, " biso"+created.Code[5:9]+created.Code[10:]+" ", alice)
	require.NoError(t, err)
	assert.EqualValues(t, 5000, res.Amount)
	assert.Equal(t, before.Credit+5000, res.Wallet.Credit)
	var promo *domain.CreditView
	for i, c := range res.Wallet.Credits {
		if c.Kind == domain.CreditKindPromo {
			promo = &res.Wallet.Credits[i]
		}
	}
	require.NotNil(t, promo, "le crédit apparaît, de nature promo")
	assert.Empty(t, promo.Reason)
	assert.WithinDuration(t, now.Add(30*24*time.Hour), promo.ExpiresAt, time.Second)

	// Une fois par organisation, une fois par personne.
	_, err = s.RedeemPromo(ctx, org, created.Code, bob)
	assert.ErrorIs(t, err, domain.ErrPromoUsed)
	org2 := uuid.New()
	require.NoError(t, db.Exec(`INSERT INTO organizations (id, display_name) VALUES (?, 'e2e-2')`, org2).Error)
	_, err = s.SetCharging(ctx, org2, true, "e2e")
	require.NoError(t, err)
	_, err = s.RedeemPromo(ctx, org2, created.Code, alice)
	assert.ErrorIs(t, err, domain.ErrPromoAlreadyOwner)
	_, err = s.RedeemPromo(ctx, org2, created.Code, bob)
	require.NoError(t, err)

	// Nombre d'utilisations atteint, puis code désactivé.
	list, err := s.ListPromos(ctx)
	require.NoError(t, err)
	var seen domain.PromoView
	for _, p := range list.Items {
		if p.ID == created.ID {
			seen = p
		}
	}
	assert.Equal(t, 2, seen.Uses)
	_, err = s.DisablePromo(ctx, created.ID, "", "e2e")
	assert.ErrorIs(t, err, domain.ErrReasonRequired)
	v, err := s.DisablePromo(ctx, created.ID, "fin du pilote", "e2e")
	require.NoError(t, err)
	assert.NotNil(t, v.DisabledAt)

	// Force brute : au-delà de 5 essais par heure, refusé même avec un bon code.
	org3 := uuid.New()
	require.NoError(t, db.Exec(`INSERT INTO organizations (id, display_name) VALUES (?, 'e2e-3')`, org3).Error)
	_, err = s.SetCharging(ctx, org3, true, "e2e")
	require.NoError(t, err)
	fresh, err := s.CreatePromo(ctx, domain.CreatePromoRequest{Label: "force brute", Currency: "XAF", Amount: 1000,
		CreditDays: 7, EndsAt: now.Add(24 * time.Hour), MaxUses: 10}, "e2e")
	require.NoError(t, err)
	carol := "user:" + uuid.NewString()
	for range domain.PromoTriesPerHour {
		_, err = s.RedeemPromo(ctx, org3, "BISO-3333-3333", carol)
		assert.ErrorIs(t, err, domain.ErrPromoInvalid)
	}
	_, err = s.RedeemPromo(ctx, org3, fresh.Code, carol)
	assert.ErrorIs(t, err, domain.ErrPromoTooMany)
}
