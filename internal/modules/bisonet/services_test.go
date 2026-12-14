package bisonet

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

type fakeServiceAdmin struct {
	fakeAdmin
	spec     *bisonetv2.ServiceSpec
	deleted  *bisonetv2.ServiceRef
	decision *bisonetv2.ServiceHostDecision
	listed   *bisonetv2.TenantRequest
}

var webService = &bisonetv2.VirtualService{Name: "web", Description: "Site interne", Ports: []string{"tcp:443"},
	VirtualIpv4: "100.100.0.1", VirtualIpv6: "fd7a::1", DnsName: "web.svc.acme.bisonet",
	Hosts: []*bisonetv2.ServiceHost{
		{NodeId: "n1", Hostname: "vps-a", Advertised: true, Approved: true, ApprovedBy: "policy:autoApprovers", Online: true, Healthy: true, Serving: true},
		{NodeId: "n2", Hostname: "vps-b", Advertised: true, Healthy: true},
		{NodeId: "n3", Hostname: "vps-c", Advertised: true, Approved: true, Online: true, HealthDetail: "tcp:8080: connect: connection refused",
			HealthCheckedAt: timestamppb.New(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))},
	}}

func (f *fakeServiceAdmin) ListServices(_ context.Context, in *bisonetv2.TenantRequest, _ ...grpc.CallOption) (*bisonetv2.ServiceList, error) {
	f.listed = in
	return &bisonetv2.ServiceList{Services: []*bisonetv2.VirtualService{webService, {Name: "dns", Ports: []string{"udp:53"}}}}, f.err
}

func (f *fakeServiceAdmin) CreateService(_ context.Context, in *bisonetv2.ServiceSpec, _ ...grpc.CallOption) (*bisonetv2.VirtualService, error) {
	f.spec = in
	return webService, f.err
}

func (f *fakeServiceAdmin) UpdateService(_ context.Context, in *bisonetv2.ServiceSpec, _ ...grpc.CallOption) (*bisonetv2.VirtualService, error) {
	f.spec = in
	return webService, f.err
}

func (f *fakeServiceAdmin) DeleteService(_ context.Context, in *bisonetv2.ServiceRef, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	f.deleted = in
	return &emptypb.Empty{}, f.err
}

func (f *fakeServiceAdmin) DecideServiceHost(_ context.Context, in *bisonetv2.ServiceHostDecision, _ ...grpc.CallOption) (*bisonetv2.VirtualService, error) {
	f.decision = in
	return webService, f.err
}

