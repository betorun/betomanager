package alerts

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"

	"github.com/thekrauss/kubemanager/internal/middleware/security"
	"github.com/thekrauss/kubemanager/internal/modules/alerts/service"
)

// ── Webhooks d'une organisation (alertes Bisonet, ADR 0029 de Bisonet) ──

// OrgWebhooksPath : organisation visée.
type OrgWebhooksPath struct {
	OrganizationID string `path:"id" binding:"required" description:"ID de l'organisation"`
}

// OrgWebhookPath : webhook visé.
type OrgWebhookPath struct {
	OrganizationID string `path:"id" binding:"required" description:"ID de l'organisation"`
	WebhookID      string `path:"webhookID" binding:"required" description:"ID du webhook"`
}

// CreateOrgWebhookInput : organisation et webhook.
type CreateOrgWebhookInput struct {
	OrgWebhooksPath
	service.CreateOrgWebhookRequest
}

// OrgWebhookEventsInput : alertes envoyées par un webhook.
type OrgWebhookEventsInput struct {
	OrgWebhookPath
	Events []string `json:"events" description:"Alertes envoyées : node_pending, node_enrolled, node_offline, routes_pending, key_expiry, acl_updated, relay_unreachable, route_failover, relay_pending, public_cert_expiring ; vide : aucune (pause)"`
}

// OrgTelegramChatsInput : organisation et jeton du bot.
type OrgTelegramChatsInput struct {
	OrgWebhooksPath
	service.TelegramChatsRequest
}

func parseOrgIDs(org, webhook string) (uuid.UUID, uuid.UUID, error) {
	o, err := uuid.Parse(org)
	if err != nil {
		return uuid.Nil, uuid.Nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
	}
	if webhook == "" {
		return o, uuid.Nil, nil
	}
	w, err := uuid.Parse(webhook)
	if err != nil {
		return uuid.Nil, uuid.Nil, betoerrors.New(betoerrors.CodeNotFound, service.ErrWebhookNotFound.Error())
	}
	return o, w, nil
}

// ListOrgWebhooks : GET /organizations/:id/bisonet/alert-webhooks.
func (c *Controller) ListOrgWebhooks(ctx *gin.Context, in *OrgWebhooksPath) (*service.OrgWebhookList, error) {
	if err := c.webhooksReady(); err != nil {
		return nil, err
	}
	o, _, err := parseOrgIDs(in.OrganizationID, "")
	if err != nil {
		return nil, err
	}
	return c.Webhooks.ListOrg(ctx.Request.Context(), o)
}

// CreateOrgWebhook : POST /organizations/:id/bisonet/alert-webhooks.
func (c *Controller) CreateOrgWebhook(ctx *gin.Context, in *CreateOrgWebhookInput) (*service.CreatedWebhook, error) {
	if err := c.webhooksReady(); err != nil {
		return nil, err
	}
	o, _, err := parseOrgIDs(in.OrganizationID, "")
	if err != nil {
		return nil, err
	}
	by := ""
	if id, ok := security.InternalUserID(ctx); ok {
		by = "user:" + id.String()
	}
	out, err := c.Webhooks.CreateOrg(ctx.Request.Context(), o, by, in.CreateOrgWebhookRequest)
	return out, webhookError(err)
}

// SetOrgWebhookEvents : PUT /organizations/:id/bisonet/alert-webhooks/:webhookID/events.
func (c *Controller) SetOrgWebhookEvents(ctx *gin.Context, in *OrgWebhookEventsInput) (*service.Webhook, error) {
	if err := c.webhooksReady(); err != nil {
		return nil, err
	}
	o, w, err := parseOrgIDs(in.OrganizationID, in.WebhookID)
	if err != nil {
		return nil, err
	}
	out, err := c.Webhooks.SetOrgEvents(ctx.Request.Context(), o, w, in.Events)
	return out, webhookError(err)
}

// TestOrgWebhook : POST /organizations/:id/bisonet/alert-webhooks/:webhookID/test.
func (c *Controller) TestOrgWebhook(ctx *gin.Context, in *OrgWebhookPath) (*service.Webhook, error) {
	if err := c.webhooksReady(); err != nil {
		return nil, err
	}
	o, w, err := parseOrgIDs(in.OrganizationID, in.WebhookID)
	if err != nil {
		return nil, err
	}
	name := ""
	if c.OrgName != nil {
		name, _ = c.OrgName(ctx.Request.Context(), o)
	}
	out, err := c.Webhooks.TestOrg(ctx.Request.Context(), o, w, name, strings.TrimRight(c.MeshURL, "/")+"/app")
	return out, webhookError(err)
}

// DeleteOrgWebhook : DELETE /organizations/:id/bisonet/alert-webhooks/:webhookID.
func (c *Controller) DeleteOrgWebhook(ctx *gin.Context, in *OrgWebhookPath) error {
	if err := c.webhooksReady(); err != nil {
		return err
	}
	o, w, err := parseOrgIDs(in.OrganizationID, in.WebhookID)
	if err != nil {
		return err
	}
	return webhookError(c.Webhooks.DeleteOrg(ctx.Request.Context(), o, w))
}

// OrgTelegramChats : POST /organizations/:id/bisonet/alert-webhooks/telegram/chats.
func (c *Controller) OrgTelegramChats(ctx *gin.Context, in *OrgTelegramChatsInput) (*service.TelegramChats, error) {
	if err := c.webhooksReady(); err != nil {
		return nil, err
	}
	if _, _, err := parseOrgIDs(in.OrganizationID, ""); err != nil {
		return nil, err
	}
	out, err := c.Webhooks.TelegramChats(ctx.Request.Context(), in.BotToken)
	return out, webhookError(err)
}
