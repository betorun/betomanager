package bisonet

import (
	"context"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
	"github.com/thekrauss/kubemanager/internal/modules/bisonet/service"
)

// ── Back-office : gestes réservés à l'exploitation ───────────────────────
//
// Recherche d'une adresse publique dans toutes les organisations, suspension
// pour abus (l'organisation ne peut pas la lever), offre Bisonet d'une
// organisation. Ces appels partent avec le certificat du back-office
// (DialPlatform), sans personne agissante : le control les refuse sinon. La
// personne de l'équipe est jointe pour le journal de Bisonet
// (x-bisonet-staff) ; son droit est vérifié ici, avant l'appel.

// PlatformAdmin : appels Platform de Bisonet (ADR 0021 et 0013 de Bisonet).
type PlatformAdmin interface {
	SuspendPublicExposure(ctx context.Context, in *bisonetv2.PublicExposureSuspendRequest, opts ...grpc.CallOption) (*bisonetv2.PublicExposureRecord, error)
	SearchPublicExposures(ctx context.Context, in *bisonetv2.PublicExposureSearch, opts ...grpc.CallOption) (*bisonetv2.PublicExposureList, error)
	service.PlanAdmin
}

// PlatformController : routes /admin de Bisonet.
type PlatformController struct {
	Admin PlatformAdmin
	Plans *service.Plans
	// OrgNames : nom affiché des organisations (ids du control) ; nil ou
	// erreur : noms vides, la recherche reste servie.
	OrgNames func(ctx context.Context, ids []string) (map[string]string, error)
}

// staff : contexte d'un appel de la plateforme pour la personne de l'équipe.
func staff(c *gin.Context) (context.Context, context.CancelFunc, error) {
	user, ok := security.InternalUserID(c)
	if !ok {
		return nil, nil, betoerrors.New(betoerrors.CodeForbidden, "only a person of the team can do this")
	}
	ctx, cancel := context.WithTimeout(bisonet.WithStaff(c.Request.Context(), user), callTimeout)
	return ctx, cancel, nil
}

// PlatformExposureSearch : recherche d'adresses publiques.
type PlatformExposureSearch struct {
	Query string `query:"q" binding:"required,min=3,max=300" description:"Nom public complet, adresse https://…, ou début du nom (3 caractères au moins)"`
}

// PlatformExposure : adresse publique vue par l'équipe, avec son organisation.
type PlatformExposure struct {
	OrganizationID   string `json:"organization_id"`
	OrganizationName string `json:"organization_name" description:"Nom affiché ; vide si l'organisation n'est plus connue"`
	PublicExposure
}

// PlatformExposures : résultats de la recherche (100 au plus).
type PlatformExposures struct {
	Exposures []PlatformExposure `json:"exposures"`
}

// SearchPublicExposures : adresses publiques de toutes les organisations
// dont le nom commence par la requête.
func (h *PlatformController) SearchPublicExposures(c *gin.Context, in *PlatformExposureSearch) (*PlatformExposures, error) {
	ctx, cancel, err := staff(c)
	if err != nil {
		return nil, err
	}
	defer cancel()
	l, err := h.Admin.SearchPublicExposures(ctx, &bisonetv2.PublicExposureSearch{Query: strings.TrimSpace(in.Query)})
	if err != nil {
		return nil, fromGRPC(err)
	}
	out := &PlatformExposures{Exposures: make([]PlatformExposure, 0, len(l.GetExposures()))}
	ids := make([]string, 0, len(l.GetExposures()))
	for _, e := range l.GetExposures() {
		ids = append(ids, e.GetTenantId())
	}
	names := h.orgNames(c.Request.Context(), ids)
	for _, e := range l.GetExposures() {
		out.Exposures = append(out.Exposures, PlatformExposure{OrganizationID: e.GetTenantId(),
			OrganizationName: names[e.GetTenantId()], PublicExposure: publicOut(e)})
	}
	return out, nil
}

func (h *PlatformController) orgNames(ctx context.Context, ids []string) map[string]string {
	if h.OrgNames == nil || len(ids) == 0 {
		return nil
	}
	names, err := h.OrgNames(ctx, ids)
	if err != nil {
		return nil
	}
	return names
}

// PlatformSuspendInput : suspendre ou rétablir une adresse publique.
type PlatformSuspendInput struct {
	OrganizationID string `path:"id" binding:"required" description:"ID de l'organisation"`
	NodeID         string `path:"node" binding:"required" description:"Identifiant de l'appareil"`
	Suspended      bool   `json:"suspended" description:"true : suspendre (l'organisation ne peut pas la lever) ; false : rétablir"`
	Reason         string `json:"reason" binding:"max=500" description:"Motif, montré à l'organisation ; obligatoire pour suspendre"`
}

