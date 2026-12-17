package service

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/modules/alerts/domain"
)

// Alertes du réseau Bisonet (décision du 2026-12-09) : Bisonet n'envoie
// rien ; ses événements arrivent par le flux WatchEvents (module bisonet) et
// partent d'ici, signés « Bisonet » (nom d'expéditeur, en-tête noir et
// blanc), avec des liens vers la console Bisonet. Destinataires : les
// propriétaires et éditeurs de l'organisation ; catégorie « bisonet »,
// qu'on peut couper.

// Types d'alertes Bisonet.
const (
	// KindBisonetPending : une alerte par appareil en attente (par jour au plus).
	KindBisonetPending = "bisonet.node_pending"
	// KindBisonetEnrolled : un appareil connecté par une personne, une fois.
	KindBisonetEnrolled = "bisonet.node_enrolled"
	// KindBisonetPolicy : règles d'accès modifiées, une alerte par période.
	KindBisonetPolicy = "bisonet.acl_updated"
	// KindBisonetRoutes : routes ou nœud de sortie proposés par un appareil,
	// en attente d'approbation (RoutesAdvertised).
	KindBisonetRoutes = "bisonet.routes_pending"

	BisonetPendingEvery  = 24 * time.Hour
	BisonetEnrolledEvery = 30 * 24 * time.Hour
	// BisonetPolicyEvery : plusieurs enregistrements d'affilée, un seul e-mail.
	BisonetPolicyEvery = 10 * time.Minute
	// BisonetRoutesEvery : un appareil qui change souvent ses annonces, un
	// e-mail par heure au plus.
	BisonetRoutesEvery = time.Hour
	// bisonetRoutesShown : routes citées dans l'e-mail, le reste en nombre.
	bisonetRoutesShown = 5

	pageBisonetDevices = "/app"
	pageBisonetAccess  = "/app/access"
	pageBisonetPublic  = "/app/public"
)

var brandBisonet = brand{Name: "Bisonet", Sender: "Bisonet", Accent: "#0a0a0a"}

var bisonetOutro = map[i18n.Locale]string{
	i18n.FR: "Vous recevez cet e-mail parce que vous êtes propriétaire ou éditeur de cette organisation dans Bisonet.",
	i18n.EN: "You receive this email because you are an owner or editor of this organization in Bisonet.",
}

var bisonetPendingCopies = pair(
	alertCopy{"« {{.Name}} » attend votre approbation", "Un appareil attend votre approbation",
		"L'appareil « {{.Name}} » demande à rejoindre le réseau Bisonet de l'organisation « {{.Project}} ». Il n'a accès à rien tant qu'un propriétaire ou un éditeur ne l'a pas approuvé. Si vous ne le reconnaissez pas, retirez-le.",
		"Voir les appareils"},
	alertCopy{"\"{{.Name}}\" is waiting for your approval", "A device is waiting for your approval",
		"The device \"{{.Name}}\" asks to join the Bisonet network of organization \"{{.Project}}\". It cannot reach anything until an owner or editor approves it. If you do not recognize it, remove it.",
		"View devices"},
)

var bisonetEnrolledCopies = pair(
	alertCopy{"Nouvel appareil dans votre réseau : « {{.Name}} »", "Un appareil a rejoint votre réseau",
		"L'appareil « {{.Name}} » a été connecté au réseau Bisonet de l'organisation « {{.Project}} » par {{.By}}. Si vous ne l'attendiez pas, retirez-le depuis la liste des appareils.",
		"Voir les appareils"},
	alertCopy{"New device in your network: \"{{.Name}}\"", "A device joined your network",
		"The device \"{{.Name}}\" was connected to the Bisonet network of organization \"{{.Project}}\" by {{.By}}. If you did not expect it, remove it from the device list.",
		"View devices"},
)

var bisonetPolicyCopies = pair(
	alertCopy{"Règles d'accès modifiées dans « {{.Project}} »", "Les règles d'accès ont changé",
		"Une nouvelle version (n° {{.Version}}) des règles d'accès du réseau Bisonet de l'organisation « {{.Project}} » vient d'être enregistrée par {{.By}}. Elles décident quels appareils peuvent se joindre. Si ce changement n'était pas prévu, vérifiez-les.",
		"Voir les règles d'accès"},
	alertCopy{"Access rules changed in \"{{.Project}}\"", "The access rules changed",
		"A new version (no. {{.Version}}) of the access rules of the Bisonet network of organization \"{{.Project}}\" was just saved by {{.By}}. They decide which devices can reach each other. If this change was not planned, check them.",
		"View access rules"},
)

