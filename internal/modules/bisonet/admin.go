package bisonet

import (
	"context"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
)

// Permissions : sous-ensemble des permissions accordées (iam.Engine).
type Permissions interface {
	TestPermissions(ctx context.Context, p iam.Principal, r iam.ResourceName, perms []iam.Permission) ([]iam.Permission, error)
}

// AdminController : administration du réseau Bisonet d'une organisation,
// relayée vers le control (ADR 0004 de Bisonet). La permission est vérifiée
// par la route ; le control fait confiance à Bisocloud pour qui peut quoi et
// n'utilise le rôle transmis que pour autogroup:admin (ADR 0005 de Bisonet).
type AdminController struct {
	Admin   bisonetv2.AdminServiceClient
	Network bisonetv2.NetworkServiceClient
	Policy  bisonetv2.PolicyEngineServiceClient
	IAM     Permissions
}

// callTimeout : un appel au control ne bloque pas une requête de la console.
const callTimeout = 15 * time.Second

// acting : contexte d'appel pour la personne de la requête, dans org.
// Une personne seulement, sauf si operator : un compte de service est alors
// accepté (opérateur Kubernetes, ADR 0028) et transmis comme « sa:<uuid> »
// avec le rôle operator ; sa permission a été vérifiée par la route
// (PersonOrServiceAccount). Bisonet inscrit chaque action à son auteur.
func (h *AdminController) acting(c *gin.Context, org uuid.UUID, operator bool) (context.Context, context.CancelFunc, error) {
	if sa, ok := serviceAccount(c); ok {
		if !operator {
			return nil, nil, betoerrors.New(betoerrors.CodeForbidden, "only a person can manage a Bisonet network")
		}
		ctx, cancel := context.WithTimeout(bisonet.WithActingServiceAccount(c.Request.Context(), sa), callTimeout)
		return ctx, cancel, nil
	}
	user, ok := security.InternalUserID(c)
	if !ok {
		return nil, nil, betoerrors.New(betoerrors.CodeForbidden, "only a person can manage a Bisonet network")
	}
	// Rôle de la personne elle-même (même derrière un jeton délégué) :
	// admin si elle peut modifier les règles du réseau.
	role := bisonet.RoleMember
	if h.IAM != nil {
		granted, err := h.IAM.TestPermissions(c.Request.Context(), iam.UserPrincipal(user), iam.OrganizationName(org), []iam.Permission{iam.BisonetPolicyUpdate})
		if err != nil {
			return nil, nil, betoerrors.Wrap(err, betoerrors.CodeServiceUnavailable, "permissions could not be checked")
		}
		if len(granted) == 1 {
			role = bisonet.RoleAdmin
		}
	}
	ctx, cancel := context.WithTimeout(bisonet.WithActingUser(c.Request.Context(), user, role), callTimeout)
	return ctx, cancel, nil
}

// serviceAccount : identifiant du compte de service appelant (clé d'API
// d'un compte de service), false pour une personne.
func serviceAccount(c *gin.Context) (uuid.UUID, bool) {
	p, ok := security.PrincipalFromContext(c)
	if !ok {
		return uuid.Nil, false
	}
	kind, id, err := p.Parse()
	if err != nil || kind != iam.KindServiceAccount {
		return uuid.Nil, false
	}
	return id, true
}

// run : appel au control pour la personne, erreurs gRPC traduites.
func run[T any](h *AdminController, c *gin.Context, orgID string, call func(ctx context.Context, org string) (T, error)) (T, error) {
	return runAs(h, c, orgID, false, call)
}

// runOperator : comme run, la personne ou le compte de service de
// l'opérateur Kubernetes (routes ouvertes par l'ADR 0028).
func runOperator[T any](h *AdminController, c *gin.Context, orgID string, call func(ctx context.Context, org string) (T, error)) (T, error) {
	return runAs(h, c, orgID, true, call)
}

func runAs[T any](h *AdminController, c *gin.Context, orgID string, operator bool, call func(ctx context.Context, org string) (T, error)) (T, error) {
	var zero T
	org, err := parseOrg(orgID)
	if err != nil {
		return zero, err
	}
	ctx, cancel, err := h.acting(c, org, operator)
	if err != nil {
		return zero, err
	}
	defer cancel()
	out, err := call(ctx, org.String())
	if err != nil {
		return zero, fromGRPC(err)
	}
	return out, nil
}

func parseOrg(s string) (uuid.UUID, error) {
	org, err := uuid.Parse(s)
	if err != nil || org == uuid.Nil {
		return uuid.Nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
	}
	return org, nil
}

// ── Machines ─────────────────────────────────────────────────────────────

// Node : machine du réseau.
type Node struct {
	ID               string   `json:"id"`
	Hostname         string   `json:"hostname"`
	GivenName        string   `json:"given_name" description:"Nom donné par un administrateur ; vide : l'appareil porte son nom de machine"`
	DNSName          string   `json:"dns_name" description:"Nom MagicDNS effectif, celui que les autres appareils résolvent (laptop-2.… quand le nom est déjà pris) ; vide si MagicDNS est coupé ou l'appareil retiré"`
	OS               string   `json:"os"`
	AgentVersion     string   `json:"agent_version"`
	IPv4             string   `json:"ipv4"`
	IPv6             string   `json:"ipv6"`
	Status           string   `json:"status" enum:"pending,approved,revoked,quarantined,unknown"`
	Ephemeral        bool     `json:"ephemeral"`
	Tags             []string `json:"tags"`
	Endpoints        []string `json:"endpoints"`
	AdvertisedRoutes []string `json:"advertised_routes"`
	ApprovedRoutes   []string `json:"approved_routes"`
	ExitNode         bool     `json:"exit_node" description:"Nœud de sortie approuvé (0.0.0.0/0 et ::/0 approuvées)"`
	// RouteApprovedBy : route approuvée → « rules » (autoApprovers des règles
	// d'accès, ADR 0009 de Bisonet) ou « user:<uuid> » (une personne).
	RouteApprovedBy map[string]string `json:"route_approved_by" description:"Qui a approuvé chaque route : rules (règles d'accès) ou user:<id>"`
	// Relay : l'appareil sert de relais à l'organisation (ADR 0015 de Bisonet) ;
	// absent s'il n'en annonce pas et n'est pas approuvé.
	Relay              *NodeRelay `json:"relay,omitempty"`
	RelayRegion        string     `json:"relay_region"`
	KeyExpiresAt       *time.Time `json:"key_expires_at"`
	KeyExpiryDisabled  bool       `json:"key_expiry_disabled"`
	LastSeenAt         *time.Time `json:"last_seen_at"`
	IPv4Inbound        string     `json:"ipv4_inbound" enum:"ok,blocked,unknown,unspecified" description:"IPv4 entrante vers l'appareil (ADR 0011 de Bisonet) ; unspecified : agent qui ne la vérifie pas"`
	IPv4BlockedBy      string     `json:"ipv4_blocked_by" enum:"tailscale,firewall,route," description:"Ce qui bloque l'IPv4 entrante, vide sinon"`
	IPv4RouteConflicts uint32     `json:"ipv4_route_conflicts" description:"Nombre d'appareils vers lesquels l'IPv4 part par un autre réseau privé (joints en IPv6)"`
	IPv4ConflictVia    string     `json:"ipv4_conflict_via" description:"Interface de l'autre réseau en cause (ex. wt0), vide sinon"`
	IPv6Unavailable    bool       `json:"ipv6_unavailable" description:"IPv6 coupée sur l'appareil (conteneur Docker par exemple) : ses pairs le joignent par son IPv4 seulement"`
	// Exposition publique (ADR 0021 de Bisonet) : lus aussi par l'opérateur
	// Kubernetes (annotation bisonet.io/public-url).
	PublicName   string `json:"public_name" description:"Adresse publique de l'appareil (nom complet), vide s'il n'en a pas"`
	PublicStatus string `json:"public_status" enum:"active,plan,forbidden,expired,disabled,blocked,suspended," description:"État de l'adresse publique, vide sans adresse"`
	// AdvertiseConnector, ConnectorApps : connecteur d'applications (ADR 0024
	// de Bisonet) ; renseignés par la liste et la fiche, pas par les
	// réponses des modifications.
	AdvertiseConnector bool     `json:"advertise_connector" description:"L'appareil se déclare connecteur d'applications"`
	ConnectorApps      []string `json:"connector_apps" description:"Applications servies par l'appareil d'après les règles en vigueur, triées ; vide s'il n'en sert aucune"`
	// Fiche d'un appareil (ADR 0034 de Bisonet).
	CreatedAt         *time.Time        `json:"created_at" description:"Date d'inscription"`
	EnrolledBy        string            `json:"enrolled_by" description:"Qui a inscrit l'appareil : user:<id> (une personne) ou key:<id> (une clé d'inscription) ; vide si inconnu"`
	NodeKey           string            `json:"node_key" description:"Clé publique WireGuard de l'appareil (base64)"`
	CertificateSHA256 string            `json:"certificate_sha256" description:"SHA-256 de la clé publique du certificat en cours (hexadécimal), comme bisonet status ; vide sans certificat valide"`
	OSVersion         string            `json:"os_version" description:"Version exacte du système (6.8.0-155-generic, macOS 15.1…) ; vide si l'agent ne la donne pas"`
	DeviceModel       string            `json:"device_model" description:"Modèle de l'appareil donné par son agent (Dell Precision 5550, Samsung SM-G955F…) ; vide s'il ne le donne pas"`
	RelayLatencies    []RelayLatency    `json:"relay_latencies" description:"Dernière latence mesurée vers chaque relais, de la plus courte à la plus longue"`
	RelayLatenciesAt  *time.Time        `json:"relay_latencies_at" description:"Date de la mesure des latences (gardée au plus toutes les 5 minutes)"`
	Connectivity      *NodeConnectivity `json:"connectivity,omitempty" description:"Ce que l'agent mesure de son réseau ; absent pour un agent ancien"`
	// Rotation de la clé WireGuard (complément ADR 0034 de Bisonet, 2026-12-16).
	KeyChangedAt           *time.Time `json:"key_changed_at" description:"Dernier changement de la clé WireGuard ; date d'inscription si elle n'a jamais changé"`
	KeyRotationRequestedAt *time.Time `json:"key_rotation_requested_at" description:"Changement de clé WireGuard demandé par un administrateur, pas encore fait par l'appareil ; vide sinon"`
}

