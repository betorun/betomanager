package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/thekrauss/kubemanager/internal/modules/bisonet/domain"
)

type alertCall struct {
	kind     string
	org      uuid.UUID
	hostname string
	by       uuid.UUID
	version  int64
}

type fakeAlerts struct{ calls []alertCall }

func (f *fakeAlerts) BisonetNodePending(_ context.Context, org, _ uuid.UUID, hostname string) {
	f.calls = append(f.calls, alertCall{kind: "pending", org: org, hostname: hostname})
}
func (f *fakeAlerts) BisonetNodeEnrolled(_ context.Context, org, _ uuid.UUID, hostname string, by uuid.UUID) {
	f.calls = append(f.calls, alertCall{kind: "enrolled", org: org, hostname: hostname, by: by})
}
func (f *fakeAlerts) BisonetPolicyUpdated(_ context.Context, org uuid.UUID, version int64, by uuid.UUID) {
	f.calls = append(f.calls, alertCall{kind: "policy", org: org, version: version, by: by})
}

func event(typ string, org uuid.UUID, payload string) domain.Event {
	return domain.Event{ID: uuid.NewString(), TenantID: org.String(), Type: typ, NodeID: uuid.NewString(), Payload: json.RawMessage(payload)}
}

// Charges utiles telles que Bisonet les publie (outbox_events).
func TestAlertHandlers(t *testing.T) {
	f := &fakeAlerts{}
	h := AlertHandlers(f)
	org, person := uuid.New(), uuid.New()
	ctx := context.Background()

	_ = h[EventNodeEnrolled].Handle(ctx, event(EventNodeEnrolled, org, `{"status":"approved","hostname":"pc-awa","enrolled_by":"user:`+person.String()+`"}`))
	_ = h[EventNodeEnrolled].Handle(ctx, event(EventNodeEnrolled, org, `{"status":"approved","hostname":"ci","enrolled_by":"key:CMPg9zJE1TCseZvb"}`))
	_ = h[EventNodeEnrolled].Handle(ctx, event(EventNodeEnrolled, org, `{"status":"pending","hostname":"x","enrolled_by":"user:`+person.String()+`"}`))
	_ = h[EventNodePendingApproval].Handle(ctx, event(EventNodePendingApproval, org, `{"status":"pending","hostname":"srv","enrolled_by":"key:k"}`))
	_ = h[EventACLPolicyUpdated].Handle(ctx, event(EventACLPolicyUpdated, org, `{"version":4,"source_version":3,"updated_by":"user:`+person.String()+`"}`))

	assert.Equal(t, []alertCall{
		{kind: "enrolled", org: org, hostname: "pc-awa", by: person},
		{kind: "pending", org: org, hostname: "srv"},
		{kind: "policy", org: org, version: 4, by: person},
	}, f.calls, "par clé ou en attente : pas d'avis « nouvel appareil »")
}

func TestAlertHandlersIgnoreUnreadable(t *testing.T) {
	f := &fakeAlerts{}
	h := AlertHandlers(f)
	ctx := context.Background()
	assert.NoError(t, h[EventNodePendingApproval].Handle(ctx, domain.Event{TenantID: "pas-une-org", NodeID: uuid.NewString(), Payload: json.RawMessage(`{}`)}))
	assert.NoError(t, h[EventACLPolicyUpdated].Handle(ctx, event(EventACLPolicyUpdated, uuid.New(), `pas du json`)))
	assert.Empty(t, f.calls)
	assert.Equal(t, uuid.Nil, personOf("service:bisocloud"))
}
