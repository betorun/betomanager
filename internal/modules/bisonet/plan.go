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

// ── Réglages de l'organisation (ADR 0012 de Bisonet, complément) ─────────

// NetworkSettings : réglages du réseau décidés par ses administrateurs ;
// ne touchent jamais l'offre.
type NetworkSettings struct {
	RequireDeviceApproval bool  `json:"require_device_approval" description:"Chaque nouvel appareil attend l'approbation d'un administrateur"`
	KeyTTLDays            int32 `json:"key_ttl_days" description:"Durée de la clé d'un appareil, de 1 à 180 jours ; 0 : valeur par défaut de Bisonet (180 jours). S'applique aux prochaines inscriptions et reconnexions ; les appareils étiquetés restent sans échéance"`
	KeyRotationDays       int32 `json:"key_rotation_days" description:"Chaque appareil change sa clé WireGuard tous les N jours, de 1 à 365 ; 0 : aucune rotation régulière"`
}

// NetworkSettingsInput : réglages complets, remplacés en entier.
type NetworkSettingsInput struct {
	OrganizationPath
	RequireDeviceApproval bool  `json:"require_device_approval" description:"Chaque nouvel appareil attend l'approbation d'un administrateur"`
	KeyTTLDays            int32 `json:"key_ttl_days" validate:"min=0,max=180" description:"Durée de la clé d'un appareil, de 1 à 180 jours ; 0 : valeur par défaut de Bisonet"`
	KeyRotationDays       int32 `json:"key_rotation_days" validate:"min=0,max=365" description:"Chaque appareil change sa clé WireGuard tous les N jours, de 1 à 365 ; 0 : aucune rotation régulière"`
}

// GetNetworkSettings : réglages du réseau, pour tout membre.
func (h *AdminController) GetNetworkSettings(c *gin.Context, in *OrganizationPath) (*NetworkSettings, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*NetworkSettings, error) {
		return settingsOut(h.Admin.GetTenantSettings(ctx, &bisonetv2.TenantRequest{TenantId: org}))
	})
}

// UpdateNetworkSettings : remplace les réglages (administrateur : le control
// exige le rôle admin, déduit de bisonet.policy.update).
func (h *AdminController) UpdateNetworkSettings(c *gin.Context, in *NetworkSettingsInput) (*NetworkSettings, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*NetworkSettings, error) {
		return settingsOut(h.Admin.UpdateTenantSettings(ctx, &bisonetv2.TenantSettings{TenantId: org,
			RequireDeviceApproval: in.RequireDeviceApproval, KeyTtlDays: in.KeyTTLDays, KeyRotationDays: in.KeyRotationDays}))
	})
}

func settingsOut(s *bisonetv2.TenantSettings, err error) (*NetworkSettings, error) {
	if err != nil {
		return nil, err
	}
	return &NetworkSettings{RequireDeviceApproval: s.GetRequireDeviceApproval(), KeyTTLDays: s.GetKeyTtlDays(),
		KeyRotationDays: s.GetKeyRotationDays()}, nil
}