// RelayLatency : latence mesurée par l'appareil vers un relais.
type RelayLatency struct {
	RelayID   string `json:"relay_id"`
	Region    string `json:"region" description:"Région du relais Bisorun, ou nom de l'appareil pour un relais d'appareil ; vide si le relais a disparu"`
	LatencyMs uint32 `json:"latency_ms"`
}

// NodeConnectivity : réseau de l'appareil, mesuré par son agent.
type NodeConnectivity struct {
	UDP           bool       `json:"udp" description:"L'UDP sort (réponse STUN)"`
	IPv6          bool       `json:"ipv6" description:"L'appareil a une IPv6 publique"`
	MappingVaries bool       `json:"mapping_varies" description:"L'adresse publique vue change selon le relais (NAT symétrique) : les connexions directes sont plus difficiles"`
	PortMapping   string     `json:"port_mapping,omitempty" description:"Port UDP ouvert par l'agent sur la box, par exemple « upnp 203.0.113.7:41641 » (méthode upnp, pcp ou nat-pmp, puis adresse publique) ; absent : aucun port ouvert"`
	MeasuredAt    *time.Time `json:"measured_at"`
}

// NodeRelay : relais tenu par un appareil de l'organisation (ADR 0015 de Bisonet).
type NodeRelay struct {
	PublicEndpoint string `json:"public_endpoint" description:"Adresse publique annoncée (hôte:port)"`
	UDPPort        uint32 `json:"udp_port" description:"Port STUN (UDP)"`
	Advertised     bool   `json:"advertised" description:"L'appareil propose d'être relais"`
	Approved       bool   `json:"approved" description:"Un administrateur ou les règles d'accès l'ont accepté"`
	ApprovedBy     string `json:"approved_by" description:"rules (règles d'accès), user:<id>, vide si non approuvé"`
	State          string `json:"state" enum:"pending,active,idle" description:"pending : annoncé, à approuver ; active : annoncé et approuvé ; idle : approuvé, plus annoncé"`
	OutsidePlan    bool   `json:"outside_plan" description:"Approuvé mais au-delà du nombre de relais d'appareil de l'offre : rien ne passe par lui"`
	// Check : joignabilité vérifiée par le control depuis Internet (ADR 0015
	// de Bisonet, complément du 2026-12-16) ; absent : pas encore vérifié.
	Check *RelayCheck `json:"check,omitempty" description:"Joignabilité du relais depuis Internet, vérifiée par Bisonet ; absent : pas encore vérifiée"`
}

// RelayCheck : dernière vérification d'un relais d'appareil.
type RelayCheck struct {
	CheckedAt *time.Time `json:"checked_at" description:"Date de la vérification"`
	HTTPS     string     `json:"https" enum:"unchecked,ok,failed,skipped" description:"Port HTTPS (TCP puis TLS) : ok, failed, skipped (adresse non publique), unchecked"`
	STUN      string     `json:"stun" enum:"unchecked,ok,failed,skipped" description:"Port STUN (UDP) : ok, failed, skipped (pas de port STUN), unchecked"`
	Error     string     `json:"error" description:"Raison en clair, dans la langue de la requête, quand une vérification n'est pas ok ; vide sinon"`
}

// ListNodesInput : filtres de la liste.
type ListNodesInput struct {
	OrganizationPath
	Query     string   `query:"q" description:"Nom, adresse ou étiquette"`
	Status    string   `query:"status" enum:"pending,approved,revoked,quarantined" description:"Filtre d'état"`
	Tags      []string `query:"tag" description:"Étiquettes (toutes requises)"`
	PageSize  int32    `query:"page_size" description:"Taille de page (100 par défaut)"`
	PageToken string   `query:"page_token" description:"Jeton de la page suivante"`
}

// NodesPage : une page de machines.
type NodesPage struct {
	Nodes         []Node `json:"nodes"`
	NextPageToken string `json:"next_page_token"`
	Total         int32  `json:"total"`
}

// NodePath : machine visée.
type NodePath struct {
	OrganizationPath
	NodeID string `path:"node" description:"Identifiant de l'appareil"`
}

// ListNodes : machines du réseau de l'organisation.
func (h *AdminController) ListNodes(c *gin.Context, in *ListNodesInput) (*NodesPage, error) {
	st, err := statusFilter(in.Status)
	if err != nil {
		return nil, err
	}
	return runOperator(h, c, in.OrganizationID, func(ctx context.Context, org string) (*NodesPage, error) {
		r, err := h.Admin.ListNodes(ctx, &bisonetv2.ListNodesRequest{TenantId: org, StatusFilter: st,
			PageSize: in.PageSize, PageToken: in.PageToken, TagFilter: in.Tags, Query: strings.TrimSpace(in.Query)})
		if err != nil {
			return nil, err
		}
		out := &NodesPage{Nodes: make([]Node, 0, len(r.GetNodes())), NextPageToken: r.GetNextPageToken(), Total: r.GetTotalSize()}
		for _, n := range r.GetNodes() {
			out.Nodes = append(out.Nodes, nodeOut(n))
		}
		return out, nil
	})
}

// GetNode : une machine.
func (h *AdminController) GetNode(c *gin.Context, in *NodePath) (*Node, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		return nodeResult(h.Admin.GetNode(ctx, &bisonetv2.NodeID{TenantId: org, NodeId: in.NodeID}))
	})
}

// ReasonInput : motif inscrit au journal de Bisonet (facultatif).
type ReasonInput struct {
	NodePath
	Reason string `json:"reason" validate:"max=500" description:"Motif inscrit au journal"`
}

// ApproveNode : approuver une machine en attente.
func (h *AdminController) ApproveNode(c *gin.Context, in *ReasonInput) (*Node, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		return nodeResult(h.Admin.ApproveNode(ctx, &bisonetv2.ApproveNodeRequest{TenantId: org, NodeId: in.NodeID, Reason: in.Reason}))
	})
}

// DeleteNode : retirer une machine (son certificat est révoqué).
func (h *AdminController) DeleteNode(c *gin.Context, in *NodePath) error {
	_, err := runOperator(h, c, in.OrganizationID, func(ctx context.Context, org string) (struct{}, error) {
		_, err := h.Admin.DeleteNode(ctx, &bisonetv2.NodeID{TenantId: org, NodeId: in.NodeID})
		return struct{}{}, err
	})
	return err
}

// TagsInput : étiquettes d'une machine (remplacent les anciennes).
type TagsInput struct {
	NodePath
	Tags []string `json:"tags" validate:"max=50" description:"Étiquettes, de la forme tag:nom"`
}

// UpdateTags : étiquettes d'une machine.
func (h *AdminController) UpdateTags(c *gin.Context, in *TagsInput) (*Node, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		return nodeResult(h.Admin.UpdateNodeTags(ctx, &bisonetv2.UpdateTagsRequest{TenantId: org, NodeId: in.NodeID, Tags: in.Tags}))
	})
}

// ExpiryInput : échéance de la clé d'une machine.
type ExpiryInput struct {
	NodePath
	DisableExpiry bool       `json:"disable_expiry" description:"Lever l'échéance (serveurs)"`
	ExpiresAt     *time.Time `json:"expires_at" description:"Nouvelle échéance ; passée : la clé expire maintenant"`
	Reason        string     `json:"reason" validate:"max=500"`
}

