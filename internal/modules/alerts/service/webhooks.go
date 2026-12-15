package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/infrastructure/mail"
)

// Webhooks d'alertes d'un projet : les alertes de projet (conteneurs, builds,
// disques, clés API) partent aussi vers Slack, vers Telegram (bot du client,
// telegram.go), Discord ou Mattermost (webhook entrant), vers une adresse
// e-mail confirmée (email.go) ou vers une URL qui reçoit un JSON signé
// (HMAC-SHA256, en-tête X-Betorun-Signature). Une organisation a aussi les
// siens, pour les alertes du réseau Bisonet (webhooks_org.go).

// Sortes de webhook.
const (
	WebhookSlack      = "slack"
	WebhookJSON       = "json"
	WebhookDiscord    = "discord"
	WebhookMattermost = "mattermost"
)

// MaxWebhooks : par projet ou par organisation.
const MaxWebhooks = 5

// Erreurs des webhooks.
var (
	ErrWebhookURL      = errors.New("the webhook address must be a public https:// URL")
	ErrWebhookKind     = errors.New("webhook type must be slack, telegram, whatsapp, discord, mattermost, email or json")
	ErrWebhookDiscord  = errors.New("a Discord webhook address starts with https://discord.com/api/webhooks/")
	ErrWebhookMatter   = errors.New("a Mattermost webhook address looks like https://<server>/hooks/<id>")
	ErrWebhookName     = errors.New("webhook name must be 1 to 60 characters")
	ErrWebhookLimit    = errors.New("the maximum number of webhooks is already reached")
	ErrWebhookNotFound = errors.New("webhook not found")
	ErrWebhookPrivate  = errors.New("refusing to call a private address")
)

// Sealer : chiffrement des URL et des secrets (auth.Sealer).
type Sealer interface {
	Seal(plain []byte, associated string) ([]byte, error)
	Open(sealed []byte, associated string) ([]byte, error)
}

// Webhook : tel que montré dans la console (jamais l'URL complète).
type Webhook struct {
	ID             uuid.UUID  `json:"id"`
	ProjectID      *uuid.UUID `json:"-"`
	OrganizationID *uuid.UUID `json:"-"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`
	URLHint        string     `json:"url_hint"`
	Locale         string     `json:"locale"`
	CreatedAt      time.Time  `json:"created_at"`
	LastDeliveryAt *time.Time `json:"last_delivery_at,omitempty"`
	// LastStatus : « ok », « HTTP 404 », « unreachable », « pending » (e-mail
	// pas encore confirmé)…
	LastStatus string `json:"last_status"`
	// ConfirmedAt : absent pour une adresse e-mail pas encore confirmée (elle
	// ne reçoit rien).
	ConfirmedAt *time.Time `json:"confirmed_at,omitempty"`
	// Events : alertes choisies (webhook d'organisation seulement).
	Events pq.StringArray `json:"events,omitempty" gorm:"type:text[]"`
}

type webhookRow struct {
	Webhook
	URLSealed    []byte
	SecretSealed []byte
	CreatedBy    string
}

func (webhookRow) TableName() string { return "alert_webhooks" }

