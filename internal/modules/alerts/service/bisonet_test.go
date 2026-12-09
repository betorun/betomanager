package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/modules/alerts/domain"
)

func newBisonetNotifier() (*Notifier, *fakeMail, *fakeStore) {
	n, m := newNotifier()
	n.MeshURL = "https://bisonet.com/"
	return n, m, n.Store.(*fakeStore)
}

func TestBisonetPendingSignedBisonet(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	org, node := uuid.New(), uuid.New()
	n.BisonetNodePending(context.Background(), org, node, "laptop-awa")
	n.BisonetNodePending(context.Background(), org, node, "laptop-awa")

	require.Len(t, m.sent, 2, "un e-mail par propriétaire ou éditeur, une fois par appareil et par jour")
	msg := m.sent[0]
	assert.Equal(t, "Bisonet", msg.FromName, "expéditeur : l'application, même adresse d'envoi")
	assert.Equal(t, "« laptop-awa » attend votre approbation", msg.Subject)
	assert.Contains(t, msg.Text, "« Bomba »")
	assert.Contains(t, msg.Text, "https://bisonet.com/app")
	assert.Contains(t, msg.Text, "— Bisonet")
	assert.Contains(t, msg.HTML, ">Bisonet</td>")
	assert.NotContains(t, msg.HTML, "#7A1F3D", "DA de Bisonet : noir et blanc, pas le bordeaux de la console")
}

func TestBisonetEnrolledNamesThePerson(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	n.BisonetNodeEnrolled(i18n.With(context.Background(), i18n.EN), uuid.New(), uuid.New(), "pc {{.Project}}", uuid.New())
	require.NotEmpty(t, m.sent)
	assert.Equal(t, `New device in your network: "pc .Project"`, m.sent[0].Subject, "nom saisi par le client : sans accolades")
	assert.Contains(t, m.sent[0].Text, "by junior@example.com")
}

func TestBisonetPolicyUpdated(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	org := uuid.New()
	n.BisonetPolicyUpdated(context.Background(), org, 7, uuid.Nil)
	n.BisonetPolicyUpdated(context.Background(), org, 8, uuid.Nil)
	require.Len(t, m.sent, 2, "enregistrements rapprochés : un seul envoi")
	assert.Equal(t, "Règles d'accès modifiées dans « Bomba »", m.sent[0].Subject)
	assert.Contains(t, m.sent[0].Text, "enregistrée par un membre de l'organisation")
	assert.Contains(t, m.sent[0].Text, "n° 7")
	assert.Contains(t, m.sent[0].Text, "https://bisonet.com/app/access")
}

func TestBisonetAlertsMutedAndWithoutMeshURL(t *testing.T) {
	n, m, store := newBisonetNotifier()
	store.owners[0].ID, store.owners[1].ID = uuid.New(), uuid.New()
	store.muted = map[string]map[uuid.UUID]bool{domain.CategoryBisonet: {store.owners[0].ID: true}}
	n.BisonetNodePending(context.Background(), uuid.New(), uuid.New(), "srv")
	require.Len(t, m.sent, 1, "catégorie coupée par la première personne")
	assert.Equal(t, "moussa@example.com", m.sent[0].To)

	n.MeshURL = ""
	n.BisonetNodePending(context.Background(), uuid.New(), uuid.New(), "srv")
	assert.Len(t, m.sent, 1, "sans console Bisonet : pas de lien, pas d'envoi")
}