// SetExpiry : lever ou fixer l'échéance de la clé d'une machine.
func (h *AdminController) SetExpiry(c *gin.Context, in *ExpiryInput) (*Node, error) {
	req := &bisonetv2.ExpiryRequest{NodeId: in.NodeID, DisableExpiry: in.DisableExpiry, Reason: in.Reason}
	if in.ExpiresAt != nil {
		req.ExpiresAt = timestamppb.New(*in.ExpiresAt)
	}
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		req.TenantId = org
		return nodeResult(h.Admin.SetNodeExpiry(ctx, req))
	})
}

// RotateNodeKey : demander à une machine de changer sa clé WireGuard
// (administrateur). L'appareil le fait à sa prochaine carte du réseau, sans
// coupure ; une seconde demande garde la date de la première.
func (h *AdminController) RotateNodeKey(c *gin.Context, in *NodePath) (*Node, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		return nodeResult(h.Admin.RotateNodeKey(ctx, &bisonetv2.NodeID{TenantId: org, NodeId: in.NodeID}))
	})
}

// RenameInput : nom donné à une machine (ADR 0008 de Bisonet).
type RenameInput struct {
	NodePath
	Name   string `json:"name" validate:"max=63" description:"Nom DNS (minuscules, chiffres, tirets) ; vide : retour au nom de machine"`
	Reason string `json:"reason" validate:"max=500"`
}

// RenameNode : donner un nom à une machine ; il remplace son nom de machine
// dans MagicDNS. Bisonet vérifie la forme et l'unicité dans l'organisation.
func (h *AdminController) RenameNode(c *gin.Context, in *RenameInput) (*Node, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		return nodeResult(h.Admin.RenameNode(ctx, &bisonetv2.RenameNodeRequest{TenantId: org, NodeId: in.NodeID,
			Name: strings.TrimSpace(in.Name), Reason: in.Reason}))
	})
}

// RoutesInput : routes approuvées d'une machine.
type RoutesInput struct {
	NodePath
	Subnets  []string `json:"subnets" validate:"max=100" description:"Sous-réseaux annoncés à approuver (CIDR)"`
	ExitNode bool     `json:"exit_node" description:"Approuver l'appareil comme nœud de sortie"`
	Reason   string   `json:"reason" validate:"max=500"`
}

// ApproveRoutes : approuver des routes annoncées ou le nœud de sortie.
func (h *AdminController) ApproveRoutes(c *gin.Context, in *RoutesInput) (*Node, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		if _, err := h.Network.ApproveRoute(ctx, &bisonetv2.ApproveRoutesRequest{TenantId: org, NodeId: in.NodeID,
			ApprovedSubnets: in.Subnets, ApproveExitNode: in.ExitNode, Reason: in.Reason}); err != nil {
			return nil, err
		}
		return nodeResult(h.Admin.GetNode(ctx, &bisonetv2.NodeID{TenantId: org, NodeId: in.NodeID}))
	})
}

// RelayInput : relais d'un appareil à approuver.
type RelayInput struct {
	NodePath
	Reason string `json:"reason" validate:"max=500"`
}

// RelayWithdrawInput : relais d'un appareil à retirer.
type RelayWithdrawInput struct {
	NodePath
	Reason string `query:"reason" validate:"max=500"`
}

// ApproveRelay : accepter l'appareil comme relais de l'organisation (ADR 0015 de Bisonet).
func (h *AdminController) ApproveRelay(c *gin.Context, in *RelayInput) (*Node, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		if _, err := h.Network.ApproveRelay(ctx, &bisonetv2.NodeRelayRequest{TenantId: org, NodeId: in.NodeID, Reason: in.Reason}); err != nil {
			return nil, err
		}
		return nodeResult(h.Admin.GetNode(ctx, &bisonetv2.NodeID{TenantId: org, NodeId: in.NodeID}))
	})
}

// WithdrawRelay : ne plus utiliser l'appareil comme relais.
func (h *AdminController) WithdrawRelay(c *gin.Context, in *RelayWithdrawInput) (*Node, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		if _, err := h.Network.WithdrawRelay(ctx, &bisonetv2.NodeRelayRequest{TenantId: org, NodeId: in.NodeID, Reason: in.Reason}); err != nil {
			return nil, err
		}
		return nodeResult(h.Admin.GetNode(ctx, &bisonetv2.NodeID{TenantId: org, NodeId: in.NodeID}))
	})
}

// WithdrawInput : route à retirer.
type WithdrawInput struct {
	NodePath
	Prefix string `query:"prefix" validate:"required" description:"Route à retirer (CIDR ; 0.0.0.0/0 retire le nœud de sortie)"`
	Reason string `query:"reason" validate:"max=500"`
}

// WithdrawRoute : retirer l'approbation d'une route.
func (h *AdminController) WithdrawRoute(c *gin.Context, in *WithdrawInput) (*Node, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Node, error) {
		if _, err := h.Network.WithdrawRoute(ctx, &bisonetv2.WithdrawRouteRequest{TenantId: org, NodeId: in.NodeID,
			Prefix: in.Prefix, Reason: in.Reason}); err != nil {
			return nil, err
		}
		return nodeResult(h.Admin.GetNode(ctx, &bisonetv2.NodeID{TenantId: org, NodeId: in.NodeID}))
	})
}

// ── Connexions SSH à confirmer (ADR 0017 de Bisonet, mode check) ─────────

// SSHCheckMaxAuthAge : fraîcheur de l'authentification exigée pour accepter
// une connexion SSH ; le control exige la même.
const SSHCheckMaxAuthAge = 10 * time.Minute

// SSHCheck : connexion SSH en attente de la confirmation de la personne qui
// se connecte. Seule la personne propriétaire de l'appareil client la voit.
type SSHCheck struct {
	ID                 string     `json:"id"`
	Status             string     `json:"status" enum:"pending,approved,denied,expired"`
	ClientNodeID       string     `json:"client_node_id" description:"Appareil depuis lequel la personne se connecte"`
	ClientHostname     string     `json:"client_hostname"`
	ServerNodeID       string     `json:"server_node_id" description:"Appareil sur lequel elle se connecte"`
	ServerHostname     string     `json:"server_hostname"`
	LocalUser          string     `json:"local_user" description:"Compte Unix demandé sur le serveur"`
	RuleID             string     `json:"rule_id" description:"Règle SSH qui demande la confirmation"`
	CheckPeriodSeconds int64      `json:"check_period_seconds" description:"Durée de l'accord en secondes ; 0 : confirmation à chaque connexion"`
	RequestedAt        *time.Time `json:"requested_at"`
	ExpiresAt          *time.Time `json:"expires_at" description:"Fin de l'attente de la réponse (10 minutes)"`
	ApprovedUntil      *time.Time `json:"approved_until" description:"Fin de validité de l'accord, une fois acceptée"`
}

// SSHCheckPath : demande visée.
type SSHCheckPath struct {
	OrganizationPath
	CheckID string `path:"check" validate:"required,max=64" description:"Identifiant de la demande (lien montré dans le terminal SSH)"`
}

// GetSSHCheck : une connexion SSH à confirmer, vue par la personne qui se connecte.
func (h *AdminController) GetSSHCheck(c *gin.Context, in *SSHCheckPath) (*SSHCheck, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*SSHCheck, error) {
		return sshCheckResult(h.Admin.GetSSHCheck(ctx, &bisonetv2.SSHCheckID{TenantId: org, CheckId: in.CheckID}))
	})
}

// ApproveSSHCheck : accepter la connexion ; la route exige une
// authentification de moins de SSHCheckMaxAuthAge, transmise au control.
func (h *AdminController) ApproveSSHCheck(c *gin.Context, in *SSHCheckPath) (*SSHCheck, error) {
	at := security.AuthTime(c)
	if at.IsZero() {
		return nil, betoerrors.New(betoerrors.CodeForbidden, "a person's session is required")
	}
	return h.decideSSHCheck(c, in, true, at)
}

// DenySSHCheck : refuser la connexion ; rien d'autre n'est exigé.
func (h *AdminController) DenySSHCheck(c *gin.Context, in *SSHCheckPath) (*SSHCheck, error) {
	return h.decideSSHCheck(c, in, false, time.Time{})
}

func (h *AdminController) decideSSHCheck(c *gin.Context, in *SSHCheckPath, approve bool, authAt time.Time) (*SSHCheck, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*SSHCheck, error) {
		d := &bisonetv2.SSHCheckDecision{TenantId: org, CheckId: in.CheckID, Approve: approve}
		if !authAt.IsZero() {
			d.AuthenticatedAt = timestamppb.New(authAt)
		}
		return sshCheckResult(h.Admin.DecideSSHCheck(ctx, d))
	})
}

