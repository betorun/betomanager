package service

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/modules/alerts/domain"
	billingDomain "github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

func TestBillingMail_MembersAndContacts(t *testing.T) {
	n, m := newNotifier()
	n.ContactKey = []byte("contact-key")
	n.APIURL = "https://api.test/kmanager/v1"
	contact := uuid.New()
	st := n.Store.(*fakeStore)
	st.contacts = []domain.Recipient{{ID: contact, Email: "compta@cabinet.sn", Locale: "en"}}

	n.BalanceAlert(context.Background(), uuid.New(), "custom", 4200, nil, "XOF")
	require.Len(t, m.sent, len(st.owners)+1, "les owners et le contact")
	last := m.sent[len(m.sent)-1]
	assert.Equal(t, "compta@cabinet.sn", last.To)
	assert.Contains(t, last.Subject, "Alert threshold reached", "langue du contact")
	assert.Contains(t, last.Text, "4\u00a0200\u00a0XOF")
	assert.Contains(t, last.Text, "Stop receiving this organization's billing emails")
	require.True(t, strings.HasPrefix(last.Unsubscribe, "https://api.test/kmanager/v1/billing/contacts/stop?token="))
	tok, err := url.QueryUnescape(strings.TrimPrefix(last.Unsubscribe, "https://api.test/kmanager/v1/billing/contacts/stop?token="))
	require.NoError(t, err)
	id, err := billingDomain.ParseContactStopToken(n.ContactKey, tok)
	require.NoError(t, err)
	assert.Equal(t, contact, id)
	for _, msg := range m.sent[:len(m.sent)-1] {
		assert.Empty(t, msg.Unsubscribe, "un membre ne coupe pas les e-mails de facturation")
	}
}

func TestContactInvite(t *testing.T) {
	n, m := newNotifier()
	require.NoError(t, n.ContactInvite(context.Background(), uuid.New(), "compta@cabinet.sn", "fr", "https://console.test/billing-contact?action=confirm&token=abc"))
	require.Len(t, m.sent, 1)
	assert.Equal(t, "compta@cabinet.sn", m.sent[0].To)
	assert.Contains(t, m.sent[0].Subject, "Bomba")
	assert.Contains(t, m.sent[0].HTML, "https://console.test/billing-contact?action=confirm&amp;token=abc")
}

func TestPaymentLinkReceipt(t *testing.T) {
	n, m := newNotifier()
	n.ContactKey = []byte("contact-key")
	n.APIURL = "https://api.test/kmanager/v1"
	st := n.Store.(*fakeStore)
	st.contacts = []domain.Recipient{{ID: uuid.New(), Email: "compta@cabinet.sn", Locale: "fr"}}

	n.PaymentLinkPaid(context.Background(), uuid.New(), 10000, "XAF", "+242 •••• 4567")
	require.Len(t, m.sent, len(st.owners)+1, "les destinataires de facturation, contacts compris")
	last := m.sent[len(m.sent)-1]
	assert.Contains(t, last.Subject, "Paiement reçu")
	assert.Contains(t, last.Text, "10 000 XAF (+242 •••• 4567)")
	assert.NotEmpty(t, last.Unsubscribe, "lien d'arrêt pour un contact externe")
}
