package service

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
)

// Revue des accès de l'équipe (ADR 0021 §7.4) : la liste des accès à
// confirmer part 14 jours avant l'échéance ; un accès échu ou retiré est
// signalé.

// StaffReviewItem : un accès à confirmer, pour l'e-mail.
type StaffReviewItem struct {
	Who      string // adresse de la personne ou nom de l'équipe
	Role     string // titre du rôle
	Resource string
	Due      time.Time
	Dormant  bool
}

const staffReviewListMax = 10

var staffReviewsDueCopies = pair(
	alertCopy{"Revue des accès : {{.Count}} accès à confirmer", "Revue des accès de l'équipe",
		"Ces accès arrivent à échéance : {{.List}}{{.More}} Confirmez ceux qui servent encore et retirez les autres ; sans décision, ils seront retirés à l'échéance.",
		"Ouvrir la revue"},
	alertCopy{"Access review: {{.Count}} access(es) to confirm", "Team access review",
		"These accesses are coming due: {{.List}}{{.More}} Confirm those still needed and remove the others; without a decision, they will be removed when due.",
		"Open the review"})

var staffAccessLapsedCopies = map[bool]map[i18n.Locale]alertCopy{
	true: pair(
		alertCopy{"Accès retiré faute de revue : {{.Who}}", "Accès retiré",
			"L'accès « {{.Role}} » sur {{.Resource}} de {{.Who}} n'a pas été confirmé à temps : il a été retiré. Il peut être redonné depuis le back-office.",
			"Ouvrir la revue"},
		alertCopy{"Access removed without review: {{.Who}}", "Access removed",
			"The access \"{{.Role}}\" on {{.Resource}} of {{.Who}} was not confirmed in time: it was removed. It can be given again from the back office.",
			"Open the review"}),
	false: pair(
		alertCopy{"Accès échu sans revue : {{.Who}}", "Accès échu",
			"L'accès « {{.Role}} » sur {{.Resource}} de {{.Who}} n'a pas été confirmé à temps. Il est gardé pour l'instant (revue en mode avertissement) : confirmez-le ou retirez-le.",
			"Ouvrir la revue"},
		alertCopy{"Access overdue for review: {{.Who}}", "Access overdue",
			"The access \"{{.Role}}\" on {{.Resource}} of {{.Who}} was not confirmed in time. It is kept for now (review in warning mode): confirm or remove it.",
			"Open the review"}),
}

var staffAccessRevokedCopies = pair(
	alertCopy{"Accès retiré : {{.Role}}", "Accès retiré lors de la revue",
		"Votre accès « {{.Role}} » sur {{.Resource}} a été retiré lors de la revue des accès{{.By}}.{{.Note}}",
		"Voir mes accès"},
	alertCopy{"Access removed: {{.Role}}", "Access removed during the review",
		"Your access \"{{.Role}}\" on {{.Resource}} was removed during the access review{{.By}}.{{.Note}}",
		"View my access"})

func dayText(lang i18n.Locale, at time.Time) string {
	if lang == i18n.EN {
		return at.UTC().Format("2006-01-02")
	}
	return at.UTC().Format("02/01/2006")
}

func reviewLine(lang i18n.Locale, it StaffReviewItem) string {
	on, before, dormant := " sur ", ", avant le ", " (inutilisé depuis 90 jours)"
	open, closing := "« ", " »"
	if lang == i18n.EN {
		on, before, dormant = " on ", ", before ", " (unused for 90 days)"
		open, closing = "\"", "\""
	}
	s := plainValue(it.Who) + " — " + open + plainValue(it.Role) + closing + on + plainValue(it.Resource) + before + dayText(lang, it.Due)
	if it.Dormant {
		s += dormant
	}
	return s
}

// StaffReviewsDue : liste des accès à confirmer, à un responsable de la revue.
func (n *Notifier) StaffReviewsDue(ctx context.Context, email string, items []StaffReviewItem, link string) {
	if n == nil || len(items) == 0 {
		return
	}
	copies := make(map[i18n.Locale]alertCopy, 2)
	for lang, c := range staffReviewsDueCopies {
		shown := items
		more := ""
		if len(shown) > staffReviewListMax {
			shown = shown[:staffReviewListMax]
			if lang == i18n.EN {
				more = " and " + strconv.Itoa(len(items)-staffReviewListMax) + " more."
			} else {
				more = " et " + strconv.Itoa(len(items)-staffReviewListMax) + " autres."
			}
		}
		lines := make([]string, 0, len(shown))
		for _, it := range shown {
			lines = append(lines, reviewLine(lang, it))
		}
		list := strings.Join(lines, " ; ")
		if more == "" {
			list += "."
		}
		r := strings.NewReplacer("{{.Count}}", strconv.Itoa(len(items)), "{{.List}}", list, "{{.More}}", more)
		c.Subject, c.Body = r.Replace(c.Subject), r.Replace(c.Body)
		copies[lang] = c
	}
	n.sendStaff(ctx, email, "access_reviews_due", copies, link)
}

// StaffAccessLapsed : accès échu sans décision (retiré ou signalé).
func (n *Notifier) StaffAccessLapsed(ctx context.Context, email string, it StaffReviewItem, removed bool, link string) {
	if n == nil {
		return
	}
	copies := make(map[i18n.Locale]alertCopy, 2)
	for lang, c := range staffAccessLapsedCopies[removed] {
		r := strings.NewReplacer("{{.Who}}", plainValue(it.Who), "{{.Role}}", plainValue(it.Role), "{{.Resource}}", plainValue(it.Resource))
		c.Subject, c.Body = r.Replace(c.Subject), r.Replace(c.Body)
		copies[lang] = c
	}
	n.sendStaff(ctx, email, "access_lapsed", copies, link)
}

// StaffAccessRevoked : à la personne dont l'accès a été retiré par la revue.
func (n *Notifier) StaffAccessRevoked(ctx context.Context, email, role, resource, by, note, link string) {
	if n == nil {
		return
	}
	copies := make(map[i18n.Locale]alertCopy, 2)
	for lang, c := range staffAccessRevokedCopies {
		r := strings.NewReplacer("{{.Role}}", plainValue(role), "{{.Resource}}", plainValue(resource), "{{.By}}", byText(lang, by),
			"{{.Note}}", quoted(lang, "Note", note))
		c.Subject, c.Body = r.Replace(c.Subject), r.Replace(c.Body)
		copies[lang] = c
	}
	n.sendStaff(ctx, email, "access_revoked", copies, link)
}
