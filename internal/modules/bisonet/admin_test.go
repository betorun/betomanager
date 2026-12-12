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

	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

type fakeAdmin struct {
	bisonetv2.AdminServiceClient
	ctx     context.Context
	list    *bisonetv2.ListNodesRequest
	err     error
	deleted *bisonetv2.NodeID
	renamed *bisonetv2.RenameNodeRequest
}

func (f *fakeAdmin) RenameNode(ctx context.Context, in *bisonetv2.RenameNodeRequest, _ ...grpc.CallOption) (*bisonetv2.NodeDetail, error) {
	f.renamed = in
	if f.err != nil {
		return nil, f.err
	}
	return &bisonetv2.NodeDetail{NodeId: in.GetNodeId(), Hostname: "ip-10-0-0-5", GivenName: in.GetName(),
		Ipv4Inbound: bisonetv2.Ipv4Inbound_IPV4_INBOUND_BLOCKED, Ipv4BlockedBy: "tailscale",
		Ipv4RouteConflicts: 2, Ipv4ConflictVia: "wt0"}, nil
}

func (f *fakeAdmin) ListNodes(ctx context.Context, in *bisonetv2.ListNodesRequest, _ ...grpc.CallOption) (*bisonetv2.ListNodesResponse, error) {
	f.ctx, f.list = ctx, in
	if f.err != nil {
		return nil, f.err
	}
	return &bisonetv2.ListNodesResponse{TotalSize: 1, Nodes: []*bisonetv2.NodeDetail{{
		NodeId: "n1", Hostname: "db-brazzaville", Status: bisonetv2.NodeStatus_NODE_STATUS_APPROVED,
		ApprovedRoutes: []string{"10.0.0.0/24", "0.0.0.0/0"}, LastSeenAt: timestamppb.New(time.Unix(100, 0)),
	}}}, nil
}

func (f *fakeAdmin) ListPreAuthKeys(ctx context.Context, in *bisonetv2.ListPreAuthKeysRequest, _ ...grpc.CallOption) (*bisonetv2.ListPreAuthKeysResponse, error) {
	return &bisonetv2.ListPreAuthKeysResponse{Keys: []*bisonetv2.PreAuthKey{{KeyId: "k1", SecretToken: "bsn_live_secret"}}}, nil
}

func (f *fakeAdmin) DeleteNode(ctx context.Context, in *bisonetv2.NodeID, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	f.deleted = in
	return &emptypb.Empty{}, nil
}

type fakeIAM struct {
	grant bool
	err   error
	got   iam.ResourceName
}

func (f *fakeIAM) TestPermissions(_ context.Context, _ iam.Principal, r iam.ResourceName, perms []iam.Permission) ([]iam.Permission, error) {
	f.got = r
	if f.err != nil {
		return nil, f.err
	}
	if f.grant {
		return perms, nil
	}
	return nil, nil
}

func person(user uuid.UUID) map[string]string {
	return map[string]string{"authMethod": "bearer", "internalUserID": user.String()}
}

func TestListNodesForThePerson(t *testing.T) {
	user, org := uuid.New(), uuid.New()
	adm, perms := &fakeAdmin{}, &fakeIAM{grant: true}
	h := &AdminController{Admin: adm, IAM: perms}

	out, err := h.ListNodes(ctx(person(user)), &ListNodesInput{OrganizationPath: OrganizationPath{org.String()}, Status: "approved", Query: "  db "})
	require.NoError(t, err)
	assert.Equal(t, org.String(), adm.list.GetTenantId(), "l'organisation vient du chemin vérifié par l'IAM")
	assert.Equal(t, bisonetv2.NodeStatus_NODE_STATUS_APPROVED, adm.list.GetStatusFilter())
	assert.Equal(t, "db", adm.list.GetQuery())
	require.Len(t, out.Nodes, 1)
	n := out.Nodes[0]
	assert.Equal(t, "approved", n.Status)
	assert.True(t, n.ExitNode, "0.0.0.0/0 approuvée : nœud de sortie")
	assert.Equal(t, []string{}, n.Tags, "listes vides plutôt que null")
	assert.Equal(t, "unspecified", n.IPv4Inbound, "ancien agent : rien à afficher")
	assert.Equal(t, "", n.IPv4BlockedBy)
	assert.Nil(t, n.KeyExpiresAt)
	require.NotNil(t, n.LastSeenAt)

	got, role, ok := bisonet.ActingUser(adm.ctx)
	require.True(t, ok)
	assert.Equal(t, user, got)
	assert.Equal(t, bisonet.RoleAdmin, role, "bisonet.policy.update accordée : autogroup:admin")
	assert.Equal(t, iam.OrganizationName(org), perms.got)
	_, hasDeadline := adm.ctx.Deadline()
	assert.True(t, hasDeadline)
}

func TestMemberRoleWithoutPolicyUpdate(t *testing.T) {
	adm := &fakeAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{}}
	_, err := h.ListNodes(ctx(person(uuid.New())), &ListNodesInput{OrganizationPath: OrganizationPath{uuid.NewString()}})
	require.NoError(t, err)
	_, role, _ := bisonet.ActingUser(adm.ctx)
	assert.Equal(t, bisonet.RoleMember, role)
}

