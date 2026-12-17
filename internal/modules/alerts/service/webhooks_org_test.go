package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
)

func TestNormalizeEvents(t *testing.T) {
	got, err := normalizeEvents(nil)
	require.NoError(t, err)
	assert.Equal(t, DefaultOrgEvents, got, "sans choix : toutes sauf appareil inscrit")
	assert.NotContains(t, got, EventNodeEnrolled)

	got, err = normalizeEvents([]string{EventACLUpdated, EventNodePending, EventACLUpdated})
	require.NoError(t, err)
	assert.Equal(t, []string{EventNodePending, EventACLUpdated}, got, "ordre de la console, sans doublon")

	got, err = normalizeEvents([]string{})
	require.NoError(t, err)
	assert.Empty(t, got, "liste vide : webhook en pause")

	_, err = normalizeEvents([]string{"disk.100"})
	assert.ErrorIs(t, err, ErrWebhookEvents)
}

func TestEventOfCoversEveryBisonetKind(t *testing.T) {
	for _, k := range []string{KindBisonetPending, KindBisonetEnrolled, KindBisonetOffline, KindBisonetOnline, KindBisonetRoutes,
		KindBisonetKeyExpiring, KindBisonetKeyExpired, KindBisonetPolicy, KindBisonetRelayDown, KindBisonetRelayUp, KindBisonetFailover,
		KindBisonetRelayPending, KindBisonetCertExpiring} {
		assert.NotEmpty(t, eventOf(k), k)
	}
	assert.Equal(t, EventNodeOffline, eventOf(KindBisonetOnline), "le retour suit le choix « hors ligne »")
	assert.Empty(t, eventOf(KindBuildFailed))
}

func TestCheckKindURL(t *testing.T) {
	ok := map[string]string{
		WebhookDiscord:    "https://discord.com/api/webhooks/123/abc",
		WebhookMattermost: "https://chat.example.org/hooks/xyz",
		WebhookSlack:      "https://hooks.slack.com/services/T0/B0/x",
	}
	for kind, raw := range ok {
		u, err := validateWebhookURL(raw)
		require.NoError(t, err)
		assert.NoError(t, checkKindURL(kind, u), kind)
	}
	u, _ := validateWebhookURL("https://example.com/api/webhooks/1/x")
	assert.ErrorIs(t, checkKindURL(WebhookDiscord, u), ErrWebhookDiscord, "autre hôte que Discord")
	u, _ = validateWebhookURL("https://chat.example.org/api/v4/posts")
	assert.ErrorIs(t, checkKindURL(WebhookMattermost, u), ErrWebhookMatter)
}

func TestCreateOrgRefusesEmail(t *testing.T) {
	s := &WebhookService{Sealer: plainSealer{}}
	_, err := s.CreateOrg(context.Background(), uuid.New(), "user:x", CreateOrgWebhookRequest{
		CreateWebhookRequest: CreateWebhookRequest{Name: "copie", Kind: WebhookEmail, Email: "a@example.com"}})
	assert.ErrorIs(t, err, ErrWebhookKind, "une organisation a déjà ses e-mails aux propriétaires et éditeurs")
	_, err = s.CreateOrg(context.Background(), uuid.New(), "user:x", CreateOrgWebhookRequest{
		CreateWebhookRequest: CreateWebhookRequest{Name: "d", Kind: WebhookDiscord, URL: "https://discord.com/api/webhooks/1/x"},
		Events:               []string{"inconnu"}})
	assert.ErrorIs(t, err, ErrWebhookEvents)
}

