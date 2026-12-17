package bisonet

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

type fakePlanAdmin struct {
	fakeAdmin
	asked *bisonetv2.TenantRequest
}

func (f *fakePlanAdmin) GetTenantPlan(ctx context.Context, in *bisonetv2.TenantRequest, _ ...grpc.CallOption) (*bisonetv2.TenantPlan, error) {
	f.ctx, f.asked = ctx, in
	return &bisonetv2.TenantPlan{TenantId: in.GetTenantId(), PlanTier: "standard", MaxNodes: 100, MaxRelays: 3, MaxPublicNodes: 2,
		AuditRetentionDays: 90, RequireDeviceApproval: true, RelayBytesPerSecond: 1 << 20}, f.err
}

// Offre en lecture : les champs utiles au client, jamais les débits relayés ;
// un compte de service n'y a pas accès.
func TestGetNetworkPlan(t *testing.T) {
	adm := &fakePlanAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{grant: true}}
	org := uuid.NewString()

	p, err := h.GetNetworkPlan(ctx(person(uuid.New())), &OrganizationPath{org})
	require.NoError(t, err)
	assert.Equal(t, org, adm.asked.GetTenantId())
	assert.Equal(t, &NetworkPlan{Plan: "standard", MaxNodes: 100, MaxRelays: 3, MaxPublicNodes: 2, AuditRetentionDays: 90, RequireDeviceApproval: true}, p)

	assert.Equal(t, "free", networkPlanOut(&bisonetv2.TenantPlan{}).Plan, "offre vide : gratuite")

	_, err = h.GetNetworkPlan(ctx(serviceAccountCtx(uuid.New())), &OrganizationPath{org})
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
}

type fakeSettingsAdmin struct {
	fakeAdmin
	saved *bisonetv2.TenantSettings
}

func (f *fakeSettingsAdmin) GetTenantSettings(ctx context.Context, in *bisonetv2.TenantRequest, _ ...grpc.CallOption) (*bisonetv2.TenantSettings, error) {
	f.ctx = ctx
	return &bisonetv2.TenantSettings{TenantId: in.GetTenantId(), RequireDeviceApproval: true, KeyTtlDays: 30}, f.err
}

func (f *fakeSettingsAdmin) UpdateTenantSettings(ctx context.Context, in *bisonetv2.TenantSettings, _ ...grpc.CallOption) (*bisonetv2.TenantSettings, error) {
	f.ctx, f.saved = ctx, in
	return in, f.err
}

// Réglages du réseau : lus par un membre, remplacés en entier par un
// administrateur (rôle admin transmis au control) ; jamais par un compte de
// service.
func TestNetworkSettings(t *testing.T) {
	adm := &fakeSettingsAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{grant: true}}
	org := uuid.NewString()

	got, err := h.GetNetworkSettings(ctx(person(uuid.New())), &OrganizationPath{org})
	require.NoError(t, err)
	assert.Equal(t, &NetworkSettings{RequireDeviceApproval: true, KeyTTLDays: 30}, got)

	out, err := h.UpdateNetworkSettings(ctx(person(uuid.New())), &NetworkSettingsInput{OrganizationPath{org}, false, 90, 30})
	require.NoError(t, err)
	assert.Equal(t, &bisonetv2.TenantSettings{TenantId: org, RequireDeviceApproval: false, KeyTtlDays: 90, KeyRotationDays: 30}, adm.saved)
	assert.Equal(t, int32(30), out.KeyRotationDays)
	assert.Equal(t, int32(90), out.KeyTTLDays)
	_, role, _ := bisonet.ActingUser(adm.ctx)
	assert.Equal(t, bisonet.RoleAdmin, role)

	adm.saved = nil
	_, err = h.UpdateNetworkSettings(ctx(serviceAccountCtx(uuid.New())), &NetworkSettingsInput{OrganizationPath{org}, true, 0, 0})
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
	assert.Nil(t, adm.saved)
}
