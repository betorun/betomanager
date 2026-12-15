package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// WhatsApp (ADR 0029 de Bisonet, lot 5) : le client apporte son compte
// WhatsApp Business (API Cloud de Meta) : identifiant du numéro, jeton
// d'accès, numéro destinataire et modèle de message approuvé (Meta impose
// un modèle hors de la fenêtre de 24 h ouverte par le destinataire). Le
// jeton est chiffré à part (secret du webhook) et n'est jamais renvoyé ni
// écrit dans une erreur ou un journal.

// WebhookWhatsApp : sorte de webhook « WhatsApp ».
const WebhookWhatsApp = "whatsapp"

// WhatsAppAPI : API Graph de Meta, version comprise (variable pour les essais).
var WhatsAppAPI = "https://graph.facebook.com/v25.0"

// Erreurs WhatsApp.
var (
	ErrWhatsAppPhone    = errors.New("the WhatsApp phone number ID is not valid or not reachable with this token")
	ErrWhatsAppToken    = errors.New("the WhatsApp access token is invalid or expired")
	ErrWhatsAppTo       = errors.New("the WhatsApp recipient must be a phone number with its country code, like +237612345678")
	ErrWhatsAppTemplate = errors.New("the WhatsApp template name or language is not valid")
	ErrWhatsAppVars     = errors.New("the number of WhatsApp template variables must be between 0 and 3")
	ErrWhatsAppFailure  = errors.New("WhatsApp could not be reached, try again")
)

