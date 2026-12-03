// Package billing : API de la facturation (docs/adr/0012-facturation.md).
// Phase 2 : coût estimé d'une organisation et grille de prix ; rien n'est
// débité.
package billing

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/loopfz/gadgeto/tonic"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"

	"github.com/thekrauss/kubemanager/internal/middleware/security"
	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
	"github.com/thekrauss/kubemanager/internal/modules/billing/service"
	"github.com/thekrauss/kubemanager/internal/modules/billing/xykpay"
)

// Controller : routes de la facturation.
type Controller struct {
	Service *service.Service
}

// Estimate : coût estimé d'une organisation pour un mois.
func (h *Controller) Estimate(c *gin.Context, in *domain.EstimateRequest) (*domain.Estimate, error) {
	org, err := uuid.Parse(in.OrganizationID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
	}
	return h.Service.Estimate(c.Request.Context(), org, in.Month)
}

// Catalog : grille de prix d'une monnaie.
func (h *Controller) Catalog(c *gin.Context, in *domain.CatalogRequest) (*domain.CatalogView, error) {
	return h.Service.Catalog(c.Request.Context(), in.Currency)
}

// Catalogs : grilles en vigueur (équipe de la plateforme).
func (h *Controller) Catalogs(c *gin.Context) (*domain.CatalogsResponse, error) {
	return h.Service.Catalogs(c.Request.Context())
}

// UpdateCatalog : nouvelle version de la grille d'une monnaie (équipe de la
// plateforme).
func (h *Controller) UpdateCatalog(c *gin.Context, in *domain.CatalogUpdate) (*domain.CatalogView, error) {
	return h.Service.UpdateCatalog(c.Request.Context(), *in, principal(c))
}

func parseOrg(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
	}
	return id, nil
}

func principal(c *gin.Context) string {
	if p, ok := security.PrincipalFromContext(c); ok {
		return string(p)
	}
	return ""
}

// ── Wallet ──────────────────────────────────────────────────────────────

// Wallet : solde de l'organisation.
func (h *Controller) Wallet(c *gin.Context, in *domain.OrgPath) (*domain.Wallet, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.Wallet(c.Request.Context(), org)
}

// Transactions : historique des mouvements.
func (h *Controller) Transactions(c *gin.Context, in *domain.TransactionsRequest) (*domain.TransactionsResponse, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.Transactions(c.Request.Context(), org, in.Before, in.Limit)
}

// CreateTopup : recharge par mobile money.
func (h *Controller) CreateTopup(c *gin.Context, in *domain.TopupRequest) (*domain.TopupView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.CreateTopup(c.Request.Context(), org, *in, principal(c))
}

// Topups : recharges récentes.
func (h *Controller) Topups(c *gin.Context, in *domain.OrgPath) (*domain.TopupsResponse, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.Topups(c.Request.Context(), org)
}

// Topup : une recharge (relue chez XYKPay si elle attend).
func (h *Controller) Topup(c *gin.Context, in *domain.TopupPath) (*domain.TopupView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(in.TopupID)
	if err != nil {
		return nil, domain.ErrTopupNotFound
	}
	return h.Service.Topup(c.Request.Context(), org, id)
}

// Webhook : signal de XYKPay (corps brut, signature vérifiée).
func (h *Controller) Webhook(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": "INVALID_INPUT", "message": "unreadable body"})
		return
	}
	switch err := h.Service.HandleWebhook(c.Request.Context(), c.GetHeader(xykpay.SignatureHeader), body); {
	case err == nil:
		c.Status(http.StatusNoContent)
	case errors.Is(err, domain.ErrBadWebhook):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": "INVALID_SIGNATURE", "message": "invalid signature"})
	case errors.Is(err, domain.ErrPaymentsDisabled):
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "PAYMENTS_DISABLED", "message": "payments are not configured"})
	default:
		// XYKPay relivrera ; le worker relit aussi les recharges en attente.
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "UNAVAILABLE", "message": "try again later"})
	}
}

// ── Administration ──────────────────────────────────────────────────────

// AdminOrgs : recherche d'organisations.
func (h *Controller) AdminOrgs(c *gin.Context, in *domain.AdminOrgsRequest) (*domain.OrgsResponse, error) {
	return h.Service.Orgs(c.Request.Context(), in.Query, in.Limit)
}

// AdminOrg : fiche d'une organisation.
func (h *Controller) AdminOrg(c *gin.Context, in *domain.AdminOrgPath) (*domain.OrgDetail, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.Org(c.Request.Context(), org)
}

