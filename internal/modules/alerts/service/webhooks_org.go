package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
)

// Webhooks d'une organisation (ADR 0029 de Bisonet, lot 4) : les alertes du
// réseau Bisonet (appareils, routes, clés, règles) partent aussi vers
// Slack, Telegram, Discord, Mattermost ou un JSON signé. Mêmes règles que
// ceux d'un projet : adresse chiffrée, 5 au plus, adresses privées
// refusées, et mêmes limites d'envoi que les e-mails (l'envoi suit la
// réservation de l'e-mail). Chaque webhook choisit ses alertes.

// Alertes au choix d'un webhook d'organisation.
const (
	EventNodePending   = "node_pending"
	EventNodeEnrolled  = "node_enrolled"
	EventNodeOffline   = "node_offline" // et son retour
	EventRoutesPending = "routes_pending"
	EventKeyExpiry     = "key_expiry"
	EventACLUpdated    = "acl_updated"
	EventRelayDown     = "relay_unreachable" // et son retour
	EventFailover      = "route_failover"
	EventRelayPending  = "relay_pending"
	EventCertExpiring  = "public_cert_expiring"
)

// OrgEvents : toutes les alertes, dans l'ordre de la console.
var OrgEvents = []string{EventNodePending, EventNodeEnrolled, EventNodeOffline, EventRoutesPending, EventKeyExpiry, EventACLUpdated, EventRelayDown, EventFailover, EventRelayPending, EventCertExpiring}

// DefaultOrgEvents : sans choix, toutes sauf « appareil inscrit » (avis de
// sécurité adressé aux personnes, bruyant dans un canal).
var DefaultOrgEvents = []string{EventNodePending, EventNodeOffline, EventRoutesPending, EventKeyExpiry, EventACLUpdated, EventRelayDown, EventFailover, EventRelayPending, EventCertExpiring}

// ErrWebhookEvents : choix d'alertes invalide.
var ErrWebhookEvents = errors.New("unknown alert in events (node_pending, node_enrolled, node_offline, routes_pending, key_expiry, acl_updated, relay_unreachable, route_failover, relay_pending, public_cert_expiring)")

// eventOf : alerte au choix correspondant à une sorte d'alerte Bisonet.
func eventOf(kind string) string {
	switch kind {
	case KindBisonetPending:
		return EventNodePending
	case KindBisonetEnrolled:
		return EventNodeEnrolled
	case KindBisonetOffline, KindBisonetOnline:
		return EventNodeOffline
	case KindBisonetRoutes:
		return EventRoutesPending
	case KindBisonetKeyExpiring, KindBisonetKeyExpired:
		return EventKeyExpiry
	case KindBisonetPolicy:
		return EventACLUpdated
	case KindBisonetRelayDown, KindBisonetRelayUp:
		return EventRelayDown
	case KindBisonetFailover:
		return EventFailover
	case KindBisonetRelayPending:
		return EventRelayPending
	case KindBisonetCertExpiring:
		return EventCertExpiring
	}
	return ""
}

// normalizeEvents : alertes connues, sans doublon, dans l'ordre de
// OrgEvents ; nil : DefaultOrgEvents. Une liste vide est permise (webhook
// en pause).
func normalizeEvents(in []string) ([]string, error) {
	if in == nil {
		return slices.Clone(DefaultOrgEvents), nil
	}
	for _, e := range in {
		if !slices.Contains(OrgEvents, e) {
			return nil, ErrWebhookEvents
		}
	}
	out := make([]string, 0, len(in))
	for _, e := range OrgEvents {
		if slices.Contains(in, e) {
			out = append(out, e)
		}
	}
	return out, nil
}

// CreateOrgWebhookRequest : webhook d'organisation ; events absent :
// DefaultOrgEvents.
type CreateOrgWebhookRequest struct {
	CreateWebhookRequest
	Events []string `json:"events" description:"Alertes envoyées : node_pending, node_enrolled, node_offline, routes_pending, key_expiry, acl_updated, relay_unreachable, route_failover, relay_pending, public_cert_expiring ; absent : toutes sauf node_enrolled"`
}