var bisonetRoutesCopies = pair(
	alertCopy{"« {{.Name}} » propose des routes à approuver", "Des routes attendent votre approbation",
		"L'appareil « {{.Name}} » du réseau Bisonet de l'organisation « {{.Project}} » propose {{.Routes}}. Aucun trafic ne passe par lui tant qu'un propriétaire ou un éditeur ne l'a pas approuvé. Si vous ne l'attendiez pas, ne l'approuvez pas.",
		"Voir les appareils"},
	alertCopy{"\"{{.Name}}\" offers routes to approve", "Routes are waiting for your approval",
		"The device \"{{.Name}}\" of the Bisonet network of organization \"{{.Project}}\" offers {{.Routes}}. No traffic goes through it until an owner or editor approves it. If you did not expect this, do not approve it.",
		"View devices"},
)

var someoneInTheOrg = map[i18n.Locale]string{i18n.FR: "un membre de l'organisation", i18n.EN: "a member of the organization"}

// BisonetNodePending : appareil inscrit mais en attente d'approbation.
func (n *Notifier) BisonetNodePending(ctx context.Context, org, node uuid.UUID, hostname string) {
	if n == nil {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, node, KindBisonetPending, BisonetPendingEvery, bisonetPendingCopies, hostname, pageBisonetDevices, nil)
	})
}

// BisonetNodeEnrolled : appareil connecté par une personne (navigateur ou
// jeton d'inscription), déjà approuvé : avis de sécurité, comme une nouvelle
// connexion au compte. Les inscriptions par clé (serveurs, CI) n'en
// envoient pas : elles sont prévues par qui a créé la clé.
func (n *Notifier) BisonetNodeEnrolled(ctx context.Context, org, node uuid.UUID, hostname string, by uuid.UUID) {
	if n == nil {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		who := n.personLabel(ctx, by)
		n.deliverBisonet(ctx, org, node, KindBisonetEnrolled, BisonetEnrolledEvery, bisonetEnrolledCopies, hostname, pageBisonetDevices,
			func(lang i18n.Locale) map[string]string { return map[string]string{"By": byOrSomeone(who, lang)} })
	})
}

// BisonetPolicyUpdated : nouvelle version des règles d'accès.
func (n *Notifier) BisonetPolicyUpdated(ctx context.Context, org uuid.UUID, version int64, by uuid.UUID) {
	if n == nil {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		who := n.personLabel(ctx, by)
		n.deliverBisonet(ctx, org, org, KindBisonetPolicy, BisonetPolicyEvery, bisonetPolicyCopies, "", pageBisonetAccess,
			func(lang i18n.Locale) map[string]string {
				return map[string]string{"By": byOrSomeone(who, lang), "Version": strconv.FormatInt(version, 10)}
			})
	})
}

// BisonetRoutesPending : un appareil propose des sous-réseaux ou de servir
// de nœud de sortie, en attente d'approbation. Rien à envoyer si rien
// n'attend (routes déjà approuvées, ou annonces retirées).
func (n *Notifier) BisonetRoutesPending(ctx context.Context, org, node uuid.UUID, hostname string, routes []string, exitNode bool) {
	if n == nil {
		return
	}
	routes = validPrefixes(routes)
	if len(routes) == 0 && !exitNode {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, node, KindBisonetRoutes, BisonetRoutesEvery, bisonetRoutesCopies, hostname, pageBisonetDevices,
			func(lang i18n.Locale) map[string]string {
				return map[string]string{"Routes": routesText(lang, routes, exitNode)}
			})
	})
}

// validPrefixes : seulement des préfixes IP lisibles, écrits sous leur forme
// canonique (le texte vient de l'agent du client).
func validPrefixes(in []string) []string {
	out := make([]string, 0, len(in))
	for _, r := range in {
		if p, err := netip.ParsePrefix(strings.TrimSpace(r)); err == nil {
			out = append(out, p.Masked().String())
		}
	}
	return out
}

