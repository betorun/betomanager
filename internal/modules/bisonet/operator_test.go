package bisonet

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"
	"google.golang.org/grpc"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// serviceAccountCtx : clé d'API d'un compte de service (pas d'identifiant
// interne de personne).
func serviceAccountCtx(sa uuid.UUID) map[string]string {
	return map[string]string{"authMethod": "api_key", "iamPrincipal": "serviceAccount:" + sa.String()}
}

type fakeOperatorAdmin struct {
	fakeServiceAdmin
	key *bisonetv2.PreAuthKeySpec
}

func (f *fakeOperatorAdmin) CreatePreAuthKey(ctx context.Context, in *bisonetv2.PreAuthKeySpec, _ ...grpc.CallOption) (*bisonetv2.PreAuthKey, error) {
	f.ctx, f.key = ctx, in
	return &bisonetv2.PreAuthKey{KeyId: "k1", Tags: in.GetTags()}, f.err
}

func (f *fakeOperatorAdmin) CreateService(ctx context.Context, in *bisonetv2.ServiceSpec, opts ...grpc.CallOption) (*bisonetv2.VirtualService, error) {
	f.ctx = ctx
	return f.fakeServiceAdmin.CreateService(ctx, in, opts...)
}

// Opérateur Kubernetes (ADR 0028) : le compte de service agit comme
// « sa:<uuid> » avec le rôle operator, dans les limites de l'API ; les
// routes qui ne lui sont pas ouvertes le refusent.
func TestOperatorServiceAccount(t *testing.T) {
	sa, org := uuid.New(), uuid.NewString()
	op := OrganizationPath{org}
	adm := &fakeOperatorAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{grant: true}}

	// Clé : étiquettes et durée d'une heure au plus obligatoires.
	for name, in := range map[string]CreateKeyInput{
		"sans étiquette":   {OrganizationPath: op, TTLSeconds: 3600},
		"sans durée":       {OrganizationPath: op, Tags: []string{"tag:k8s"}},
		"plus d'une heure": {OrganizationPath: op, Tags: []string{"tag:k8s"}, TTLSeconds: 3601},
	} {
		adm.key = nil
		_, err := h.CreateKey(ctx(serviceAccountCtx(sa)), &in)
		require.True(t, betoerrors.Is(err, betoerrors.CodeInvalidInput), "%s : %v", name, err)
		assert.Nil(t, adm.key, "%s : rien n'est envoyé au control", name)
	}
	_, err := h.CreateKey(ctx(serviceAccountCtx(sa)), &CreateKeyInput{OrganizationPath: op, Reusable: true, PreApproved: true,
		Tags: []string{"tag:k8s"}, TTLSeconds: 3600})
	require.NoError(t, err)
	user, role, ok := bisonet.ActingUser(adm.ctx)
	require.True(t, ok)
	assert.Equal(t, sa, user)
	assert.Equal(t, bisonet.RoleOperator, role)

	// Une personne garde ses clés sans ces limites.
	_, err = h.CreateKey(ctx(person(uuid.New())), &CreateKeyInput{OrganizationPath: op})
	require.NoError(t, err)
	_, role, _ = bisonet.ActingUser(adm.ctx)
	assert.Equal(t, bisonet.RoleAdmin, role)

	// Service : description de l'opérateur imposée à la création.
	_, err = h.CreateService(ctx(serviceAccountCtx(sa)), &CreateServiceInput{OrganizationPath: op, Name: "web",
		ServiceFields: ServiceFields{Description: "Site interne", Ports: []string{"tcp:443"}}})
	require.True(t, betoerrors.Is(err, betoerrors.CodeInvalidInput), "%v", err)
	_, err = h.CreateService(ctx(serviceAccountCtx(sa)), &CreateServiceInput{OrganizationPath: op, Name: "web",
		ServiceFields: ServiceFields{Description: "bisonet-operator: prod/default/web", Ports: []string{"tcp:443"}}})
	require.NoError(t, err)
	_, role, _ = bisonet.ActingUser(adm.ctx)
	assert.Equal(t, bisonet.RoleOperator, role)

	// Routes ouvertes : lister, modifier, supprimer, approuver une machine.
	sp := ServicePath{op, "web"}
	_, err = h.ListServices(ctx(serviceAccountCtx(sa)), &op)
	require.NoError(t, err)
	_, err = h.UpdateService(ctx(serviceAccountCtx(sa)), &UpdateServiceInput{ServicePath: sp, ServiceFields: ServiceFields{Ports: []string{"tcp:443"}}})
	require.True(t, betoerrors.Is(err, betoerrors.CodeInvalidInput), "description de l'opérateur gardée : %v", err)
	_, err = h.UpdateService(ctx(serviceAccountCtx(sa)), &UpdateServiceInput{ServicePath: sp,
		ServiceFields: ServiceFields{Description: "bisonet-operator: prod/default/web", Ports: []string{"tcp:443"}}})
	require.NoError(t, err)
	require.NoError(t, h.DeleteService(ctx(serviceAccountCtx(sa)), &DeleteServiceInput{ServicePath: sp}))
	_, err = h.ApproveServiceHost(ctx(serviceAccountCtx(sa)), &ServiceHostInput{ServicePath: sp, NodeID: "n2"})
	require.NoError(t, err)
	_, err = h.ListNodes(ctx(serviceAccountCtx(sa)), &ListNodesInput{OrganizationPath: op, Tags: []string{"tag:k8s"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"tag:k8s"}, adm.list.GetTagFilter())
	require.NoError(t, h.DeleteNode(ctx(serviceAccountCtx(sa)), &NodePath{OrganizationPath: op, NodeID: "n2"}))

	// Le reste reste aux personnes : retirer une machine d'un service,
	// étiquettes, règles d'accès, journal…
	adm.decision = nil
	_, err = h.RemoveServiceHost(ctx(serviceAccountCtx(sa)), &ServiceHostRemoveInput{ServicePath: sp, NodeID: "n1"})
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
	assert.Nil(t, adm.decision)
	_, err = h.UpdateTags(ctx(serviceAccountCtx(sa)), &TagsInput{NodePath: NodePath{OrganizationPath: op, NodeID: "n1"}, Tags: []string{"tag:x"}})
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
	_, err = h.GetPolicy(ctx(serviceAccountCtx(sa)), &op)
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
	_, err = h.ListKeys(ctx(serviceAccountCtx(sa)), &ListKeysInput{OrganizationPath: op})
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
}
