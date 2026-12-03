package service

// Destinataires des e-mails de facturation d'une organisation (ADR 0022,
// lot C) : owners et administrateurs facturation, plus les contacts externes
// confirmés, chacun avec un lien d'arrêt signé.

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/infrastructure/mail"
	"github.com/thekrauss/kubemanager/internal/modules/alerts/domain"
	billingDomain "github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

var billingMemberOutro = map[i18n.Locale]string{
	i18n.FR: "Vous recevez cet e-mail parce que vous êtes propriétaire de cette organisation ou administrateur de sa facturation.",
	i18n.EN: "You receive this email because you own this organization or manage its billing.",
}

var billingContactOutro = map[i18n.Locale]string{
	i18n.FR: "Vous recevez cet e-mail parce que cette adresse est un contact de facturation de cette organisation sur Bisorun.",
	i18n.EN: "You receive this email because this address is a billing contact of this organization on Bisorun.",
}

var contactStopText = map[i18n.Locale]string{
	i18n.FR: "Ne plus recevoir les e-mails de facturation de cette organisation",
	i18n.EN: "Stop receiving this organization's billing emails",
}

// contactStopLinks : page de la console et URL « un clic » de l'API.
func (n *Notifier) contactStopLinks(contact uuid.UUID) (page, oneClick string) {
	if len(n.ContactKey) == 0 {
		return "", ""
	}
	tok := url.QueryEscape(billingDomain.ContactStopToken(n.ContactKey, contact))
	page = strings.TrimRight(n.ConsoleURL, "/") + "/billing-contact?action=stop&token=" + tok
	if n.APIURL != "" {
		oneClick = strings.TrimRight(n.APIURL, "/") + "/billing/contacts/stop?token=" + tok
	}
	return page, oneClick
}

// sendBilling : un e-mail de facturation de l'organisation à chacun.
// what : nature de l'e-mail, pour le journal.
func (n *Notifier) sendBilling(ctx context.Context, org uuid.UUID, copies map[i18n.Locale]alertCopy, value, what string) {
	members, err := n.Store.BillingRecipients(ctx, org)
	if err != nil {
		n.log().Warnw(what+" recipients lookup failed", "organization", org, zap.Error(err))
		return
	}
	contacts, err := n.Store.BillingContacts(ctx, org)
	if err != nil {
		// Les membres sont prévenus quand même.
		n.log().Warnw(what+" contacts lookup failed", "organization", org, zap.Error(err))
		contacts = nil
	}
	name, err := n.Store.OrgName(ctx, org)
	if err != nil {
		n.log().Warnw(what+" organization lookup failed", "organization", org, zap.Error(err))
		return
	}
	link := strings.TrimRight(n.ConsoleURL, "/") + pageBilling
	seen := map[string]bool{}
	send := func(r domain.Recipient, msg mail.Message, err error) {
		if err == nil {
			err = n.Mail.Send(ctx, msg)
		}
		if err != nil {
			n.log().Warnw(what+" email failed", "organization", org, zap.Error(err))
		}
	}
	for _, r := range members {
		seen[strings.ToLower(r.Email)] = true
		msg, err := renderWith(ctx, copies, r, name, value, link, billingMemberOutro)
		send(r, msg, err)
	}
	for _, r := range contacts {
		if seen[strings.ToLower(r.Email)] {
			continue
		}
		page, oneClick := n.contactStopLinks(r.ID)
		msg, err := renderFull(ctx, copies, r, name, value, link, billingContactOutro, page)
		if err == nil && page != "" {
			// Libellé propre aux contacts (pas « ce type d'alertes »).
			msg = relabelStop(msg, r.Locale)
		}
		msg.Unsubscribe = oneClick
		send(r, msg, err)
	}
}

// relabelStop : libellé du lien d'arrêt d'un contact externe.
func relabelStop(msg mail.Message, locale string) mail.Message {
	from, to := unsubscribeText[i18n.FR], contactStopText[i18n.FR]
	if locale == "en" {
		from, to = unsubscribeText[i18n.EN], contactStopText[i18n.EN]
	}
	msg.Text = strings.ReplaceAll(msg.Text, from, to)
	msg.HTML = strings.ReplaceAll(msg.HTML, from, to)
	return msg
}

var contactInviteCopies = map[i18n.Locale]struct{ Subject, Title, Body, Button, Outro string }{
	i18n.FR: {
		Subject: "Confirmez : contact de facturation de « %s »", Title: "Recevoir les e-mails de facturation ?",
		Body:   "Quelqu'un de l'organisation « %s » sur Bisorun a ajouté cette adresse à ses contacts de facturation : alertes de solde, factures en retard, avis avant suppression des données. Rien ne sera envoyé sans votre confirmation.",
		Button: "Confirmer l'adresse",
		Outro:  "Ce n'est pas vous ? Ignorez cet e-mail : l'adresse ne recevra rien. Le lien est valable 7 jours.",
	},
	i18n.EN: {
		Subject: "Confirm: billing contact of \"%s\"", Title: "Receive billing emails?",
		Body:   "Someone from organization \"%s\" on Bisorun added this address to its billing contacts: balance alerts, overdue invoices, notices before data deletion. Nothing will be sent without your confirmation.",
		Button: "Confirm the address",
		Outro:  "Not you? Ignore this email: the address will receive nothing. The link is valid for 7 days.",
	},
}

// ContactInvite : lien de confirmation d'un contact de facturation (envoyé
// dans l'appel : l'organisation sait aussitôt s'il est parti).
func (n *Notifier) ContactInvite(ctx context.Context, org uuid.UUID, email, locale, link string) error {
	if n == nil || n.Mail == nil || n.Store == nil {
		return fmt.Errorf("mail not configured")
	}
	name, err := n.Store.OrgName(ctx, org)
	if err != nil {
		return err
	}
	l := i18n.FR
	if locale == "en" {
		l = i18n.EN
	}
	c := contactInviteCopies[l]
	msg, err := renderEmail(l, email, fmt.Sprintf(c.Subject, name), c.Title, fmt.Sprintf(c.Body, name), c.Button, link, c.Outro, "", "")
	if err != nil {
		return err
	}
	return n.Mail.Send(ctx, msg)
}
