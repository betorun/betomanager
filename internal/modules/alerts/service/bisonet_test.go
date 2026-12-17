package service

import (
	"context"
	"strings"
	"testing"
	"time"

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

func TestBisonetRoutesPending(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	org, node := uuid.New(), uuid.New()
	n.BisonetRoutesPending(context.Background(), org, node, "routeur", []string{"10.99.0.0/24", "192.168.1.7/24", "n'importe quoi"}, true)
	n.BisonetRoutesPending(context.Background(), org, node, "routeur", []string{"10.99.0.0/24"}, false)
	require.Len(t, m.sent, 2, "un e-mail par personne, une fois par heure et par appareil")
	assert.Equal(t, "« routeur » propose des routes à approuver", m.sent[0].Subject)
	assert.Contains(t, m.sent[0].Text, "de rendre joignables les réseaux 10.99.0.0/24, 192.168.1.0/24, et de servir de nœud de sortie")
	assert.NotContains(t, m.sent[0].Text, "n'importe quoi", "seulement des préfixes IP lisibles")
	assert.Contains(t, m.sent[0].Text, "https://bisonet.com/app")
	assert.Equal(t, "Bisonet", m.sent[0].FromName)

	n.BisonetRoutesPending(context.Background(), org, uuid.New(), "rien", []string{"pas une route"}, false)
	assert.Len(t, m.sent, 2, "rien d'approuvable : pas d'e-mail")
}

func TestBisonetRoutesTextEnglishAndLong(t *testing.T) {
	many := []string{"10.0.1.0/24", "10.0.2.0/24", "10.0.3.0/24", "10.0.4.0/24", "10.0.5.0/24", "10.0.6.0/24", "10.0.7.0/24"}
	assert.Equal(t, "to make the networks 10.0.1.0/24, 10.0.2.0/24, 10.0.3.0/24, 10.0.4.0/24, 10.0.5.0/24 and 2 more reachable",
		routesText(i18n.EN, many, false))
	assert.Equal(t, "de rendre joignables le réseau 10.0.1.0/24", routesText(i18n.FR, many[:1], false))
	assert.Equal(t, "de servir de nœud de sortie (le trafic Internet des autres appareils pourrait passer par lui)", routesText(i18n.FR, nil, true))
}

func TestBisonetKeyExpiry(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	org, node := uuid.New(), uuid.New()
	at := time.Date(2026, 12, 19, 13, 45, 0, 0, time.UTC)
	n.BisonetKeyExpiring(context.Background(), org, node, "vps-6e953931", at)
	n.BisonetKeyExpiring(context.Background(), org, node, "vps-6e953931", at)
	n.BisonetKeyExpired(context.Background(), org, node, "vps-6e953931", at)
	require.Len(t, m.sent, 4, "un avis « expire » et un « a expiré » par personne ; le doublon est écarté")
	assert.Equal(t, "La clé de « vps-6e953931 » expire le 19/12/2026 à 13:45 UTC", m.sent[0].Subject)
	assert.Contains(t, m.sent[0].Text, "lever l'échéance")
	assert.NotContains(t, m.sent[0].Text, "sudo bisonet up", "bisonet up seul ne renouvelle pas la clé")
	assert.Equal(t, "La clé de « vps-6e953931 » a expiré", m.sent[2].Subject)
	assert.Contains(t, m.sent[2].Text, "a expiré le 19/12/2026 à 13:45 UTC")
	assert.Contains(t, m.sent[2].Text, "sudo bisonet up --force-reauth --auth-key-file", "reconnexion : le geste côté machine")
	assert.Contains(t, m.sent[2].Text, "reste le même appareil")
	assert.NotContains(t, m.sent[2].Text, "nouvel appareil", "ADR 0012 de Bisonet : l'appareil est repris, pas recréé")
	assert.Contains(t, m.sent[2].Text, "https://bisonet.com/app")

	n.BisonetKeyExpired(i18n.With(context.Background(), i18n.EN), uuid.New(), uuid.New(), "srv", at)
	assert.Equal(t, `The key of "srv" expired`, m.sent[4].Subject)
	assert.Contains(t, m.sent[4].Text, "expired on Dec 19, 2026 at 13:45 UTC")
}

func TestBisonetPresence(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	org, node := uuid.New(), uuid.New()
	since := time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)
	n.BisonetNodeOffline(context.Background(), org, node, "vps-6e953931", since)
	n.BisonetNodeOffline(context.Background(), org, node, "vps-6e953931", since)
	n.BisonetNodeOnline(context.Background(), org, node, "vps-6e953931", 11*time.Minute)
	require.Len(t, m.sent, 4, "un avis « hors ligne » et un « revenu » par personne ; le doublon rapproché est écarté")
	assert.Equal(t, "« vps-6e953931 » est hors ligne", m.sent[0].Subject)
	assert.Contains(t, m.sent[0].Text, "depuis le 15/12/2026 à 09:30 UTC")
	assert.Contains(t, m.sent[0].Text, "https://bisonet.com/app")
	assert.Equal(t, "Bisonet", m.sent[0].FromName)
	assert.Equal(t, "« vps-6e953931 » est de nouveau en ligne", m.sent[2].Subject)
	assert.Contains(t, m.sent[2].Text, "après 11 minutes sans nouvelles")

	n.BisonetNodeOnline(i18n.With(context.Background(), i18n.EN), uuid.New(), uuid.New(), "srv", 125*time.Minute)
	assert.Equal(t, `"srv" is back online`, m.sent[4].Subject)
	assert.Contains(t, m.sent[4].Text, "after 2 h 05 min without news")
}