func TestAdminRefusals(t *testing.T) {
	adm := &fakeAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{}}
	org := OrganizationPath{uuid.NewString()}

	// Compte de service : pas de personne à inscrire au journal de Bisonet.
	_, err := h.ListNodes(ctx(map[string]string{"authMethod": "bearer"}), &ListNodesInput{OrganizationPath: org})
	assert.True(t, betoerrors.Is(err, betoerrors.CodeForbidden))
	// Organisation illisible, filtre inconnu.
	_, err = h.ListNodes(ctx(person(uuid.New())), &ListNodesInput{OrganizationPath: OrganizationPath{"sunupay"}})
	assert.True(t, betoerrors.Is(err, betoerrors.CodeInvalidInput))
	_, err = h.ListNodes(ctx(person(uuid.New())), &ListNodesInput{OrganizationPath: org, Status: "online"})
	assert.True(t, betoerrors.Is(err, betoerrors.CodeInvalidInput))
	assert.Nil(t, adm.list, "le control n'est pas appelé")

	// IAM indisponible : refus, jamais un rôle admin par défaut.
	h.IAM = &fakeIAM{err: context.DeadlineExceeded}
	_, err = h.ListNodes(ctx(person(uuid.New())), &ListNodesInput{OrganizationPath: org})
	assert.True(t, betoerrors.Is(err, betoerrors.CodeServiceUnavailable))
	assert.Nil(t, adm.list)
}

func TestKeysNeverShowTheSecretAgain(t *testing.T) {
	h := &AdminController{Admin: &fakeAdmin{}, IAM: &fakeIAM{}}
	out, err := h.ListKeys(ctx(person(uuid.New())), &ListKeysInput{OrganizationPath: OrganizationPath{uuid.NewString()}})
	require.NoError(t, err)
	require.Len(t, out.Keys, 1)
	assert.Empty(t, out.Keys[0].Secret)
}

func TestDeleteNodeScopedToTheOrganization(t *testing.T) {
	adm := &fakeAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{}}
	org := uuid.New()
	require.NoError(t, h.DeleteNode(ctx(person(uuid.New())), &NodePath{OrganizationPath{org.String()}, "n1"}))
	assert.Equal(t, org.String(), adm.deleted.GetTenantId())
	assert.Equal(t, "n1", adm.deleted.GetNodeId())
}

func TestRenameNode(t *testing.T) {
	adm := &fakeAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{}}
	org := uuid.New()
	n, err := h.RenameNode(ctx(person(uuid.New())), &RenameInput{NodePath: NodePath{OrganizationPath{org.String()}, "n1"}, Name: " db-paris "})
	require.NoError(t, err)
	assert.Equal(t, org.String(), adm.renamed.GetTenantId(), "renommage limité à l'organisation")
	assert.Equal(t, "db-paris", adm.renamed.GetName(), "espaces retirés")
	assert.Equal(t, "db-paris", n.GivenName)
	assert.Equal(t, "ip-10-0-0-5", n.Hostname, "le nom de machine reste visible")
	assert.Equal(t, "blocked", n.IPv4Inbound, "ADR 0011 : IPv4 entrante relayée")
	assert.Equal(t, "tailscale", n.IPv4BlockedBy)
	assert.Equal(t, uint32(2), n.IPv4RouteConflicts, "ADR 0011 : routes en conflit relayées")
	assert.Equal(t, "wt0", n.IPv4ConflictVia)

	// Nom pris : le message de Bisonet (dans la langue de la personne) passe tel quel.
	adm.err = status.Error(codes.AlreadyExists, "Un autre appareil de l'organisation porte déjà ce nom")
	_, err = h.RenameNode(ctx(person(uuid.New())), &RenameInput{NodePath: NodePath{OrganizationPath{org.String()}, "n1"}, Name: "db"})
	require.True(t, betoerrors.Is(err, betoerrors.CodeConflict), "%v", err)
	var be *betoerrors.Error
	require.ErrorAs(t, err, &be)
	assert.Equal(t, "Un autre appareil de l'organisation porte déjà ce nom", be.Message)
}

func TestGRPCErrors(t *testing.T) {
	cases := []struct {
		in      error
		code    string
		message string
	}{
		{status.Error(codes.InvalidArgument, "étiquette non permise : tag:db"), betoerrors.CodeInvalidInput, "étiquette non permise : tag:db"},
		{status.Error(codes.NotFound, "node not found"), betoerrors.CodeNotFound, "node not found"},
		{status.Error(codes.Aborted, "policy version changed"), betoerrors.CodeConflict, "policy version changed"},
		{status.Error(codes.FailedPrecondition, "plan limit"), betoerrors.CodeUnprocessable, "plan limit"},
		{status.Error(codes.Unavailable, "dial tcp 10.0.0.5:443"), betoerrors.CodeServiceUnavailable, ""},
		{status.Error(codes.Unauthenticated, "service certificate rejected"), betoerrors.CodeInternal, ""},
	}
	for _, c := range cases {
		adm := &fakeAdmin{err: c.in}
		h := &AdminController{Admin: adm, IAM: &fakeIAM{}}
		_, err := h.ListNodes(ctx(person(uuid.New())), &ListNodesInput{OrganizationPath: OrganizationPath{uuid.NewString()}})
		require.True(t, betoerrors.Is(err, c.code), "%v → %v", c.in, err)
		var be *betoerrors.Error
		require.ErrorAs(t, err, &be)
		if c.message != "" {
			assert.Equal(t, c.message, be.Message)
		} else {
			assert.NotContains(t, be.Message, "10.0.0.5", "aucun détail interne")
			assert.NotContains(t, be.Message, "certificate")
		}
	}
}