// CreateWebhookRequest : nouveau webhook.
type CreateWebhookRequest struct {
	Name string `json:"name" binding:"required" description:"Nom affiché (1 à 60 caractères)"`
	Kind string `json:"kind" binding:"required" description:"slack, telegram, whatsapp, discord, mattermost, email ou json"`
	URL  string `json:"url" description:"Slack, Discord, Mattermost ou json : adresse https:// publique (webhook entrant, ou votre service)"`
	// Telegram : jeton du bot (@BotFather) et discussion (id ou @canal).
	BotToken string `json:"bot_token" description:"Telegram : jeton du bot, jamais renvoyé"`
	ChatID   string `json:"chat_id" description:"Telegram : discussion (identifiant, ou @nom d'un canal public)"`
	// E-mail : adresse à confirmer.
	Email string `json:"email" description:"E-mail : adresse qui recevra les alertes après confirmation"`
	// WhatsApp : compte WhatsApp Business du client (whatsapp.go).
	PhoneNumberID string `json:"phone_number_id" description:"WhatsApp : identifiant du numéro de l'entreprise (Phone number ID chez Meta)"`
	AccessToken   string `json:"access_token" description:"WhatsApp : jeton d'accès (jeton d'utilisateur système conseillé), jamais renvoyé"`
	To            string `json:"to" description:"WhatsApp : numéro qui reçoit les alertes, avec l'indicatif (ex. +237612345678)"`
	Template      string `json:"template" description:"WhatsApp : nom d'un modèle de message approuvé"`
	Language      string `json:"language" description:"WhatsApp : langue du modèle (ex. fr, en_US) ; vide : celle de la console"`
	Variables     int    `json:"variables" description:"WhatsApp : variables du corps du modèle : 0 ; 1 (titre, texte et lien) ; 2 (titre, puis texte et lien) ; 3 (titre, texte, lien)"`
}

// CreatedWebhook : le secret de signature (sorte json) n'est montré qu'ici.
type CreatedWebhook struct {
	Webhook
	Secret string `json:"secret,omitempty"`
}

// WebhookList : webhooks d'un projet.
type WebhookList struct {
	Webhooks []Webhook `json:"webhooks"`
	Max      int       `json:"max"`
}

// WebhookService : webhooks en base et envoi.
type WebhookService struct {
	DB     *gorm.DB
	Sealer Sealer
	Client *http.Client
	Now    func() time.Time
	// Sorte « email » (nil ou vide : refusée) : envoi, clé des liens signés,
	// console (liens) et API publique (retrait en un clic).
	Mail        mail.Sender
	Key         []byte
	ConsoleURL  string
	APIURL      string
	ProjectName func(ctx context.Context, project uuid.UUID) (string, error)
}