// routesText : « de rendre joignables les réseaux A et B, et de servir de
// nœud de sortie », dans la langue du destinataire.
func routesText(lang i18n.Locale, routes []string, exitNode bool) string {
	shown, more := routes, 0
	if len(shown) > bisonetRoutesShown {
		shown, more = routes[:bisonetRoutesShown], len(routes)-bisonetRoutesShown
	}
	list := strings.Join(shown, ", ")
	var parts []string
	if lang == i18n.EN {
		if len(routes) > 0 {
			nets := "the network " + list
			if len(routes) > 1 {
				nets = "the networks " + list
			}
			if more > 0 {
				nets += " and " + strconv.Itoa(more) + " more"
			}
			parts = append(parts, "to make "+nets+" reachable")
		}
		if exitNode {
			parts = append(parts, "to act as an exit node (the Internet traffic of other devices could go through it)")
		}
		return strings.Join(parts, ", and ")
	}
	if len(routes) > 0 {
		nets := "le réseau " + list
		if len(routes) > 1 {
			nets = "les réseaux " + list
		}
		if more > 0 {
			nets += " et " + strconv.Itoa(more) + " autres"
		}
		parts = append(parts, "de rendre joignables "+nets)
	}
	if exitNode {
		parts = append(parts, "de servir de nœud de sortie (le trafic Internet des autres appareils pourrait passer par lui)")
	}
	return strings.Join(parts, ", et ")
}

// byOrSomeone : l'adresse de la personne, sinon « un membre de l'organisation ».
func byOrSomeone(by string, lang i18n.Locale) string {
	if by == "" {
		return someoneInTheOrg[lang]
	}
	return by
}

// personLabel : adresse de la personne, sinon « un membre de l'organisation »
// (marqueur remplacé à la langue de chaque destinataire).
func (n *Notifier) personLabel(ctx context.Context, user uuid.UUID) string {
	if user == uuid.Nil || n.Store == nil {
		return ""
	}
	email, err := n.Store.UserEmail(ctx, user)
	if err != nil {
		return ""
	}
	return plainValue(email)
}

func (n *Notifier) deliverBisonet(ctx context.Context, org, subject uuid.UUID, kind string, every time.Duration,
	copies map[i18n.Locale]alertCopy, name, page string, vars func(i18n.Locale) map[string]string) {
	if n.Mail == nil || n.Store == nil || n.MeshURL == "" {
		return
	}
	claimed, err := n.Store.Claim(ctx, subject, kind, every)
	if err != nil || !claimed {
		if err != nil {
			n.log().Warnw("bisonet alert throttle check failed", "kind", kind, "subject", subject, zap.Error(err))
		}
		return
	}
	orgName, err := n.Store.OrgName(ctx, org)
	if err != nil {
		n.log().Warnw("bisonet alert organization lookup failed", "organization", org, zap.Error(err))
		return
	}
	link := strings.TrimRight(n.MeshURL, "/") + page
	if name != "" {
		name = plainValue(name)
	}
	// Webhooks de l'organisation : mêmes limites d'envoi (après la
	// réservation), même si chaque personne a coupé ses e-mails.
	if n.Webhooks != nil {
		n.Webhooks.SendOrg(ctx, org, kind, subject, name, plainValue(orgName), link, bisonetWebhookTexts(copies, plainValue(orgName), name, vars))
	}
	recipients, err := n.Store.OrgMembers(ctx, org)
	if err != nil {
		n.log().Warnw("bisonet alert recipients lookup failed", "kind", kind, "organization", org, zap.Error(err))
		return
	}
	recipients = n.withoutMuted(ctx, recipients, domain.CategoryBisonet)
	for _, r := range recipients {
		localized := make(map[i18n.Locale]alertCopy, len(copies))
		for lang, c := range copies {
			if vars != nil {
				var pairs []string
				for k, v := range vars(lang) {
					pairs = append(pairs, "{{."+k+"}}", v)
				}
				r := strings.NewReplacer(pairs...)
				c.Subject, c.Body = r.Replace(c.Subject), r.Replace(c.Body)
			}
			localized[lang] = c
		}
		unsub, oneClick := n.unsubscribeLinks(r.ID, domain.CategoryBisonet)
		msg, err := renderBranded(ctx, brandBisonet, localized, r, plainValue(orgName), name, link, bisonetOutro, unsub)
		msg.Unsubscribe = oneClick
		if err == nil {
			err = n.Mail.Send(ctx, msg)
		}
		if err != nil {
			n.log().Warnw("bisonet alert email failed", "kind", kind, "subject", subject, zap.Error(err))
		}
	}
}

