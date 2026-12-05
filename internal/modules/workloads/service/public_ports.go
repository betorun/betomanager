package service

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
	"github.com/thekrauss/kubemanager/internal/modules/workloads/repository"
)

// Ports publics TCP et UDP (ADR 0027). Le Service NodePort et la
// NetworkPolicy d'un conteneur sont posés par l'API, hors du chart : un
// retour arrière Helm ne rouvre jamais un port retiré, et le port public
// écrit dans le Service ne change pas d'un déploiement à l'autre.

// PortSettings : réglages des ports publics (nil ou Enabled faux : coupés).
type PortSettings struct {
	Enabled bool
}

// PortsGate : préalables du compte pour publier un nouveau port (solde).
// nil : aucun.
type PortsGate interface {
	CanPublish(ctx context.Context, project uuid.UUID) error
}

// publicPortsSuffix : nom des objets <conteneur>-public.
const publicPortsSuffix = "-public"

// publicPortsLabel : objets posés pour les ports publics (relevé, ménage).
const publicPortsLabel = "betorun.io/public-ports"

func (s *WorkloadService) portsReady() error {
	if s.Ports == nil || s.PortsCfg == nil || !s.PortsCfg.Enabled {
		return domain.ErrPublicPortsUnavailable
	}
	return nil
}

// portsHost : hôte des adresses : ports.<domaine des applications>, sinon
// l'IP ou le nom du point d'entrée du cluster.
func (s *WorkloadService) portsHost(ctx context.Context, project uuid.UUID) string {
	prof, err := s.profileFor(ctx, project)
	if err != nil {
		return ""
	}
	switch {
	case prof.AppsDomain != "":
		return "ports." + prof.AppsDomain
	case prof.PublicIP != "":
		return prof.PublicIP
	}
	return prof.Target
}

// ListPublicPorts : ports publiés d'un conteneur.
func (s *WorkloadService) ListPublicPorts(ctx context.Context, workload uuid.UUID) (*domain.PublicPortsResponse, error) {
	if err := s.portsReady(); err != nil {
		return nil, err
	}
	w, err := s.Repo.GetByID(ctx, workload)
	if err != nil {
		return nil, err
	}
	ports, err := s.Ports.Active(ctx, workload)
	if err != nil {
		return nil, err
	}
	return s.portsResponse(ctx, w, ports)
}

func (s *WorkloadService) portsResponse(ctx context.Context, w *domain.Workload, ports []domain.PublicPort) (*domain.PublicPortsResponse, error) {
	used, max, err := s.Ports.Usage(ctx, w.ProjectID)
	if err != nil {
		return nil, err
	}
	enabled, err := s.Ports.OrgEnabled(ctx, w.ProjectID)
	if err != nil {
		return nil, err
	}
	host := s.portsHost(ctx, w.ProjectID)
	out := &domain.PublicPortsResponse{Ports: make([]domain.PublicPortView, 0, len(ports)), Host: host, Enabled: enabled,
		MaxPerWorkload: domain.MaxPublicPortsPerWorkload, ProjectMax: max, ProjectUsed: used}
	for _, p := range ports {
		out.Ports = append(out.Ports, domain.PublicPortView{Protocol: p.Protocol, ContainerPort: p.ContainerPort,
			PublicPort: p.NodePort, Address: domain.PublicPortAddress(host, p.NodePort), CreatedAt: p.CreatedAt})
	}
	return out, nil
}

