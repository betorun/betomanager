package service

import (
	"context"
	"strings"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/modules/alerts/domain"
)

// Invitation dans l'équipe Bisorun (ADR 0021 §8) : lien valable 72 h vers
// la console de l'équipe. Le jeton est dans le fragment de l'adresse
// (#…) : il n'est envoyé à aucun serveur ni gardé dans un journal d'accès.

var staffInviteCopies = pair(
	alertCopy{"Invitation dans l'équipe Bisorun", "Rejoindre l'équipe",
		"Vous êtes invité à rejoindre l'équipe d'exploitation de Bisorun{{.By}}. Rôles proposés : {{.Roles}}.{{.Note}} " +
			"Le lien vaut 72 heures. Connectez-vous avec le compte de cette adresse ; un second facteur vous sera demandé.",
		"Accepter l'invitation"},
	alertCopy{"Invitation to the Bisorun team", "Join the team",
		"You are invited to join the Bisorun operations team{{.By}}. Proposed roles: {{.Roles}}.{{.Note}} " +
			"The link is valid for 72 hours. Sign in with the account of this address; a second factor will be required.",
		"Accept the invitation"})

var staffOutro = map[i18n.Locale]string{
	i18n.FR: "Si vous n'attendiez pas cette invitation, ignorez cet e-mail : rien ne se passe sans vous.",
	i18n.EN: "If you did not expect this invitation, ignore this email: nothing happens without you.",
}

// StaffInvitation : e-mail d'invitation ; link : adresse complète du lien.
func (n *Notifier) StaffInvitation(ctx context.Context, email string, roles []string, note, by, link string) {
	if n == nil {
		return
	}
	copies := make(map[i18n.Locale]alertCopy, 2)
	for lang, c := range staffInviteCopies {
		quoted := ""
		if note = strings.TrimSpace(note); note != "" {
			quoted = " « " + plainValue(note) + " »"
			if lang == i18n.EN {
				quoted = " \"" + plainValue(note) + "\""
			}
		}
		c.Body = strings.NewReplacer("{{.Roles}}", rolesText(lang, roles), "{{.By}}", byText(lang, by),
			"{{.Note}}", quoted).Replace(c.Body)
		copies[lang] = c
	}
	to := domain.Recipient{Email: email}
	n.run(ctx, func(ctx context.Context) {
		if n.Mail == nil {
			return
		}
		msg, err := renderWith(ctx, copies, to, "", "", link, staffOutro)
		if err == nil {
			err = n.Mail.Send(ctx, msg)
		}
		if err != nil {
			n.log().Warnw("staff invitation email failed", "error", err)
		}
	})
}