func sshCheckResult(k *bisonetv2.SSHCheck, err error) (*SSHCheck, error) {
	if err != nil {
		return nil, err
	}
	return &SSHCheck{ID: k.GetCheckId(), Status: k.GetStatus(),
		ClientNodeID: k.GetClientNodeId(), ClientHostname: k.GetClientHostname(),
		ServerNodeID: k.GetServerNodeId(), ServerHostname: k.GetServerHostname(),
		LocalUser: k.GetLocalUser(), RuleID: k.GetRuleId(), CheckPeriodSeconds: k.GetCheckPeriodSeconds(),
		RequestedAt: optTime(k.GetRequestedAt()), ExpiresAt: optTime(k.GetExpiresAt()),
		ApprovedUntil: optTime(k.GetApprovedUntil())}, nil
}

func nodeResult(n *bisonetv2.NodeDetail, err error) (*Node, error) {
	if err != nil {
		return nil, err
	}
	out := nodeOut(n)
	return &out, nil
}

func nodeOut(n *bisonetv2.NodeDetail) Node {
	approved := orEmpty(n.GetApprovedRoutes())
	exit := false
	for _, r := range approved {
		if r == "0.0.0.0/0" || r == "::/0" {
			exit = true
		}
	}
	return Node{
		ID: n.GetNodeId(), Hostname: n.GetHostname(), GivenName: n.GetGivenName(), DNSName: n.GetDnsName(), OS: n.GetOs(), AgentVersion: n.GetAgentVersion(),
		IPv4: n.GetVirtualIpv4(), IPv6: n.GetVirtualIpv6(), Status: statusName(n.GetStatus()),
		Ephemeral: n.GetEphemeral(), Tags: orEmpty(n.GetTags()), Endpoints: orEmpty(n.GetEndpoints()),
		AdvertisedRoutes: orEmpty(n.GetAdvertisedRoutes()), ApprovedRoutes: approved, ExitNode: exit,
		RelayRegion: n.GetPreferredRelayRegion(), KeyExpiresAt: optTime(n.GetKeyExpiresAt()),
		KeyExpiryDisabled: n.GetKeyExpiryDisabled(), LastSeenAt: optTime(n.GetLastSeenAt()),
		IPv4Inbound: ipv4InboundNames[n.GetIpv4Inbound()], IPv4BlockedBy: n.GetIpv4BlockedBy(),
		IPv4RouteConflicts: n.GetIpv4RouteConflicts(), IPv4ConflictVia: n.GetIpv4ConflictVia(),
		IPv6Unavailable: n.GetIpv6Unavailable(),
		RouteApprovedBy: approvers(n.GetRouteApprovedBy()),
		Relay:           relayOut(n.GetRelay()),
		PublicName:      n.GetPublicName(), PublicStatus: n.GetPublicStatus(),
		AdvertiseConnector: n.GetAdvertiseConnector(), ConnectorApps: orEmpty(n.GetConnectorApps()),
		CreatedAt: optTime(n.GetCreatedAt()), EnrolledBy: enrolledBy(n.GetEnrolledBy()), NodeKey: n.GetNodeKey(),
		CertificateSHA256: n.GetCertificateSha256(), OSVersion: n.GetOsVersion(), DeviceModel: n.GetDeviceModel(),
		RelayLatencies: relayLatencies(n.GetRelayLatencies()), RelayLatenciesAt: optTime(n.GetRelayLatenciesAt()),
		Connectivity: connectivityOut(n.GetConnectivity()),
		KeyChangedAt: optTime(n.GetKeyChangedAt()), KeyRotationRequestedAt: optTime(n.GetKeyRotationRequestedAt()),
	}
}

// enrolledBy : « user:<id> » (sans le service éventuel) ou « key:<id> ».
func enrolledBy(by string) string {
	if strings.HasPrefix(by, "user:") {
		by, _, _ = strings.Cut(by, " ")
	}
	return by
}

func relayLatencies(in []*bisonetv2.RelayLatency) []RelayLatency {
	out := make([]RelayLatency, 0, len(in))
	for _, r := range in {
		out = append(out, RelayLatency{RelayID: r.GetRelayId(), Region: r.GetRegion(), LatencyMs: r.GetLatencyMs()})
	}
	return out
}

func connectivityOut(c *bisonetv2.NodeConnectivity) *NodeConnectivity {
	if c == nil {
		return nil
	}
	return &NodeConnectivity{UDP: c.GetUdp(), IPv6: c.GetIpv6(), MappingVaries: c.GetMappingVaries(), PortMapping: c.GetPortMapping(), MeasuredAt: optTime(c.GetMeasuredAt())}
}

func relayOut(r *bisonetv2.NodeRelayRecord) *NodeRelay {
	if r == nil || (!r.GetAdvertised() && !r.GetApproved()) {
		return nil
	}
	state := "idle"
	switch {
	case r.GetAdvertised() && r.GetApproved():
		state = "active"
	case r.GetAdvertised():
		state = "pending"
	}
	return &NodeRelay{PublicEndpoint: r.GetPublicEndpoint(), UDPPort: r.GetUdpPort(), Advertised: r.GetAdvertised(),
		Approved: r.GetApproved(), ApprovedBy: approvers(map[string]string{"": r.GetApprovedBy()})[""], State: state,
		OutsidePlan: r.GetOutsidePlan(), Check: relayCheckOut(r.GetCheck())}
}

func relayCheckOut(c *bisonetv2.RelayCheck) *RelayCheck {
	if c == nil {
		return nil
	}
	return &RelayCheck{CheckedAt: optTime(c.GetCheckedAt()), HTTPS: relayCheckState(c.GetHttps()), STUN: relayCheckState(c.GetStun()),
		Error: c.GetError()}
}

func relayCheckState(s bisonetv2.RelayCheckState) string {
	switch s {
	case bisonetv2.RelayCheckState_RELAY_CHECK_STATE_OK:
		return "ok"
	case bisonetv2.RelayCheckState_RELAY_CHECK_STATE_FAILED:
		return "failed"
	case bisonetv2.RelayCheckState_RELAY_CHECK_STATE_SKIPPED:
		return "skipped"
	}
	return "unchecked"
}

// approvers : « policy:autoApprovers » → « rules », « user:<uuid> via
// <service> » → « user:<uuid> » ; le service ne regarde pas la console.
func approvers(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for prefix, by := range in {
		switch {
		case by == "policy:autoApprovers":
			out[prefix] = "rules"
		case strings.HasPrefix(by, "user:"):
			out[prefix], _, _ = strings.Cut(by, " ")
		case by != "":
			out[prefix] = by
		}
	}
	return out
}

// Valeur absente de la table (enum plus récent que cette copie du contrat) :
// "", que la console traite comme unspecified.
var ipv4InboundNames = map[bisonetv2.Ipv4Inbound]string{
	bisonetv2.Ipv4Inbound_IPV4_INBOUND_UNSPECIFIED: "unspecified",
	bisonetv2.Ipv4Inbound_IPV4_INBOUND_OK:          "ok",
	bisonetv2.Ipv4Inbound_IPV4_INBOUND_BLOCKED:     "blocked",
	bisonetv2.Ipv4Inbound_IPV4_INBOUND_UNKNOWN:     "unknown",
}

var statusNames = map[bisonetv2.NodeStatus]string{
	bisonetv2.NodeStatus_NODE_STATUS_PENDING:     "pending",
	bisonetv2.NodeStatus_NODE_STATUS_APPROVED:    "approved",
	bisonetv2.NodeStatus_NODE_STATUS_REVOKED:     "revoked",
	bisonetv2.NodeStatus_NODE_STATUS_QUARANTINED: "quarantined",
}

func statusName(s bisonetv2.NodeStatus) string {
	if n, ok := statusNames[s]; ok {
		return n
	}
	return "unknown"
}

func statusFilter(s string) (bisonetv2.NodeStatus, error) {
	if s == "" {
		return bisonetv2.NodeStatus_NODE_STATUS_UNSPECIFIED, nil
	}
	for k, v := range statusNames {
		if v == s {
			return k, nil
		}
	}
	return 0, betoerrors.New(betoerrors.CodeInvalidInput, "unknown status filter")
}

// ── Clés d'inscription ───────────────────────────────────────────────────

// Key : clé d'inscription ; Secret n'est rempli qu'à la création.
type Key struct {
	ID          string     `json:"id"`
	Secret      string     `json:"secret,omitempty" description:"Montré une seule fois, à la création"`
	Ephemeral   bool       `json:"ephemeral"`
	Reusable    bool       `json:"reusable"`
	MaxUses     int32      `json:"max_uses"`
	UsedCount   int32      `json:"used_count"`
	Tags        []string   `json:"tags"`
	PreApproved bool       `json:"pre_approved"`
	Revoked     bool       `json:"revoked"`
	ExpiresAt   *time.Time `json:"expires_at"`
	CreatedAt   *time.Time `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at"`
}