var (
	waPhoneIDRE  = regexp.MustCompile(`^[0-9]{5,25}$`)
	waTokenRE    = regexp.MustCompile(`^[A-Za-z0-9_|.\-]+$`) // 20 à 1 024 caractères : longueur vérifiée à part
	waTemplateRE = regexp.MustCompile(`^[a-z0-9_]{1,512}$`)
	waLangRE     = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?$`)
	waSpacesRE   = regexp.MustCompile(`\s+`)
)

// whatsAppTo : numéro E.164 (« + », indicatif, 8 à 15 chiffres) ; espaces,
// tirets, points et parenthèses retirés.
func whatsAppTo(raw string) (string, error) {
	s := strings.NewReplacer(" ", "", "-", "", ".", "", "(", "", ")", "").Replace(strings.TrimSpace(raw))
	if strings.HasPrefix(s, "00") {
		s = "+" + s[2:]
	}
	digits := strings.TrimPrefix(s, "+")
	if !strings.HasPrefix(s, "+") || len(digits) < 8 || len(digits) > 15 || digits[0] == '0' || strings.Trim(digits, "0123456789") != "" {
		return "", ErrWhatsAppTo
	}
	return s, nil
}

// whatsAppTarget : vérifie le numéro et le jeton auprès de Meta ; rend
// l'adresse d'envoi (destinataire et modèle en paramètres, retirés à
// l'envoi) et le libellé affiché.
func (s *WebhookService) whatsAppTarget(ctx context.Context, in CreateWebhookRequest, locale string) (target, label, token string, err error) {
	phone, token := strings.TrimSpace(in.PhoneNumberID), strings.TrimSpace(in.AccessToken)
	if !waPhoneIDRE.MatchString(phone) {
		return "", "", "", ErrWhatsAppPhone
	}
	if len(token) < 20 || len(token) > 1024 || !waTokenRE.MatchString(token) {
		return "", "", "", ErrWhatsAppToken
	}
	to, err := whatsAppTo(in.To)
	if err != nil {
		return "", "", "", err
	}
	tpl, lang := strings.TrimSpace(in.Template), strings.TrimSpace(in.Language)
	if lang == "" {
		lang = locale
	}
	if !waTemplateRE.MatchString(tpl) || !waLangRE.MatchString(lang) {
		return "", "", "", ErrWhatsAppTemplate
	}
	if in.Variables < 0 || in.Variables > 3 {
		return "", "", "", ErrWhatsAppVars
	}
	name, err := s.whatsAppPhone(ctx, phone, token)
	if err != nil {
		return "", "", "", err
	}
	q := url.Values{"to": {to}, "template": {tpl}, "lang": {lang}, "vars": {strconv.Itoa(in.Variables)}}
	label = "WhatsApp · " + name + " → …" + to[len(to)-4:]
	return WhatsAppAPI + "/" + phone + "/messages?" + q.Encode(), label, token, nil
}

// whatsAppPhone : nom vérifié (ou numéro affiché) du numéro de l'entreprise.
func (s *WebhookService) whatsAppPhone(ctx context.Context, phone, token string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, WhatsAppAPI+"/"+phone+"?fields=display_phone_number,verified_name", nil)
	if err != nil {
		return "", ErrWhatsAppFailure
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "betorun-alerts/1")
	res, err := s.client().Do(req)
	if err != nil {
		return "", ErrWhatsAppFailure
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var out struct {
		Display  string `json:"display_phone_number"`
		Verified string `json:"verified_name"`
		Error    *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &out)
	switch {
	case res.StatusCode == http.StatusOK:
	case res.StatusCode == http.StatusUnauthorized || (out.Error != nil && out.Error.Code == 190):
		return "", ErrWhatsAppToken
	case res.StatusCode >= 500:
		return "", ErrWhatsAppFailure
	default:
		return "", ErrWhatsAppPhone
	}
	name := strings.TrimSpace(out.Verified)
	if name == "" {
		name = strings.TrimSpace(out.Display)
	}
	if r := []rune(name); len(r) > 40 {
		name = string(r[:40]) + "…"
	}
	return name, nil
}

// waText : variable de modèle : Meta refuse retours à la ligne, tabulations
// et longues suites d'espaces ; jamais vide.
func waText(s string, n int) string {
	s = strings.TrimSpace(waSpacesRE.ReplaceAllString(s, " "))
	if s == "" {
		return "-"
	}
	return cut(s, n)
}

// whatsAppRequest : adresse d'envoi (sans paramètres) et corps du message
// de modèle.
func whatsAppRequest(raw string, ev WebhookEvent) (string, []byte, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", nil, err
	}
	q := u.Query()
	u.RawQuery = ""
	vars := []string{}
	textLink := strings.TrimSpace(ev.Text + " " + ev.Link)
	switch q.Get("vars") {
	case "1":
		vars = []string{waText(ev.Title+" : "+textLink, 900)}
	case "2":
		vars = []string{waText(ev.Title, 200), waText(textLink, 700)}
	case "3":
		vars = []string{waText(ev.Title, 200), waText(ev.Text, 500), waText(ev.Link, 300)}
	}
	tpl := map[string]any{"name": q.Get("template"), "language": map[string]string{"code": q.Get("lang")}}
	if len(vars) > 0 {
		params := make([]map[string]string, 0, len(vars))
		for _, v := range vars {
			params = append(params, map[string]string{"type": "text", "text": v})
		}
		tpl["components"] = []map[string]any{{"type": "body", "parameters": params}}
	}
	body, err := json.Marshal(map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual",
		"to": q.Get("to"), "type": "template", "template": tpl})
	return u.String(), body, err
}

// postWhatsApp : envoi ; état « ok » ou « HTTP <code> (<code Meta>) ».
func (s *WebhookService) postWhatsApp(ctx context.Context, row webhookRow, ev WebhookEvent) string {
	rawURL, err := s.Sealer.Open(row.URLSealed, sealContext(row.ID, "url"))
	if err != nil {
		return "error"
	}
	token, err := s.Sealer.Open(row.SecretSealed, sealContext(row.ID, "secret"))
	if err != nil {
		return "error"
	}
	target, body, err := whatsAppRequest(string(rawURL), ev)
	if err != nil {
		return "error"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return "error"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "betorun-alerts/1")
	req.Header.Set("Authorization", "Bearer "+string(token))
	res, err := s.client().Do(req)
	if err != nil {
		if strings.Contains(err.Error(), ErrWebhookPrivate.Error()) {
			return "private address refused"
		}
		return "unreachable"
	}
	defer res.Body.Close()
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return "ok"
	}
	status := "HTTP " + strconv.Itoa(res.StatusCode)
	var out struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if json.Unmarshal(raw, &out) == nil && out.Error != nil && out.Error.Code != 0 {
		status += " (" + strconv.Itoa(out.Error.Code) + ")"
	}
	return status
}