func (s *WebhookService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func sealContext(id uuid.UUID, what string) string {
	return "alert-webhook:" + id.String() + ":" + what
}

// validateWebhookURL : https, hôte public nommé ou IP publique, sans
// identifiants. La connexion vérifie de nouveau l'adresse (DNS).
func validateWebhookURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(raw) > 2048 {
		return nil, ErrWebhookURL
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil && privateIP(ip) {
		return nil, ErrWebhookURL
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") || !strings.Contains(host, ".") {
		return nil, ErrWebhookURL
	}
	return u, nil
}

// PublicURL : adresse https:// publique (mêmes règles qu'un webhook) et son
// libellé masqué ; pour les autres envois vers le client (export du journal
// Bisonet).
func PublicURL(raw string) (u *url.URL, masked string, err error) {
	if u, err = validateWebhookURL(raw); err != nil {
		return nil, "", err
	}
	return u, hint(u), nil
}

// PublicHost : nom d'hôte qu'on accepte d'appeler (ni adresse privée, ni
// nom local) ; la connexion vérifie de nouveau l'adresse (DNS).
func PublicHost(host string) bool {
	_, err := validateWebhookURL("https://" + host + "/")
	return err == nil
}

// hint : hôte et fin du chemin (« hooks.slack.com/…/AbCd »).
func hint(u *url.URL) string {
	path := strings.Trim(u.EscapedPath(), "/")
	if path == "" {
		return u.Host
	}
	tail := path
	if len(tail) > 4 {
		tail = tail[len(tail)-4:]
	}
	return u.Host + "/…" + tail
}

// scope : projet ou organisation propriétaire des webhooks.
type scope struct {
	col string
	id  uuid.UUID
}

func projectScope(id uuid.UUID) scope { return scope{"project_id", id} }
func orgScope(id uuid.UUID) scope     { return scope{"organization_id", id} }

func (sc scope) where(db *gorm.DB) *gorm.DB { return db.Where(sc.col+" = ?", sc.id) }

// List : webhooks du projet.
func (s *WebhookService) List(ctx context.Context, project uuid.UUID) (*WebhookList, error) {
	return s.list(ctx, projectScope(project))
}

func (s *WebhookService) list(ctx context.Context, sc scope) (*WebhookList, error) {
	var rows []webhookRow
	if err := sc.where(s.DB.WithContext(ctx)).Order("created_at").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := &WebhookList{Webhooks: make([]Webhook, 0, len(rows)), Max: MaxWebhooks}
	for _, r := range rows {
		out.Webhooks = append(out.Webhooks, r.Webhook)
	}
	return out, nil
}

// Create : URL et secret chiffrés ; langue des messages : celle de la requête.
func (s *WebhookService) Create(ctx context.Context, project uuid.UUID, by string, in CreateWebhookRequest) (*CreatedWebhook, error) {
	return s.create(ctx, projectScope(project), by, in, nil)
}

func (s *WebhookService) create(ctx context.Context, sc scope, by string, in CreateWebhookRequest, events []string) (*CreatedWebhook, error) {
	name := strings.TrimSpace(in.Name)
	if n := len([]rune(name)); n == 0 || n > 60 {
		return nil, ErrWebhookName
	}
	switch in.Kind {
	case WebhookSlack, WebhookJSON, WebhookTelegram, WebhookWhatsApp, WebhookDiscord, WebhookMattermost:
	case WebhookEmail:
		// Les propriétaires et éditeurs d'une organisation reçoivent déjà
		// les alertes par e-mail ; une adresse en plus : seulement pour un
		// projet.
		if sc.col != "project_id" {
			return nil, ErrWebhookKind
		}
	default:
		return nil, ErrWebhookKind
	}
	locale := "fr"
	if i18n.From(ctx) == i18n.EN {
		locale = "en"
	}
	// Adresse à chiffrer et libellé affiché.
	var target, urlHint, waToken string
	switch in.Kind {
	case WebhookWhatsApp:
		t, h, tok, err := s.whatsAppTarget(ctx, in, locale)
		if err != nil {
			return nil, err
		}
		target, urlHint, waToken = t, h, tok
	case WebhookEmail:
		if !s.emailReady() {
			return nil, ErrEmailUnavailable
		}
		addr, err := validEmail(in.Email)
		if err != nil {
			return nil, err
		}
		target, urlHint = "mailto:"+addr, maskEmail(addr)
	case WebhookTelegram:
		// Adresse construite ici (API de Telegram) ; jeton et discussion vérifiés.
		t, h, err := s.telegramTarget(ctx, in.BotToken, in.ChatID)
		if err != nil {
			return nil, err
		}
		target, urlHint = t, h
	default:
		u, err := validateWebhookURL(in.URL)
		if err != nil {
			return nil, err
		}
		if err := checkKindURL(in.Kind, u); err != nil {
			return nil, err
		}
		target, urlHint = u.String(), hint(u)
	}
	var count int64
	if err := sc.where(s.DB.WithContext(ctx).Model(&webhookRow{})).Count(&count).Error; err != nil {
		return nil, err
	}
	if count >= MaxWebhooks {
		return nil, ErrWebhookLimit
	}
	row := webhookRow{Webhook: Webhook{ID: uuid.New(), Name: name, Kind: in.Kind, URLHint: urlHint,
		Locale: locale, CreatedAt: s.now()}, CreatedBy: by}
	owner := sc.id
	if sc.col == "project_id" {
		row.ProjectID = &owner
	} else {
		row.OrganizationID = &owner
		row.Events = pq.StringArray(events)
	}
	if in.Kind == WebhookEmail {
		row.LastStatus = StatusPending
	} else {
		now := s.now()
		row.ConfirmedAt = &now
	}
	var err error
	if row.URLSealed, err = s.Sealer.Seal([]byte(target), sealContext(row.ID, "url")); err != nil {
		return nil, err
	}
	out := &CreatedWebhook{Webhook: row.Webhook}
	if in.Kind == WebhookWhatsApp {
		if row.SecretSealed, err = s.Sealer.Seal([]byte(waToken), sealContext(row.ID, "secret")); err != nil {
			return nil, err
		}
	}
	if in.Kind == WebhookJSON {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		out.Secret = "whsec_" + hex.EncodeToString(b)
		if row.SecretSealed, err = s.Sealer.Seal([]byte(out.Secret), sealContext(row.ID, "secret")); err != nil {
			return nil, err
		}
	}
	if err := s.DB.WithContext(ctx).Create(&row).Error; err != nil {
		return nil, err
	}
	if in.Kind == WebhookEmail {
		project := ""
		if s.ProjectName != nil {
			project, _ = s.ProjectName(ctx, sc.id)
		}
		if err := s.sendConfirmation(ctx, row, project); err != nil {
			return nil, err
		}
		_ = s.DB.WithContext(ctx).Where("id = ?", row.ID).Take(&row).Error
		out.Webhook = row.Webhook
	}
	return out, nil
}

// Delete : retire un webhook du projet.
func (s *WebhookService) Delete(ctx context.Context, project, id uuid.UUID) error {
	return s.delete(ctx, projectScope(project), id)
}

func (s *WebhookService) delete(ctx context.Context, sc scope, id uuid.UUID) error {
	res := sc.where(s.DB.WithContext(ctx)).Where("id = ?", id).Delete(&webhookRow{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrWebhookNotFound
	}
	return nil
}

// WebhookEvent : contenu commun d'une alerte envoyée aux webhooks.
type WebhookEvent struct {
	Type      string    `json:"type"`
	ProjectID uuid.UUID `json:"project_id"`
	Project   string    `json:"project"`
	SubjectID uuid.UUID `json:"subject_id"`
	Title     string    `json:"title"`
	Text      string    `json:"text"`
	Link      string    `json:"link"`
	SentAt    time.Time `json:"sent_at"`
	// org : alerte d'organisation ; le JSON signé prend alors sa forme
	// (orgEvent).
	org *orgEvent
}

// Test : message d'essai ; renvoie l'état obtenu (« ok », « HTTP 404 »…).
func (s *WebhookService) Test(ctx context.Context, project, id uuid.UUID, projectName, consoleURL string) (*Webhook, error) {
	var row webhookRow
	if err := s.DB.WithContext(ctx).Where("project_id = ? AND id = ?", project, id).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrWebhookNotFound
		}
		return nil, err
	}
	// Adresse pas encore confirmée : on renvoie le lien, pas une alerte.
	if row.Kind == WebhookEmail && row.ConfirmedAt == nil {
		if err := s.sendConfirmation(ctx, row, projectName); err != nil {
			return nil, err
		}
		if err := s.DB.WithContext(ctx).Where("id = ?", id).Take(&row).Error; err != nil {
			return nil, err
		}
		return &row.Webhook, nil
	}
	copies := testCopies[i18n.FR]
	if row.Locale == "en" {
		copies = testCopies[i18n.EN]
	}
	ev := WebhookEvent{Type: "test", ProjectID: project, Project: projectName, SubjectID: id, Title: copies[0],
		Text: strings.ReplaceAll(copies[1], "{p}", projectName), Link: strings.TrimRight(consoleURL, "/") + "/dashboard", SentAt: s.now()}
	s.deliver(ctx, row, ev)
	if err := s.DB.WithContext(ctx).Where("id = ?", id).Take(&row).Error; err != nil {
		return nil, err
	}
	return &row.Webhook, nil
}