// ListKeysInput : filtres de la liste des clés.
type ListKeysInput struct {
	OrganizationPath
	IncludeExpired bool   `query:"include_expired" description:"Inclure les clés expirées ou révoquées"`
	PageSize       int32  `query:"page_size"`
	PageToken      string `query:"page_token"`
}

// KeysPage : une page de clés.
type KeysPage struct {
	Keys          []Key  `json:"keys"`
	NextPageToken string `json:"next_page_token"`
}

// CreateKeyInput : nouvelle clé d'inscription.
type CreateKeyInput struct {
	OrganizationPath
	Reusable    bool     `json:"reusable" description:"Utilisable par plusieurs appareils"`
	MaxUses     int32    `json:"max_uses" validate:"min=0,max=10000" description:"Nombre d'utilisations (0 : une seule, ou illimité si réutilisable)"`
	Ephemeral   bool     `json:"ephemeral" description:"Appareils retirés à leur déconnexion"`
	PreApproved bool     `json:"pre_approved" description:"Appareils approuvés dès l'inscription"`
	Tags        []string `json:"tags" validate:"max=50" description:"Étiquettes posées sur les appareils inscrits"`
	TTLSeconds  int64    `json:"ttl_seconds" validate:"min=0" description:"Durée de validité en secondes (au plus un an)"`
}

// KeyPath : clé visée.
type KeyPath struct {
	OrganizationPath
	KeyID string `path:"key" description:"Identifiant de la clé"`
}

// ListKeys : clés d'inscription, sans leur secret.
func (h *AdminController) ListKeys(c *gin.Context, in *ListKeysInput) (*KeysPage, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*KeysPage, error) {
		r, err := h.Admin.ListPreAuthKeys(ctx, &bisonetv2.ListPreAuthKeysRequest{TenantId: org,
			IncludeExpired: in.IncludeExpired, PageSize: in.PageSize, PageToken: in.PageToken})
		if err != nil {
			return nil, err
		}
		out := &KeysPage{Keys: make([]Key, 0, len(r.GetKeys())), NextPageToken: r.GetNextPageToken()}
		for _, k := range r.GetKeys() {
			key := keyOut(k)
			key.Secret = "" // jamais relu
			out.Keys = append(out.Keys, key)
		}
		return out, nil
	})
}

// CreateKey : clé d'inscription ; son secret n'est montré qu'ici.
func (h *AdminController) CreateKey(c *gin.Context, in *CreateKeyInput) (*Key, error) {
	if _, sa := serviceAccount(c); sa {
		if err := operatorKeyLimits(in); err != nil {
			return nil, err
		}
	}
	return runOperator(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Key, error) {
		k, err := h.Admin.CreatePreAuthKey(ctx, &bisonetv2.PreAuthKeySpec{TenantId: org, Ephemeral: in.Ephemeral,
			Reusable: in.Reusable, MaxUses: in.MaxUses, Tags: in.Tags, TtlSeconds: in.TTLSeconds, PreApproved: in.PreApproved})
		if err != nil {
			return nil, err
		}
		out := keyOut(k)
		return &out, nil
	})
}

// RevokeKey : révoquer une clé (les appareils déjà inscrits restent).
func (h *AdminController) RevokeKey(c *gin.Context, in *KeyPath) error {
	_, err := runOperator(h, c, in.OrganizationID, func(ctx context.Context, org string) (struct{}, error) {
		_, err := h.Admin.RevokePreAuthKey(ctx, &bisonetv2.KeyID{TenantId: org, KeyId: in.KeyID})
		return struct{}{}, err
	})
	return err
}

// OperatorKeyMaxTTL : durée maximale d'une clé créée par le compte de
// service de l'opérateur Kubernetes (ADR 0028 § 3) : elle ne sert qu'à la
// première inscription d'un pod.
const OperatorKeyMaxTTL = time.Hour

// operatorKeyLimits : une clé d'opérateur porte des étiquettes (le control
// vérifie qu'elles appartiennent au compte de service) et vit une heure au
// plus, durée explicite.
func operatorKeyLimits(in *CreateKeyInput) error {
	if len(in.Tags) == 0 {
		return betoerrors.New(betoerrors.CodeInvalidInput, "an operator key must carry tags")
	}
	if in.TTLSeconds < 1 || in.TTLSeconds > int64(OperatorKeyMaxTTL/time.Second) {
		return betoerrors.New(betoerrors.CodeInvalidInput, "an operator key lasts one hour at most (ttl_seconds from 1 to 3600)")
	}
	return nil
}

func keyOut(k *bisonetv2.PreAuthKey) Key {
	return Key{ID: k.GetKeyId(), Secret: k.GetSecretToken(), Ephemeral: k.GetEphemeral(), Reusable: k.GetReusable(),
		MaxUses: k.GetMaxUses(), UsedCount: k.GetUsedCount(), Tags: orEmpty(k.GetTags()), PreApproved: k.GetPreApproved(),
		Revoked: k.GetRevoked(), ExpiresAt: optTime(k.GetExpiresAt()), CreatedAt: optTime(k.GetCreatedAt()),
		LastUsedAt: optTime(k.GetLastUsedAt())}
}

// ── Règles d'accès ───────────────────────────────────────────────────────

// Policy : règles d'accès du réseau (HuJSON, ADR 0005 de Bisonet).
type Policy struct {
	Version   uint64     `json:"version"`
	Policy    string     `json:"policy" description:"Règles d'accès (JSON avec commentaires)"`
	UpdatedBy string     `json:"updated_by"`
	UpdatedAt *time.Time `json:"updated_at"`
}

// PolicyInput : nouvelles règles.
type PolicyInput struct {
	OrganizationPath
	Version uint64 `json:"version" description:"Version lue : refus si les règles ont changé depuis (0 : aucune règle enregistrée encore)"`
	Policy  string `json:"policy" validate:"required,max=1048576"`
}

// ValidateInput : règles à vérifier sans les enregistrer.
type ValidateInput struct {
	OrganizationPath
	Policy string `json:"policy" validate:"required,max=1048576"`
}

// Validation : résultat de la vérification.
type Validation struct {
	Valid    bool          `json:"valid"`
	Errors   []string      `json:"errors"`
	Warnings []string      `json:"warnings"`
	Issues   []PolicyIssue `json:"issues" description:"Erreurs puis avertissements, situés dans le texte"`
}

// PolicyIssue : une erreur ou un avertissement des règles, situé dans le
// texte (ADR 0030 de Bisonet). Rendu aussi dans le champ « issues » des
// refus d'enregistrement, de retour arrière, de test et d'aperçu.
type PolicyIssue struct {
	Severity string `json:"severity" enum:"error,warning"`
	Message  string `json:"message"`
	Line     int32  `json:"line" description:"Ligne, à partir de 1 ; 0 : non située"`
	Column   int32  `json:"column" description:"Colonne en caractères, à partir de 1 ; 0 : non située"`
	Path     string `json:"path" description:"Élément en cause, par exemple rules[2].dst[0] ; vide si inconnu"`
}

func issuesOut(in []*bisonetv2.PolicyIssue) []PolicyIssue {
	out := make([]PolicyIssue, len(in))
	for i, x := range in {
		out[i] = PolicyIssue{Severity: x.GetSeverity(), Message: x.GetMessage(), Line: x.GetLine(), Column: x.GetColumn(), Path: x.GetPath()}
	}
	return out
}

// PolicyVersion : une version enregistrée des règles, sans son texte.
type PolicyVersion struct {
	Version       uint64     `json:"version"`
	CreatedAt     *time.Time `json:"created_at"`
	CreatedBy     string     `json:"created_by" description:"Auteur : user:<id> d'une personne, sinon le service"`
	Reason        string     `json:"reason" description:"Raison donnée (retour arrière)"`
	SourceVersion uint64     `json:"source_version" description:"Version recopiée par un retour arrière ; 0 sinon"`
	RuleCount     int32      `json:"rule_count" description:"Nombre de règles d'accès réseau"`
	SizeBytes     int32      `json:"size_bytes"`
	Current       bool       `json:"current" description:"Version en vigueur"`
}

// PolicyVersions : une page de l'historique.
type PolicyVersions struct {
	Versions      []PolicyVersion `json:"versions" description:"De la plus récente à la plus ancienne"`
	NextPageToken string          `json:"next_page_token" description:"Jeton de la page suivante ; vide à la fin"`
}

// PolicyVersionsInput : page demandée.
type PolicyVersionsInput struct {
	OrganizationPath
	PageSize  int32  `query:"page_size" description:"Versions par page (20 par défaut, 100 au plus)"`
	PageToken string `query:"page_token" description:"Jeton de la page suivante"`
}

// PolicyVersionPath : une version.
type PolicyVersionPath struct {
	OrganizationPath
	Version uint64 `path:"version" description:"Numéro de version"`
}