// SetPublicPorts : la liste publiée du conteneur devient req.Ports.
func (s *WorkloadService) SetPublicPorts(ctx context.Context, workload uuid.UUID, req domain.SetPublicPortsRequest, by string) (*domain.PublicPortsResponse, error) {
	if err := s.portsReady(); err != nil {
		return nil, err
	}
	w, err := s.Repo.GetByID(ctx, workload)
	if err != nil {
		return nil, err
	}
	if err := ensureNotDeleting(w); err != nil {
		return nil, err
	}
	want, err := domain.NormalizePublicPorts(kindOf(w), w.TargetPort, req.Ports)
	if err != nil {
		return nil, err
	}
	current, err := s.Ports.Active(ctx, workload)
	if err != nil {
		return nil, err
	}
	if adds(current, want) {
		// Retirer reste toujours permis (organisation retirée, solde épuisé).
		enabled, err := s.Ports.OrgEnabled(ctx, w.ProjectID)
		if err != nil {
			return nil, err
		}
		if !enabled {
			return nil, domain.ErrPublicPortsNotEnabled
		}
		if s.PortsGate != nil {
			if err := s.PortsGate.CanPublish(ctx, w.ProjectID); err != nil {
				return nil, err
			}
		}
	}
	kube, err := s.cluster(ctx, w)
	if err != nil {
		return nil, err
	}
	busy, err := clusterNodePorts(ctx, kube.Client, w)
	if err != nil {
		return nil, err
	}
	res, err := s.Ports.Replace(ctx, repository.ReplacePorts{Project: w.ProjectID, Workload: w.ID,
		ClusterKey: clusterKey(kube.ClusterID), Want: want, By: by, Busy: busy, Now: time.Now().UTC()})
	if err != nil {
		return nil, err
	}
	audit.Annotate(ctx, "public_ports", portsSummary(res.Ports))
	if len(res.Added) > 0 {
		audit.Annotate(ctx, "public_ports_added", portsSummary(res.Added))
		s.warnIfRangeFull(ctx, clusterKey(kube.ClusterID))
	}
	if len(res.Released) > 0 {
		audit.Annotate(ctx, "public_ports_removed", portsSummary(res.Released))
	}
	// La base fait foi : un échec ici est repris au prochain appel.
	if err := applyPublicPorts(ctx, kube.Client, w, res.Ports); err != nil {
		return nil, err
	}
	return s.portsResponse(ctx, w, res.Ports)
}

// adds : want contient un port pas encore publié.
func adds(current []domain.PublicPort, want []domain.PublicPortSpec) bool {
	have := map[string]bool{}
	for _, p := range current {
		have[p.Protocol+"/"+strconv.Itoa(p.ContainerPort)] = true
	}
	for _, p := range want {
		if !have[p.Protocol+"/"+strconv.Itoa(p.Port)] {
			return true
		}
	}
	return false
}

func portsSummary(ports []domain.PublicPort) []string {
	out := make([]string, 0, len(ports))
	for _, p := range ports {
		out = append(out, p.Protocol+"/"+strconv.Itoa(p.ContainerPort)+"→"+strconv.Itoa(p.NodePort))
	}
	return out
}

func clusterKey(id string) string {
	if id == "" {
		return "default"
	}
	return id
}

// clusterNodePorts : ports NodePort déjà pris sur le cluster, hors des
// objets de ce conteneur (relus et réécrits ensuite).
func clusterNodePorts(ctx context.Context, kube kubernetes.Interface, w *domain.Workload) (map[int]bool, error) {
	list, err := kube.CoreV1().Services("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	busy := map[int]bool{}
	for _, svc := range list.Items {
		if svc.Namespace == w.Namespace && svc.Name == w.Name+publicPortsSuffix {
			continue
		}
		for _, p := range svc.Spec.Ports {
			if p.NodePort > 0 {
				busy[int(p.NodePort)] = true
			}
		}
	}
	return busy, nil
}

// applyPublicPorts : Service NodePort et NetworkPolicy du conteneur
// (aucun port : les deux sont supprimés).
func applyPublicPorts(ctx context.Context, kube kubernetes.Interface, w *domain.Workload, ports []domain.PublicPort) error {
	name := w.Name + publicPortsSuffix
	svcAPI := kube.CoreV1().Services(w.Namespace)
	polAPI := kube.NetworkingV1().NetworkPolicies(w.Namespace)
	if len(ports) == 0 {
		if err := svcAPI.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		if err := polAPI.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		return nil
	}
	svc, pol := publicPortObjects(w, ports)
	// Politique d'abord : le port n'est ouvert qu'une fois filtré.
	cur, err := polAPI.Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		if _, err := polAPI.Create(ctx, pol, metav1.CreateOptions{}); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		cur.Labels, cur.Spec = pol.Labels, pol.Spec
		if _, err := polAPI.Update(ctx, cur, metav1.UpdateOptions{}); err != nil {
			return err
		}
	}
	curSvc, err := svcAPI.Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		_, err = svcAPI.Create(ctx, svc, metav1.CreateOptions{})
		return err
	case err != nil:
		return err
	}
	curSvc.Labels = svc.Labels
	curSvc.Spec.Type, curSvc.Spec.ExternalTrafficPolicy = svc.Spec.Type, svc.Spec.ExternalTrafficPolicy
	curSvc.Spec.Selector, curSvc.Spec.Ports = svc.Spec.Selector, svc.Spec.Ports
	_, err = svcAPI.Update(ctx, curSvc, metav1.UpdateOptions{})
	return err
}