var testCopies = map[i18n.Locale][2]string{
	i18n.FR: {"Test des alertes Bisorun", "Ce webhook recevra les alertes du projet « {p} »."},
	i18n.EN: {"Bisorun alert test", "This webhook will receive the alerts of project \"{p}\"."},
}

// Send : une alerte vers tous les webhooks du projet ; copies : textes par
// langue (déjà remplis).
func (s *WebhookService) Send(ctx context.Context, project uuid.UUID, kind string, subject uuid.UUID, projectName, link string,
	texts map[i18n.Locale][2]string) {
	var rows []webhookRow
	if err := s.DB.WithContext(ctx).Where("project_id = ?", project).Find(&rows).Error; err != nil {
		return
	}
	for _, row := range rows {
		if row.ConfirmedAt == nil {
			continue // adresse e-mail pas encore confirmée
		}
		t := texts[i18n.FR]
		if row.Locale == "en" {
			t = texts[i18n.EN]
		}
		s.deliver(ctx, row, WebhookEvent{Type: kind, ProjectID: project, Project: projectName, SubjectID: subject,
			Title: t[0], Text: t[1], Link: link, SentAt: s.now()})
	}
}

// deliver : un envoi, état enregistré (jamais l'URL ni la réponse).
func (s *WebhookService) deliver(ctx context.Context, row webhookRow, ev WebhookEvent) {
	status := s.post(ctx, row, ev)
	now := s.now()
	_ = s.DB.WithContext(ctx).Model(&webhookRow{}).Where("id = ?", row.ID).
		Updates(map[string]any{"last_delivery_at": now, "last_status": status}).Error
}