// RollbackInput : retour à une version.
type RollbackInput struct {
	OrganizationPath
	Version         uint64 `json:"version" validate:"required" description:"Version à remettre en vigueur (recopiée dans une nouvelle version)"`
	ExpectedVersion uint64 `json:"expected_version" validate:"required" description:"Version en vigueur lue par l'écran : refus si elle a changé depuis"`
	Reason          string `json:"reason" validate:"max=500" description:"Raison, visible dans l'historique"`
}

// EvaluateInput : « src peut-il joindre dst ? ».
type EvaluateInput struct {
	OrganizationPath
	Src      string `json:"src" validate:"required,max=128" description:"Source : user:<id>, group:<nom>, tag:<nom>, project:<id>, ou identifiant d'appareil"`
	Dst      string `json:"dst" validate:"required,max=128" description:"Destination : tag:<nom>, user:<id>, project:<id>, app:<nom>, identifiant ou adresse d'appareil"`
	Protocol string `json:"protocol" enum:"tcp,udp,icmp," description:"tcp (par défaut), udp ou icmp"`
	Port     int32  `json:"port" validate:"min=0,max=65535" description:"Port (sans objet pour icmp)"`
	Policy   string `json:"policy" validate:"max=1048576" description:"Brouillon des règles ; absent : règles en vigueur"`
}

// EvaluateQuery : même question, en GET, sur les règles en vigueur.
type EvaluateQuery struct {
	OrganizationPath
	Src      string `query:"src" validate:"required,max=128" description:"Source : user:<id>, group:<nom>, tag:<nom>, project:<id>, ou identifiant d'appareil"`
	Dst      string `query:"dst" validate:"required,max=128" description:"Destination : tag:<nom>, user:<id>, project:<id>, app:<nom>, identifiant ou adresse d'appareil"`
	Protocol string `query:"protocol" enum:"tcp,udp,icmp," description:"tcp (par défaut), udp ou icmp"`
	Port     int32  `query:"port" validate:"min=0,max=65535" description:"Port (sans objet pour icmp)"`
}

// EvaluateCurrent : GET de EvaluateAccess, sans brouillon.
func (h *AdminController) EvaluateCurrent(c *gin.Context, in *EvaluateQuery) (*AccessDecision, error) {
	return h.EvaluateAccess(c, &EvaluateInput{OrganizationPath: in.OrganizationPath, Src: in.Src, Dst: in.Dst, Protocol: in.Protocol, Port: in.Port})
}

// AccessDecision : réponse à une question d'accès.
type AccessDecision struct {
	Allowed       bool   `json:"allowed"`
	RuleID        string `json:"rule_id" description:"Règle qui autorise ; vide si refusé"`
	Reason        string `json:"reason" enum:"matched_rule,no_rule,source_not_found,target_not_found"`
	PolicyVersion uint64 `json:"policy_version" description:"Version évaluée ; 0 pour un brouillon"`
}

// PreviewInput : aperçu de ce qu'un sujet peut joindre.
type PreviewInput struct {
	OrganizationPath
	Subject string `json:"subject" validate:"required,max=128" description:"user:<id>, tag:<nom> ou project:<id>"`
	Policy  string `json:"policy" validate:"max=1048576" description:"Brouillon des règles ; absent : règles en vigueur"`
}

// PreviewQuery : aperçu en GET, sur les règles en vigueur.
type PreviewQuery struct {
	OrganizationPath
	Subject string `query:"subject" validate:"required,max=128" description:"user:<id>, tag:<nom> ou project:<id>"`
}

// PreviewCurrent : GET de PreviewAccess, sans brouillon.
func (h *AdminController) PreviewCurrent(c *gin.Context, in *PreviewQuery) (*Preview, error) {
	return h.PreviewAccess(c, &PreviewInput{OrganizationPath: in.OrganizationPath, Subject: in.Subject})
}

// Preview : ce que le sujet peut joindre et qui peut le joindre. Ce que les
// règles permettent, pas ce qui est joignable (appareil hors ligne, port
// fermé non vus).
type Preview struct {
	Subject       string         `json:"subject"`
	Outbound      []PreviewEntry `json:"outbound" description:"Ce que le sujet peut joindre"`
	Inbound       []PreviewEntry `json:"inbound" description:"Qui peut joindre le sujet"`
	PolicyVersion uint64         `json:"policy_version" description:"0 pour un brouillon"`
}

// PreviewEntry : une règle qui s'applique au sujet.
type PreviewEntry struct {
	RuleID       string          `json:"rule_id"`
	RuleName     string          `json:"rule_name"`
	Selectors    []string        `json:"selectors" description:"L'autre côté de la règle, tel qu'écrit"`
	Protocol     string          `json:"protocol" description:"Vide : tous"`
	Ports        []string        `json:"ports" description:"Vide : tous"`
	Devices      []PreviewDevice `json:"devices" description:"Appareils approuvés désignés aujourd'hui (50 au plus)"`
	DevicesTotal int32           `json:"devices_total"`
}

// PreviewDevice : un appareil désigné par une règle.
type PreviewDevice struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
}

// GetPolicy : règles d'accès en vigueur.
func (h *AdminController) GetPolicy(c *gin.Context, in *OrganizationPath) (*Policy, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Policy, error) {
		return policyResult(h.Admin.GetACLPolicy(ctx, &bisonetv2.TenantRequest{TenantId: org}))
	})
}

// UpdatePolicy : enregistrer de nouvelles règles (nouvelle version).
func (h *AdminController) UpdatePolicy(c *gin.Context, in *PolicyInput) (*Policy, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Policy, error) {
		return policyResult(h.Admin.UpdateACLPolicy(ctx, &bisonetv2.ACLPolicy{TenantId: org, Version: in.Version, PolicyJson: in.Policy}))
	})
}

// ValidatePolicy : vérifier des règles sans les enregistrer.
func (h *AdminController) ValidatePolicy(c *gin.Context, in *ValidateInput) (*Validation, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Validation, error) {
		r, err := h.Policy.ValidatePolicy(ctx, &bisonetv2.ACLPolicy{TenantId: org, PolicyJson: in.Policy})
		if err != nil {
			return nil, err
		}
		return &Validation{Valid: r.GetValid(), Errors: orEmpty(r.GetErrors()), Warnings: orEmpty(r.GetWarnings()),
			Issues: issuesOut(r.GetIssues())}, nil
	})
}

// ListPolicyVersions : historique des règles, sans les textes.
func (h *AdminController) ListPolicyVersions(c *gin.Context, in *PolicyVersionsInput) (*PolicyVersions, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*PolicyVersions, error) {
		r, err := h.Policy.ListPolicyVersions(ctx, &bisonetv2.ListPolicyVersionsRequest{TenantId: org, PageSize: in.PageSize, PageToken: in.PageToken})
		if err != nil {
			return nil, err
		}
		out := &PolicyVersions{Versions: []PolicyVersion{}, NextPageToken: r.GetNextPageToken()}
		for _, v := range r.GetVersions() {
			out.Versions = append(out.Versions, PolicyVersion{
				Version: v.GetVersion(), CreatedAt: optTime(v.GetCreatedAt()), CreatedBy: author(v.GetCreatedBy()),
				Reason: v.GetReason(), SourceVersion: v.GetSourceVersion(), RuleCount: v.GetRuleCount(),
				SizeBytes: v.GetSizeBytes(), Current: v.GetCurrent(),
			})
		}
		return out, nil
	})
}

// GetPolicyVersion : texte d'une ancienne version.
func (h *AdminController) GetPolicyVersion(c *gin.Context, in *PolicyVersionPath) (*Policy, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Policy, error) {
		return policyResult(h.Policy.GetPolicyVersion(ctx, &bisonetv2.GetPolicyVersionRequest{TenantId: org, Version: in.Version}))
	})
}

// RollbackPolicy : remettre une ancienne version en vigueur (recopiée dans
// une nouvelle version, revalidée contre les appareils d'aujourd'hui).
func (h *AdminController) RollbackPolicy(c *gin.Context, in *RollbackInput) (*Policy, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Policy, error) {
		return policyResult(h.Policy.RollbackPolicy(ctx, &bisonetv2.PolicyRollbackRequest{TenantId: org,
			TargetVersion: in.Version, ExpectedVersion: in.ExpectedVersion, Reason: in.Reason}))
	})
}