// publicPortObjects : objets voulus pour ces ports.
func publicPortObjects(w *domain.Workload, ports []domain.PublicPort) (*corev1.Service, *networkingv1.NetworkPolicy) {
	name := w.Name + publicPortsSuffix
	labels := map[string]string{publicPortsLabel: "true", "app.kubernetes.io/managed-by": "betorun",
		"km-workload-id": w.ID.String()}
	selector := map[string]string{"app": w.Name}
	svcPorts := make([]corev1.ServicePort, 0, len(ports))
	polPorts := make([]networkingv1.NetworkPolicyPort, 0, len(ports))
	for _, p := range ports {
		proto := corev1.ProtocolTCP
		if p.Protocol == domain.ProtocolUDP {
			proto = corev1.ProtocolUDP
		}
		target := intstr.FromInt(p.ContainerPort)
		svcPorts = append(svcPorts, corev1.ServicePort{Name: p.Protocol + "-" + strconv.Itoa(p.ContainerPort), Protocol: proto,
			Port: int32(p.ContainerPort), TargetPort: target, NodePort: int32(p.NodePort)})
		pr := proto
		polPorts = append(polPorts, networkingv1.NetworkPolicyPort{Protocol: &pr, Port: &target})
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: w.Namespace, Labels: labels},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeNodePort,
			// Le conteneur voit la vraie adresse du client.
			ExternalTrafficPolicy: corev1.ServiceExternalTrafficPolicyLocal,
			Selector:              selector,
			Ports:                 svcPorts,
		},
	}
	// Ouvert à tout Internet, sur ces seuls ports : c'est le sens d'un port
	// public (un autre client le joint de toute façon par l'adresse publique).
	pol := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: w.Namespace, Labels: labels},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: selector},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{
					{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0"}},
					{IPBlock: &networkingv1.IPBlock{CIDR: "::/0"}},
				},
				Ports: polPorts,
			}},
		},
	}
	return svc, pol
}

// SetOrganizationPublicPorts : autorisation donnée ou retirée par l'équipe.
// Retirée : toutes les publications de l'organisation sont coupées (ports
// rendus, gardés 7 jours). Rend le nombre de conteneurs coupés.
func (s *WorkloadService) SetOrganizationPublicPorts(ctx context.Context, org uuid.UUID, enabled bool, by string) (int, error) {
	if s.Ports == nil {
		return 0, domain.ErrPublicPortsUnavailable
	}
	found, err := s.Ports.SetOrgEnabled(ctx, org, enabled)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, gorm.ErrRecordNotFound
	}
	audit.Annotate(ctx, "public_ports_enabled", enabled)
	if enabled {
		return 0, nil
	}
	ids, err := s.Ports.OrgWorkloads(ctx, org)
	if err != nil {
		return 0, err
	}
	cut := 0
	for _, id := range ids {
		if err := s.unpublishAll(ctx, id, by); err != nil {
			return cut, err
		}
		cut++
	}
	audit.Annotate(ctx, "public_ports_cut", cut)
	return cut, nil
}

// unpublishAll : retire tous les ports d'un conteneur (geste de l'équipe).
func (s *WorkloadService) unpublishAll(ctx context.Context, workload uuid.UUID, by string) error {
	w, err := s.Repo.GetByID(ctx, workload)
	if err != nil {
		return err
	}
	kube, err := s.cluster(ctx, w)
	if err != nil {
		return err
	}
	if _, err := s.Ports.Replace(ctx, repository.ReplacePorts{Project: w.ProjectID, Workload: w.ID,
		ClusterKey: clusterKey(kube.ClusterID), Want: nil, By: by, Now: time.Now().UTC()}); err != nil {
		return err
	}
	return applyPublicPorts(ctx, kube.Client, w, nil)
}