// AdminCredit : offrir un crédit.
func (h *Controller) AdminCredit(c *gin.Context, in *domain.CreditRequest) (*domain.Wallet, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.GrantCredit(c.Request.Context(), org, *in, principal(c))
}

// AdminAdjust : corriger l'argent d'un client.
func (h *Controller) AdminAdjust(c *gin.Context, in *domain.AdjustmentRequest) (*domain.Wallet, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.Adjust(c.Request.Context(), org, *in, principal(c))
}

// AdminCharging : activer ou suspendre la facturation réelle.
func (h *Controller) AdminCharging(c *gin.Context, in *domain.ChargingRequest) (*domain.Wallet, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.SetCharging(c.Request.Context(), org, in.Enabled, principal(c))
}

// AdminRevenue : recettes.
func (h *Controller) AdminRevenue(c *gin.Context, in *domain.RevenueRequest) (*domain.RevenueResponse, error) {
	return h.Service.Revenue(c.Request.Context(), in.Days)
}

// ── Phase 4 ─────────────────────────────────────────────────────────────

// Profile : informations portées sur les factures.
func (h *Controller) Profile(c *gin.Context, in *domain.OrgPath) (*domain.Profile, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.Profile(c.Request.Context(), org)
}

// SetProfile : modifie les informations de facturation.
func (h *Controller) SetProfile(c *gin.Context, in *domain.ProfileRequest) (*domain.Profile, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.SetProfile(c.Request.Context(), org, *in)
}

// Documents : factures et reçus.
func (h *Controller) Documents(c *gin.Context, in *domain.OrgPath) (*domain.DocumentsResponse, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.Documents(c.Request.Context(), org)
}

// DocumentPDF : le PDF archivé (application/pdf).
func (h *Controller) DocumentPDF(c *gin.Context, in *domain.DocumentPath) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": "INVALID_INPUT", "message": "invalid organization id"})
		return
	}
	id, err := uuid.Parse(in.DocumentID)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"code": "NOT_FOUND", "message": "document not found"})
		return
	}
	d, err := h.Service.DocumentPDF(c.Request.Context(), org, id)
	if errors.Is(err, domain.ErrDocumentNotFound) {
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"code": "NOT_FOUND", "message": "document not found"})
		return
	}
	if err != nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "UNAVAILABLE", "message": "try again later"})
		return
	}
	c.Header("Content-Disposition", `attachment; filename="`+d.Number+`.pdf"`)
	c.Header("Cache-Control", "private, max-age=3600")
	c.Data(http.StatusOK, "application/pdf", d.PDF)
}

func parseProject(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid project id")
	}
	return id, nil
}

// Budget : budget mensuel d'un projet.
func (h *Controller) Budget(c *gin.Context, in *domain.ProjectPath) (*domain.Budget, error) {
	project, err := parseProject(in.ProjectID)
	if err != nil {
		return nil, err
	}
	return h.Service.Budget(c.Request.Context(), project)
}

// SetBudget : fixe ou retire le budget d'un projet.
func (h *Controller) SetBudget(c *gin.Context, in *domain.BudgetRequest) (*domain.Budget, error) {
	project, err := parseProject(in.ProjectID)
	if err != nil {
		return nil, err
	}
	return h.Service.SetBudget(c.Request.Context(), project, *in, principal(c))
}

// ── Plans ───────────────────────────────────────────────────────────────

// PublicPlans : plans proposés (page Tarifs).
func (h *Controller) PublicPlans(c *gin.Context, in *domain.PlansRequest) (*domain.PlansResponse, error) {
	return h.Service.PublicPlans(c.Request.Context(), in.Currency)
}

// OrgPlan : plan de l'organisation et plans proposés.
func (h *Controller) OrgPlan(c *gin.Context, in *domain.OrgPath) (*domain.OrgPlan, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.OrgPlan(c.Request.Context(), org)
}

// ChangePlan : le client change de plan.
func (h *Controller) ChangePlan(c *gin.Context, in *domain.ChangePlanRequest) (*domain.OrgPlan, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.ChangePlan(c.Request.Context(), org, in.Plan, principal(c), false)
}

// AdminChangePlan : l'équipe attribue un plan (y compris non public, sans
// facturation active).
func (h *Controller) AdminChangePlan(c *gin.Context, in *domain.ChangePlanRequest) (*domain.OrgPlan, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.ChangePlan(c.Request.Context(), org, in.Plan, principal(c), true)
}