// EvaluateAccess : « src peut-il joindre dst ? », sur les règles en vigueur
// ou sur un brouillon.
func (h *AdminController) EvaluateAccess(c *gin.Context, in *EvaluateInput) (*AccessDecision, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*AccessDecision, error) {
		q := accessQuestion(org, in)
		var d *bisonetv2.AccessDecision
		if in.Policy != "" {
			r, err := h.Policy.SimulatePolicy(ctx, &bisonetv2.PolicySimulationRequest{TenantId: org,
				CandidatePolicy: &bisonetv2.ACLPolicy{TenantId: org, PolicyJson: in.Policy}, TestCases: []*bisonetv2.AccessDecisionRequest{q}})
			if err != nil {
				return nil, err
			}
			if len(r.GetResults()) != 1 {
				return nil, betoerrors.New(betoerrors.CodeInternal, "Bisonet request failed")
			}
			d = r.GetResults()[0]
		} else {
			var err error
			if d, err = h.Policy.EvaluateAccess(ctx, q); err != nil {
				return nil, err
			}
		}
		return &AccessDecision{Allowed: d.GetAction() == bisonetv2.PolicyAction_POLICY_ACTION_ALLOW, RuleID: d.GetMatchedRuleId(),
			Reason: d.GetReasonCode(), PolicyVersion: d.GetPolicyVersion()}, nil
	})
}

// accessQuestion : un sélecteur (avec « : ») ou un appareil, de chaque côté.
func accessQuestion(org string, in *EvaluateInput) *bisonetv2.AccessDecisionRequest {
	q := &bisonetv2.AccessDecisionRequest{TenantId: org, Protocol: in.Protocol, Port: in.Port}
	if isSelector(in.Src) {
		q.SourceSelector = in.Src
	} else {
		q.SourceNodeId = in.Src
	}
	if isSelector(in.Dst) {
		q.DestinationSelector = in.Dst
	} else {
		q.DestinationTarget = in.Dst
	}
	return q
}

// isSelector : user:, group:, tag:, project: ou app: (une adresse IPv6 a
// aussi des « : », d'où les préfixes).
func isSelector(s string) bool {
	for _, p := range []string{"user:", "group:", "tag:", "project:", "app:"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// PreviewAccess : ce qu'un sujet peut joindre et qui peut le joindre.
func (h *AdminController) PreviewAccess(c *gin.Context, in *PreviewInput) (*Preview, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*Preview, error) {
		req := &bisonetv2.PreviewAccessRequest{TenantId: org, Subject: in.Subject}
		if in.Policy != "" {
			req.CandidatePolicy = &bisonetv2.ACLPolicy{TenantId: org, PolicyJson: in.Policy}
		}
		r, err := h.Policy.PreviewAccess(ctx, req)
		if err != nil {
			return nil, err
		}
		return &Preview{Subject: r.GetSubject(), Outbound: previewOut(r.GetOutbound()), Inbound: previewOut(r.GetInbound()),
			PolicyVersion: r.GetPolicyVersion()}, nil
	})
}

func previewOut(in []*bisonetv2.PreviewEntry) []PreviewEntry {
	out := make([]PreviewEntry, 0, len(in))
	for _, e := range in {
		p := PreviewEntry{RuleID: e.GetRuleId(), RuleName: e.GetRuleName(), Selectors: orEmpty(e.GetSelectors()),
			Protocol: e.GetProtocol(), Ports: orEmpty(e.GetPorts()), Devices: []PreviewDevice{}, DevicesTotal: e.GetDevicesTotal()}
		for _, d := range e.GetDevices() {
			p.Devices = append(p.Devices, PreviewDevice{ID: d.GetNodeId(), Name: d.GetName(), Addresses: orEmpty(d.GetAddresses())})
		}
		out = append(out, p)
	}
	return out
}

// author : « user:<id> via <service> » → « user:<id> » ; le service ne
// regarde pas la console.
func author(by string) string {
	if strings.HasPrefix(by, "user:") {
		by, _, _ = strings.Cut(by, " ")
	}
	return by
}

func policyResult(p *bisonetv2.ACLPolicy, err error) (*Policy, error) {
	if err != nil {
		return nil, err
	}
	return &Policy{Version: p.GetVersion(), Policy: p.GetPolicyJson(), UpdatedBy: author(p.GetUpdatedBy()), UpdatedAt: optTime(p.GetUpdatedAt())}, nil
}

// ── DNS ──────────────────────────────────────────────────────────────────

// DNS : réglages DNS du réseau (ADR 0008 de Bisonet).
type DNS struct {
	MagicDNS      bool              `json:"magic_dns" description:"Noms des appareils (<nom>.<domaine>)"`
	BaseDomain    string            `json:"base_domain"`
	Nameservers   []string          `json:"nameservers"`
	StaticRecords map[string]string `json:"static_records"`
	// SearchDomains : « nas » est essayé comme nas.<domaine> ; le domaine du
	// réseau vient toujours en premier sans figurer dans la liste.
	SearchDomains []string   `json:"search_domains" validate:"max=8" description:"Domaines de recherche (8 au plus)"`
	Routes        []DNSRoute `json:"routes" validate:"max=32,dive" description:"Serveurs par domaine (split DNS, 32 au plus)"`
	// FallbackToSystem : UpdateDNSConfig remplace tout, le champ doit faire
	// l'aller-retour sinon un enregistrement de la console le remet à faux.
	FallbackToSystem bool `json:"fallback_to_system" description:"Si aucun serveur DNS général ne répond, l'appareil repose la question aux serveurs DNS de son système (jamais pour les serveurs par domaine)"`
}

// DNSRoute : serveurs d'un domaine (split DNS).
type DNSRoute struct {
	Domain      string   `json:"domain" validate:"required" description:"Domaine, zone inverse permise (ex. 168.192.in-addr.arpa)"`
	Nameservers []string `json:"nameservers" validate:"min=1,max=4" description:"Serveurs de ce domaine (1 à 4)"`
}

// DNSInput : nouveaux réglages DNS.
type DNSInput struct {
	OrganizationPath
	DNS
}

// GetDNS : réglages DNS.
func (h *AdminController) GetDNS(c *gin.Context, in *OrganizationPath) (*DNS, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*DNS, error) {
		return dnsResult(h.Network.GetDNSConfig(ctx, &bisonetv2.TenantRequest{TenantId: org}))
	})
}

// UpdateDNS : modifier les réglages DNS.
func (h *AdminController) UpdateDNS(c *gin.Context, in *DNSInput) (*DNS, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*DNS, error) {
		return dnsResult(h.Network.UpdateDNSConfig(ctx, &bisonetv2.DNSConfig{TenantId: org, MagicDnsEnabled: in.MagicDNS,
			BaseDomain: in.BaseDomain, Nameservers: in.Nameservers, StaticRecords: in.StaticRecords,
			SearchDomains: in.SearchDomains, Routes: dnsRoutesIn(in.Routes), FallbackToSystem: in.FallbackToSystem}))
	})
}

func dnsResult(d *bisonetv2.DNSConfig, err error) (*DNS, error) {
	if err != nil {
		return nil, err
	}
	rec := d.GetStaticRecords()
	if rec == nil {
		rec = map[string]string{}
	}
	routes := make([]DNSRoute, 0, len(d.GetRoutes()))
	for _, r := range d.GetRoutes() {
		routes = append(routes, DNSRoute{Domain: r.GetDomain(), Nameservers: orEmpty(r.GetNameservers())})
	}
	return &DNS{MagicDNS: d.GetMagicDnsEnabled(), BaseDomain: d.GetBaseDomain(), Nameservers: orEmpty(d.GetNameservers()),
		StaticRecords: rec, SearchDomains: orEmpty(d.GetSearchDomains()), Routes: routes, FallbackToSystem: d.GetFallbackToSystem()}, nil
}

func dnsRoutesIn(in []DNSRoute) []*bisonetv2.DNSRoute {
	out := make([]*bisonetv2.DNSRoute, 0, len(in))
	for _, r := range in {
		out = append(out, &bisonetv2.DNSRoute{Domain: r.Domain, Nameservers: r.Nameservers})
	}
	return out
}

// ── Alertes « appareil hors ligne » ─────────────────────────────────────