// SetProjectMaxPublicPorts : plafond d'un projet (équipe). Abaisser le
// plafond ne coupe rien : seules les nouvelles publications sont refusées.
func (s *WorkloadService) SetProjectMaxPublicPorts(ctx context.Context, project uuid.UUID, max int) error {
	if s.Ports == nil {
		return domain.ErrPublicPortsUnavailable
	}
	found, err := s.Ports.SetProjectMax(ctx, project, max)
	if err != nil {
		return err
	}
	if !found {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// ── Équipe (back-office) ────────────────────────────────────────────────

// warnIfRangeFull : alerte dans les journaux quand la plage d'un cluster est
// prise à 90 % (ports actifs et en quarantaine). Le back-office l'affiche aussi.
func (s *WorkloadService) warnIfRangeFull(ctx context.Context, cluster string) {
	usage, err := s.Ports.ClusterUsage(ctx, time.Now().UTC().Add(-domain.PublicPortQuarantine))
	if err != nil {
		return
	}
	for _, u := range usage {
		if u.ClusterKey == cluster && u.NearlyFull {
			s.warn("public ports range nearly full", "cluster", cluster, "active", u.Active, "quarantined", u.Quarantined, "free", u.Free)
		}
	}
}

// AdminListPublicPorts : ports publiés (d'un cluster, d'une organisation si
// donnés) et occupation de la plage de chaque cluster.
func (s *WorkloadService) AdminListPublicPorts(ctx context.Context, cluster string, org *uuid.UUID) (*domain.AdminPublicPortsResponse, error) {
	if s.Ports == nil {
		return nil, domain.ErrPublicPortsUnavailable
	}
	usage, err := s.Ports.ClusterUsage(ctx, time.Now().UTC().Add(-domain.PublicPortQuarantine))
	if err != nil {
		return nil, err
	}
	ports, err := s.Ports.AdminList(ctx, cluster, org)
	if err != nil {
		return nil, err
	}
	return &domain.AdminPublicPortsResponse{Enabled: s.PortsCfg != nil && s.PortsCfg.Enabled, Clusters: usage, Ports: ports}, nil
}

// CutPublicPort : l'équipe retire un port publié (abus, attaque). Les autres
// ports du conteneur restent publiés ; le port rendu est gardé 7 jours.
func (s *WorkloadService) CutPublicPort(ctx context.Context, id uuid.UUID, by string) (*domain.PublicPort, error) {
	if s.Ports == nil {
		return nil, domain.ErrPublicPortsUnavailable
	}
	p, err := s.Ports.Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.ReleasedAt != nil || p.WorkloadID == nil || p.ProjectID == nil {
		return nil, gorm.ErrRecordNotFound
	}
	w, err := s.Repo.GetByID(ctx, *p.WorkloadID)
	if err != nil {
		return nil, err
	}
	current, err := s.Ports.Active(ctx, w.ID)
	if err != nil {
		return nil, err
	}
	want := make([]domain.PublicPortSpec, 0, len(current))
	for _, c := range current {
		if c.ID != p.ID {
			want = append(want, domain.PublicPortSpec{Protocol: c.Protocol, Port: c.ContainerPort})
		}
	}
	kube, err := s.cluster(ctx, w)
	if err != nil {
		return nil, err
	}
	res, err := s.Ports.Replace(ctx, repository.ReplacePorts{Project: w.ProjectID, Workload: w.ID,
		ClusterKey: clusterKey(kube.ClusterID), Want: want, By: by, Now: time.Now().UTC()})
	if err != nil {
		return nil, err
	}
	audit.Annotate(ctx, "public_port_cut", portsSummary([]domain.PublicPort{*p}))
	audit.Annotate(ctx, "workload", w.Name)
	if err := applyPublicPorts(ctx, kube.Client, w, res.Ports); err != nil {
		return nil, err
	}
	return p, nil
}

// OrganizationPublicPorts : autorisation d'une organisation et ses ports publiés.
func (s *WorkloadService) OrganizationPublicPorts(ctx context.Context, org uuid.UUID) (*domain.OrganizationPublicPorts, error) {
	if s.Ports == nil {
		return nil, domain.ErrPublicPortsUnavailable
	}
	enabled, found, err := s.Ports.OrgState(ctx, org)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, gorm.ErrRecordNotFound
	}
	ports, err := s.Ports.AdminList(ctx, "", &org)
	if err != nil {
		return nil, err
	}
	return &domain.OrganizationPublicPorts{Enabled: enabled, Ports: ports}, nil
}