func TestPost_DiscordMattermostAndOrgJSON(t *testing.T) {
	var body []byte
	var sig, ts string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		sig, ts = r.Header.Get("X-Betorun-Signature"), r.Header.Get("X-Betorun-Timestamp")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	s := &WebhookService{Sealer: plainSealer{}, Client: srv.Client()}
	org, node := uuid.New(), uuid.New()
	ev := WebhookEvent{Type: KindBisonetOffline, Project: "Bomba", SubjectID: node, Title: "« srv » est hors ligne",
		Text: "@everyone [clic](https://x) *gras*", Link: "https://mesh/app", SentAt: time.Unix(1_800_000_000, 0),
		org: &orgEvent{ID: "e1", OrganizationID: org.String(), Organization: "Bomba", DeviceID: node.String(), Device: "srv"}}

	row := webhookRow{Webhook: Webhook{ID: uuid.New(), Kind: WebhookDiscord}, URLSealed: []byte(srv.URL)}
	require.Equal(t, "ok", s.post(context.Background(), row, ev))
	var d struct {
		Embeds []struct {
			Title, Description, URL string
		}
		AllowedMentions struct {
			Parse []string `json:"parse"`
		} `json:"allowed_mentions"`
	}
	require.NoError(t, json.Unmarshal(body, &d))
	require.Len(t, d.Embeds, 1)
	assert.Equal(t, "« srv » est hors ligne", d.Embeds[0].Title)
	assert.Equal(t, "https://mesh/app", d.Embeds[0].URL)
	assert.NotNil(t, d.AllowedMentions.Parse, "aucune mention permise")
	assert.Empty(t, d.AllowedMentions.Parse)

	row.Kind = WebhookMattermost
	require.Equal(t, "ok", s.post(context.Background(), row, ev))
	var mm map[string]string
	require.NoError(t, json.Unmarshal(body, &mm))
	assert.Equal(t, "#### « srv » est hors ligne\n@\u200beveryone \\[clic\\](https://x) \\*gras\\*\n[Bomba](https://mesh/app)", mm["text"],
		"texte du client affiché tel quel : ni mention, ni lien, ni mise en forme")

	row.Kind, row.SecretSealed = WebhookJSON, []byte("whsec_org")
	require.Equal(t, "ok", s.post(context.Background(), row, ev))
	m := hmac.New(sha256.New, []byte("whsec_org"))
	m.Write([]byte(ts + "." + string(body)))
	assert.Equal(t, "sha256="+hex.EncodeToString(m.Sum(nil)), sig)
	var j map[string]any
	require.NoError(t, json.Unmarshal(body, &j))
	assert.Equal(t, "bisonet.node_offline", j["type"])
	assert.Equal(t, "e1", j["id"])
	assert.Equal(t, org.String(), j["organization_id"])
	assert.Equal(t, "Bomba", j["organization"])
	assert.Equal(t, node.String(), j["device_id"])
	assert.Equal(t, "srv", j["device"])
	assert.Equal(t, "https://mesh/app", j["link"])
	assert.NotContains(t, j, "project_id", "forme d'organisation, sans projet")
	assert.Equal(t, "par awa@betorun.test, @\u200bici (@\u200bhere)", markdownEscape("par awa@betorun.test, @ici (@here)"), "adresse e-mail intacte")
}

// Une alerte Bisonet part aussi vers les webhooks de l'organisation, une
// fois, avec les mêmes limites d'envoi, même si chacun a coupé ses e-mails.
func TestBisonetAlertGoesToOrgWebhooks(t *testing.T) {
	n, m, store := newBisonetNotifier()
	rec := &recordingHooks{}
	n.Webhooks = rec
	org, node := uuid.New(), uuid.New()
	store.owners[0].ID, store.owners[1].ID = uuid.New(), uuid.New()
	n.BisonetNodeOffline(context.Background(), org, node, "vps-6e953931", time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC))
	n.BisonetNodeOffline(context.Background(), org, node, "vps-6e953931", time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC))
	require.Equal(t, []string{KindBisonetOffline}, rec.orgKinds, "doublon rapproché écarté, comme l'e-mail")
	assert.Equal(t, []string{"vps-6e953931"}, rec.devices)
	assert.Equal(t, "« vps-6e953931 » est hors ligne", rec.texts[0][i18n.FR][0])
	assert.Contains(t, rec.texts[0][i18n.FR][1], "depuis le 15/12/2026 à 09:30 UTC", "variables posées")
	assert.NotContains(t, rec.texts[0][i18n.EN][1], "{{")
	assert.Empty(t, rec.kinds, "pas de webhook de projet")
	assert.Len(t, m.sent, 2)

	store.muted = map[string]map[uuid.UUID]bool{"bisonet": {store.owners[0].ID: true, store.owners[1].ID: true}}
	n.BisonetPolicyUpdated(context.Background(), uuid.New(), 3, uuid.Nil)
	assert.Equal(t, []string{KindBisonetOffline, KindBisonetPolicy}, rec.orgKinds, "e-mails coupés : le webhook reçoit quand même")
	assert.Len(t, m.sent, 2)
}
