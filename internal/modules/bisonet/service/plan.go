package service

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"google.golang.org/grpc"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// Offres Bisonet (décision du 2026-12-12) : leurs valeurs sont fixées à la
// fin, quand toutes les fonctionnalités seront faites ; d'ici là, aucune
// n'est en dur (configs.BisonetConfig.Plans).
const (
	PlanFree     = "free" // offre par défaut de Bisonet
	PlanStandard = "standard"
	PlanPremium  = "premium"
)

// PlanAdmin : appels d'offre de Bisonet (identité de service Bisocloud, sans
// personne agissante ; UpdateTenantPlan est réservé au certificat du
// back-office quand le control a pki.platform_services).
type PlanAdmin interface {
	GetTenantPlan(ctx context.Context, in *bisonetv2.TenantRequest, opts ...grpc.CallOption) (*bisonetv2.TenantPlan, error)
	UpdateTenantPlan(ctx context.Context, in *bisonetv2.TenantPlan, opts ...grpc.CallOption) (*bisonetv2.TenantPlan, error)
}

// Plans : pose l'offre Bisonet d'une organisation (ADR 0013 de Bisonet).
type Plans struct {
	Admin PlanAdmin
	// Tiers : débit relayé de chaque offre (configuration).
	Tiers map[string]configs.BisonetPlan
}

// Apply : l'organisation passe à l'offre tier, avec son débit relayé. À
// appeler à l'activation du réseau et à chaque changement d'offre.
// UpdateTenantPlan remplace l'offre entière : elle est relue, seuls l'offre,
// le débit et le nombre d'adresses publiques changent ; le reste
// (appareils, journal…) est gardé.
func (p *Plans) Apply(ctx context.Context, org uuid.UUID, tier string) (*bisonetv2.TenantPlan, error) {
	switch tier {
	case PlanFree, PlanStandard, PlanPremium:
	default:
		return nil, fmt.Errorf("bisonet: unknown plan %q", tier)
	}
	cur, err := p.Admin.GetTenantPlan(ctx, &bisonetv2.TenantRequest{TenantId: org.String()})
	if err != nil {
		return nil, fmt.Errorf("bisonet: read plan: %w", err)
	}
	rate := p.Tiers[tier]
	// Adresses publiques (ADR 0021 de Bisonet) : offres payantes seulement.
	if tier == PlanFree {
		rate.MaxPublicNodes = 0
	}
	next := &bisonetv2.TenantPlan{
		TenantId: org.String(), PlanTier: tier,
		MaxNodes: cur.GetMaxNodes(), MaxRelays: cur.GetMaxRelays(),
		AuditRetentionDays: cur.GetAuditRetentionDays(), RequireDeviceApproval: cur.GetRequireDeviceApproval(),
		RelayBytesPerSecond: rate.RelayBytesPerSecond, RelayBurstBytes: rate.RelayBurstBytes,
		RelayTenantBytesPerSecond: rate.RelayTenantBytesPerSecond,
		MaxPublicNodes:            max(rate.MaxPublicNodes, 0),
		// Page d'avertissement avant les sites exposés (ADR 0021, lot 5) :
		// gardée telle quelle, aucune offre ne la retire encore.
		HidePublicWarning: cur.GetHidePublicWarning(),
		// Options pas encore prises en charge par Bisonet : laissées vides,
		// sinon InvalidArgument.
	}
	out, err := p.Admin.UpdateTenantPlan(ctx, next)
	if err != nil {
		return nil, fmt.Errorf("bisonet: update plan: %w", err)
	}
	return out, nil
}