// bisonetWebhookTexts : titre et texte par langue, variables posées.
func bisonetWebhookTexts(copies map[i18n.Locale]alertCopy, orgName, name string, vars func(i18n.Locale) map[string]string) map[i18n.Locale][2]string {
	filled := make(map[i18n.Locale]alertCopy, len(copies))
	for lang, c := range copies {
		if vars != nil {
			var pairs []string
			for k, v := range vars(lang) {
				pairs = append(pairs, "{{."+k+"}}", v)
			}
			r := strings.NewReplacer(pairs...)
			c.Subject, c.Body = r.Replace(c.Subject), r.Replace(c.Body)
		}
		filled[lang] = c
	}
	return webhookTexts(filled, orgName, name)
}

// Échéance de la clé d'un appareil (NodeKeyExpiring, NodeKeyExpired de
// Bisonet) : passé ce moment, l'appareil n'a plus de pairs.
const (
	KindBisonetKeyExpiring = "bisonet.key_expiring"
	KindBisonetKeyExpired  = "bisonet.key_expired"
	// BisonetKeyEvery : Bisonet ne publie qu'une fois par échéance ; ceci
	// garde d'un doublon rapproché.
	BisonetKeyEvery = 24 * time.Hour
)

var bisonetKeyExpiringCopies = pair(
	alertCopy{"La clé de « {{.Name}} » expire le {{.Date}}", "La clé d'un appareil va expirer",
		"La clé de l'appareil « {{.Name}} » du réseau Bisonet de l'organisation « {{.Project}} » expire le {{.Date}}. À ce moment, il ne joindra plus les autres appareils. Pour l'éviter, un propriétaire ou un éditeur peut lever l'échéance depuis la liste des appareils (conseillé pour un serveur).",
		"Voir les appareils"},
	alertCopy{"The key of \"{{.Name}}\" expires on {{.Date}}", "A device key is about to expire",
		"The key of the device \"{{.Name}}\" of the Bisonet network of organization \"{{.Project}}\" expires on {{.Date}}. From then on, it will no longer reach the other devices. To avoid this, an owner or editor can disable key expiry from the device list (recommended for a server).",
		"View devices"},
)

var bisonetKeyExpiredCopies = pair(
	alertCopy{"La clé de « {{.Name}} » a expiré", "Un appareil est coupé du réseau",
		"La clé de l'appareil « {{.Name}} » du réseau Bisonet de l'organisation « {{.Project}} » a expiré le {{.Date}} : il ne joint plus les autres appareils. Un propriétaire ou un éditeur peut lever l'échéance depuis la liste des appareils. Sinon, reconnectez-le avec une clé d'inscription de l'organisation (sudo bisonet up --force-reauth --auth-key-file <clé>) ou par une connexion de la personne qui l'a inscrit : il reste le même appareil, avec les mêmes adresses.",
		"Voir les appareils"},
	alertCopy{"The key of \"{{.Name}}\" expired", "A device was cut off from the network",
		"The key of the device \"{{.Name}}\" of the Bisonet network of organization \"{{.Project}}\" expired on {{.Date}}: it no longer reaches the other devices. An owner or editor can disable key expiry from the device list. Otherwise, reconnect it with an enrollment key of the organization (sudo bisonet up --force-reauth --auth-key-file <key>) or through a login by the person who enrolled it: it stays the same device, with the same addresses.",
		"View devices"},
)

// BisonetKeyExpiring : la clé de l'appareil expire bientôt (7 jours par défaut).
func (n *Notifier) BisonetKeyExpiring(ctx context.Context, org, node uuid.UUID, hostname string, expires time.Time) {
	n.bisonetKey(ctx, org, node, hostname, expires, KindBisonetKeyExpiring, bisonetKeyExpiringCopies)
}

// BisonetKeyExpired : la clé de l'appareil a expiré.
func (n *Notifier) BisonetKeyExpired(ctx context.Context, org, node uuid.UUID, hostname string, expires time.Time) {
	n.bisonetKey(ctx, org, node, hostname, expires, KindBisonetKeyExpired, bisonetKeyExpiredCopies)
}

func (n *Notifier) bisonetKey(ctx context.Context, org, node uuid.UUID, hostname string, expires time.Time, kind string,
	copies map[i18n.Locale]alertCopy) {
	if n == nil || expires.IsZero() {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, node, kind, BisonetKeyEvery, copies, hostname, pageBisonetDevices,
			func(lang i18n.Locale) map[string]string { return map[string]string{"Date": keyDate(lang, expires)} })
	})
}