func TestDurationText(t *testing.T) {
	assert.Equal(t, "1 minute", durationText(i18n.FR, 10*time.Second))
	assert.Equal(t, "5 minutes", durationText(i18n.EN, 5*time.Minute))
	assert.Equal(t, "1 h 00", durationText(i18n.FR, time.Hour))
	assert.Equal(t, "3 jours", durationText(i18n.FR, 75*time.Hour))
	assert.Equal(t, "2 days", durationText(i18n.EN, 50*time.Hour))
}

func TestBisonetRelayCheck(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	org, node := uuid.New(), uuid.New()
	n.BisonetRelayUnreachable(context.Background(), org, node, "bisonet-b", "203.0.113.7:8444", "TCP port 8444 not reachable", "port TCP 8444 injoignable")
	n.BisonetRelayUnreachable(context.Background(), org, node, "bisonet-b", "203.0.113.7:8444", "TCP port 8444 not reachable", "port TCP 8444 injoignable")
	n.BisonetRelayReachable(context.Background(), org, node, "bisonet-b", "203.0.113.7:8444")
	require.Len(t, m.sent, 4, "un avis « injoignable » et un « de nouveau joignable » par personne ; le doublon est écarté")
	assert.Equal(t, "Le relais de « bisonet-b » n'est plus joignable", m.sent[0].Subject)
	assert.Contains(t, m.sent[0].Text, "(203.0.113.7:8444)")
	assert.Contains(t, m.sent[0].Text, "Raison donnée : port TCP 8444 injoignable.", "raison en français (error_fr)")
	assert.Contains(t, m.sent[0].Text, "https://bisonet.com/app")
	assert.Equal(t, "Le relais de « bisonet-b » est de nouveau joignable", m.sent[2].Subject)

	n.BisonetRelayUnreachable(i18n.With(context.Background(), i18n.EN), uuid.New(), uuid.New(), "srv", "198.51.100.2:443", "", "")
	assert.Equal(t, `The relay of "srv" is no longer reachable`, m.sent[4].Subject)
	assert.NotContains(t, m.sent[4].Text, "Reason given", "sans raison : pas de phrase vide")
}

