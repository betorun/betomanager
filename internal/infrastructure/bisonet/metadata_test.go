package bisonet

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// fakeControl : enregistre les métadonnées reçues.
type fakeControl struct {
	bisonetv2.UnimplementedAdminServiceServer
	bisonetv2.UnimplementedCloudSyncServiceServer
	got chan metadata.MD
}

func (f *fakeControl) ListNodes(ctx context.Context, _ *bisonetv2.ListNodesRequest) (*bisonetv2.ListNodesResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	f.got <- md
	return &bisonetv2.ListNodesResponse{}, nil
}

func (f *fakeControl) WatchEvents(_ *bisonetv2.WatchEventsRequest, st bisonetv2.CloudSyncService_WatchEventsServer) error {
	md, _ := metadata.FromIncomingContext(st.Context())
	f.got <- md
	return nil
}

func TestMetadata(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeControl{got: make(chan metadata.MD, 8)}
	srv := grpc.NewServer()
	bisonetv2.RegisterAdminServiceServer(srv, fake)
	bisonetv2.RegisterCloudSyncServiceServer(srv, fake)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	c, err := Dial(configs.BisonetConfig{Endpoint: lis.Addr().String(), Insecure: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Pour une personne, dans la langue de sa requête.
	user := uuid.New()
	if _, err := c.Admin.ListNodes(WithActingUser(i18n.With(ctx, i18n.EN), user, RoleFor("roles/viewer", iam.RoleEditor)), &bisonetv2.ListNodesRequest{}); err != nil {
		t.Fatal(err)
	}
	md := <-fake.got
	if got := md.Get(ActingUserHeader); len(got) != 1 || got[0] != "user:"+user.String() {
		t.Fatalf("personne : %v", got)
	}
	if got := md.Get(ActingRoleHeader); len(got) != 1 || got[0] != "admin" {
		t.Fatalf("rôle : %v", got)
	}
	if got := md.Get(LanguageHeader); len(got) != 1 || got[0] != "en" {
		t.Fatalf("langue : %v", got)
	}

	// Compte de service de l'opérateur Kubernetes (ADR 0028) : « sa: » et
	// rôle operator ; WithActingUser ne transmet jamais operator.
	sa := uuid.New()
	if _, err := c.Admin.ListNodes(WithActingServiceAccount(ctx, sa), &bisonetv2.ListNodesRequest{}); err != nil {
		t.Fatal(err)
	}
	md = <-fake.got
	if got := md.Get(ActingUserHeader); len(got) != 1 || got[0] != "sa:"+sa.String() {
		t.Fatalf("compte de service : %v", got)
	}
	if got := md.Get(ActingRoleHeader); len(got) != 1 || got[0] != "operator" {
		t.Fatalf("rôle du compte de service : %v", got)
	}
	if _, err := c.Admin.ListNodes(WithActingUser(ctx, user, RoleOperator), &bisonetv2.ListNodesRequest{}); err != nil {
		t.Fatal(err)
	}
	md = <-fake.got
	if got := md.Get(ActingRoleHeader); len(got) != 1 || got[0] != "member" {
		t.Fatalf("operator pour une personne : %v", got)
	}

	// Back-office (geste réservé à l'exploitation) : « staff: » seul, jamais
	// de personne agissante ; ignoré si une personne agissante est posée.
	staff := uuid.New()
	if _, err := c.Admin.ListNodes(WithStaff(ctx, staff), &bisonetv2.ListNodesRequest{}); err != nil {
		t.Fatal(err)
	}
	md = <-fake.got
	if got := md.Get(StaffHeader); len(got) != 1 || got[0] != "staff:"+staff.String() {
		t.Fatalf("équipe : %v", got)
	}
	if len(md.Get(ActingUserHeader))+len(md.Get(ActingRoleHeader)) != 0 {
		t.Fatalf("équipe avec personne agissante : %v", md)
	}
	if _, err := c.Admin.ListNodes(WithStaff(WithActingUser(ctx, user, RoleAdmin), staff), &bisonetv2.ListNodesRequest{}); err != nil {
		t.Fatal(err)
	}
	md = <-fake.got
	if got := md.Get(StaffHeader); len(got) != 0 {
		t.Fatalf("équipe et personne agissante : %v", got)
	}

	// Plateforme (worker) : ni personne ni langue ; flux compris.
	st, err := c.CloudSync.WatchEvents(ctx, &bisonetv2.WatchEventsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.Recv()
	md = <-fake.got
	if len(md.Get(ActingUserHeader))+len(md.Get(ActingRoleHeader))+len(md.Get(LanguageHeader))+len(md.Get(StaffHeader)) != 0 {
		t.Fatalf("worker : %v", md)
	}
}

func TestRoleFor(t *testing.T) {
	cases := map[Role][][]string{
		RoleAdmin:  {{iam.RoleOwner}, {iam.RoleEditor}, {iam.RoleViewer, iam.RoleOwner}},
		RoleMember: {{}, {iam.RoleDeveloper}, {iam.RoleViewer}, {"organizations/o/roles/custom"}, {iam.RolePlatformAdmin}},
	}
	for want, list := range cases {
		for _, roles := range list {
			if got := RoleFor(roles...); got != want {
				t.Errorf("RoleFor(%v) = %s, attendu %s", roles, got, want)
			}
		}
	}
	// Un rôle inventé est ramené à member.
	ctx := outgoing(WithActingUser(context.Background(), uuid.New(), Role("owner")))
	md, _ := metadata.FromOutgoingContext(ctx)
	if got := md.Get(ActingRoleHeader); len(got) != 1 || got[0] != "member" {
		t.Fatalf("rôle inconnu : %v", got)
	}
}