// keyDate : « 19/12/2026 à 13:45 UTC » ou « Dec 19, 2026 at 13:45 UTC »
// (même forme que les alertes de clés d'API, avec l'heure).
func keyDate(lang i18n.Locale, t time.Time) string {
	if lang == i18n.EN {
		return t.UTC().Format("Jan 2, 2006 at 15:04") + " UTC"
	}
	return t.UTC().Format("02/01/2006 à 15:04") + " UTC"
}

// Appareil surveillé hors ligne, puis revenu (NodeOffline, NodeOnline de
// Bisonet, ADR 0029) : seulement les appareils portant une étiquette
// choisie par l'organisation.
const (
	KindBisonetOffline = "bisonet.node_offline"
	KindBisonetOnline  = "bisonet.node_online"
	// BisonetPresenceEvery : Bisonet publie une fois par passage, à
	// 2 minutes d'écart au moins ; une limite plus longue cacherait un vrai
	// changement d'état. Ceci garde seulement d'un doublon rapproché.
	BisonetPresenceEvery = time.Minute
)

var bisonetOfflineCopies = pair(
	alertCopy{"« {{.Name}} » est hors ligne", "Un appareil surveillé ne répond plus",
		"L'appareil « {{.Name}} » du réseau Bisonet de l'organisation « {{.Project}} » n'a plus donné de nouvelles depuis le {{.Date}}. Il est peut-être éteint, privé d'Internet, ou son agent Bisonet est arrêté. Vous recevrez un autre e-mail quand il reviendra.",
		"Voir les appareils"},
	alertCopy{"\"{{.Name}}\" is offline", "A watched device stopped responding",
		"The device \"{{.Name}}\" of the Bisonet network of organization \"{{.Project}}\" has not been heard from since {{.Date}}. It may be turned off, without Internet, or its Bisonet agent may be stopped. You will get another email when it comes back.",
		"View devices"},
)

var bisonetOnlineCopies = pair(
	alertCopy{"« {{.Name}} » est de nouveau en ligne", "Un appareil surveillé est revenu",
		"L'appareil « {{.Name}} » du réseau Bisonet de l'organisation « {{.Project}} » est de nouveau joignable, après {{.Duration}} sans nouvelles.",
		"Voir les appareils"},
	alertCopy{"\"{{.Name}}\" is back online", "A watched device is back",
		"The device \"{{.Name}}\" of the Bisonet network of organization \"{{.Project}}\" can be reached again, after {{.Duration}} without news.",
		"View devices"},
)

// BisonetNodeOffline : appareil surveillé muet depuis since (dernier contact).
func (n *Notifier) BisonetNodeOffline(ctx context.Context, org, node uuid.UUID, name string, since time.Time) {
	if n == nil || since.IsZero() {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, node, KindBisonetOffline, BisonetPresenceEvery, bisonetOfflineCopies, name, pageBisonetDevices,
			func(lang i18n.Locale) map[string]string { return map[string]string{"Date": keyDate(lang, since)} })
	})
}

// BisonetNodeOnline : appareil surveillé revenu après offline sans contact.
func (n *Notifier) BisonetNodeOnline(ctx context.Context, org, node uuid.UUID, name string, offline time.Duration) {
	if n == nil {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, node, KindBisonetOnline, BisonetPresenceEvery, bisonetOnlineCopies, name, pageBisonetDevices,
			func(lang i18n.Locale) map[string]string {
				return map[string]string{"Duration": durationText(lang, offline)}
			})
	})
}

// durationText : « 12 minutes », « 2 h 05 », « 3 jours » (ou en anglais),
// arrondi à la minute ; une minute au moins.
func durationText(lang i18n.Locale, d time.Duration) string {
	m := max(int64(d.Round(time.Minute)/time.Minute), 1)
	h, days := m/60, m/(60*24)
	switch {
	case days >= 2:
		if lang == i18n.EN {
			return strconv.FormatInt(days, 10) + " days"
		}
		return strconv.FormatInt(days, 10) + " jours"
	case h >= 1:
		if lang == i18n.EN {
			return strconv.FormatInt(h, 10) + " h " + twoDigits(m%60) + " min"
		}
		return strconv.FormatInt(h, 10) + " h " + twoDigits(m%60)
	case m == 1:
		return "1 minute"
	}
	return strconv.FormatInt(m, 10) + " minutes"
}

func twoDigits(v int64) string {
	if v < 10 {
		return "0" + strconv.FormatInt(v, 10)
	}
	return strconv.FormatInt(v, 10)
}