func (s *WebhookService) post(ctx context.Context, row webhookRow, ev WebhookEvent) string {
	if row.Kind == WebhookEmail {
		return s.sendEmailAlert(ctx, row, ev)
	}
	if row.Kind == WebhookWhatsApp {
		return s.postWhatsApp(ctx, row, ev)
	}
	rawURL, err := s.Sealer.Open(row.URLSealed, sealContext(row.ID, "url"))
	if err != nil {
		return "error"
	}
	var body []byte
	if row.Kind == WebhookTelegram {
		target, b, err := telegramRequest(string(rawURL), ev)
		if err != nil {
			return "error"
		}
		rawURL, body = []byte(target), b
	} else {
		body = webhookBody(row.Kind, ev)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, string(rawURL), bytes.NewReader(body))
	if err != nil {
		return "error"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "betorun-alerts/1")
	if row.Kind == WebhookJSON && len(row.SecretSealed) > 0 {
		secret, err := s.Sealer.Open(row.SecretSealed, sealContext(row.ID, "secret"))
		if err != nil {
			return "error"
		}
		ts := strconv.FormatInt(ev.SentAt.Unix(), 10)
		m := hmac.New(sha256.New, secret)
		m.Write([]byte(ts + "." + string(body)))
		req.Header.Set("X-Betorun-Timestamp", ts)
		req.Header.Set("X-Betorun-Signature", "sha256="+hex.EncodeToString(m.Sum(nil)))
	}
	res, err := s.client().Do(req)
	if err != nil {
		if errors.Is(err, ErrWebhookPrivate) || strings.Contains(err.Error(), ErrWebhookPrivate.Error()) {
			return "private address refused"
		}
		return "unreachable"
	}
	defer res.Body.Close()
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return "ok"
	}
	return "HTTP " + strconv.Itoa(res.StatusCode)
}

// slackEscape : caractères de contrôle de Slack (&, <, >).
func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// PublicHTTPClient : pas de redirection, adresses internes refusées au moment
// de la connexion (une résolution DNS ne peut pas le contourner).
func PublicHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: refusePrivateDial}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 5 * time.Second,
			Proxy: nil, MaxIdleConns: 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var cgnat = net.IPNet{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}

func privateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || cgnat.Contains(ip)
}

func refusePrivateDial(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || privateIP(ip) {
		return ErrWebhookPrivate
	}
	return nil
}

// webhookTexts : titre (sujet de l'e-mail) et texte par langue.
func webhookTexts(copies map[i18n.Locale]alertCopy, project, name string) map[i18n.Locale][2]string {
	out := map[i18n.Locale][2]string{}
	vars := map[string]string{"Name": name, "Project": project}
	for lang, c := range copies {
		title, err1 := fill(c.Subject, vars)
		body, err2 := fill(c.Body, vars)
		if err1 == nil && err2 == nil {
			out[lang] = [2]string{title, body}
		}
	}
	return out
}
