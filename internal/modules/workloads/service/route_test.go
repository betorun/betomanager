package service

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	k8sprovider "github.com/thekrauss/kubemanager/internal/infrastructure/kubernetes"
	"github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
	"github.com/thekrauss/kubemanager/internal/modules/workloads/workflows"
)

func TestPublicRoute(t *testing.T) {
	saved := configs.AppConfig
	defer func() { configs.AppConfig = saved }()
	project := uuid.MustParse("37f62891-bdce-40b1-be27-833c1fea931c")
	s := &WorkloadService{}

	// Sans IP du point d'entrée : pas d'URL (avant : hôte invalide « web-37f628..sslip.io »).
	configs.AppConfig.Vps.AdressIp = ""
	assert.Equal(t, route{}, publicRoute("web", project, false, s.configProfile()))

	configs.AppConfig.Vps.AdressIp = " 5.196.223.196 "
	configs.AppConfig.Kubernetes.IngressClass = "traefik"
	configs.AppConfig.Kubernetes.IngressNamespace = "kube-system"
	r := publicRoute("web", project, false, s.configProfile())
	assert.Equal(t, "web-37f628.5.196.223.196.sslip.io", r.Host)
	assert.Equal(t, "http://web-37f628.5.196.223.196.sslip.io", r.URL, "URL enregistrée avec le workload")
	assert.Equal(t, "traefik", r.IngressClass)
	assert.Equal(t, "kube-system", r.IngressNamespace)
	assert.Equal(t, "https://web-37f628.5.196.223.196.sslip.io", publicRoute("web", project, true, s.configProfile()).URL)
}

type fakeClusterSettings struct {
	by  map[uuid.UUID]k8sprovider.Settings
	err error
}

func (f fakeClusterSettings) SettingsForProject(_ context.Context, p uuid.UUID) (k8sprovider.Settings, error) {
	return f.by[p], f.err
}

// Lot 2c : un projet d'un autre cluster prend son ingress, son point
// d'entrée et sa classe de disques ; champ vide : celui de la configuration.
func TestProfileFor_ClusterSettings(t *testing.T) {
	saved := configs.AppConfig
	defer func() { configs.AppConfig = saved }()
	configs.AppConfig.Vps.AdressIp = "5.196.223.196"
	configs.AppConfig.Kubernetes.IngressClass = "traefik"
	configs.AppConfig.Kubernetes.IngressNamespace = "kube-system"

	onDefault, onIP, onName := uuid.New(), uuid.New(), uuid.New()
	dns := &fakeDNS{hosts: map[string][]string{"edge.gra.example": {"2001:db8::1", "198.51.100.7"}}}
	s := &WorkloadService{
		DomainCfg: &DomainSettings{Resolver: dns, Target: "5.196.223.196"},
		Clusters: fakeClusterSettings{by: map[uuid.UUID]k8sprovider.Settings{
			onDefault: {ClusterID: "main"},
			onIP:      {ClusterID: "gra", IngressClass: "nginx", IngressNamespace: "ingress-nginx", IngressTarget: "203.0.113.20", StorageClass: "csi-cinder"},
			onName:    {ClusterID: "sbg", IngressTarget: "edge.gra.example"},
		}},
	}
	ctx := context.Background()

	p, err := s.profileFor(ctx, onDefault)
	require.NoError(t, err)
	assert.Equal(t, s.configProfile(), p, "cluster sans réglage : la configuration")

	p, err = s.profileFor(ctx, onIP)
	require.NoError(t, err)
	assert.Equal(t, profile{IngressClass: "nginx", IngressNamespace: "ingress-nginx", PublicIP: "203.0.113.20",
		Target: "203.0.113.20", StorageClass: "csi-cinder"}, p)
	assert.Equal(t, "http://web-"+onIP.String()[:6]+".203.0.113.20.sslip.io",
		routeFor(domain.KindWeb, "web", onIP, false, false, p).URL, "adresse automatique sur le point d'entrée du cluster")

	p, err = s.profileFor(ctx, onName)
	require.NoError(t, err)
	assert.Equal(t, "edge.gra.example", p.Target, "cible des domaines : le nom")
	assert.Equal(t, "198.51.100.7", p.PublicIP, "sslip.io : première IPv4 du nom")
	assert.Equal(t, "traefik", p.IngressClass, "classe non réglée : la configuration")

	// Réglages illisibles : erreur, jamais ceux d'un autre cluster.
	s.Clusters = fakeClusterSettings{err: errors.New("db down")}
	_, err = s.profileFor(ctx, onIP)
	assert.Error(t, err)
}