// AdminPlans : tous les plans.
func (h *Controller) AdminPlans(c *gin.Context) (*domain.AdminPlansResponse, error) {
	return h.Service.AdminPlans(c.Request.Context())
}

// AdminSavePlan : crée ou modifie un plan ; ses limites suivent aussitôt.
func (h *Controller) AdminSavePlan(c *gin.Context, in *domain.PlanUpdate) (*domain.SavePlanResponse, error) {
	return h.Service.SavePlan(c.Request.Context(), *in, principal(c))
}

// AdminClearOverride : le projet revient aux limites de son plan.
func (h *Controller) AdminClearOverride(c *gin.Context, in *domain.ProjectLimitsPath) (*domain.SavePlanResponse, error) {
	project, err := parseProject(in.ProjectID)
	if err != nil {
		return nil, err
	}
	missed, err := h.Service.ClearOverride(c.Request.Context(), project)
	if err != nil {
		return nil, err
	}
	return &domain.SavePlanResponse{NotApplied: missed}, nil
}

// ── Postpayé ────────────────────────────────────────────────────────────

// AdminPostpaid : passer une organisation en postpayé, ou au prépayé.
func (h *Controller) AdminPostpaid(c *gin.Context, in *domain.PostpaidRequest) (*domain.Wallet, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.SetPostpaid(c.Request.Context(), org, *in, principal(c))
}

// AdminCurrency : monnaie d'un compte sans mouvement (équipe).
func (h *Controller) AdminCurrency(c *gin.Context, in *domain.CurrencyRequest) (*domain.Wallet, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.AdminSetCurrency(c.Request.Context(), org, *in, principal(c))
}

// AdminPayment : virement reçu.
func (h *Controller) AdminPayment(c *gin.Context, in *domain.PaymentRequest) (*domain.Wallet, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.RecordPayment(c.Request.Context(), org, *in, principal(c))
}

// ── Codes d'invitation et consommation (ADR 0022, lot A) ──────────────

// RedeemPromo : utiliser un code d'invitation.
func (h *Controller) RedeemPromo(c *gin.Context, in *domain.RedeemPromoRequest) (*domain.RedeemPromoResponse, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.RedeemPromo(c.Request.Context(), org, in.Code, principal(c))
}

// Daily : consommation jour par jour.
func (h *Controller) Daily(c *gin.Context, in *domain.DailyRequest) (*domain.DailyResponse, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.Daily(c.Request.Context(), org, in.Days)
}

// AdminPromos : codes d'invitation (équipe).
func (h *Controller) AdminPromos(c *gin.Context) (*domain.PromoListResponse, error) {
	return h.Service.ListPromos(c.Request.Context())
}

// AdminCreatePromo : nouveau code, montré une seule fois.
func (h *Controller) AdminCreatePromo(c *gin.Context, in *domain.CreatePromoRequest) (*domain.PromoCreated, error) {
	return h.Service.CreatePromo(c.Request.Context(), *in, principal(c))
}

// AdminDisablePromo : désactiver un code.
func (h *Controller) AdminDisablePromo(c *gin.Context, in *domain.DisablePromoRequest) (*domain.PromoView, error) {
	id, err := uuid.Parse(in.CodeID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid code id")
	}
	return h.Service.DisablePromo(c.Request.Context(), id, in.Reason, principal(c))
}

// ── ADR 0022, lot B ─────────────────────────────────────────────────────

// AdminCreditNote : avoir sur une facture (équipe).
func (h *Controller) AdminCreditNote(c *gin.Context, in *domain.CreditNoteRequest) (*domain.DocumentView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.IssueCreditNote(c.Request.Context(), org, *in, principal(c))
}

// Proforma : pro forma d'une recharge par virement.
func (h *Controller) Proforma(c *gin.Context, in *domain.ProformaRequest) (*domain.DocumentView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.IssueProforma(c.Request.Context(), org, *in)
}

// ExportCSV : mouvements du solde sur une période, en CSV.
func (h *Controller) ExportCSV(c *gin.Context, in *domain.ExportRequest) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": "INVALID_INPUT", "message": "invalid organization id"})
		return
	}
	data, name, err := h.Service.ExportCSV(c.Request.Context(), org, *in)
	if errors.Is(err, domain.ErrExportRange) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": "INVALID_INPUT", "message": err.Error()})
		return
	}
	if err != nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "UNAVAILABLE", "message": "try again later"})
		return
	}
	c.Header("Content-Disposition", `attachment; filename="`+name+`"`)
	c.Header("Cache-Control", "private, no-store")
	c.Data(http.StatusOK, "text/csv; charset=utf-8", data)
}

