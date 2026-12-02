package service

import (
	"context"
	"strings"
	"time"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/modules/alerts/domain"
)

// Élévation activée (ADR 0021 §7.1) : les propriétaires de la plateforme
// sont prévenus de chaque élévation, avec le motif et la fin prévue.

var staffElevationCopies = pair(
	alertCopy{"Élévation activée par {{.Who}}", "Élévation activée",
		"{{.Who}} a activé une élévation sur {{.Resource}} jusqu'au {{.Until}}. Motif : « {{.Reason}} ».{{.Ticket}} Gestes déverrouillés : {{.Perms}}.",
		"Voir la personne"},
	alertCopy{"Elevation activated by {{.Who}}", "Elevation activated",
		"{{.Who}} activated an elevation on {{.Resource}} until {{.Until}}. Reason: \"{{.Reason}}\".{{.Ticket}} Unlocked actions: {{.Perms}}.",
		"View the person"})

var staffElevationOutro = map[i18n.Locale]string{
	i18n.FR: "Vous recevez cet e-mail en tant que propriétaire de la plateforme Bisorun.",
	i18n.EN: "You receive this email as an owner of the Bisorun platform.",
}

// StaffElevation : e-mail à un propriétaire ; link : fiche de la personne.
func (n *Notifier) StaffElevation(ctx context.Context, email, who, resource string, perms []string, reason, ticket string, until time.Time, link string) {
	if n == nil {
		return
	}
	copies := make(map[i18n.Locale]alertCopy, 2)
	for lang, c := range staffElevationCopies {
		t := ""
		if ticket = strings.TrimSpace(ticket); ticket != "" {
			t = " Ticket : " + plainValue(ticket) + "."
			if lang == i18n.EN {
				t = " Ticket: " + plainValue(ticket) + "."
			}
		}
		r := strings.NewReplacer("{{.Who}}", plainValue(who), "{{.Resource}}", plainValue(resource),
			"{{.Until}}", whenText(lang, until), "{{.Reason}}", plainValue(reason), "{{.Ticket}}", t,
			"{{.Perms}}", rolesText(lang, perms))
		c.Subject, c.Body = r.Replace(c.Subject), r.Replace(c.Body)
		copies[lang] = c
	}
	to := domain.Recipient{Email: email}
	n.run(ctx, func(ctx context.Context) {
		if n.Mail == nil {
			return
		}
		msg, err := renderWith(ctx, copies, to, "", "", link, staffElevationOutro)
		if err == nil {
			err = n.Mail.Send(ctx, msg)
		}
		if err != nil {
			n.log().Warnw("staff elevation email failed", "error", err)
		}
	})
}
