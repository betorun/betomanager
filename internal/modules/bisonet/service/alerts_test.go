package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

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
	routes   []string
	exit     bool
	expires  time.Time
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

func (f *fakeAlerts) BisonetRoutesPending(_ context.Context, org, _ uuid.UUID, hostname string, routes []string, exit bool) {
	f.calls = append(f.calls, alertCall{kind: "routes", org: org, hostname: hostname, routes: routes, exit: exit})
}

func (f *fakeAlerts) BisonetKeyExpiring(_ context.Context, org, _ uuid.UUID, hostname string, expires time.Time) {
	f.calls = append(f.calls, alertCall{kind: "expiring", org: org, hostname: hostname, expires: expires})
}
func (f *fakeAlerts) BisonetKeyExpired(_ context.Context, org, _ uuid.UUID, hostname string, expires time.Time) {
	f.calls = append(f.calls, alertCall{kind: "expired", org: org, hostname: hostname, expires: expires})
}

func (f *fakeAlerts) BisonetNodeOffline(_ context.Context, org, _ uuid.UUID, name string, since time.Time) {
	f.calls = append(f.calls, alertCall{kind: "offline", org: org, hostname: name, expires: since})
}
func (f *fakeAlerts) BisonetNodeOnline(_ context.Context, org, _ uuid.UUID, name string, offline time.Duration) {
	f.calls = append(f.calls, alertCall{kind: "online", org: org, hostname: name, version: int64(offline / time.Second)})
}

func (f *fakeAlerts) BisonetRelayUnreachable(_ context.Context, org, _ uuid.UUID, hostname, endpoint, reason, reasonFR string) {
	f.calls = append(f.calls, alertCall{kind: "relay-down", org: org, hostname: hostname, routes: []string{endpoint, reason, reasonFR}})
}
func (f *fakeAlerts) BisonetPublicCertExpiring(_ context.Context, org, _ uuid.UUID, hostname, publicName string, notAfter time.Time, daysLeft int, certError string) {
	f.calls = append(f.calls, alertCall{kind: "cert-expiring", org: org, hostname: hostname, routes: []string{publicName, certError}, version: int64(daysLeft), expires: notAfter})
}
func (f *fakeAlerts) BisonetRelayReachable(_ context.Context, org, _ uuid.UUID, hostname, endpoint string) {
	f.calls = append(f.calls, alertCall{kind: "relay-up", org: org, hostname: hostname, routes: []string{endpoint}})
}

func (f *fakeAlerts) BisonetRouteFailover(_ context.Context, org, _ uuid.UUID, prefix, from, to string, fromOnline bool) {
	f.calls = append(f.calls, alertCall{kind: "failover", org: org, hostname: to, routes: []string{prefix, from}, exit: fromOnline})
}
func (f *fakeAlerts) BisonetRelayPending(_ context.Context, org, _ uuid.UUID, hostname, endpoint string) {
	f.calls = append(f.calls, alertCall{kind: "relay-pending", org: org, hostname: hostname, routes: []string{endpoint}})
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

// RoutesAdvertised tel que Bisonet le publie (commit fd134b4) : un e-mail
// seulement pour ce qui attend une approbation.
func TestRoutesAdvertisedAlertsOnlyWhatWaits(t *testing.T) {
	f := &fakeAlerts{}
	h := AlertHandlers(f)[EventRoutesAdvertised]
	org := uuid.New()
	ctx := context.Background()

	_ = h.Handle(ctx, event(EventRoutesAdvertised, org, `{"hostname":"vps-ea37327f","routes":["10.99.0.0/24"],"exit_node":true,"pending_routes":["10.99.0.0/24"],"exit_node_pending":false}`))
	_ = h.Handle(ctx, event(EventRoutesAdvertised, org, `{"hostname":"sortie","routes":[],"exit_node":true,"pending_routes":[],"exit_node_pending":true}`))
	_ = h.Handle(ctx, event(EventRoutesAdvertised, org, `{"hostname":"deja","routes":["10.0.0.0/8"],"exit_node":false,"pending_routes":[],"exit_node_pending":false}`))
	_ = h.Handle(ctx, event(EventRoutesAdvertised, org, `pas du json`))

	assert.Equal(t, []alertCall{
		{kind: "routes", org: org, hostname: "vps-ea37327f", routes: []string{"10.99.0.0/24"}},
		{kind: "routes", org: org, hostname: "sortie", routes: []string{}, exit: true},
	}, f.calls, "routes déjà approuvées ou charge illisible : rien")
}

// NodeKeyExpiring / NodeKeyExpired tels que Bisonet les publie (commit 3a51351).
func TestKeyExpiryAlerts(t *testing.T) {
	f := &fakeAlerts{}
	h := AlertHandlers(f)
	org := uuid.New()
	ctx := context.Background()
	at := time.Date(2026, 12, 19, 13, 45, 0, 0, time.UTC)

	_ = h[EventNodeKeyExpiring].Handle(ctx, event(EventNodeKeyExpiring, org, `{"hostname":"vps-6e953931","expires_at":"2026-12-19T13:45:00Z"}`))
	_ = h[EventNodeKeyExpired].Handle(ctx, event(EventNodeKeyExpired, org, `{"hostname":"vps-6e953931","expires_at":"2026-12-19T13:45:00Z"}`))
	_ = h[EventNodeKeyExpired].Handle(ctx, event(EventNodeKeyExpired, org, `{"hostname":"sans-date"}`))

	assert.Equal(t, []alertCall{
		{kind: "expiring", org: org, hostname: "vps-6e953931", expires: at},
		{kind: "expired", org: org, hostname: "vps-6e953931", expires: at},
	}, f.calls, "sans échéance lisible : rien")
}

// NodeOffline / NodeOnline tels que Bisonet les publie (ADR 0029, lot 3) :
// le nom donné passe avant le nom de machine.
func TestPresenceAlerts(t *testing.T) {
	f := &fakeAlerts{}
	h := AlertHandlers(f)
	org := uuid.New()
	ctx := context.Background()
	since := time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)

	_ = h[EventNodeOffline].Handle(ctx, event(EventNodeOffline, org, `{"hostname":"vps-6e953931","name":"","tags":["tag:serveur"],"offline_since":"2026-12-15T09:30:00Z","after_seconds":300}`))
	_ = h[EventNodeOnline].Handle(ctx, event(EventNodeOnline, org, `{"hostname":"vps-6e953931","name":"base","offline_since":"2026-12-15T09:30:00Z","online_at":"2026-12-15T09:41:00Z","offline_seconds":660}`))
	_ = h[EventNodeOffline].Handle(ctx, event(EventNodeOffline, org, `{"hostname":"sans-date"}`))
	_ = h[EventNodeOnline].Handle(ctx, event(EventNodeOnline, org, `pas du json`))

	assert.Equal(t, []alertCall{
		{kind: "offline", org: org, hostname: "vps-6e953931", expires: since},
		{kind: "online", org: org, hostname: "base", version: 660},
	}, f.calls, "sans date ou illisible : rien")
}

