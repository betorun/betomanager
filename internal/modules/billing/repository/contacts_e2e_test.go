package repository_test

// Seuil d'alerte réglable et contacts de facturation (ADR 0022, lot C) sur
// un vrai Postgres (IAM_E2E=1 ; voir phase4_e2e_test.go).

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
	"github.com/thekrauss/kubemanager/internal/modules/billing/repository"
	"github.com/thekrauss/kubemanager/internal/modules/billing/service"
)

type balanceAlerts struct{ statuses []string }

func (b *balanceAlerts) BalanceAlert(_ context.Context, _ uuid.UUID, status string, _ int64, _ *int64, _ string) {
	b.statuses = append(b.statuses, status)
}

type inviteMail struct{ links map[string]string }

func (m *inviteMail) ContactInvite(_ context.Context, _ uuid.UUID, email, _, link string) error {
	m.links[email] = link
	return nil
}

func tokenOf(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	require.NoError(t, err)
	return u.Query().Get("token")
}

func TestE2E_AlertThresholdAndContacts(t *testing.T) {
	db, org, project := e2e(t)
	ctx := context.Background()
	now := time.Date(2032, 3, 10, 9, 10, 0, 0, time.UTC)
	s := walletService(db, &now, &fakePayments{status: "succeeded"})
	alerts, mails := &balanceAlerts{}, &inviteMail{links: map[string]string{}}
	s.Alerts, s.Contacts, s.ContactMail = alerts, repository.NewContacts(db), mails
	s.ContactKey, s.ConsoleURL = []byte("e2e-contact-key"), "https://console.test"

	// Seuil : jours ou montant, dans les bornes.
	_, err := s.SetAlerts(ctx, org, domain.AlertsRequest{Kind: "days", Value: 61}, "e2e")
	assert.ErrorIs(t, err, domain.ErrAlertSettings)
	_, err = s.SetAlerts(ctx, org, domain.AlertsRequest{Kind: "weeks", Value: 2}, "e2e")
	assert.ErrorIs(t, err, domain.ErrAlertSettings)
	v, err := s.SetAlerts(ctx, org, domain.AlertsRequest{Kind: "amount", Value: 60000}, "e2e")
	require.NoError(t, err)
	assert.Equal(t, "amount", v.Kind)
	assert.EqualValues(t, 60000, v.Value)

	// Recharge de 50 000 (+ 5 000 d'essai) : sous le seuil de 60 000, sans
	// alerte fixe (pas de consommation) : une alerte « custom », une seule.
	_, err = s.SetCharging(ctx, org, true, "e2e")
	require.NoError(t, err)
	top, err := s.CreateTopup(ctx, org, domain.TopupRequest{Amount: 50000, Phone: fmt.Sprintf("+24206%07d", rand.IntN(10_000_000)),
		Operator: "cg_mtn"}, "e2e")
	require.NoError(t, err)
	require.NoError(t, signed(t, s, "pay-"+top.ID, now))
	count := func() int {
		n := 0
		for _, st := range alerts.statuses {
			if st == service.StatusCustom {
				n++
			}
		}
		return n
	}
	assert.Equal(t, 1, count(), "une alerte au franchissement : %v", alerts.statuses)
	_, err = s.Charge(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count(), "pas de seconde alerte tant que le solde reste dessous")

	// Le solde remonte au-dessus : réarmé ; puis une consommation forte fait
	// partir une alerte fixe, et l'alerte réglée ne fait pas doublon.
	top, err = s.CreateTopup(ctx, org, domain.TopupRequest{Amount: 20000, Phone: fmt.Sprintf("+24206%07d", rand.IntN(10_000_000)),
		Operator: "cg_mtn"}, "e2e")
	require.NoError(t, err)
	require.NoError(t, signed(t, s, "pay-"+top.ID, now))
	set, err := s.Contacts.AlertSettings(ctx, org)
	require.NoError(t, err)
	assert.False(t, set.Alerted, "réarmé au-dessus du seuil")
	now = now.Add(2 * time.Hour)
	usageAt(t, db, org, project, now.Truncate(time.Hour).Add(-time.Hour), 20000)
	_, err = s.Charge(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count(), "alerte fixe partie au même moment : %v", alerts.statuses)
	set, err = s.Contacts.AlertSettings(ctx, org)
	require.NoError(t, err)
	assert.True(t, set.Alerted)

	// Retirer le seuil.
	v, err = s.SetAlerts(ctx, org, domain.AlertsRequest{Kind: ""}, "e2e")
	require.NoError(t, err)
	assert.Empty(t, v.Kind)

	// Contacts : adresse valide, lien envoyé, rien avant confirmation.
	_, err = s.AddContact(ctx, org, domain.ContactRequest{Email: "Comptable <compta@cabinet.sn>"}, "e2e")
	assert.ErrorIs(t, err, domain.ErrContactEmail)
	v, err = s.AddContact(ctx, org, domain.ContactRequest{Email: "Compta@Cabinet.sn"}, "e2e")
	require.NoError(t, err)
	require.Len(t, v.Contacts, 1)
	assert.Equal(t, "compta@cabinet.sn", v.Contacts[0].Email)
	assert.Equal(t, "pending", v.Contacts[0].Status)
	link := mails.links["compta@cabinet.sn"]
	require.True(t, strings.HasPrefix(link, "https://console.test/billing-contact?action=confirm&token="))
	_, err = s.AddContact(ctx, org, domain.ContactRequest{Email: "compta@cabinet.sn"}, "e2e")
	assert.ErrorIs(t, err, domain.ErrContactExists)
	var confirmed int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM billing_contacts WHERE organization_id = ? AND confirmed_at IS NOT NULL`, org).
		Scan(&confirmed).Error)
	assert.Zero(t, confirmed)

	// Confirmation : jeton faux refusé, bon jeton une fois.
	_, err = s.ConfirmContact(ctx, "faux")
	assert.ErrorIs(t, err, domain.ErrContactToken)
	c, err := s.ConfirmContact(ctx, tokenOf(t, link))
	require.NoError(t, err)
	assert.Equal(t, "compta@cabinet.sn", c.Email)
	_, err = s.ConfirmContact(ctx, tokenOf(t, link))
	assert.ErrorIs(t, err, domain.ErrContactToken, "lien à usage unique")
	v, err = s.BillingAlerts(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, "confirmed", v.Contacts[0].Status)

	// Lien expiré après 7 jours.
	_, err = s.AddContact(ctx, org, domain.ContactRequest{Email: "dg@cabinet.sn", Locale: "en"}, "e2e")
	require.NoError(t, err)
	late := mails.links["dg@cabinet.sn"]
	now = now.Add(domain.ContactConfirmTTL + time.Minute)
	_, err = s.ConfirmContact(ctx, tokenOf(t, late))
	assert.ErrorIs(t, err, domain.ErrContactToken)
	v, err = s.BillingAlerts(ctx, org)
	require.NoError(t, err)
	statuses := map[string]string{}
	for _, x := range v.Contacts {
		statuses[x.Email] = x.Status
	}
	assert.Equal(t, "expired", statuses["dg@cabinet.sn"])

	// Trois au plus.
	_, err = s.AddContact(ctx, org, domain.ContactRequest{Email: "rh@cabinet.sn"}, "e2e")
	require.NoError(t, err)
	_, err = s.AddContact(ctx, org, domain.ContactRequest{Email: "plus@cabinet.sn"}, "e2e")
	assert.ErrorIs(t, err, domain.ErrContactsFull)

	// Arrêt par le lien signé (rejouable), retrait par l'organisation.
	id := uuid.MustParse(v.Contacts[len(v.Contacts)-1].ID)
	for _, x := range v.Contacts {
		if x.Email == "compta@cabinet.sn" {
			id = uuid.MustParse(x.ID)
		}
	}
	_, err = s.StopContact(ctx, domain.ContactStopToken([]byte("autre-cle"), id))
	assert.ErrorIs(t, err, domain.ErrContactToken)
	stop := domain.ContactStopToken(s.ContactKey, id)
	_, err = s.StopContact(ctx, stop)
	require.NoError(t, err)
	_, err = s.StopContact(ctx, stop)
	require.NoError(t, err, "rejouable")
	v, err = s.BillingAlerts(ctx, org)
	require.NoError(t, err)
	assert.Len(t, v.Contacts, 2)
	_, err = s.RemoveContact(ctx, org, uuid.MustParse(v.Contacts[0].ID), "e2e")
	require.NoError(t, err)
	_, err = s.RemoveContact(ctx, org, uuid.MustParse(v.Contacts[0].ID), "e2e")
	assert.ErrorIs(t, err, domain.ErrContactNotFound)
	_, err = s.RemoveContact(ctx, uuid.New(), uuid.MustParse(v.Contacts[1].ID), "e2e")
	assert.ErrorIs(t, err, domain.ErrContactNotFound, "le contact d'une autre organisation")
}