// Création sur un autre cluster : sa classe de disques, son ingress et son
// point d'entrée ; une classe demandée explicitement reste celle du client.
func TestDeploy_UsesProjectClusterSettings(t *testing.T) {
	saved := configs.AppConfig
	defer func() { configs.AppConfig = saved }()
	configs.AppConfig.Vps.AdressIp = "5.196.223.196"
	configs.AppConfig.Kubernetes.IngressClass = "traefik"

	s, _, dist := createService(t)
	project := uuid.New()
	s.Clusters = fakeClusterSettings{by: map[uuid.UUID]k8sprovider.Settings{
		project: {ClusterID: "gra", IngressClass: "nginx", IngressTarget: "203.0.113.20", StorageClass: "csi-cinder"}}}
	req := createRequest(func(r *domain.CreateWorkloadRequest) {
		r.ProjectID, r.PersistenceEnabled, r.StorageSize = project.String(), true, "1Gi"
	})
	w, err := s.Deploy(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "csi-cinder", w.StorageClass)
	in := dist.args[0].(workflows.DeployWorkloadInput)
	assert.Equal(t, "csi-cinder", in.StorageClass)
	assert.Equal(t, "nginx", in.IngressClass)
	assert.Contains(t, in.ExternalHost, ".203.0.113.20.sslip.io")
	assert.Contains(t, w.ExternalURL, ".203.0.113.20.sslip.io")

	req = createRequest(func(r *domain.CreateWorkloadRequest) {
		r.ProjectID, r.Name, r.StorageClass = project.String(), "other", "fast-ssd"
	})
	w, err = s.Deploy(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "fast-ssd", w.StorageClass, "classe choisie par le client gardée")

	// Réglages illisibles : rien n'est créé.
	s.Clusters = fakeClusterSettings{err: errors.New("db down")}
	_, err = s.Deploy(context.Background(), createRequest(func(r *domain.CreateWorkloadRequest) { r.ProjectID, r.Name = project.String(), "third" }))
	assert.Error(t, err)
}

// Domaine des applications : <nom>-<projet>.<apps_domain>, toujours en https
// (certificat joker par défaut), même si TLS n'est pas demandé. Un projet
// d'un autre cluster (autre point d'entrée) garde sslip.io.
func TestPublicRoute_AppsDomain(t *testing.T) {
	saved := configs.AppConfig
	defer func() { configs.AppConfig = saved }()
	project := uuid.MustParse("37f62891-bdce-40b1-be27-833c1fea931c")
	configs.AppConfig.Vps.AdressIp = "5.196.223.196"
	configs.AppConfig.Kubernetes.AppsDomain = " apps.bisocloud.com. "
	s := &WorkloadService{}

	r := publicRoute("web", project, false, s.configProfile())
	assert.Equal(t, "web-37f628.apps.bisocloud.com", r.Host)
	assert.Equal(t, "https://web-37f628.apps.bisocloud.com", r.URL)
	assert.True(t, r.DefaultCert)

	same, other := uuid.New(), uuid.New()
	s.Clusters = fakeClusterSettings{by: map[uuid.UUID]k8sprovider.Settings{
		same:  {IngressTarget: "5.196.223.196"},
		other: {IngressTarget: "198.51.100.7"},
	}}
	p, err := s.profileFor(context.Background(), same)
	require.NoError(t, err)
	assert.Equal(t, "apps.bisocloud.com", p.AppsDomain, "même point d'entrée")
	p, err = s.profileFor(context.Background(), other)
	require.NoError(t, err)
	assert.Empty(t, p.AppsDomain, "autre cluster : sslip.io")
	r = publicRoute("web", other, false, p)
	assert.Equal(t, "web-"+other.String()[:6]+".198.51.100.7.sslip.io", r.Host)
	assert.False(t, r.DefaultCert)
}

// Adresse de la configuration illisible (« invalid IP » d'un nœud arrêté au
// démarrage) : pas d'adresse automatique plutôt qu'un nom d'hôte faux.
func TestConfigProfile_InvalidPublicIP(t *testing.T) {
	saved := configs.AppConfig
	defer func() { configs.AppConfig = saved }()
	for _, raw := range []string{"invalid IP", "", "2001:db8::1", "edge.example"} {
		configs.AppConfig.Vps.AdressIp = raw
		p := (&WorkloadService{}).configProfile()
		assert.Empty(t, p.PublicIP, raw)
		assert.Empty(t, routeFor(domain.KindWeb, "web", uuid.New(), false, false, p).URL, raw)
	}
	configs.AppConfig.Vps.AdressIp = " 5.196.223.196 "
	assert.Equal(t, "5.196.223.196", (&WorkloadService{}).configProfile().PublicIP)
}

func TestPublicURLBeforeDeploy(t *testing.T) {
	saved := configs.AppConfig
	defer func() { configs.AppConfig = saved }()
	project := uuid.MustParse("37f62891-bdce-40b1-be27-833c1fea931c")
	configs.AppConfig.Vps.AdressIp = "5.196.223.196"
	u, err := (&WorkloadService{}).PublicURL(context.Background(), project, "chat")
	require.NoError(t, err)
	assert.Equal(t, "https://chat-37f628.5.196.223.196.sslip.io", u)
}