// Relais tenu par un appareil injoignable depuis Internet, puis de nouveau
// joignable (NodeRelayUnreachable, NodeRelayReachable de Bisonet, ADR 0015
// complément) : Bisonet publie une fois par panne, au second échec de suite.
const (
	KindBisonetRelayDown = "bisonet.relay_unreachable"
	KindBisonetRelayUp   = "bisonet.relay_reachable"
	// BisonetRelayEvery : garde seulement d'un doublon rapproché.
	BisonetRelayEvery = time.Minute
)

var bisonetRelayDownCopies = pair(
	alertCopy{"Le relais de « {{.Name}} » n'est plus joignable", "Un relais de votre réseau ne répond plus",
		"Le relais tenu par l'appareil « {{.Name}} » ({{.Endpoint}}) du réseau Bisonet de l'organisation « {{.Project}} » n'est plus joignable depuis Internet : Bisonet l'a vérifié deux fois de suite.{{.Reason}} Vérifiez que la machine est allumée et que les ports du relais sont toujours ouverts sur sa box ou son pare-feu. Vous recevrez un autre e-mail quand il sera de nouveau joignable.",
		"Voir les appareils"},
	alertCopy{"The relay of \"{{.Name}}\" is no longer reachable", "A relay of your network stopped responding",
		"The relay run by the device \"{{.Name}}\" ({{.Endpoint}}) of the Bisonet network of organization \"{{.Project}}\" can no longer be reached from the Internet: Bisonet checked it twice in a row.{{.Reason}} Check that the machine is on and that the relay ports are still open on its router or firewall. You will get another email when it can be reached again.",
		"View devices"},
)

var bisonetRelayUpCopies = pair(
	alertCopy{"Le relais de « {{.Name}} » est de nouveau joignable", "Un relais de votre réseau répond de nouveau",
		"Le relais tenu par l'appareil « {{.Name}} » ({{.Endpoint}}) du réseau Bisonet de l'organisation « {{.Project}} » est de nouveau joignable depuis Internet.",
		"Voir les appareils"},
	alertCopy{"The relay of \"{{.Name}}\" can be reached again", "A relay of your network responds again",
		"The relay run by the device \"{{.Name}}\" ({{.Endpoint}}) of the Bisonet network of organization \"{{.Project}}\" can be reached from the Internet again.",
		"View devices"},
)

// BisonetRelayUnreachable : le relais d'un appareil ne répond plus depuis
// Internet. reason : raison en anglais donnée par la vérification ;
// reasonFR : la même en français (vide : Bisonet antérieur à 8e2ebbc).
func (n *Notifier) BisonetRelayUnreachable(ctx context.Context, org, node uuid.UUID, hostname, endpoint, reason, reasonFR string) {
	if n == nil {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, node, KindBisonetRelayDown, BisonetRelayEvery, bisonetRelayDownCopies, hostname, pageBisonetDevices,
			func(lang i18n.Locale) map[string]string {
				r := reason
				if lang == i18n.FR && strings.TrimSpace(reasonFR) != "" {
					r = reasonFR
				}
				return map[string]string{"Endpoint": plainValue(endpoint), "Reason": relayReason(lang, r)}
			})
	})
}

// BisonetRelayReachable : le relais répond de nouveau.
func (n *Notifier) BisonetRelayReachable(ctx context.Context, org, node uuid.UUID, hostname, endpoint string) {
	if n == nil {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, node, KindBisonetRelayUp, BisonetRelayEvery, bisonetRelayUpCopies, hostname, pageBisonetDevices,
			func(lang i18n.Locale) map[string]string { return map[string]string{"Endpoint": plainValue(endpoint)} })
	})
}

// relayReason : « Raison donnée : … » (texte du control), ou rien ;
// 200 caractères au plus.
func relayReason(lang i18n.Locale, reason string) string {
	if strings.TrimSpace(reason) == "" {
		return ""
	}
	reason = plainValue(strings.TrimSpace(reason))
	if r := []rune(reason); len(r) > 200 {
		reason = string(r[:200]) + "…"
	}
	end := "."
	if strings.HasSuffix(reason, "…") || strings.HasSuffix(reason, ".") {
		end = ""
	}
	if lang == i18n.EN {
		return " Reason given: " + reason + end
	}
	return " Raison donnée : " + reason + end
}

