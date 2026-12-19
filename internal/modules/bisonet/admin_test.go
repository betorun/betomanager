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
		Ipv4RouteConflicts: 2, Ipv4ConflictVia: "wt0", Ipv6Unavailable: true, DeviceModel: "Dell Precision 5550",
		RouteApprovedBy: map[string]string{"10.0.0.0/24": "policy:autoApprovers", "0.0.0.0/0": "user:2b1c0d6e-1111-4c2d-9e3f-000000000001 via bisocloud"}}, nil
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
	assert.False(t, n.AdvertiseConnector)
	assert.Equal(t, []string{}, n.ConnectorApps, "connecteur absent : liste vide")
	c := nodeOut(&bisonetv2.NodeDetail{AdvertiseConnector: true, ConnectorApps: []string{"erp", "github"}})
	assert.True(t, c.AdvertiseConnector)
	assert.Equal(t, []string{"erp", "github"}, c.ConnectorApps)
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
	assert.True(t, n.IPv6Unavailable, "ADR 0011 : IPv6 coupée relayée")
	assert.Equal(t, "Dell Precision 5550", n.DeviceModel, "modèle de l'appareil relayé")
	assert.Equal(t, map[string]string{"10.0.0.0/24": "rules", "0.0.0.0/0": "user:2b1c0d6e-1111-4c2d-9e3f-000000000001"}, n.RouteApprovedBy,
		"ADR 0009 : approbation par les règles ou par une personne, sans le service")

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

type fakeNetwork struct {
	bisonetv2.NetworkServiceClient
	updated *bisonetv2.DNSConfig
}

func (f *fakeNetwork) UpdateDNSConfig(_ context.Context, in *bisonetv2.DNSConfig, _ ...grpc.CallOption) (*bisonetv2.DNSConfig, error) {
	f.updated = in
	return in, nil
}

func (f *fakeNetwork) GetDNSConfig(_ context.Context, in *bisonetv2.TenantRequest, _ ...grpc.CallOption) (*bisonetv2.DNSConfig, error) {
	return &bisonetv2.DNSConfig{TenantId: in.GetTenantId(), MagicDnsEnabled: true, BaseDomain: "acme.bisonet"}, nil
}

func TestDNSSearchDomainsAndRoutes(t *testing.T) {
	net := &fakeNetwork{}
	h := &AdminController{Admin: &fakeAdmin{}, Network: net, IAM: &fakeIAM{}}
	org := uuid.NewString()

	// Lecture sans domaines ni routes : listes vides, jamais null pour la console.
	got, err := h.GetDNS(ctx(person(uuid.New())), &OrganizationPath{org})
	require.NoError(t, err)
	assert.Equal(t, []string{}, got.SearchDomains)
	assert.Equal(t, []DNSRoute{}, got.Routes)

	in := &DNSInput{OrganizationPath: OrganizationPath{org}, DNS: DNS{MagicDNS: true, BaseDomain: "acme.bisonet",
		Nameservers: []string{"1.1.1.1"}, SearchDomains: []string{"corp.local"},
		Routes: []DNSRoute{{Domain: "corp.local", Nameservers: []string{"10.0.0.53", "10.0.0.54"}}}, FallbackToSystem: true}}
	got, err = h.UpdateDNS(ctx(person(uuid.New())), in)
	require.NoError(t, err)
	assert.Equal(t, org, net.updated.GetTenantId())
	assert.Equal(t, []string{"corp.local"}, net.updated.GetSearchDomains(), "domaines de recherche transmis")
	require.Len(t, net.updated.GetRoutes(), 1)
	assert.Equal(t, "corp.local", net.updated.GetRoutes()[0].GetDomain())
	assert.Equal(t, []string{"10.0.0.53", "10.0.0.54"}, net.updated.GetRoutes()[0].GetNameservers())
	assert.Equal(t, in.Routes, got.Routes, "routes relues")
	assert.Equal(t, []string{"corp.local"}, got.SearchDomains)
	assert.True(t, net.updated.GetFallbackToSystem(), "repli vers le DNS du système transmis (sinon remis à faux)")
	assert.True(t, got.FallbackToSystem, "repli relu")
}

type fakeRelayNetwork struct {
	bisonetv2.NetworkServiceClient
	approved, withdrawn *bisonetv2.NodeRelayRequest
	err                 error
}

func (f *fakeRelayNetwork) ApproveRelay(_ context.Context, in *bisonetv2.NodeRelayRequest, _ ...grpc.CallOption) (*bisonetv2.NodeRelayRecord, error) {
	f.approved = in
	return &bisonetv2.NodeRelayRecord{}, f.err
}