func TestBisonetPublicCertExpiring(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	org, node := uuid.New(), uuid.New()
	at := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	n.BisonetPublicCertExpiring(context.Background(), org, node, "srv-1", "blog-abc.bisorun.test", at, 13, "acme: rate limited")
	n.BisonetPublicCertExpiring(context.Background(), org, node, "srv-1", "blog-abc.bisorun.test", at, 13, "acme: rate limited")
	n.BisonetPublicCertExpiring(context.Background(), org, uuid.New(), "srv-2", "", at, 13, "")
	require.Len(t, m.sent, 2, "un e-mail par personne ; doublon et adresse sans nom écartés")
	assert.Equal(t, "Le certificat de https://blog-abc.bisorun.test expire dans 13 jours", m.sent[0].Subject)
	assert.Contains(t, m.sent[0].Text, "servie par l'appareil « srv-1 »")
	assert.Contains(t, m.sent[0].Text, "expire le 1 janvier 2027")
	assert.Contains(t, m.sent[0].Text, "Dernière erreur : acme: rate limited.")
	assert.Contains(t, m.sent[0].Text, "https://bisonet.com/app/public")

	n.BisonetPublicCertExpiring(i18n.With(context.Background(), i18n.EN), uuid.New(), uuid.New(), "srv", "x.bisorun.test", at, 1, "")
	assert.Equal(t, "The certificate of https://x.bisorun.test expires in 1 day", m.sent[2].Subject)
	assert.NotContains(t, m.sent[2].Text, "Last error", "sans erreur : pas de phrase vide")
	assert.Equal(t, "moins d'un jour", daysText(i18n.FR, 0))
	long := certReason(i18n.FR, strings.Repeat("x", 250))
	assert.True(t, strings.HasSuffix(long, "…") && !strings.HasSuffix(long, "…."), "coupée : pas de point après « … » (%q)", long)
}

func TestBisonetRouteFailover(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	org, node := uuid.New(), uuid.New()
	n.BisonetRouteFailover(context.Background(), org, node, "192.168.1.0/24", "routeur-a", "routeur-b", false)
	n.BisonetRouteFailover(context.Background(), org, node, "192.168.1.0/24", "routeur-a", "routeur-b", false)
	n.BisonetRouteFailover(context.Background(), org, node, "10.0.0.0/8", "routeur-a", "routeur-b", true)
	n.BisonetRouteFailover(context.Background(), org, node, "pas un préfixe", "a", "b", false)
	require.Len(t, m.sent, 4, "un e-mail par route et par personne ; doublon rapproché et préfixe illisible écartés")
	assert.Equal(t, "La route 192.168.1.0/24 passe maintenant par « routeur-b »", m.sent[0].Subject)
	assert.Contains(t, m.sent[0].Text, "à la place de « routeur-a », qui ne répondait plus")
	assert.Contains(t, m.sent[2].Text, "(qui répondait encore)")

	n.BisonetRouteFailover(i18n.With(context.Background(), i18n.EN), uuid.New(), uuid.New(), "10.1.0.0/16", "", "gw", false)
	assert.Equal(t, `Route 10.1.0.0/16 now goes through "gw"`, m.sent[4].Subject)
	assert.NotContains(t, m.sent[4].Text, "instead of", "sans ancien routeur nommé : rien")
}

func TestBisonetRelayPending(t *testing.T) {
	n, m, _ := newBisonetNotifier()
	org, node := uuid.New(), uuid.New()
	n.BisonetRelayPending(context.Background(), org, node, "box", "203.0.113.7:8443")
	n.BisonetRelayPending(context.Background(), org, node, "box", "203.0.113.7:8443")
	require.Len(t, m.sent, 2, "une fois par heure au plus pour un appareil")
	assert.Equal(t, "« box » propose de servir de relais", m.sent[0].Subject)
	assert.Contains(t, m.sent[0].Text, "à l'adresse 203.0.113.7:8443")
}