// OfflineAlerts : appareils surveillés (ADR 0029 de Bisonet) : un appareil
// portant une de ces étiquettes, sans contact depuis le délai, donne un
// e-mail aux propriétaires et éditeurs, puis un autre à son retour.
type OfflineAlerts struct {
	Tags         []string   `json:"tags" validate:"max=16" description:"Étiquettes surveillées (tag:nom, 16 au plus) ; vide : aucune alerte"`
	AfterSeconds int32      `json:"after_seconds" validate:"omitempty,min=120,max=3600" description:"Délai sans contact avant l'alerte, en secondes (120 à 3600 ; 0 : 300)"`
	UpdatedBy    string     `json:"updated_by,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
}

// OfflineAlertsInput : nouveau réglage.
type OfflineAlertsInput struct {
	OrganizationPath
	Tags         []string `json:"tags" validate:"max=16" description:"Étiquettes surveillées (tag:nom, 16 au plus) ; vide : aucune alerte"`
	AfterSeconds int32    `json:"after_seconds" validate:"omitempty,min=120,max=3600" description:"Délai sans contact avant l'alerte, en secondes (120 à 3600 ; 0 : 300)"`
}

// GetOfflineAlerts : appareils surveillés et délai.
func (h *AdminController) GetOfflineAlerts(c *gin.Context, in *OrganizationPath) (*OfflineAlerts, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*OfflineAlerts, error) {
		return offlineResult(h.Admin.GetOfflineAlerts(ctx, &bisonetv2.TenantRequest{TenantId: org}))
	})
}

// UpdateOfflineAlerts : choisir les appareils surveillés et le délai.
func (h *AdminController) UpdateOfflineAlerts(c *gin.Context, in *OfflineAlertsInput) (*OfflineAlerts, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*OfflineAlerts, error) {
		return offlineResult(h.Admin.UpdateOfflineAlerts(ctx, &bisonetv2.OfflineAlertConfig{TenantId: org,
			Tags: orEmpty(in.Tags), AfterSeconds: in.AfterSeconds}))
	})
}

func offlineResult(r *bisonetv2.OfflineAlertConfig, err error) (*OfflineAlerts, error) {
	if err != nil {
		return nil, err
	}
	return &OfflineAlerts{Tags: orEmpty(r.GetTags()), AfterSeconds: r.GetAfterSeconds(), UpdatedBy: r.GetUpdatedBy(),
		UpdatedAt: optTime(r.GetUpdatedAt())}, nil
}

// ── Journal des flux réseau ──────────────────────────────────────────────

// FlowLogs : journal des flux réseau (ADR 0031 de Bisonet) : désactivé par
// défaut ; activé, chaque appareil rapporte chaque minute qui il a joint
// (adresses, protocole, port, octets), exportable par les destinations
// network de log-streams. Jamais le contenu.
type FlowLogs struct {
	Enabled   bool       `json:"enabled" description:"Journal des flux réseau activé"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// FlowLogsInput : nouveau réglage.
type FlowLogsInput struct {
	OrganizationPath
	Enabled bool `json:"enabled" description:"Activer (true) ou couper (false) le journal des flux réseau"`
}

// GetFlowLogs : journal des flux réseau activé ou non.
func (h *AdminController) GetFlowLogs(c *gin.Context, in *OrganizationPath) (*FlowLogs, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*FlowLogs, error) {
		return flowLogsResult(h.Admin.GetFlowLogs(ctx, &bisonetv2.TenantRequest{TenantId: org}))
	})
}

// UpdateFlowLogs : activer ou couper le journal des flux réseau.
func (h *AdminController) UpdateFlowLogs(c *gin.Context, in *FlowLogsInput) (*FlowLogs, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*FlowLogs, error) {
		return flowLogsResult(h.Admin.UpdateFlowLogs(ctx, &bisonetv2.FlowLogsConfig{TenantId: org, Enabled: in.Enabled}))
	})
}

func flowLogsResult(r *bisonetv2.FlowLogsConfig, err error) (*FlowLogs, error) {
	if err != nil {
		return nil, err
	}
	return &FlowLogs{Enabled: r.GetEnabled(), UpdatedBy: r.GetUpdatedBy(), UpdatedAt: optTime(r.GetUpdatedAt())}, nil
}

// ── Envoi de fichiers entre appareils ────────────────────────────────────

// FileSharing : envoi de fichiers entre appareils (ADR 0032 de Bisonet) :
// activé par défaut ; coupé, plus aucun appareil de l'organisation ne peut
// envoyer de fichier, règles bisodrop comprises. Chaque fichier reçu ou
// refusé entre au journal du réseau (FileReceived, FileSendFailed).
type FileSharing struct {
	Enabled   bool       `json:"enabled" description:"Envoi de fichiers entre appareils activé"`
	HideNames bool       `json:"hide_file_names" description:"Nom des fichiers masqué au journal : seule l'extension est gardée"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// FileSharingInput : nouveau réglage.
type FileSharingInput struct {
	OrganizationPath
	Enabled bool `json:"enabled" description:"Activer (true) ou couper (false) l'envoi de fichiers entre appareils"`
	// HideNames : absent, le réglage reste tel quel.
	HideNames *bool `json:"hide_file_names,omitempty" description:"Masquer (true) ou garder (false) le nom des fichiers au journal ; absent : inchangé"`
}

// GetFileSharing : envoi de fichiers activé ou non.
func (h *AdminController) GetFileSharing(c *gin.Context, in *OrganizationPath) (*FileSharing, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*FileSharing, error) {
		return fileSharingResult(h.Admin.GetFileSharing(ctx, &bisonetv2.TenantRequest{TenantId: org}))
	})
}

// UpdateFileSharing : activer ou couper l'envoi de fichiers.
func (h *AdminController) UpdateFileSharing(c *gin.Context, in *FileSharingInput) (*FileSharing, error) {
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*FileSharing, error) {
		return fileSharingResult(h.Admin.UpdateFileSharing(ctx, &bisonetv2.FileSharingConfig{TenantId: org, Enabled: in.Enabled, HideFileNames: in.HideNames}))
	})
}

func fileSharingResult(r *bisonetv2.FileSharingConfig, err error) (*FileSharing, error) {
	if err != nil {
		return nil, err
	}
	return &FileSharing{Enabled: r.GetEnabled(), HideNames: r.GetHideFileNames(), UpdatedBy: r.GetUpdatedBy(), UpdatedAt: optTime(r.GetUpdatedAt())}, nil
}

// ── Journal ──────────────────────────────────────────────────────────────

// AuditInput : filtres du journal.
type AuditInput struct {
	OrganizationPath
	NodeID       string     `query:"node" description:"Appareil visé"`
	Type         string     `query:"type" description:"Type d'événement"`
	ActorID      string     `query:"actor" validate:"max=200" description:"Auteur (égalité exacte, ou partie avant « via » pour une action déléguée)"`
	ResourceType string     `query:"resource_type" validate:"max=64" description:"Type de la cible (avec resource_id)"`
	ResourceID   string     `query:"resource_id" validate:"max=200" description:"Identifiant de la cible"`
	From         *time.Time `query:"from"`
	To           *time.Time `query:"to"`
	Limit        int32      `query:"limit" validate:"min=0,max=200" description:"Taille de page"`
	PageToken    string     `query:"page_token"`
}

// AuditEvent : événement du journal de Bisonet.
type AuditEvent struct {
	ID           string     `json:"id"`
	Type         string     `json:"type"`
	ActorType    string     `json:"actor_type"`
	ActorID      string     `json:"actor_id"`
	NodeID       string     `json:"node_id"`
	ResourceType string     `json:"resource_type"`
	ResourceID   string     `json:"resource_id"`
	Result       string     `json:"result"`
	Reason       string     `json:"reason"`
	ClientIP     string     `json:"client_ip"`
	Details      string     `json:"details" description:"Détails (JSON)"`
	OccurredAt   *time.Time `json:"occurred_at"`
}

// AuditPage : une page du journal.
type AuditPage struct {
	Events        []AuditEvent `json:"events"`
	NextPageToken string       `json:"next_page_token"`
}

// QueryAudit : journal du réseau, du plus récent au plus ancien.
func (h *AdminController) QueryAudit(c *gin.Context, in *AuditInput) (*AuditPage, error) {
	f := &bisonetv2.AuditFilter{NodeId: in.NodeID, EventType: in.Type, ActorId: strings.TrimSpace(in.ActorID),
		ResourceType: strings.TrimSpace(in.ResourceType), ResourceId: strings.TrimSpace(in.ResourceID),
		Limit: in.Limit, PageToken: in.PageToken}
	if in.From != nil {
		f.From = timestamppb.New(*in.From)
	}
	if in.To != nil {
		f.To = timestamppb.New(*in.To)
	}
	return run(h, c, in.OrganizationID, func(ctx context.Context, org string) (*AuditPage, error) {
		f.TenantId = org
		r, err := h.Admin.QueryAuditLogs(ctx, f)
		if err != nil {
			return nil, err
		}
		out := &AuditPage{Events: make([]AuditEvent, 0, len(r.GetEvents())), NextPageToken: r.GetNextPageToken()}
		for _, e := range r.GetEvents() {
			out.Events = append(out.Events, AuditEvent{ID: e.GetEventId(), Type: e.GetEventType(), ActorType: e.GetActorType(),
				ActorID: e.GetActorId(), NodeID: e.GetNodeId(), ResourceType: e.GetResourceType(), ResourceID: e.GetResourceId(),
				Result: e.GetResult(), Reason: e.GetReason(), ClientIP: e.GetClientIp(), Details: e.GetPayloadJson(),
				OccurredAt: optTime(e.GetOccurredAt())})
		}
		return out, nil
	})
}

func optTime(ts *timestamppb.Timestamp) *time.Time {
	if ts == nil || (ts.GetSeconds() == 0 && ts.GetNanos() == 0) {
		return nil
	}
	t := ts.AsTime()
	return &t
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