func (f *fakeRelayNetwork) WithdrawRelay(_ context.Context, in *bisonetv2.NodeRelayRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	f.withdrawn = in
	return &emptypb.Empty{}, f.err
}

type fakeRelayAdmin struct {
	fakeAdmin
	relay *bisonetv2.NodeRelayRecord
}

func (f *fakeRelayAdmin) GetNode(_ context.Context, in *bisonetv2.NodeID, _ ...grpc.CallOption) (*bisonetv2.NodeDetail, error) {
	return &bisonetv2.NodeDetail{NodeId: in.GetNodeId(), Relay: f.relay}, nil
}

func TestRelay(t *testing.T) {
	net := &fakeRelayNetwork{}
	adm := &fakeRelayAdmin{relay: &bisonetv2.NodeRelayRecord{PublicEndpoint: "203.0.113.7:443", UdpPort: 3478,
		Advertised: true, Approved: true, ApprovedBy: "user:2b1c0d6e-1111-4c2d-9e3f-000000000001 via bisocloud"}}
	h := &AdminController{Admin: adm, Network: net, IAM: &fakeIAM{}}
	org := uuid.NewString()
	path := NodePath{OrganizationPath{org}, "n1"}

	n, err := h.ApproveRelay(ctx(person(uuid.New())), &RelayInput{NodePath: path, Reason: "bureau de Pointe-Noire"})
	require.NoError(t, err)
	assert.Equal(t, org, net.approved.GetTenantId(), "relais limité à l'organisation")
	assert.Equal(t, "bureau de Pointe-Noire", net.approved.GetReason())
	require.NotNil(t, n.Relay)
	assert.Equal(t, NodeRelay{PublicEndpoint: "203.0.113.7:443", UDPPort: 3478, Advertised: true, Approved: true,
		ApprovedBy: "user:2b1c0d6e-1111-4c2d-9e3f-000000000001", State: "active"}, *n.Relay)

	// États : annoncé seul → pending ; approuvé seul → idle ; ni l'un ni l'autre → absent.
	assert.Equal(t, "pending", relayOut(&bisonetv2.NodeRelayRecord{Advertised: true}).State)
	assert.Equal(t, "idle", relayOut(&bisonetv2.NodeRelayRecord{Approved: true, ApprovedBy: "policy:autoApprovers"}).State)
	assert.Equal(t, "rules", relayOut(&bisonetv2.NodeRelayRecord{Approved: true, ApprovedBy: "policy:autoApprovers"}).ApprovedBy)
	assert.Nil(t, relayOut(&bisonetv2.NodeRelayRecord{}))
	assert.True(t, relayOut(&bisonetv2.NodeRelayRecord{Advertised: true, Approved: true, OutsidePlan: true}).OutsidePlan, "hors offre relayé")

	_, err = h.WithdrawRelay(ctx(person(uuid.New())), &RelayWithdrawInput{NodePath: path})
	require.NoError(t, err)
	assert.Equal(t, "n1", net.withdrawn.GetNodeId())

	// Plafond de 16 relais : le message de Bisonet passe tel quel (422).
	net.err = status.Error(codes.ResourceExhausted, "16 relais au plus par organisation")
	_, err = h.ApproveRelay(ctx(person(uuid.New())), &RelayInput{NodePath: path})
	require.True(t, betoerrors.Is(err, betoerrors.CodeUnprocessable), "%v", err)
}

type fakeSSHCheckAdmin struct {
	fakeAdmin
	got     *bisonetv2.SSHCheckID
	decided *bisonetv2.SSHCheckDecision
	err     error
}

func (f *fakeSSHCheckAdmin) GetSSHCheck(_ context.Context, in *bisonetv2.SSHCheckID, _ ...grpc.CallOption) (*bisonetv2.SSHCheck, error) {
	f.got = in
	if f.err != nil {
		return nil, f.err
	}
	return &bisonetv2.SSHCheck{CheckId: in.GetCheckId(), Status: "pending", ClientHostname: "pc-awa", ServerHostname: "srv-1",
		LocalUser: "deploy", CheckPeriodSeconds: 43200, RequestedAt: timestamppb.New(time.Unix(1_800_000_000, 0))}, nil
}

func (f *fakeSSHCheckAdmin) DecideSSHCheck(_ context.Context, in *bisonetv2.SSHCheckDecision, _ ...grpc.CallOption) (*bisonetv2.SSHCheck, error) {
	f.decided = in
	if f.err != nil {
		return nil, f.err
	}
	st := "denied"
	if in.GetApprove() {
		st = "approved"
	}
	return &bisonetv2.SSHCheck{CheckId: in.GetCheckId(), Status: st}, nil
}

