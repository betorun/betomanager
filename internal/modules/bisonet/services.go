package bisonet

import (
	"context"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// ── Services virtuels (ADR 0019 de Bisonet) ──────────────────────────────
//
// Un service : un nom, des ports, une adresse stable (IPv4 et IPv6) et un nom
// DNS, servis par plusieurs machines. Les machines le proposent (config de
// l'agent) ; un administrateur les approuve. Le control vérifie le nom, les
// ports et le plafond (64 par organisation) et refuse un non-administrateur.

// VirtualService : un service virtuel et les machines qui le proposent.
type VirtualService struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Ports       []string      `json:"ports" description:"Ports du service : « tcp:443 », « udp:53 »"`
	IPv4        string        `json:"ipv4" description:"Adresse IPv4 propre au service"`
	IPv6        string        `json:"ipv6" description:"Adresse IPv6 propre au service"`
	DNSName     string        `json:"dns_name" description:"<nom>.svc.<domaine du réseau> ; vide si les noms d'appareils (MagicDNS) sont coupés"`
	TLSCAPEM    string        `json:"tls_ca_pem" description:"Autorités de certification (PEM) du certificat servi par le service, pour que les clients le vérifient ; vide s'il n'en publie pas"`
	HealthCheck string        `json:"health_check" description:"Vérification faite par les machines qui servent : « tcp » (connexion à chaque port TCP), « http:/chemin » ou « https:/chemin » (GET, sain sous 400)"`
	Hosts       []ServiceHost `json:"hosts"`
	CreatedAt   *time.Time    `json:"created_at"`
}

// ServiceHost : machine qui propose le service.
type ServiceHost struct {
	NodeID     string `json:"node_id"`
	Hostname   string `json:"hostname"`
	Advertised bool   `json:"advertised" description:"La machine annonce le service"`
	Approved   bool   `json:"approved" description:"Approuvée par un administrateur ou par les règles (autoApprovers)"`
	ApprovedBy string `json:"approved_by" description:"rules : approuvée par les règles (autoApprovers) ; user:<id> : par cette personne"`
	Online     bool   `json:"online"`
	// Santé de l'application (lot 2) : la machine fait toutes les 10 s la
	// vérification du service (health_check : connexion à chaque port TCP
	// par défaut, ou GET HTTP(S)) ; un service seulement UDP sans GET n'est
	// jamais vérifié.
	Healthy         bool       `json:"healthy" description:"Vrai tant que la machine n'a signalé aucune panne de l'application"`
	HealthDetail    string     `json:"health_detail" description:"Dernière erreur signalée (une ligne) ; vide quand la machine est saine"`
	HealthCheckedAt *time.Time `json:"health_checked_at" description:"Dernier rapport de santé ; absent avant le premier"`
	Serving         bool       `json:"serving" description:"Annoncé, approuvé, en ligne et sain : la machine reçoit des clients"`
}

// ServicesPage : services de l'organisation.
type ServicesPage struct {
	Services []VirtualService `json:"services"`
}

// ServicePath : un service, par son nom.
type ServicePath struct {
	OrganizationPath
	Name string `path:"service" description:"Nom du service (a-z, 0-9, tiret ; 63 caractères au plus)"`
}

// ServiceFields : ce qui se règle sur un service (le nom ne change pas).
type ServiceFields struct {
	Description string   `json:"description" validate:"max=200" description:"Une ligne, 200 caractères au plus"`
	Ports       []string `json:"ports" validate:"min=1,max=16" description:"1 à 16 ports uniques : « tcp:443 », « udp:53 »"`
	Reason      string   `json:"reason" validate:"max=500" description:"Motif inscrit au journal"`
	// TLSCAPEM : autorités du certificat servi (ADR 0020 de Bisonet, lot 3) ;
	// posées par l'opérateur, vérifiées par Bisonet (1 à 4 certificats).
	TLSCAPEM string `json:"tls_ca_pem" validate:"max=16384" description:"Autorités de certification (PEM, 1 à 4 certificats, 16 Kio au plus) du certificat servi par le service ; vide à la modification : inchangées"`
	// HealthCheck : vérification de l'application (complément de l'ADR 0019
	// de Bisonet) ; le control vérifie la forme.
	HealthCheck string `json:"health_check" validate:"max=300" description:"« tcp » (connexion, par défaut), « http:/chemin » ou « https:/chemin » (GET, sain sous 400) ; vide à la modification : inchangée ; « tcp » la ramène à la connexion"`
}

