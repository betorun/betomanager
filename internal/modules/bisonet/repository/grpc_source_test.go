package repository

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// fakeCloudSync : WatchEvents rend des événements fixes et note la requête.
type fakeCloudSync struct {
	bisonetv2.UnimplementedCloudSyncServiceServer
	got    *bisonetv2.WatchEventsRequest
	events []*bisonetv2.PlatformEvent
}

func (f *fakeCloudSync) WatchEvents(req *bisonetv2.WatchEventsRequest, s grpc.ServerStreamingServer[bisonetv2.PlatformEvent]) error {
	f.got = req
	for _, e := range f.events {
		if err := s.Send(e); err != nil {
			return err
		}
	}
	return nil
}

func TestGRPCSourceMapsEvents(t *testing.T) {
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	srv := &fakeCloudSync{events: []*bisonetv2.PlatformEvent{
		{EventId: "e1", Cursor: "c1", TenantId: "t1", EventType: "NodeApproved", NodeId: "n1",
			PayloadJson: `{"hostname":"laptop"}`, OccurredAt: timestamppb.New(at)},
		{EventId: "e2", Cursor: "c2", EventType: "NodeRevoked", PayloadJson: "not json"},
	}}
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	bisonetv2.RegisterCloudSyncServiceServer(gs, srv)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	src := &GRPCSource{Client: bisonetv2.NewCloudSyncServiceClient(conn)}
	stream, err := src.Watch(ctx, "c0", []string{"NodeApproved", "NodeRevoked"})
	require.NoError(t, err)

	e1, err := stream.Recv()
	require.NoError(t, err)
	assert.Equal(t, "e1", e1.ID)
	assert.Equal(t, "c1", e1.Cursor)
	assert.Equal(t, "t1", e1.TenantID)
	assert.Equal(t, "NodeApproved", e1.Type)
	assert.Equal(t, "n1", e1.NodeID)
	assert.JSONEq(t, `{"hostname":"laptop"}`, string(e1.Payload))
	assert.True(t, at.Equal(e1.OccurredAt))

	e2, err := stream.Recv()
	require.NoError(t, err)
	assert.Nil(t, e2.Payload, "charge utile illisible : écartée")
	assert.True(t, e2.OccurredAt.IsZero())

	_, err = stream.Recv()
	assert.True(t, errors.Is(err, io.EOF))
	assert.Equal(t, "c0", srv.got.GetCursor())
	assert.Equal(t, []string{"NodeApproved", "NodeRevoked"}, srv.got.GetEventTypes())
}
