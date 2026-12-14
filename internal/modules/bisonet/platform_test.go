package bisonet

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
	"github.com/thekrauss/kubemanager/internal/modules/bisonet/service"
)

type fakePlatform struct {
	ctx       context.Context
	search    *bisonetv2.PublicExposureSearch
	suspend   *bisonetv2.PublicExposureSuspendRequest
	plan      *bisonetv2.TenantPlan
	updateErr error
}

func (f *fakePlatform) SearchPublicExposures(ctx context.Context, in *bisonetv2.PublicExposureSearch, _ ...grpc.CallOption) (*bisonetv2.PublicExposureList, error) {
	f.ctx, f.search = ctx, in
	return &bisonetv2.PublicExposureList{Exposures: []*bisonetv2.PublicExposureRecord{{TenantId: "t1", NodeId: "n1", PublicName: "web-a1b2.example.net", Status: "active"}}}, nil
}

func (f *fakePlatform) SuspendPublicExposure(ctx context.Context, in *bisonetv2.PublicExposureSuspendRequest, _ ...grpc.CallOption) (*bisonetv2.PublicExposureRecord, error) {
	f.ctx, f.suspend = ctx, in
	return &bisonetv2.PublicExposureRecord{TenantId: in.GetTenantId(), NodeId: in.GetNodeId(), Status: "suspended", Suspended: in.GetSuspended(), SuspendedReason: in.GetReason()}, nil
}

func (f *fakePlatform) GetTenantPlan(ctx context.Context, in *bisonetv2.TenantRequest, _ ...grpc.CallOption) (*bisonetv2.TenantPlan, error) {
	f.ctx = ctx
	return &bisonetv2.TenantPlan{TenantId: in.GetTenantId(), MaxNodes: 25}, nil
}

func (f *fakePlatform) UpdateTenantPlan(ctx context.Context, in *bisonetv2.TenantPlan, _ ...grpc.CallOption) (*bisonetv2.TenantPlan, error) {
	f.ctx, f.plan = ctx, in
	return in, f.updateErr
}

// Back-office (ADR 0021 de Bisonet) : appels de la plateforme pour une
// personne de l'équipe, jamais avec une personne agissante.
func TestPlatformController(t *testing.T) {
	f := &fakePlatform{}
	h := &PlatformController{Admin: f, Plans: &service.Plans{Admin: f, Tiers: map[string]configs.BisonetPlan{
		service.PlanStandard: {MaxPublicNodes: 2}, service.PlanFree: {MaxPublicNodes: 9}}},
		OrgNames: func(_ context.Context, ids []string) (map[string]string, error) {
			return map[string]string{"t1": "Acme"}, nil
		}}
	staffID, org := uuid.New(), uuid.New()
	noActing := func() {
		t.Helper()
		_, _, acting := bisonet.ActingUser(f.ctx)
		assert.False(t, acting, "un geste de la plateforme ne porte jamais de personne agissante")
		got, ok := bisonet.StaffUser(f.ctx)
		assert.True(t, ok)
		assert.Equal(t, staffID, got)
	}

	res, err := h.SearchPublicExposures(ctx(person(staffID)), &PlatformExposureSearch{Query: "  web-a1 "})
	require.NoError(t, err)
	assert.Equal(t, "web-a1", f.search.GetQuery())
	require.Len(t, res.Exposures, 1)
	assert.Equal(t, "t1", res.Exposures[0].OrganizationID)
	assert.Equal(t, "Acme", res.Exposures[0].OrganizationName)
	assert.Equal(t, "web-a1b2.example.net", res.Exposures[0].PublicName)
	noActing()

	// Suspendre exige un motif ; rétablir non.
	in := &PlatformSuspendInput{OrganizationID: org.String(), NodeID: "n1", Suspended: true, Reason: " x "}
	_, err = h.SuspendPublicExposure(ctx(person(staffID)), in)
	require.True(t, betoerrors.Is(err, betoerrors.CodeInvalidInput), "%v", err)
	assert.Nil(t, f.suspend, "rien n'est envoyé")
	in.Reason = "  hameçonnage signalé "
	out, err := h.SuspendPublicExposure(ctx(person(staffID)), in)
	require.NoError(t, err)
	assert.Equal(t, &bisonetv2.PublicExposureSuspendRequest{TenantId: org.String(), NodeId: "n1", Suspended: true, Reason: "hameçonnage signalé"}, f.suspend)
	assert.Equal(t, org.String(), out.OrganizationID)
	assert.True(t, out.Suspended)
	noActing()
	_, err = h.SuspendPublicExposure(ctx(person(staffID)), &PlatformSuspendInput{OrganizationID: org.String(), NodeID: "n1"})
	require.NoError(t, err)
	assert.False(t, f.suspend.GetSuspended())

	// Offre : lue, puis changée avec les valeurs de la configuration.
	p, err := h.GetTenantPlan(ctx(person(staffID)), &PlatformOrganizationPath{org.String()})
	require.NoError(t, err)
	assert.Equal(t, service.PlanFree, p.Plan, "offre vide : gratuite")
	assert.Equal(t, int32(25), p.MaxNodes)
	noActing()
	p, err = h.SetTenantPlan(ctx(person(staffID)), &TenantPlanInput{PlatformOrganizationPath{org.String()}, service.PlanStandard})
	require.NoError(t, err)
	assert.Equal(t, int32(2), p.MaxPublicNodes)
	assert.Equal(t, int32(25), f.plan.GetMaxNodes(), "le reste de l'offre est gardé")
	noActing()
	_, err = h.SetTenantPlan(ctx(person(staffID)), &TenantPlanInput{PlatformOrganizationPath{org.String()}, service.PlanFree})
	require.NoError(t, err)
	assert.Zero(t, f.plan.GetMaxPublicNodes(), "aucune adresse publique pour l'offre gratuite")

	// Erreur du control : son message est gardé, sans le préfixe interne.
	f.updateErr = status.Error(codes.InvalidArgument, "relay_bytes_per_second too low")
	_, err = h.SetTenantPlan(ctx(person(staffID)), &TenantPlanInput{PlatformOrganizationPath{org.String()}, service.PlanStandard})
	require.True(t, betoerrors.Is(err, betoerrors.CodeInvalidInput), "%v", err)
	assert.Contains(t, err.Error(), "relay_bytes_per_second too low")
	assert.NotContains(t, err.Error(), "bisonet: update plan")

	// Un compte de service n'est pas une personne de l'équipe.
	f.search = nil
	_, err = h.SearchPublicExposures(ctx(serviceAccountCtx(uuid.New())), &PlatformExposureSearch{Query: "web"})
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
	assert.Nil(t, f.search)
	_, err = h.GetTenantPlan(ctx(person(staffID)), &PlatformOrganizationPath{"x"})
	require.True(t, betoerrors.Is(err, betoerrors.CodeInvalidInput), "%v", err)
}
