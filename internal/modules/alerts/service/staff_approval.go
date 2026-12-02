package service

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/modules/alerts/domain"
)

// Validation à deux (ADR 0021 §7.2) : les personnes qui peuvent approuver
// reçoivent la demande ; la personne qui a demandé reçoit la décision.

var staffApprovalRequestedCopies = pair(
	alertCopy{"Validation demandée par {{.Who}} : {{.Title}}", "Validation à deux",
		"{{.Who}} demande à faire ce geste : « {{.Title}} » sur {{.Resource}}.{{.Amount}} Motif : « {{.Reason}} ». " +
			"La demande vaut jusqu'au {{.Until}}. Vous pouvez l'approuver si vous détenez vous-même ce geste.",
		"Voir la demande"},
	alertCopy{"Approval requested by {{.Who}}: {{.Title}}", "Two-person approval",
		"{{.Who}} asks to perform this action: \"{{.Title}}\" on {{.Resource}}.{{.Amount}} Reason: \"{{.Reason}}\". " +
			"The request is valid until {{.Until}}. You can approve it if you hold this action yourself.",
		"View the request"})

var staffApprovalDecidedCopies = map[bool]map[i18n.Locale]alertCopy{
	true: pair(
		alertCopy{"Demande approuvée : {{.Title}}", "Demande approuvée",
			"Votre demande « {{.Title}} » a été approuvée{{.By}}.{{.Note}} Refaites le geste à l'identique avant le {{.Until}} : il passera une seule fois.",
			"Voir mes demandes"},
		alertCopy{"Request approved: {{.Title}}", "Request approved",
			"Your request \"{{.Title}}\" was approved{{.By}}.{{.Note}} Perform the same action again before {{.Until}}: it will go through once.",
			"View my requests"}),
	false: pair(
		alertCopy{"Demande refusée : {{.Title}}", "Demande refusée",
			"Votre demande « {{.Title}} » a été refusée{{.By}}.{{.Note}} Rien n'a été fait.",
			"Voir mes demandes"},
		alertCopy{"Request rejected: {{.Title}}", "Request rejected",
			"Your request \"{{.Title}}\" was rejected{{.By}}.{{.Note}} Nothing was done.",
			"View my requests"}),
}

var staffApprovalOutro = map[i18n.Locale]string{
	i18n.FR: "Vous recevez cet e-mail en tant que membre de l'équipe Bisorun.",
	i18n.EN: "You receive this email as a member of the Bisorun team.",
}

func quoted(lang i18n.Locale, label, s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return ""
	}
	if lang == i18n.EN {
		return " " + label + ": \"" + plainValue(s) + "\"."
	}
	return " " + label + " : « " + plainValue(s) + " »."
}

func (n *Notifier) sendStaff(ctx context.Context, email, kind string, copies map[i18n.Locale]alertCopy, link string) {
	to := domain.Recipient{Email: email}
	n.run(ctx, func(ctx context.Context) {
		if n.Mail == nil {
			return
		}
		msg, err := renderWith(ctx, copies, to, "", "", link, staffApprovalOutro)
		if err == nil {
			err = n.Mail.Send(ctx, msg)
		}
		if err != nil {
			n.log().Warnw("staff approval email failed", "kind", kind, "error", err)
		}
	})
}

// StaffApprovalRequested : e-mail à une personne qui peut approuver.
func (n *Notifier) StaffApprovalRequested(ctx context.Context, email, who, title, resource, reason string, amount *int64, currency string, until time.Time, link string) {
	if n == nil {
		return
	}
	copies := make(map[i18n.Locale]alertCopy, 2)
	for lang, c := range staffApprovalRequestedCopies {
		amt := ""
		if amount != nil {
			label := "Montant"
			if lang == i18n.EN {
				label = "Amount"
			}
			amt = quoted(lang, label, strconv.FormatInt(*amount, 10)+" "+currency)
		}
		r := strings.NewReplacer("{{.Who}}", plainValue(who), "{{.Title}}", plainValue(title), "{{.Resource}}", plainValue(resource),
			"{{.Amount}}", amt, "{{.Reason}}", plainValue(reason), "{{.Until}}", whenText(lang, until))
		c.Subject, c.Body = r.Replace(c.Subject), r.Replace(c.Body)
		copies[lang] = c
	}
	n.sendStaff(ctx, email, "approval_requested", copies, link)
}

// StaffApprovalDecided : e-mail à la personne qui a demandé.
func (n *Notifier) StaffApprovalDecided(ctx context.Context, email, title string, approved bool, by, note string, until time.Time, link string) {
	if n == nil {
		return
	}
	copies := make(map[i18n.Locale]alertCopy, 2)
	for lang, c := range staffApprovalDecidedCopies[approved] {
		label := "Note"
		r := strings.NewReplacer("{{.Title}}", plainValue(title), "{{.By}}", byText(lang, by),
			"{{.Note}}", quoted(lang, label, note), "{{.Until}}", whenText(lang, until))
		c.Subject, c.Body = r.Replace(c.Subject), r.Replace(c.Body)
		copies[lang] = c
	}
	n.sendStaff(ctx, email, "approval_decided", copies, link)
}
