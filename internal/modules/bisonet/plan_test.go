package bisonet

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"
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