// Charges de NodeRelayUnreachable et NodeRelayReachable (noderelays de Bisonet).
func TestRelayCheckAlerts(t *testing.T) {
	f := &fakeAlerts{}
	h := AlertHandlers(f)
	org := uuid.New()
	ctx := context.Background()
	_ = h[EventNodeRelayUnreachable].Handle(ctx, event(EventNodeRelayUnreachable, org,
		`{"hostname":"bisonet-b","public_endpoint":"203.0.113.7:8444","error":"TCP port 8444 not reachable","error_fr":"port TCP 8444 injoignable"}`))
	_ = h[EventNodeRelayReachable].Handle(ctx, event(EventNodeRelayReachable, org, `{"hostname":"bisonet-b","public_endpoint":"203.0.113.7:8444","error":""}`))
	_ = h[EventNodeRelayReachable].Handle(ctx, event(EventNodeRelayReachable, org, `{`))
	assert.Equal(t, []alertCall{
		{kind: "relay-down", org: org, hostname: "bisonet-b", routes: []string{"203.0.113.7:8444", "TCP port 8444 not reachable", "port TCP 8444 injoignable"}},
		{kind: "relay-up", org: org, hostname: "bisonet-b", routes: []string{"203.0.113.7:8444"}},
	}, f.calls, "charge illisible : rien")
}

// Charge de PublicCertificateExpiring (publicexpose de Bisonet, 611908d).
func TestPublicCertAlerts(t *testing.T) {
	f := &fakeAlerts{}
	h := AlertHandlers(f)
	org := uuid.New()
	ctx := context.Background()
	_ = h[EventPublicCertificateExpiring].Handle(ctx, event(EventPublicCertificateExpiring, org,
		`{"hostname":"srv-1","public_name":"blog-abc.bisorun.test","not_after":"2027-01-01T10:00:00Z","days_left":13,"cert_error":"acme: rate limited"}`))
	_ = h[EventPublicCertificateExpiring].Handle(ctx, event(EventPublicCertificateExpiring, org, `{"hostname":"srv-1","days_left":3}`))
	_ = h[EventPublicCertificateExpiring].Handle(ctx, event(EventPublicCertificateExpiring, org, `{`))
	assert.Equal(t, []alertCall{
		{kind: "cert-expiring", org: org, hostname: "srv-1", routes: []string{"blog-abc.bisorun.test", "acme: rate limited"}, version: 13,
			expires: time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)},
	}, f.calls, "sans nom public ni date, ou illisible : rien")
}

// Charges de RouteFailover (routes) et NodeRelayAdvertised (noderelays) de Bisonet.
func TestFailoverAndRelayPendingAlerts(t *testing.T) {
	f := &fakeAlerts{}
	h := AlertHandlers(f)
	org := uuid.New()
	ctx := context.Background()
	_ = h[EventRouteFailover].Handle(ctx, event(EventRouteFailover, org,
		`{"prefix":"192.168.1.0/24","from_node_id":"x","from_hostname":"routeur-a","to_node_id":"y","to_hostname":"routeur-b","from_online":false}`))
	_ = h[EventRouteFailover].Handle(ctx, event(EventRouteFailover, org, `{"to_hostname":"routeur-b"}`))
	_ = h[EventNodeRelayAdvertised].Handle(ctx, event(EventNodeRelayAdvertised, org,
		`{"hostname":"box","advertised":true,"public_endpoint":"203.0.113.7:8443","udp_port":3478,"pending":true}`))
	_ = h[EventNodeRelayAdvertised].Handle(ctx, event(EventNodeRelayAdvertised, org,
		`{"hostname":"box","advertised":true,"public_endpoint":"203.0.113.7:8443","udp_port":3478,"pending":false}`))
	_ = h[EventNodeRelayAdvertised].Handle(ctx, event(EventNodeRelayAdvertised, org, `{"hostname":"box","advertised":false,"public_endpoint":"","pending":false}`))
	assert.Equal(t, []alertCall{
		{kind: "failover", org: org, hostname: "routeur-b", routes: []string{"192.168.1.0/24", "routeur-a"}},
		{kind: "relay-pending", org: org, hostname: "box", routes: []string{"203.0.113.7:8443"}},
	}, f.calls, "sans préfixe, approuvé d'office ou retiré : rien")
}