func TestSSHCheck(t *testing.T) {
	adm := &fakeSSHCheckAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{}}
	org := uuid.NewString()
	path := &SSHCheckPath{OrganizationPath{org}, "chk-1"}

	k, err := h.GetSSHCheck(ctx(person(uuid.New())), path)
	require.NoError(t, err)
	assert.Equal(t, org, adm.got.GetTenantId(), "demande cherchée dans l'organisation du chemin")
	assert.Equal(t, SSHCheck{ID: "chk-1", Status: "pending", ClientHostname: "pc-awa", ServerHostname: "srv-1", LocalUser: "deploy",
		CheckPeriodSeconds: 43200, RequestedAt: k.RequestedAt}, *k)
	require.NotNil(t, k.RequestedAt)
	assert.Nil(t, k.ExpiresAt, "instant absent : null")

	// Accord : l'instant de la dernière authentification part au control.
	at := time.Now().Add(-3 * time.Minute).Truncate(time.Second)
	c := ctx(person(uuid.New()))
	c.Set("authTime", at.Unix())
	k, err = h.ApproveSSHCheck(c, path)
	require.NoError(t, err)
	assert.Equal(t, "approved", k.Status)
	assert.True(t, adm.decided.GetApprove())
	assert.True(t, at.Equal(adm.decided.GetAuthenticatedAt().AsTime()))

	// Sans session de personne (instant inconnu) : refus avant le control.
	adm.decided = nil
	_, err = h.ApproveSSHCheck(ctx(map[string]string{"internalUserID": uuid.NewString()}), path)
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
	assert.Nil(t, adm.decided)

	// Refus : aucun instant transmis.
	k, err = h.DenySSHCheck(ctx(person(uuid.New())), path)
	require.NoError(t, err)
	assert.Equal(t, "denied", k.Status)
	assert.False(t, adm.decided.GetApprove())
	assert.Nil(t, adm.decided.GetAuthenticatedAt())

	// Demande d'une autre personne : introuvable (404) ; déjà répondue : 422.
	adm.err = status.Error(codes.NotFound, "SSH check not found")
	_, err = h.GetSSHCheck(ctx(person(uuid.New())), path)
	require.True(t, betoerrors.Is(err, betoerrors.CodeNotFound), "%v", err)
	adm.err = status.Error(codes.FailedPrecondition, "this request was already answered")
	_, err = h.DenySSHCheck(ctx(person(uuid.New())), path)
	require.True(t, betoerrors.Is(err, betoerrors.CodeUnprocessable), "%v", err)
}

type fakeAuditAdmin struct {
	fakeAdmin
	got *bisonetv2.AuditFilter
}

func (f *fakeAuditAdmin) QueryAuditLogs(_ context.Context, in *bisonetv2.AuditFilter, _ ...grpc.CallOption) (*bisonetv2.AuditLogPage, error) {
	f.got = in
	return &bisonetv2.AuditLogPage{NextPageToken: "p2", Events: []*bisonetv2.AuditEvent{{EventId: "e1", EventType: "NodeEnrolled",
		ActorId: "user:u1", ResourceType: "node", ResourceId: "n1", OccurredAt: timestamppb.New(time.Unix(100, 0))}}}, nil
}

func TestQueryAuditFilters(t *testing.T) {
	adm := &fakeAuditAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{}}
	org := uuid.NewString()
	from, to := time.Unix(10, 0), time.Unix(20, 0)

	out, err := h.QueryAudit(ctx(person(uuid.New())), &AuditInput{OrganizationPath: OrganizationPath{org},
		NodeID: "n1", Type: "NodeEnrolled", ActorID: " user:u1 ", ResourceType: "node", ResourceID: " n1 ",
		From: &from, To: &to, Limit: 50, PageToken: "p1"})
	require.NoError(t, err)
	f := adm.got
	assert.Equal(t, org, f.GetTenantId(), "l'organisation vient du chemin vérifié")
	assert.Equal(t, "n1", f.GetNodeId())
	assert.Equal(t, "NodeEnrolled", f.GetEventType())
	assert.Equal(t, "user:u1", f.GetActorId(), "auteur transmis, espaces retirés")
	assert.Equal(t, "node", f.GetResourceType())
	assert.Equal(t, "n1", f.GetResourceId(), "cible transmise, espaces retirés")
	assert.Equal(t, from.Unix(), f.GetFrom().GetSeconds())
	assert.Equal(t, to.Unix(), f.GetTo().GetSeconds())
	assert.Equal(t, int32(50), f.GetLimit())
	assert.Equal(t, "p1", f.GetPageToken())
	require.Len(t, out.Events, 1)
	assert.Equal(t, "p2", out.NextPageToken)

	// Sans filtre : rien d'inventé.
	_, err = h.QueryAudit(ctx(person(uuid.New())), &AuditInput{OrganizationPath: OrganizationPath{org}})
	require.NoError(t, err)
	assert.Empty(t, adm.got.GetActorId())
	assert.Empty(t, adm.got.GetResourceType())
	assert.Nil(t, adm.got.GetFrom())
}