// Certificat HTTPS d'une adresse publique qui finit bientôt, son
// renouvellement automatique échouant (PublicCertificateExpiring de
// Bisonet, ADR 0021 complément) : Bisonet publie une fois par certificat.
const (
	KindBisonetCertExpiring = "bisonet.public_cert_expiring"
	// BisonetCertEvery : par appareil ; garde d'un doublon, bien moins que
	// la durée d'un certificat renouvelé.
	BisonetCertEvery = 24 * time.Hour
)

var bisonetCertExpiringCopies = pair(
	alertCopy{"Le certificat de https://{{.PublicName}} expire dans {{.Days}}", "Le certificat d'une adresse publique va expirer",
		"Le certificat HTTPS de l'adresse publique https://{{.PublicName}}, servie par l'appareil « {{.Name}} » du réseau Bisonet de l'organisation « {{.Project}} », expire le {{.Date}} : son renouvellement automatique échoue depuis deux semaines.{{.Reason}} Vérifiez que l'appareil est en ligne et que l'adresse est toujours ouverte ; Bisonet réessaie seul. Sans renouvellement, les visiteurs verront une erreur de certificat.",
		"Voir les adresses publiques"},
	alertCopy{"The certificate of https://{{.PublicName}} expires in {{.Days}}", "The certificate of a public address is about to expire",
		"The HTTPS certificate of the public address https://{{.PublicName}}, served by the device \"{{.Name}}\" of the Bisonet network of organization \"{{.Project}}\", expires on {{.Date}}: its automatic renewal has been failing for two weeks.{{.Reason}} Check that the device is online and that the address is still open; Bisonet retries on its own. Without a renewal, visitors will see a certificate error.",
		"View public addresses"},
)

// BisonetPublicCertExpiring : le certificat HTTPS d'une adresse publique
// finit bientôt. certError : dernier échec du renouvellement, en anglais.
func (n *Notifier) BisonetPublicCertExpiring(ctx context.Context, org, node uuid.UUID, hostname, publicName string, notAfter time.Time,
	daysLeft int, certError string) {
	if n == nil || notAfter.IsZero() || publicName == "" {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, node, KindBisonetCertExpiring, BisonetCertEvery, bisonetCertExpiringCopies, hostname, pageBisonetPublic,
			func(lang i18n.Locale) map[string]string {
				return map[string]string{"PublicName": plainValue(publicName), "Days": daysText(lang, daysLeft),
					"Date": dateText(lang, notAfter), "Reason": certReason(lang, certError)}
			})
	})
}

// daysText : « 13 jours », « 1 jour », « moins d'un jour ».
func daysText(lang i18n.Locale, d int) string {
	switch {
	case d < 1 && lang == i18n.EN:
		return "less than a day"
	case d < 1:
		return "moins d'un jour"
	case d == 1 && lang == i18n.EN:
		return "1 day"
	case d == 1:
		return "1 jour"
	case lang == i18n.EN:
		return strconv.Itoa(d) + " days"
	}
	return strconv.Itoa(d) + " jours"
}

// dateText : date du jour en UTC, « 1 janvier 2027 » ou « January 1, 2027 ».
func dateText(lang i18n.Locale, t time.Time) string {
	t = t.UTC()
	if lang == i18n.EN {
		return t.Format("January 2, 2006")
	}
	months := [...]string{"janvier", "février", "mars", "avril", "mai", "juin", "juillet", "août", "septembre", "octobre", "novembre", "décembre"}
	return strconv.Itoa(t.Day()) + " " + months[t.Month()-1] + " " + strconv.Itoa(t.Year())
}

// certReason : « Dernière erreur : … » (texte de l'autorité de
// certification, en anglais), ou rien ; 200 caractères au plus.
func certReason(lang i18n.Locale, reason string) string {
	if strings.TrimSpace(reason) == "" {
		return ""
	}
	reason = plainValue(strings.TrimSpace(reason))
	if r := []rune(reason); len(r) > 200 {
		reason = string(r[:200]) + "…"
	}
	end := "."
	if strings.HasSuffix(reason, "…") || strings.HasSuffix(reason, ".") {
		end = ""
	}
	if lang == i18n.EN {
		return " Last error: " + reason + end
	}
	return " Dernière erreur : " + reason + end
}

