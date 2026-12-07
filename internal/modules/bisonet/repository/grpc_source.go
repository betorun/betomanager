package repository

import (
	"context"
	"encoding/json"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
	"github.com/thekrauss/kubemanager/internal/modules/bisonet/domain"
	"github.com/thekrauss/kubemanager/internal/modules/bisonet/service"
)

// GRPCSource : flux CloudSyncService.WatchEvents de Bisonet.
type GRPCSource struct {
	Client bisonetv2.CloudSyncServiceClient
}

// Watch : ouvre le flux après cursor ("" : depuis le plus ancien conservé).
func (s *GRPCSource) Watch(ctx context.Context, cursor string, types []string) (service.Stream, error) {
	stream, err := s.Client.WatchEvents(ctx, &bisonetv2.WatchEventsRequest{Cursor: cursor, EventTypes: types})
	if err != nil {
		return nil, err
	}
	return grpcStream{stream}, nil
}

type grpcStream struct {
	s bisonetv2.CloudSyncService_WatchEventsClient
}

func (g grpcStream) Recv() (*domain.Event, error) {
	m, err := g.s.Recv()
	if err != nil {
		return nil, err
	}
	ev := &domain.Event{
		ID:       m.GetEventId(),
		Cursor:   m.GetCursor(),
		TenantID: m.GetTenantId(),
		Type:     m.GetEventType(),
		NodeID:   m.GetNodeId(),
	}
	if p := m.GetPayloadJson(); p != "" && json.Valid([]byte(p)) {
		ev.Payload = json.RawMessage(p)
	}
	if t := m.GetOccurredAt(); t != nil {
		ev.OccurredAt = t.AsTime()
	}
	return ev, nil
}
