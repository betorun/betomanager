package service

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

type fakePlans struct {
	cur  *bisonetv2.TenantPlan
	sent *bisonetv2.TenantPlan
}

func (f *fakePlans) GetTenantPlan(_ context.Context, in *bisonetv2.TenantRequest, _ ...grpc.CallOption) (*bisonetv2.TenantPlan, error) {
	c := proto.Clone(f.cur).(*bisonetv2.TenantPlan)
	c.TenantId = in.GetTenantId()
	return c, nil
}

func (f *fakePlans) UpdateTenantPlan(_ context.Context, in *bisonetv2.TenantPlan, _ ...grpc.CallOption) (*bisonetv2.TenantPlan, error) {
	f.sent = in
	return in, nil
}

func TestPlanApplyKeepsTheRest(t *testing.T) {
	f := &fakePlans{cur: &bisonetv2.TenantPlan{PlanTier: "free", MaxNodes: 25, MaxRelays: 2, AuditRetentionDays: 90,
		RequireDeviceApproval: true, RelayBytesPerSecond: 1 << 20, PostureCheckEnabled: true}}
	p := &Plans{Admin: f, Tiers: map[string]configs.BisonetPlan{PlanStandard: {RelayBytesPerSecond: 3 << 20, RelayTenantBytesPerSecond: 12 << 20}}}
	org := uuid.New()

	_, err := p.Apply(context.Background(), org, PlanStandard)
	require.NoError(t, err)
	s := f.sent
	assert.Equal(t, org.String(), s.GetTenantId())
	assert.Equal(t, "standard", s.GetPlanTier())
	assert.Equal(t, int32(25), s.GetMaxNodes(), "offre remplacée entière : le reste est relu et gardé")
	assert.Equal(t, int32(2), s.GetMaxRelays())
	assert.Equal(t, int32(90), s.GetAuditRetentionDays())
	assert.True(t, s.GetRequireDeviceApproval())
	assert.Equal(t, int64(3<<20), s.GetRelayBytesPerSecond(), "débit lu dans la configuration")
	assert.Equal(t, int64(12<<20), s.GetRelayTenantBytesPerSecond())
	assert.False(t, s.GetPostureCheckEnabled(), "options pas prises en charge : laissées vides")
}

func TestPlanApplyWithoutValuesUsesRelayDefault(t *testing.T) {
	f := &fakePlans{cur: &bisonetv2.TenantPlan{PlanTier: "standard", AuditRetentionDays: 90, RelayBytesPerSecond: 3 << 20}}
	p := &Plans{Admin: f}
	_, err := p.Apply(context.Background(), uuid.New(), PlanPremium)
	require.NoError(t, err)
	assert.Equal(t, "premium", f.sent.GetPlanTier())
	assert.Zero(t, f.sent.GetRelayBytesPerSecond(), "aucune valeur en dur : débit par défaut du relais")
	assert.Zero(t, f.sent.GetRelayTenantBytesPerSecond())
}

func TestPlanApplyRefusesUnknownTier(t *testing.T) {
	f := &fakePlans{cur: &bisonetv2.TenantPlan{}}
	_, err := (&Plans{Admin: f}).Apply(context.Background(), uuid.New(), "gold")
	require.Error(t, err)
	assert.Nil(t, f.sent, "rien n'est envoyé")
}