func TestServices(t *testing.T) {
	adm := &fakeServiceAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{grant: true}}
	org := uuid.NewString()
	op := OrganizationPath{org}
	sp := ServicePath{op, "web"}

	page, err := h.ListServices(ctx(person(uuid.New())), &op)
	require.NoError(t, err)
	assert.Equal(t, org, adm.listed.GetTenantId(), "services limités à l'organisation")
	require.Len(t, page.Services, 2)
	web := page.Services[0]
	assert.Equal(t, "100.100.0.1", web.IPv4)
	assert.Equal(t, "web.svc.acme.bisonet", web.DNSName)
	assert.Equal(t, ServiceHost{NodeID: "n1", Hostname: "vps-a", Advertised: true, Approved: true, ApprovedBy: "rules", Online: true, Healthy: true, Serving: true}, web.Hosts[0])
	assert.Equal(t, ServiceHost{NodeID: "n2", Hostname: "vps-b", Advertised: true, Healthy: true}, web.Hosts[1], "en attente d'un administrateur")
	sick := web.Hosts[2]
	assert.False(t, sick.Healthy, "application en panne")
	assert.Equal(t, "tcp:8080: connect: connection refused", sick.HealthDetail)
	require.NotNil(t, sick.HealthCheckedAt)
	assert.Nil(t, web.Hosts[0].HealthCheckedAt, "absent avant le premier rapport")
	assert.Equal(t, []ServiceHost{}, page.Services[1].Hosts, "listes vides plutôt que null")

	_, err = h.CreateService(ctx(person(uuid.New())), &CreateServiceInput{OrganizationPath: op, Name: "web",
		ServiceFields: ServiceFields{Description: "Site interne", Ports: []string{"tcp:443"}, Reason: "lancement"}})
	require.NoError(t, err)
	assert.Equal(t, &bisonetv2.ServiceSpec{TenantId: org, Name: "web", Description: "Site interne", Ports: []string{"tcp:443"}, Reason: "lancement"}, adm.spec)

	_, err = h.UpdateService(ctx(person(uuid.New())), &UpdateServiceInput{ServicePath: sp, ServiceFields: ServiceFields{Ports: []string{"tcp:443", "tcp:80"}}})
	require.NoError(t, err)
	assert.Equal(t, "web", adm.spec.GetName(), "le nom vient du chemin")
	assert.Equal(t, []string{"tcp:443", "tcp:80"}, adm.spec.GetPorts())

	require.NoError(t, h.DeleteService(ctx(person(uuid.New())), &DeleteServiceInput{ServicePath: sp, Reason: "fin"}))
	assert.Equal(t, &bisonetv2.ServiceRef{TenantId: org, Name: "web", Reason: "fin"}, adm.deleted)

	_, err = h.ApproveServiceHost(ctx(person(uuid.New())), &ServiceHostInput{ServicePath: sp, NodeID: "n2"})
	require.NoError(t, err)
	assert.True(t, adm.decision.GetApprove())
	assert.Equal(t, "n2", adm.decision.GetNodeId())
	_, err = h.RemoveServiceHost(ctx(person(uuid.New())), &ServiceHostRemoveInput{ServicePath: sp, NodeID: "n1"})
	require.NoError(t, err)
	assert.False(t, adm.decision.GetApprove(), "retirer : approve=false")

	// Nom déjà pris (409) et plafond de 64 services (422) : messages de Bisonet.
	adm.err = status.Error(codes.AlreadyExists, "le service web existe déjà")
	_, err = h.CreateService(ctx(person(uuid.New())), &CreateServiceInput{OrganizationPath: op, Name: "web"})
	require.True(t, betoerrors.Is(err, betoerrors.CodeConflict), "%v", err)
	adm.err = status.Error(codes.ResourceExhausted, "64 services au plus")
	_, err = h.CreateService(ctx(person(uuid.New())), &CreateServiceInput{OrganizationPath: op, Name: "x"})
	require.True(t, betoerrors.Is(err, betoerrors.CodeUnprocessable), "%v", err)
}

// Autorités du certificat servi (ADR 0020 de Bisonet, lot 3 : proxy de
// l'API Kubernetes) : relayées à la création, à la modification et en
// lecture.
func TestServicesTLSCA(t *testing.T) {
	adm := &fakeServiceAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{grant: true}}
	org := uuid.NewString()
	pem := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	fields := ServiceFields{Ports: []string{"tcp:443"}, TLSCAPEM: pem}

	_, err := h.CreateService(ctx(person(uuid.New())), &CreateServiceInput{OrganizationPath: OrganizationPath{org}, Name: "k8s-prod", ServiceFields: fields})
	require.NoError(t, err)
	assert.Equal(t, pem, adm.spec.GetTlsCaPem())

	_, err = h.UpdateService(ctx(person(uuid.New())), &UpdateServiceInput{ServicePath: ServicePath{OrganizationPath{org}, "k8s-prod"}, ServiceFields: fields})
	require.NoError(t, err)
	assert.Equal(t, pem, adm.spec.GetTlsCaPem())

	out := serviceOut(&bisonetv2.VirtualService{Name: "k8s-prod", TlsCaPem: pem})
	assert.Equal(t, pem, out.TLSCAPEM)
}