// SuspendPublicExposure : l'équipe suspend (abus) ou rétablit une adresse ;
// les connexions ouvertes sont coupées par les relais.
func (h *PlatformController) SuspendPublicExposure(c *gin.Context, in *PlatformSuspendInput) (*PlatformExposure, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(in.Reason)
	if in.Suspended && len([]rune(reason)) < 3 {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "a reason is required to suspend a public address")
	}
	ctx, cancel, err := staff(c)
	if err != nil {
		return nil, err
	}
	defer cancel()
	audit.Annotate(c.Request.Context(), "reason", reason)
	e, err := h.Admin.SuspendPublicExposure(ctx, &bisonetv2.PublicExposureSuspendRequest{TenantId: org.String(), NodeId: in.NodeID,
		Suspended: in.Suspended, Reason: reason})
	if err != nil {
		return nil, fromGRPC(err)
	}
	return &PlatformExposure{OrganizationID: org.String(), OrganizationName: h.orgNames(c.Request.Context(), []string{org.String()})[org.String()],
		PublicExposure: publicOut(e)}, nil
}

// TenantPlan : offre Bisonet d'une organisation.
type TenantPlan struct {
	OrganizationID string `json:"organization_id"`
	Plan           string `json:"plan" enum:"free,standard,premium" description:"Offre Bisonet"`
	MaxNodes       int32  `json:"max_nodes" description:"Appareils au plus ; 0 : valeur par défaut de Bisonet"`
	MaxPublicNodes int32  `json:"max_public_nodes" description:"Appareils qui peuvent avoir une adresse publique ; 0 : aucun"`
	// Débit relayé (ADR 0013 de Bisonet), en octets par seconde ; 0 : valeur
	// par défaut du relais.
	RelayBytesPerSecond       int64 `json:"relay_bytes_per_second"`
	RelayTenantBytesPerSecond int64 `json:"relay_tenant_bytes_per_second"`
}

func planOut(p *bisonetv2.TenantPlan) *TenantPlan {
	tier := p.GetPlanTier()
	if tier == "" {
		tier = service.PlanFree
	}
	return &TenantPlan{OrganizationID: p.GetTenantId(), Plan: tier, MaxNodes: p.GetMaxNodes(), MaxPublicNodes: p.GetMaxPublicNodes(),
		RelayBytesPerSecond: p.GetRelayBytesPerSecond(), RelayTenantBytesPerSecond: p.GetRelayTenantBytesPerSecond()}
}

// PlatformOrganizationPath : organisation dans le chemin.
type PlatformOrganizationPath struct {
	OrganizationID string `path:"id" binding:"required" description:"ID de l'organisation"`
}

// GetTenantPlan : offre Bisonet d'une organisation.
func (h *PlatformController) GetTenantPlan(c *gin.Context, in *PlatformOrganizationPath) (*TenantPlan, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	ctx, cancel, err := staff(c)
	if err != nil {
		return nil, err
	}
	defer cancel()
	p, err := h.Admin.GetTenantPlan(ctx, &bisonetv2.TenantRequest{TenantId: org.String()})
	if err != nil {
		return nil, fromGRPC(err)
	}
	return planOut(p), nil
}

// TenantPlanInput : nouvelle offre Bisonet.
type TenantPlanInput struct {
	PlatformOrganizationPath
	Plan string `json:"plan" binding:"required,oneof=free standard premium" description:"Offre ; débit relayé et adresses publiques lus dans la configuration (bisonet.plans), aucune adresse publique pour free"`
}

// SetTenantPlan : l'organisation passe à l'offre donnée.
func (h *PlatformController) SetTenantPlan(c *gin.Context, in *TenantPlanInput) (*TenantPlan, error) {
	org, err := parseOrg(in.OrganizationID)
	if err != nil {
		return nil, err
	}
	if h.Plans == nil {
		return nil, betoerrors.New(betoerrors.CodeNotImplemented, "Bisonet plans are not configured")
	}
	ctx, cancel, err := staff(c)
	if err != nil {
		return nil, err
	}
	defer cancel()
	audit.Annotate(c.Request.Context(), "plan", in.Plan)
	p, err := h.Plans.Apply(ctx, org, in.Plan)
	if err != nil {
		return nil, fromGRPC(unwrapGRPC(err))
	}
	return planOut(p), nil
}

// unwrapGRPC : Plans.Apply enveloppe l'erreur du control (fmt.Errorf %w) ;
// l'erreur gRPC elle-même, pour garder son message tel quel.
func unwrapGRPC(err error) error {
	var st interface {
		error
		GRPCStatus() *status.Status
	}
	if errors.As(err, &st) {
		return st
	}
	return err
}
