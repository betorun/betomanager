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
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

type fakePublicAdmin struct {
	fakeAdmin
	listed  *bisonetv2.TenantRequest
	blocked *bisonetv2.PublicExposureBlockRequest
}

var exposure = &bisonetv2.PublicExposureRecord{NodeId: "n1", Hostname: "web", PublicName: "web-a1b2.example.net", Status: "active",
	EnabledAt: timestamppb.New(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)), Connections_30D: 12, Bytes_30D: 4096,
	Usage: []*bisonetv2.PublicUsageDay{{Day: "2026-12-13", Connections: 12, Bytes: 4096}}}

func (f *fakePublicAdmin) ListPublicExposures(ctx context.Context, in *bisonetv2.TenantRequest, _ ...grpc.CallOption) (*bisonetv2.PublicExposureList, error) {
	f.ctx, f.listed = ctx, in
	return &bisonetv2.PublicExposureList{Exposures: []*bisonetv2.PublicExposureRecord{exposure, {NodeId: "n2", Status: "plan"}}, MaxPublicNodes: 1}, f.err
}

func (f *fakePublicAdmin) SetPublicExposureBlocked(ctx context.Context, in *bisonetv2.PublicExposureBlockRequest, _ ...grpc.CallOption) (*bisonetv2.PublicExposureRecord, error) {
	f.ctx, f.blocked = ctx, in
	return &bisonetv2.PublicExposureRecord{NodeId: in.GetNodeId(), Status: "blocked", Blocked: true, BlockedBy: "user:x", BlockedReason: in.GetReason()}, f.err
}

// Exposition publique (ADR 0021 de Bisonet) : lecture et fermeture pour
// une personne de l'organisation ; jamais pour un compte de service.
func TestPublicExposures(t *testing.T) {
	adm := &fakePublicAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{grant: true}}
	org := uuid.NewString()
	op := OrganizationPath{org}

	page, err := h.ListPublicExposures(ctx(person(uuid.New())), &op)
	require.NoError(t, err)
	assert.Equal(t, org, adm.listed.GetTenantId())
	assert.Equal(t, int32(1), page.MaxPublicNodes)
	require.Len(t, page.Exposures, 2)
	e := page.Exposures[0]
	assert.Equal(t, "web-a1b2.example.net", e.PublicName)
	assert.Equal(t, int64(12), e.Connections30d)
	assert.Equal(t, []PublicUsageDay{{Day: "2026-12-13", Connections: 12, Bytes: 4096}}, e.Usage)
	require.NotNil(t, e.EnabledAt)
	assert.Equal(t, []PublicUsageDay{}, page.Exposures[1].Usage, "liste vide plutôt que null")
	assert.Nil(t, page.Exposures[1].EnabledAt)

	out, err := h.SetPublicExposureBlocked(ctx(person(uuid.New())), &PublicExposureBlockInput{NodePath: NodePath{op, "n1"}, Blocked: true, Reason: "abus"})
	require.NoError(t, err)
	assert.Equal(t, &bisonetv2.PublicExposureBlockRequest{TenantId: org, NodeId: "n1", Blocked: true, Reason: "abus"}, adm.blocked)
	assert.Equal(t, "blocked", out.Status)
	_, role, _ := bisonet.ActingUser(adm.ctx)
	assert.Equal(t, bisonet.RoleAdmin, role)

	sa := uuid.New()
	_, err = h.ListPublicExposures(ctx(serviceAccountCtx(sa)), &op)
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
	adm.blocked = nil
	_, err = h.SetPublicExposureBlocked(ctx(serviceAccountCtx(sa)), &PublicExposureBlockInput{NodePath: NodePath{op, "n1"}, Blocked: false})
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
	assert.Nil(t, adm.blocked)
}

// Certificat de l'adresse publique : absent tant que l'appareil n'a rien
// dit, état et dates sinon.
func TestPublicCertificateOut(t *testing.T) {
	assert.Nil(t, publicCertOut(nil), "jamais signalé : rien")
	at := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	until := at.Add(90 * 24 * time.Hour)
	ok := publicCertOut(&bisonetv2.PublicCertificate{State: bisonetv2.PublicCertState_PUBLIC_CERT_STATE_OK,
		CheckedAt: timestamppb.New(at), NotAfter: timestamppb.New(until)})
	require.NotNil(t, ok)
	assert.Equal(t, "ok", ok.State)
	require.NotNil(t, ok.CheckedAt)
	assert.True(t, ok.CheckedAt.Equal(at))
	require.NotNil(t, ok.NotAfter)
	assert.True(t, ok.NotAfter.Equal(until))

	failed := publicCertOut(&bisonetv2.PublicCertificate{State: bisonetv2.PublicCertState_PUBLIC_CERT_STATE_FAILED, Error: "rejectedIdentifier"})
	assert.Equal(t, "failed", failed.State)
	assert.Equal(t, "rejectedIdentifier", failed.Error)
	assert.Nil(t, failed.CheckedAt, "repris du cache : pas d'heure d'essai")
	assert.Nil(t, failed.NotAfter)

	assert.Equal(t, "pending", publicCertOut(&bisonetv2.PublicCertificate{State: bisonetv2.PublicCertState_PUBLIC_CERT_STATE_PENDING}).State)
	assert.Equal(t, "unknown", publicCertOut(&bisonetv2.PublicCertificate{}).State)

	out := publicOut(&bisonetv2.PublicExposureRecord{NodeId: "n", Certificate: &bisonetv2.PublicCertificate{State: bisonetv2.PublicCertState_PUBLIC_CERT_STATE_FAILED}})
	require.NotNil(t, out.Certificate)
	assert.Equal(t, "failed", out.Certificate.State)
}
