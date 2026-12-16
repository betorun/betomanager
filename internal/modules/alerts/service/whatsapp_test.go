package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const waToken = "EAAGtestTOKEN_0123456789abcdefABCDEF"

type waCall struct {
	method, path, query, auth string
	body                      map[string]any
}

// fakeWhatsApp : API Graph en mémoire ; garde les appels.
func fakeWhatsApp(t *testing.T, handle func(c waCall) (int, string)) (*WebhookService, *[]waCall) {
	t.Helper()
	calls := &[]waCall{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		c := waCall{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, auth: r.Header.Get("Authorization"), body: map[string]any{}}
		_ = json.Unmarshal(raw, &c.body)
		*calls = append(*calls, c)
		if c.auth != "Bearer "+waToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid OAuth access token.","type":"OAuthException","code":190}}`))
			return
		}
		code, out := handle(c)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(out))
	}))
	t.Cleanup(srv.Close)
	old := WhatsAppAPI
	WhatsAppAPI = srv.URL + "/v25.0"
	t.Cleanup(func() { WhatsAppAPI = old })
	return &WebhookService{Sealer: plainSealer{}, Client: srv.Client()}, calls
}

func TestWhatsAppTo(t *testing.T) {
	for in, want := range map[string]string{"+237 6 12 34 56 78": "+237612345678", "00221-77-123-45-67": "+221771234567", "+1 (631) 555-1234": "+16315551234"} {
		got, err := whatsAppTo(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	for _, in := range []string{"612345678", "+0612345678", "+12", "+2376123456789012345", "+237abc45678", ""} {
		_, err := whatsAppTo(in)
		assert.ErrorIs(t, err, ErrWhatsAppTo, in)
	}
}

func TestWhatsAppTarget_VerifiesNumber(t *testing.T) {
	s, calls := fakeWhatsApp(t, func(c waCall) (int, string) {
		if c.path == "/v25.0/1055551234" {
			return 200, `{"display_phone_number":"+1 555-0100","verified_name":"Acme Ops","id":"1055551234"}`
		}
		return 400, `{"error":{"message":"Unsupported get request.","code":100}}`
	})
	in := CreateWebhookRequest{PhoneNumberID: "1055551234", AccessToken: waToken, To: "+237 612 34 56 78", Template: "bisorun_alerte", Variables: 2}
	u, label, tok, err := s.whatsAppTarget(context.Background(), in, "fr")
	require.NoError(t, err)
	require.Len(t, *calls, 1)
	assert.Equal(t, http.MethodGet, (*calls)[0].method)
	assert.Equal(t, "fields=display_phone_number,verified_name", (*calls)[0].query)
	assert.Equal(t, "WhatsApp · Acme Ops → …5678", label, "jamais le jeton dans le libellé")
	assert.Equal(t, waToken, tok)
	assert.NotContains(t, u, waToken, "le jeton est chiffré à part")
	assert.Contains(t, u, "/v25.0/1055551234/messages?")
	assert.Contains(t, u, "lang=fr", "langue de la console par défaut")

	bad := in
	bad.PhoneNumberID = "999999"
	_, _, _, err = s.whatsAppTarget(context.Background(), bad, "fr")
	assert.ErrorIs(t, err, ErrWhatsAppPhone)
	bad = in
	bad.AccessToken = "EAAGwrongTOKEN_0123456789abcdef"
	_, _, _, err = s.whatsAppTarget(context.Background(), bad, "fr")
	assert.ErrorIs(t, err, ErrWhatsAppToken)

	n := len(*calls)
	for name, c := range map[string]struct {
		in   CreateWebhookRequest
		want error
	}{
		"identifiant": {CreateWebhookRequest{PhoneNumberID: "12ab", AccessToken: waToken, To: "+237612345678", Template: "t"}, ErrWhatsAppPhone},
		"jeton":       {CreateWebhookRequest{PhoneNumberID: "1055551234", AccessToken: "court", To: "+237612345678", Template: "t"}, ErrWhatsAppToken},
		"numéro":      {CreateWebhookRequest{PhoneNumberID: "1055551234", AccessToken: waToken, To: "612345678", Template: "t"}, ErrWhatsAppTo},
		"modèle":      {CreateWebhookRequest{PhoneNumberID: "1055551234", AccessToken: waToken, To: "+237612345678", Template: "Mon Modèle"}, ErrWhatsAppTemplate},
		"langue":      {CreateWebhookRequest{PhoneNumberID: "1055551234", AccessToken: waToken, To: "+237612345678", Template: "t", Language: "français"}, ErrWhatsAppTemplate},
		"variables":   {CreateWebhookRequest{PhoneNumberID: "1055551234", AccessToken: waToken, To: "+237612345678", Template: "t", Variables: 4}, ErrWhatsAppVars},
	} {
		_, _, _, err := s.whatsAppTarget(context.Background(), c.in, "fr")
		assert.ErrorIs(t, err, c.want, name)
	}
	assert.Len(t, *calls, n, "réglages invalides : Meta n'est pas appelé")
}

func TestPost_WhatsApp(t *testing.T) {
	status := 200
	s, calls := fakeWhatsApp(t, func(waCall) (int, string) {
		if status != 200 {
			return status, `{"error":{"message":"(#132001) Template name does not exist in the translation","code":132001}}`
		}
		return 200, `{"messaging_product":"whatsapp","messages":[{"id":"wamid.x"}]}`
	})
	row := webhookRow{Webhook: Webhook{ID: uuid.New(), Kind: WebhookWhatsApp},
		URLSealed:    []byte(WhatsAppAPI + "/1055551234/messages?lang=fr&template=bisorun_alerte&to=%2B237612345678&vars=3"),
		SecretSealed: []byte(waToken)}
	ev := WebhookEvent{Type: "disk.100", Project: "boutique", Title: "Disque plein", Text: "Le disque\n\tde « db »    est plein.",
		Link: "https://console/x?a=1&b=2", SentAt: time.Unix(1_800_000_000, 0)}
	require.Equal(t, "ok", s.post(context.Background(), row, ev))
	c := (*calls)[0]
	assert.Equal(t, "/v25.0/1055551234/messages", c.path)
	assert.Empty(t, c.query, "destinataire et modèle dans le corps, pas dans l'adresse")
	assert.Equal(t, "Bearer "+waToken, c.auth)
	assert.Equal(t, "whatsapp", c.body["messaging_product"])
	assert.Equal(t, "+237612345678", c.body["to"])
	assert.Equal(t, "template", c.body["type"])
	b, _ := json.Marshal(c.body["template"])
	assert.JSONEq(t, `{"name":"bisorun_alerte","language":{"code":"fr"},"components":[{"type":"body","parameters":[
		{"type":"text","text":"Disque plein"},
		{"type":"text","text":"Le disque de « db » est plein."},
		{"type":"text","text":"https://console/x?a=1&b=2"}]}]}`, string(b), "sans retour à la ligne ni suite d'espaces")

	// Sans variable (modèle hello_world) : pas de composant.
	row.URLSealed = []byte(WhatsAppAPI + "/1055551234/messages?lang=en_US&template=hello_world&to=%2B237612345678&vars=0")
	require.Equal(t, "ok", s.post(context.Background(), row, ev))
	b, _ = json.Marshal((*calls)[1].body["template"])
	assert.JSONEq(t, `{"name":"hello_world","language":{"code":"en_US"}}`, string(b))

	// Une variable, et un texte trop long : coupé.
	row.URLSealed = []byte(WhatsAppAPI + "/1055551234/messages?lang=fr&template=t&to=%2B237612345678&vars=1")
	ev.Text = strings.Repeat("x", 2000)
	require.Equal(t, "ok", s.post(context.Background(), row, ev))
	params := (*calls)[2].body["template"].(map[string]any)["components"].([]any)[0].(map[string]any)["parameters"].([]any)
	require.Len(t, params, 1)
	assert.LessOrEqual(t, len([]rune(params[0].(map[string]any)["text"].(string))), 901)

	// Erreur de Meta : son code est montré.
	status = 404
	assert.Equal(t, "HTTP 404 (132001)", s.post(context.Background(), row, ev))
	// Jeton révoqué.
	row.SecretSealed = []byte("EAAGrevokedTOKEN_0123456789abcdef")
	assert.Equal(t, "HTTP 401 (190)", s.post(context.Background(), row, ev))
}