// Bascule d'une route de sous-réseau vers un autre routeur (RouteFailover
// de Bisonet, ADR 0009 complément) et relais proposé par un appareil, à
// approuver (NodeRelayAdvertised, ADR 0015).
const (
	KindBisonetFailover     = "bisonet.route_failover"
	KindBisonetRelayPending = "bisonet.relay_pending"
	// BisonetFailoverEvery : par route ; un routeur qui va et vient, un
	// e-mail toutes les 10 minutes au plus.
	BisonetFailoverEvery = 10 * time.Minute
	// BisonetRelayPendingEvery : par appareil, comme les routes à approuver.
	BisonetRelayPendingEvery = time.Hour
)

var bisonetFailoverCopies = pair(
	alertCopy{"La route {{.Prefix}} passe maintenant par « {{.Name}} »", "Une route a changé de routeur",
		"Dans le réseau Bisonet de l'organisation « {{.Project}} », le réseau {{.Prefix}} est maintenant joint par l'appareil « {{.Name}} »{{.From}}. Les appareils qui l'utilisent ont suivi d'eux-mêmes. Vérifiez l'ancien routeur s'il ne devait pas s'arrêter.",
		"Voir les appareils"},
	alertCopy{"Route {{.Prefix}} now goes through \"{{.Name}}\"", "A route changed router",
		"In the Bisonet network of organization \"{{.Project}}\", the network {{.Prefix}} is now reached through the device \"{{.Name}}\"{{.From}}. The devices using it followed on their own. Check the previous router if it was not supposed to stop.",
		"View devices"},
)

var bisonetRelayPendingCopies = pair(
	alertCopy{"« {{.Name}} » propose de servir de relais", "Un relais attend votre approbation",
		"L'appareil « {{.Name}} » du réseau Bisonet de l'organisation « {{.Project}} » propose de servir de relais à vos autres appareils, à l'adresse {{.Endpoint}}. Aucun trafic ne passe par lui tant qu'un propriétaire ou un éditeur ne l'a pas approuvé (menu de l'appareil, « Relais »). Si vous ne l'attendiez pas, ne l'approuvez pas.",
		"Voir les appareils"},
	alertCopy{"\"{{.Name}}\" offers to act as a relay", "A relay is waiting for your approval",
		"The device \"{{.Name}}\" of the Bisonet network of organization \"{{.Project}}\" offers to act as a relay for your other devices, at {{.Endpoint}}. No traffic goes through it until an owner or editor approves it (device menu, \"Relay\"). If you did not expect this, do not approve it.",
		"View devices"},
)

// BisonetRouteFailover : la route prefix passe de from à to ; fromOnline :
// l'ancien routeur répondait encore. Un e-mail par route (sujet tiré de
// l'organisation et du préfixe).
func (n *Notifier) BisonetRouteFailover(ctx context.Context, org, node uuid.UUID, prefix, from, to string, fromOnline bool) {
	if n == nil {
		return
	}
	p, err := netip.ParsePrefix(strings.TrimSpace(prefix))
	if err != nil {
		return
	}
	prefix = p.Masked().String()
	subject := uuid.NewSHA1(org, []byte("route:"+prefix))
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, subject, KindBisonetFailover, BisonetFailoverEvery, bisonetFailoverCopies, to, pageBisonetDevices,
			func(lang i18n.Locale) map[string]string {
				return map[string]string{"Prefix": prefix, "From": failoverFrom(lang, from, fromOnline)}
			})
	})
}

// failoverFrom : « , à la place de « a », qui ne répondait plus » (ou
// « qui répondait encore »), dans la langue du destinataire ; rien sans nom.
func failoverFrom(lang i18n.Locale, from string, online bool) string {
	if strings.TrimSpace(from) == "" {
		return ""
	}
	from = plainValue(from)
	if lang == i18n.EN {
		if online {
			return ", instead of \"" + from + "\" (which was still answering)"
		}
		return ", instead of \"" + from + "\", which stopped answering"
	}
	if online {
		return ", à la place de « " + from + " » (qui répondait encore)"
	}
	return ", à la place de « " + from + " », qui ne répondait plus"
}

// BisonetRelayPending : un appareil propose de servir de relais, en attente
// d'approbation.
func (n *Notifier) BisonetRelayPending(ctx context.Context, org, node uuid.UUID, hostname, endpoint string) {
	if n == nil {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, node, KindBisonetRelayPending, BisonetRelayPendingEvery, bisonetRelayPendingCopies, hostname, pageBisonetDevices,
			func(lang i18n.Locale) map[string]string { return map[string]string{"Endpoint": plainValue(endpoint)} })
	})
}