// CreateServiceInput : nouveau service.
type CreateServiceInput struct {
	OrganizationPath
	Name string `json:"name" validate:"required,max=63" description:"Nom du service (a-z, 0-9, tiret ; 63 caractères au plus)"`
	ServiceFields
}

// UpdateServiceInput : description et ports d'un service.
type UpdateServiceInput struct {
	ServicePath
	ServiceFields
}

// DeleteServiceInput : service à supprimer.
type DeleteServiceInput struct {
	ServicePath
	Reason string `query:"reason" validate:"max=500"`
}

// ServiceHostInput : machine approuvée pour servir le service.
type ServiceHostInput struct {
	ServicePath
	NodeID string `path:"node" description:"Identifiant de l'appareil"`
	Reason string `json:"reason" validate:"max=500"`
}

// ServiceHostRemoveInput : machine qui ne sert plus le service.
type ServiceHostRemoveInput struct {
	ServicePath
	NodeID string `path:"node" description:"Identifiant de l'appareil"`
	Reason string `query:"reason" validate:"max=500"`
}

// OperatorDescriptionPrefix : début imposé de la description d'un service
// créé par l'opérateur Kubernetes (ADR 0028 § 3) :
// « bisonet-operator: <cluster>/<espace>/<service> ». La console y lit le
// badge « Kubernetes ».
const OperatorDescriptionPrefix = "bisonet-operator: "

// operatorDescription : un compte de service décrit ses services
// « bisonet-operator: … », à la création comme à la modification (le
// control le revérifie).
func operatorDescription(c *gin.Context, description string) error {
	if _, sa := serviceAccount(c); sa && !strings.HasPrefix(description, OperatorDescriptionPrefix) {
		return betoerrors.New(betoerrors.CodeInvalidInput,
			"a service created by the Kubernetes operator is described as \"bisonet-operator: <cluster>/<namespace>/<service>\"")
	}
	return nil
}

// ListServices : services virtuels de l'organisation.
func (h *AdminController) ListServices(c *gin.Context, in *OrganizationPath) (*ServicesPage, error) {
	return runOperator(h, c, in.OrganizationID, func(ctx context.Context, org string) (*ServicesPage, error) {
		l, err := h.Admin.ListServices(ctx, &bisonetv2.TenantRequest{TenantId: org})
		if err != nil {
			return nil, err
		}
		out := make([]VirtualService, 0, len(l.GetServices()))
		for _, s := range l.GetServices() {
			out = append(out, serviceOut(s))
		}
		return &ServicesPage{Services: out}, nil
	})
}

// CreateService : créer un service virtuel.
func (h *AdminController) CreateService(c *gin.Context, in *CreateServiceInput) (*VirtualService, error) {
	if err := operatorDescription(c, in.Description); err != nil {
		return nil, err
	}
	return runOperator(h, c, in.OrganizationID, func(ctx context.Context, org string) (*VirtualService, error) {
		return serviceResult(h.Admin.CreateService(ctx, &bisonetv2.ServiceSpec{TenantId: org, Name: in.Name,
			Description: in.Description, Ports: in.Ports, Reason: in.Reason, TlsCaPem: in.TLSCAPEM, HealthCheck: in.HealthCheck}))
	})
}

