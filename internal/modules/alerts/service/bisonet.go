package service

import (
	"context"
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

	BisonetPendingEvery  = 24 * time.Hour
	BisonetEnrolledEvery = 30 * 24 * time.Hour
	// BisonetPolicyEvery : plusieurs enregistrements d'affilée, un seul e-mail.
	BisonetPolicyEvery = 10 * time.Minute

	pageBisonetDevices = "/app"
	pageBisonetAccess  = "/app/access"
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
		n.deliverBisonet(ctx, org, node, KindBisonetEnrolled, BisonetEnrolledEvery, bisonetEnrolledCopies, hostname, pageBisonetDevices,
			map[string]string{"By": n.personLabel(ctx, by)})
	})
}

// BisonetPolicyUpdated : nouvelle version des règles d'accès.
func (n *Notifier) BisonetPolicyUpdated(ctx context.Context, org uuid.UUID, version int64, by uuid.UUID) {
	if n == nil {
		return
	}
	n.run(ctx, func(ctx context.Context) {
		n.deliverBisonet(ctx, org, org, KindBisonetPolicy, BisonetPolicyEvery, bisonetPolicyCopies, "", pageBisonetAccess,
			map[string]string{"By": n.personLabel(ctx, by), "Version": strconv.FormatInt(version, 10)})
	})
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
	copies map[i18n.Locale]alertCopy, name, page string, vars map[string]string) {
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
	recipients, err := n.Store.OrgMembers(ctx, org)
	if err != nil {
		n.log().Warnw("bisonet alert recipients lookup failed", "kind", kind, "organization", org, zap.Error(err))
		return
	}
	orgName, err := n.Store.OrgName(ctx, org)
	if err != nil {
		n.log().Warnw("bisonet alert organization lookup failed", "organization", org, zap.Error(err))
		return
	}
	recipients = n.withoutMuted(ctx, recipients, domain.CategoryBisonet)
	link := strings.TrimRight(n.MeshURL, "/") + page
	if name != "" {
		name = plainValue(name)
	}
	for _, r := range recipients {
		localized := make(map[i18n.Locale]alertCopy, len(copies))
		for lang, c := range copies {
			by := vars["By"]
			if by == "" {
				by = someoneInTheOrg[lang]
			}
			rep := strings.NewReplacer("{{.By}}", by, "{{.Version}}", vars["Version"])
			c.Subject, c.Body = rep.Replace(c.Subject), rep.Replace(c.Body)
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