// OrgWebhookList : webhooks d'une organisation et alertes possibles.
type OrgWebhookList struct {
	WebhookList
	Events        []string `json:"events"`
	DefaultEvents []string `json:"default_events"`
}

// ListOrg : webhooks de l'organisation.
func (s *WebhookService) ListOrg(ctx context.Context, org uuid.UUID) (*OrgWebhookList, error) {
	l, err := s.list(ctx, orgScope(org))
	if err != nil {
		return nil, err
	}
	for i := range l.Webhooks {
		if l.Webhooks[i].Events == nil {
			l.Webhooks[i].Events = pq.StringArray{}
		}
	}
	return &OrgWebhookList{WebhookList: *l, Events: OrgEvents, DefaultEvents: DefaultOrgEvents}, nil
}

// CreateOrg : webhook d'organisation (pas de sorte « email »).
func (s *WebhookService) CreateOrg(ctx context.Context, org uuid.UUID, by string, in CreateOrgWebhookRequest) (*CreatedWebhook, error) {
	events, err := normalizeEvents(in.Events)
	if err != nil {
		return nil, err
	}
	return s.create(ctx, orgScope(org), by, in.CreateWebhookRequest, events)
}

// DeleteOrg : retire un webhook de l'organisation.
func (s *WebhookService) DeleteOrg(ctx context.Context, org, id uuid.UUID) error {
	return s.delete(ctx, orgScope(org), id)
}

// SetOrgEvents : alertes envoyées par un webhook de l'organisation.
func (s *WebhookService) SetOrgEvents(ctx context.Context, org, id uuid.UUID, events []string) (*Webhook, error) {
	if events == nil {
		events = []string{}
	}
	ev, err := normalizeEvents(events)
	if err != nil {
		return nil, err
	}
	res := orgScope(org).where(s.DB.WithContext(ctx).Model(&webhookRow{})).Where("id = ?", id).
		Update("events", pq.StringArray(ev))
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrWebhookNotFound
	}
	var row webhookRow
	if err := s.DB.WithContext(ctx).Where("id = ?", id).Take(&row).Error; err != nil {
		return nil, err
	}
	return &row.Webhook, nil
}

var orgTestCopies = map[i18n.Locale][2]string{
	i18n.FR: {"Test des alertes Bisonet", "Ce webhook recevra les alertes du réseau Bisonet de l'organisation « {p} »."},
	i18n.EN: {"Bisonet alert test", "This webhook will receive the Bisonet network alerts of organization \"{p}\"."},
}

// TestOrg : message d'essai ; renvoie l'état obtenu.
func (s *WebhookService) TestOrg(ctx context.Context, org, id uuid.UUID, orgName, link string) (*Webhook, error) {
	var row webhookRow
	if err := orgScope(org).where(s.DB.WithContext(ctx)).Where("id = ?", id).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrWebhookNotFound
		}
		return nil, err
	}
	copies := orgTestCopies[i18n.FR]
	if row.Locale == "en" {
		copies = orgTestCopies[i18n.EN]
	}
	ev := WebhookEvent{Type: "test", Project: orgName, SubjectID: id, Title: copies[0],
		Text: strings.ReplaceAll(copies[1], "{p}", orgName), Link: link, SentAt: s.now(),
		org: &orgEvent{ID: uuid.NewString(), OrganizationID: org.String(), Organization: orgName}}
	s.deliver(ctx, row, ev)
	if err := s.DB.WithContext(ctx).Where("id = ?", id).Take(&row).Error; err != nil {
		return nil, err
	}
	return &row.Webhook, nil
}

