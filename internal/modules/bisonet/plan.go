package bisonet

import (
	"context"

	"github.com/gin-gonic/gin"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
	"github.com/thekrauss/kubemanager/internal/modules/bisonet/service"
)

// NetworkPlan : ce que l'offre Bisonet de l'organisation comprend, en
// lecture pour ses membres (page Réglages). Les débits relayés restent au
// back-office : techniques, sans intérêt pour le client.
type NetworkPlan struct {
	Plan                  string `json:"plan" enum:"free,standard,premium" description:"Offre Bisonet de l'organisation"`
	MaxNodes              int32  `json:"max_nodes" description:"Appareils au plus ; 0 : valeur par défaut de Bisonet"`
	MaxRelays             int32  `json:"max_relays" description:"Relais d'appareil au plus ; 0 : valeur par défaut de Bisonet"`
	MaxPublicNodes        int32  `json:"max_public_nodes" description:"Appareils qui peuvent avoir une adresse publique ; 0 : aucun"`
	AuditRetentionDays    int32  `json:"audit_retention_days" description:"Jours de conservation du journal ; 0 : valeur par défaut de Bisonet"`
	RequireDeviceApproval bool   `json:"require_device_approval" description:"Chaque nouvel appareil attend l'approbation d'un administrateur"`
}

// GetNetworkPlan : offre Bisonet de l'organisation (GetTenantPlan, accès
// service : la personne est d'abord vérifiée membre par run).
func (h *AdminController) GetNetworkPlan(c *gin.Context, in *OrganizationPath) (*NetworkPlan, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*NetworkPlan, error) {
		p, err := h.Admin.GetTenantPlan(ctx, &bisonetv2.TenantRequest{TenantId: org})
		if err != nil {
			return nil, err
		}
		return networkPlanOut(p), nil
	})
}

func networkPlanOut(p *bisonetv2.TenantPlan) *NetworkPlan {
	tier := p.GetPlanTier()
	if tier == "" {
		tier = service.PlanFree
	}
	return &NetworkPlan{Plan: tier, MaxNodes: p.GetMaxNodes(), MaxRelays: p.GetMaxRelays(), MaxPublicNodes: p.GetMaxPublicNodes(),
		AuditRetentionDays: p.GetAuditRetentionDays(), RequireDeviceApproval: p.GetRequireDeviceApproval()}
}