// UpdateService : changer la description et les ports d'un service.
func (h *AdminController) UpdateService(c *gin.Context, in *UpdateServiceInput) (*VirtualService, error) {
	if err := operatorDescription(c, in.Description); err != nil {
		return nil, err
	}
	return runOperator(h, c, in.OrganizationID, func(ctx context.Context, org string) (*VirtualService, error) {
		return serviceResult(h.Admin.UpdateService(ctx, &bisonetv2.ServiceSpec{TenantId: org, Name: in.Name,
			Description: in.Description, Ports: in.Ports, Reason: in.Reason, TlsCaPem: in.TLSCAPEM, HealthCheck: in.HealthCheck}))
	})
}

// DeleteService : supprimer un service (ses clients perdent l'accès).
func (h *AdminController) DeleteService(c *gin.Context, in *DeleteServiceInput) error {
	_, err := runOperator(h, c, in.OrganizationID, func(ctx context.Context, org string) (struct{}, error) {
		_, err := h.Admin.DeleteService(ctx, &bisonetv2.ServiceRef{TenantId: org, Name: in.Name, Reason: in.Reason})
		return struct{}{}, err
	})
	return err
}

// ApproveServiceHost : approuver une machine pour servir le service.
func (h *AdminController) ApproveServiceHost(c *gin.Context, in *ServiceHostInput) (*VirtualService, error) {
	return h.decideHost(c, in.ServicePath, in.NodeID, true, in.Reason)
}

// RemoveServiceHost : retirer l'approbation d'une machine.
func (h *AdminController) RemoveServiceHost(c *gin.Context, in *ServiceHostRemoveInput) (*VirtualService, error) {
	return h.decideHost(c, in.ServicePath, in.NodeID, false, in.Reason)
}

// decideHost : le compte de service de l'opérateur peut approuver une
// machine, jamais la retirer (ADR 0028 § 3) ; la route du retrait le refuse
// déjà (PersonPerm), acting le refuse aussi.
func (h *AdminController) decideHost(c *gin.Context, p ServicePath, node string, approve bool, reason string) (*VirtualService, error) {
	return runAs(h, c, p.OrganizationID, approve, func(ctx context.Context, org string) (*VirtualService, error) {
		return serviceResult(h.Admin.DecideServiceHost(ctx, &bisonetv2.ServiceHostDecision{TenantId: org, Name: p.Name,
			NodeId: node, Approve: approve, Reason: reason}))
	})
}

func serviceResult(s *bisonetv2.VirtualService, err error) (*VirtualService, error) {
	if err != nil {
		return nil, err
	}
	out := serviceOut(s)
	return &out, nil
}

func serviceOut(s *bisonetv2.VirtualService) VirtualService {
	hosts := make([]ServiceHost, 0, len(s.GetHosts()))
	for _, x := range s.GetHosts() {
		hosts = append(hosts, ServiceHost{NodeID: x.GetNodeId(), Hostname: x.GetHostname(), Advertised: x.GetAdvertised(),
			Approved: x.GetApproved(), ApprovedBy: approvedBy(x.GetApprovedBy()), Online: x.GetOnline(),
			Healthy: x.GetHealthy(), HealthDetail: x.GetHealthDetail(), HealthCheckedAt: optTime(x.GetHealthCheckedAt()), Serving: x.GetServing()})
	}
	return VirtualService{Name: s.GetName(), Description: s.GetDescription(), Ports: orEmpty(s.GetPorts()),
		IPv4: s.GetVirtualIpv4(), IPv6: s.GetVirtualIpv6(), DNSName: s.GetDnsName(), TLSCAPEM: s.GetTlsCaPem(), HealthCheck: s.GetHealthCheck(), Hosts: hosts, CreatedAt: optTime(s.GetCreatedAt())}
}

// approvedBy : « rules » (autoApprovers) ou « user:<id> », comme les routes.
func approvedBy(by string) string {
	return approvers(map[string]string{"": by})[""]
}