// ── ADR 0022, lot C ─────────────────────────────────────────────────────

// Alerts : seuil d'alerte réglé et contacts de facturation.
func (h *Controller) Alerts(c *gin.Context, in *domain.OrgPath) (*domain.AlertsView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.BillingAlerts(c.Request.Context(), org)
}

// SetAlerts : régler ou retirer le seuil d'alerte.
func (h *Controller) SetAlerts(c *gin.Context, in *domain.AlertsRequest) (*domain.AlertsView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.SetAlerts(c.Request.Context(), org, *in, principal(c))
}

// AddContact : ajouter un contact de facturation (lien de confirmation envoyé).
func (h *Controller) AddContact(c *gin.Context, in *domain.ContactRequest) (*domain.AlertsView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.AddContact(c.Request.Context(), org, *in, principal(c))
}

// RemoveContact : retirer un contact de facturation.
func (h *Controller) RemoveContact(c *gin.Context, in *domain.ContactPath) (*domain.AlertsView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(in.ContactID)
	if err != nil {
		return nil, domain.ErrContactNotFound
	}
	return h.Service.RemoveContact(c.Request.Context(), org, id, principal(c))
}

// contactToken : jeton dans l'URL (arrêt « un clic » des messageries) ou
// dans le corps JSON (page de la console).
func contactToken(c *gin.Context) string {
	if t := c.Query("token"); t != "" {
		return t
	}
	var in domain.ContactTokenRequest
	if strings.HasPrefix(c.ContentType(), "application/json") {
		_ = c.ShouldBindJSON(&in)
	} else {
		_ = c.ShouldBind(&in)
	}
	return in.Token
}

func (h *Controller) contactLink(c *gin.Context, run func(ctx context.Context, token string) (*domain.ContactConfirmed, error)) {
	out, err := run(c.Request.Context(), contactToken(c))
	if err != nil {
		status, body := tonic.GetErrorHook()(c, err)
		c.JSON(status, body)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ConfirmContact : POST /billing/contacts/confirm, lien reçu ; sans session.
func (h *Controller) ConfirmContact(c *gin.Context) { h.contactLink(c, h.Service.ConfirmContact) }

// StopContact : POST /billing/contacts/stop, lien d'arrêt ; sans session, rejouable.
func (h *Controller) StopContact(c *gin.Context) { h.contactLink(c, h.Service.StopContact) }

// ── Liens de paiement et opérateurs (ADR 0022, lot D) ──────────────────

// Operators : pays et opérateurs proposés pour recharger.
func (h *Controller) Operators(c *gin.Context, in *domain.OrgPath) (*domain.OperatorsView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.Operators(c.Request.Context(), org)
}

// PaymentLinks : liens de paiement récents.
func (h *Controller) PaymentLinks(c *gin.Context, in *domain.OrgPath) (*domain.PaymentLinksResponse, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.PaymentLinks(c.Request.Context(), org)
}

// CreatePaymentLink : nouveau lien ; l'URL n'est montrée qu'à la création.
func (h *Controller) CreatePaymentLink(c *gin.Context, in *domain.PaymentLinkRequest) (*domain.PaymentLinkView, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	return h.Service.CreatePaymentLink(c.Request.Context(), org, *in, principal(c))
}

// RevokePaymentLink : retirer un lien.
func (h *Controller) RevokePaymentLink(c *gin.Context, in *domain.PaymentLinkPath) (*domain.PaymentLinksResponse, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(in.LinkID)
	if err != nil {
		return nil, domain.ErrPaymentLinkNotFound
	}
	return h.Service.RevokePaymentLink(c.Request.Context(), org, id, principal(c))
}

// PayerLink : POST /billing/payment-links/view ; sans session.
func (h *Controller) PayerLink(c *gin.Context, in *domain.PayerRequest) (*domain.PayerView, error) {
	return h.Service.PayerLink(c.Request.Context(), in.Token)
}

// PayLink : POST /billing/payment-links/pay ; sans session.
func (h *Controller) PayLink(c *gin.Context, in *domain.PayRequest) (*domain.PayerView, error) {
	return h.Service.PayLink(c.Request.Context(), *in)
}
