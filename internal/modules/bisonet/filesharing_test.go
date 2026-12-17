package bisonet

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// fileSharingAdmin : réglage de l'envoi de fichiers côté control.
type fileSharingAdmin struct {
	bisonetv2.AdminServiceClient
	ctx     context.Context
	get     *bisonetv2.TenantRequest
	updated *bisonetv2.FileSharingConfig
}

func (f *fileSharingAdmin) GetFileSharing(ctx context.Context, in *bisonetv2.TenantRequest, _ ...grpc.CallOption) (*bisonetv2.FileSharingConfig, error) {
	f.ctx, f.get = ctx, in
	return &bisonetv2.FileSharingConfig{TenantId: in.GetTenantId(), Enabled: true}, nil
}

func (f *fileSharingAdmin) UpdateFileSharing(ctx context.Context, in *bisonetv2.FileSharingConfig, _ ...grpc.CallOption) (*bisonetv2.FileSharingConfig, error) {
	f.ctx, f.updated = ctx, in
	return &bisonetv2.FileSharingConfig{TenantId: in.GetTenantId(), Enabled: in.GetEnabled(), HideFileNames: in.HideFileNames,
		UpdatedBy: "user:x via bisocloud", UpdatedAt: timestamppb.New(time.Unix(200, 0))}, nil
}

// ADR 0032 de Bisonet, lot 2 : lecture et changement pour la personne,
// avec son rôle (administrateur si bisonet.policy.update est accordée).
func TestFileSharing(t *testing.T) {
	user, org := uuid.New(), uuid.New()
	adm := &fileSharingAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{grant: true}}

	got, err := h.GetFileSharing(ctx(person(user)), &OrganizationPath{org.String()})
	require.NoError(t, err)
	assert.True(t, got.Enabled)
	assert.Nil(t, got.UpdatedAt, "jamais changé : pas de date")
	assert.Equal(t, org.String(), adm.get.GetTenantId())

	got, err = h.UpdateFileSharing(ctx(person(user)), &FileSharingInput{OrganizationPath: OrganizationPath{org.String()}})
	require.NoError(t, err)
	assert.False(t, adm.updated.GetEnabled(), "coupé")
	assert.Nil(t, adm.updated.HideFileNames, "absent : réglage du journal inchangé")
	assert.Equal(t, org.String(), adm.updated.GetTenantId())
	assert.False(t, got.Enabled)
	assert.Equal(t, "user:x via bisocloud", got.UpdatedBy)
	require.NotNil(t, got.UpdatedAt)
	who, role, ok := bisonet.ActingUser(adm.ctx)
	require.True(t, ok)
	assert.Equal(t, user, who)
	assert.Equal(t, bisonet.RoleAdmin, role)

	hide := true
	got, err = h.UpdateFileSharing(ctx(person(user)), &FileSharingInput{OrganizationPath: OrganizationPath{org.String()}, Enabled: true, HideNames: &hide})
	require.NoError(t, err)
	assert.True(t, adm.updated.GetHideFileNames(), "nom masqué transmis")
	assert.True(t, got.HideNames)
}