func TestRelayCheckOut(t *testing.T) {
	assert.Nil(t, relayCheckOut(nil))
	got := relayCheckOut(&bisonetv2.RelayCheck{CheckedAt: timestamppb.New(time.Unix(1_800_000_000, 0)),
		Https: bisonetv2.RelayCheckState_RELAY_CHECK_STATE_FAILED, Stun: bisonetv2.RelayCheckState_RELAY_CHECK_STATE_SKIPPED,
		Error: "TCP port 8444 not reachable"})
	assert.Equal(t, "failed", got.HTTPS)
	assert.Equal(t, "skipped", got.STUN)
	assert.Equal(t, "TCP port 8444 not reachable", got.Error)
	assert.NotNil(t, got.CheckedAt)
	assert.Equal(t, "unchecked", relayCheckState(bisonetv2.RelayCheckState_RELAY_CHECK_STATE_UNSPECIFIED))
	assert.Equal(t, "ok", relayCheckState(bisonetv2.RelayCheckState_RELAY_CHECK_STATE_OK))
}

func TestNodeDetailFields(t *testing.T) {
	assert.Equal(t, "user:11111111-1111-1111-1111-111111111111", enrolledBy("user:11111111-1111-1111-1111-111111111111 via betorunapi"))
	assert.Equal(t, "key:abc", enrolledBy("key:abc"))
	assert.Nil(t, connectivityOut(nil))
	c := connectivityOut(&bisonetv2.NodeConnectivity{Udp: true, Ipv6: true})
	assert.True(t, c.UDP && c.IPv6 && !c.MappingVaries)
	assert.Empty(t, c.PortMapping)
	assert.Equal(t, "upnp 203.0.113.7:41641", connectivityOut(&bisonetv2.NodeConnectivity{PortMapping: "upnp 203.0.113.7:41641"}).PortMapping)
	assert.Equal(t, []RelayLatency{{RelayID: "r1", Region: "par", LatencyMs: 7}}, relayLatencies([]*bisonetv2.RelayLatency{{RelayId: "r1", Region: "par", LatencyMs: 7}}))
	assert.Equal(t, []RelayLatency{}, relayLatencies(nil))
}

type fakeRotateAdmin struct {
	fakeAdmin
	asked *bisonetv2.NodeID
}

func (f *fakeRotateAdmin) RotateNodeKey(ctx context.Context, in *bisonetv2.NodeID, _ ...grpc.CallOption) (*bisonetv2.NodeDetail, error) {
	f.ctx, f.asked = ctx, in
	if f.err != nil {
		return nil, f.err
	}
	changed := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	asked := time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)
	return &bisonetv2.NodeDetail{NodeId: in.GetNodeId(), Hostname: "db", KeyChangedAt: timestamppb.New(changed),
		KeyRotationRequestedAt: timestamppb.New(asked)}, nil
}

// Changement de clé WireGuard demandé par une personne : limité à
// l'organisation, dates relayées ; jamais par un compte de service.
func TestRotateNodeKey(t *testing.T) {
	adm := &fakeRotateAdmin{}
	h := &AdminController{Admin: adm, IAM: &fakeIAM{grant: true}}
	org := uuid.NewString()
	n, err := h.RotateNodeKey(ctx(person(uuid.New())), &NodePath{OrganizationPath{org}, "n1"})
	require.NoError(t, err)
	assert.Equal(t, org, adm.asked.GetTenantId())
	assert.Equal(t, "n1", adm.asked.GetNodeId())
	require.NotNil(t, n.KeyChangedAt)
	require.NotNil(t, n.KeyRotationRequestedAt)
	assert.Equal(t, 16, n.KeyRotationRequestedAt.Day())

	adm.asked = nil
	_, err = h.RotateNodeKey(ctx(serviceAccountCtx(uuid.New())), &NodePath{OrganizationPath{org}, "n1"})
	require.True(t, betoerrors.Is(err, betoerrors.CodeForbidden), "%v", err)
	assert.Nil(t, adm.asked)
}
