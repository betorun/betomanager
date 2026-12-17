package bisonet

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// ── Exposition publique (ADR 0021 de Bisonet) ────────────────────────────
//
// Un appareil sert un port web sur internet, à https://<machine>-<org>.<domaine
// public> ; le TLS se termine sur l'appareil, le relais ne voit que du
// chiffré. Les membres lisent les adresses ; un administrateur peut en
// fermer une : l'appareil ne peut plus la rouvrir tant qu'elle n'est pas
// réautorisée (état blocked). La suspension par l'exploitation passe par le
// back-office, jamais par ces routes.

// PublicExposure : adresse publique d'un appareil.
type PublicExposure struct {
	NodeID     string `json:"node_id"`
	Hostname   string `json:"hostname"`
	PublicName string `json:"public_name" description:"Nom public complet"`
	Status     string `json:"status" enum:"active,plan,forbidden,expired,disabled,blocked,suspended" description:"active : servie ; plan : offre pleine ou sans adresse ; forbidden : la section funnel des règles ne le permet pas ; expired : clé de l'appareil échue ; disabled : fermée par l'appareil ; blocked : fermée par un administrateur ; suspended : suspendue par l'exploitation"`
	// EnabledAt : dernière ouverture par l'appareil ; absent : fermée.
	EnabledAt       *time.Time       `json:"enabled_at"`
	Blocked         bool             `json:"blocked"`
	BlockedBy       string           `json:"blocked_by" description:"user:<id> de l'administrateur qui l'a fermée"`
	BlockedReason   string           `json:"blocked_reason"`
	BlockedAt       *time.Time       `json:"blocked_at"`
	Suspended       bool             `json:"suspended"`
	SuspendedReason string           `json:"suspended_reason" description:"Motif donné par l'exploitation"`
	SuspendedAt     *time.Time       `json:"suspended_at"`
	Connections30d  int64            `json:"connections_30d" description:"Connexions publiques raccordées sur 30 jours"`
	Bytes30d        int64            `json:"bytes_30d" description:"Octets relayés sur 30 jours"`
	Usage           []PublicUsageDay `json:"usage" description:"Détail par jour UTC sur 30 jours"`
	// Certificate : certificat HTTPS remonté par l'appareil ; absent : jamais
	// signalé (agent ancien) ou adresse fermée.
	Certificate *PublicCertificate `json:"certificate,omitempty" description:"Certificat HTTPS remonté par l'appareil ; absent : jamais signalé"`
}

// PublicCertificate : certificat HTTPS d'une adresse publique, vu par
// l'appareil.
type PublicCertificate struct {
	State     string     `json:"state" enum:"unknown,pending,ok,failed" description:"pending : première demande en cours ; ok : valide (error non vide : renouvellement en échec, l'ancien sert encore) ; failed : aucun certificat valide, le site ne répond pas en HTTPS ; unknown : état inconnu"`
	CheckedAt *time.Time `json:"checked_at" description:"Dernier essai d'obtention ou de renouvellement ; absent : certificat repris du cache"`
	Error     string     `json:"error" description:"Raison du dernier échec, en anglais, 300 caractères au plus"`
	NotAfter  *time.Time `json:"not_after" description:"Fin de validité du certificat servi"`
}

// PublicUsageDay : trafic d'un jour UTC.
type PublicUsageDay struct {
	Day         string `json:"day" description:"AAAA-MM-JJ"`
	Connections int64  `json:"connections"`
	Bytes       int64  `json:"bytes"`
}

// PublicExposuresPage : adresses de l'organisation et plafond de l'offre.
type PublicExposuresPage struct {
	Exposures      []PublicExposure `json:"exposures"`
	MaxPublicNodes int32            `json:"max_public_nodes" description:"Adresses publiques que l'offre sert ; 0 : aucune (offre gratuite)"`
}

// PublicExposureBlockInput : fermer (blocked) ou réautoriser une adresse.
type PublicExposureBlockInput struct {
	NodePath
	Blocked bool   `json:"blocked" description:"true : fermer et empêcher l'appareil de la rouvrir ; false : réautoriser"`
	Reason  string `json:"reason" validate:"max=500" description:"Motif inscrit au journal"`
}

// ListPublicExposures : adresses publiques de l'organisation.
func (h *AdminController) ListPublicExposures(c *gin.Context, in *OrganizationPath) (*PublicExposuresPage, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*PublicExposuresPage, error) {
		l, err := h.Admin.ListPublicExposures(ctx, &bisonetv2.TenantRequest{TenantId: org})
		if err != nil {
			return nil, err
		}
		out := &PublicExposuresPage{Exposures: make([]PublicExposure, 0, len(l.GetExposures())), MaxPublicNodes: l.GetMaxPublicNodes()}
		for _, e := range l.GetExposures() {
			out.Exposures = append(out.Exposures, publicOut(e))
		}
		return out, nil
	})
}

// SetPublicExposureBlocked : fermer ou réautoriser l'adresse d'un appareil.
func (h *AdminController) SetPublicExposureBlocked(c *gin.Context, in *PublicExposureBlockInput) (*PublicExposure, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*PublicExposure, error) {
		e, err := h.Admin.SetPublicExposureBlocked(ctx, &bisonetv2.PublicExposureBlockRequest{TenantId: org, NodeId: in.NodeID,
			Blocked: in.Blocked, Reason: in.Reason})
		if err != nil {
			return nil, err
		}
		out := publicOut(e)
		return &out, nil
	})
}

func publicOut(e *bisonetv2.PublicExposureRecord) PublicExposure {
	usage := make([]PublicUsageDay, 0, len(e.GetUsage()))
	for _, d := range e.GetUsage() {
		usage = append(usage, PublicUsageDay{Day: d.GetDay(), Connections: d.GetConnections(), Bytes: d.GetBytes()})
	}
	return PublicExposure{NodeID: e.GetNodeId(), Hostname: e.GetHostname(), PublicName: e.GetPublicName(), Status: e.GetStatus(),
		EnabledAt: optTime(e.GetEnabledAt()), Blocked: e.GetBlocked(), BlockedBy: e.GetBlockedBy(), BlockedReason: e.GetBlockedReason(),
		BlockedAt: optTime(e.GetBlockedAt()), Suspended: e.GetSuspended(), SuspendedReason: e.GetSuspendedReason(),
		SuspendedAt: optTime(e.GetSuspendedAt()), Connections30d: e.GetConnections_30D(), Bytes30d: e.GetBytes_30D(), Usage: usage,
		Certificate: publicCertOut(e.GetCertificate())}
}

func publicCertOut(c *bisonetv2.PublicCertificate) *PublicCertificate {
	if c == nil {
		return nil
	}
	state := "unknown"
	switch c.GetState() {
	case bisonetv2.PublicCertState_PUBLIC_CERT_STATE_PENDING:
		state = "pending"
	case bisonetv2.PublicCertState_PUBLIC_CERT_STATE_OK:
		state = "ok"
	case bisonetv2.PublicCertState_PUBLIC_CERT_STATE_FAILED:
		state = "failed"
	}
	return &PublicCertificate{State: state, CheckedAt: optTime(c.GetCheckedAt()), Error: c.GetError(), NotAfter: optTime(c.GetNotAfter())}
}