// SendOrg : une alerte Bisonet vers les webhooks de l'organisation qui
// l'ont choisie. device : appareil visé (uuid.Nil pour les règles).
func (s *WebhookService) SendOrg(ctx context.Context, org uuid.UUID, kind string, device uuid.UUID, deviceName, orgName, link string,
	texts map[i18n.Locale][2]string) {
	event := eventOf(kind)
	if event == "" {
		return
	}
	var rows []webhookRow
	if err := orgScope(org).where(s.DB.WithContext(ctx)).Find(&rows).Error; err != nil {
		return
	}
	// Même identifiant pour tous les webhooks : le destinataire dédoublonne.
	id := uuid.NewString()
	for _, row := range rows {
		if row.ConfirmedAt == nil || !slices.Contains(row.Events, event) {
			continue
		}
		t := texts[i18n.FR]
		if row.Locale == "en" {
			t = texts[i18n.EN]
		}
		oe := &orgEvent{ID: id, OrganizationID: org.String(), Organization: orgName}
		if device != uuid.Nil && device != org {
			oe.DeviceID, oe.Device = device.String(), deviceName
		}
		s.deliver(ctx, row, WebhookEvent{Type: kind, Project: orgName, SubjectID: device, Title: t[0], Text: t[1],
			Link: link, SentAt: s.now(), org: oe})
	}
}

// orgEvent : JSON signé d'une alerte d'organisation.
type orgEvent struct {
	Type           string    `json:"type"`
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	Organization   string    `json:"organization"`
	DeviceID       string    `json:"device_id,omitempty"`
	Device         string    `json:"device,omitempty"`
	Title          string    `json:"title"`
	Text           string    `json:"text"`
	Link           string    `json:"link"`
	SentAt         time.Time `json:"sent_at"`
}

// webhookBody : corps envoyé, selon la sorte (sauf Telegram et e-mail).
func webhookBody(kind string, ev WebhookEvent) []byte {
	var body []byte
	switch kind {
	case WebhookSlack:
		body, _ = json.Marshal(map[string]string{"text": fmt.Sprintf("*%s*\n%s\n<%s|%s>", slackEscape(ev.Title),
			slackEscape(ev.Text), ev.Link, slackEscape(ev.Project))})
	case WebhookDiscord:
		// Pas de mention possible (@everyone dans un nom d'appareil).
		body, _ = json.Marshal(map[string]any{
			"embeds": []map[string]any{{"title": cut(ev.Title, 256), "description": cut(ev.Text, 4000),
				"url": ev.Link, "color": 0x0A0A0A}},
			"allowed_mentions": map[string]any{"parse": []string{}},
		})
	case WebhookMattermost:
		body, _ = json.Marshal(map[string]string{"text": fmt.Sprintf("#### %s\n%s\n[%s](%s)", markdownEscape(ev.Title),
			markdownEscape(ev.Text), markdownEscape(ev.Project), ev.Link)})
	default: // json
		if ev.org != nil {
			o := *ev.org
			o.Type, o.Title, o.Text, o.Link, o.SentAt = ev.Type, ev.Title, ev.Text, ev.Link, ev.SentAt
			body, _ = json.Marshal(o)
		} else {
			body, _ = json.Marshal(ev)
		}
	}
	return body
}

// markdownEscape : texte affiché tel quel par Mattermost (pas de lien, de
// mention ni de mise en forme venus d'un nom choisi par le client). Une
// adresse e-mail reste intacte (mentionRe).
func markdownEscape(s string) string {
	s = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "*", `\*`, "_", `\_`,
		"`", "\\`", "#", `\#`, "<", `\<`, ">", `\>`, "~", `\~`).Replace(s)
	return mentionRe.ReplaceAllString(s, "${1}@\u200b")
}

// mentionRe : « @ » qui n'est pas collé à une lettre ou un chiffre (une
// adresse e-mail l'est).
var mentionRe = regexp.MustCompile(`(^|[^\p{L}\p{N}_.])@`)

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// checkKindURL : adresse attendue pour Discord et Mattermost (une erreur de
// copie est signalée à l'ajout plutôt qu'au premier envoi).
func checkKindURL(kind string, u *url.URL) error {
	switch kind {
	case WebhookDiscord:
		host := u.Hostname()
		if (host != "discord.com" && host != "discordapp.com" && host != "ptb.discord.com" && host != "canary.discord.com") ||
			!strings.HasPrefix(u.Path, "/api/webhooks/") {
			return ErrWebhookDiscord
		}
	case WebhookMattermost:
		if !strings.Contains(u.Path, "/hooks/") {
			return ErrWebhookMatter
		}
	}
	return nil
}
