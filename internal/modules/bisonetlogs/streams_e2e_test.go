package bisonetlogs

// Sur un vrai Postgres (toutes les migrations) : bash scripts/iam_e2e_db.sh
// puis IAM_E2E=1 go test ./internal/modules/bisonetlogs/ -count=1.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	bisonetv2 "github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

func e2eDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("IAM_E2E") == "" {
		t.Skip("IAM_E2E not set")
	}
	dsn := os.Getenv("IAM_E2E_DSN")
	if dsn == "" {
		dsn = "postgres://postgres:pw@127.0.0.1:55433/postgres?sslmode=disable"
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	return db
}

// plainSealer : chiffrement factice (le vrai est testé dans auth).
type plainSealer struct{}

func (plainSealer) Seal(p []byte, ad string) ([]byte, error) {
	return append([]byte(ad+"|"), p...), nil
}
func (plainSealer) Open(s []byte, ad string) ([]byte, error) {
	return bytes.TrimPrefix(s, []byte(ad+"|")), nil
}

// redirect : toute requête part vers le récepteur de test (l'adresse
// publique validée reste celle de la destination).
type redirect struct{ to *url.URL }

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.to.Scheme, r.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

// fakeSource : journal de l'organisation en mémoire.
type fakeSource struct {
	mu     sync.Mutex
	events []*bisonetv2.AuditEvent
	flows  []*bisonetv2.FlowLog
	purged int64
}

func (f *fakeSource) ReadLogStream(_ context.Context, in *bisonetv2.LogStreamRequest, _ ...grpc.CallOption) (*bisonetv2.LogStreamPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &bisonetv2.LogStreamPage{LastSeq: in.GetAfterSeq(), PurgedSeq: f.purged}
	if in.GetKind() == bisonetv2.LogKind_LOG_KIND_NETWORK {
		for _, e := range f.flows {
			if e.GetTenantId() == in.GetTenantId() && e.GetSeq() > in.GetAfterSeq() && len(out.Network) < int(in.GetLimit()) {
				out.Network = append(out.Network, e)
				out.LastSeq = e.GetSeq()
			}
		}
		return out, nil
	}
	for _, e := range f.events {
		if e.GetTenantId() == in.GetTenantId() && e.GetSeq() > in.GetAfterSeq() && len(out.Configuration) < int(in.GetLimit()) {
			out.Configuration = append(out.Configuration, e)
			out.LastSeq = e.GetSeq()
		}
	}
	return out, nil
}

func (f *fakeSource) add(org uuid.UUID, seqs ...int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range seqs {
		f.events = append(f.events, &bisonetv2.AuditEvent{EventId: uuid.NewString(), TenantId: org.String(), Seq: s,
			EventType: "NodeRenamed", ActorType: "user", ActorId: "user:x via bisocloud", Result: "success",
			PayloadJson: `{"name":"srv"}`, OccurredAt: timestamppb.New(time.Now().Add(-time.Minute))})
	}
}

type received struct {
	body webhookBody
	sig  string
	ts   string
	raw  []byte
}

func TestE2E_LogStreams(t *testing.T) {
	db := e2eDB(t)
	ctx := context.Background()
	org := uuid.New()
	require.NoError(t, db.Exec(`INSERT INTO organizations (id, display_name) VALUES (?, 'journal')`, org).Error)
	t.Cleanup(func() { db.Exec(`DELETE FROM organizations WHERE id = ?`, org) })

	var mu sync.Mutex
	var got []received
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b webhookBody
		_ = json.Unmarshal(raw, &b)
		mu.Lock()
		got = append(got, received{body: b, sig: r.Header.Get("X-Betorun-Signature"), ts: r.Header.Get("X-Betorun-Timestamp"), raw: raw})
		code := status
		mu.Unlock()
		w.WriteHeader(code)
	}))
	defer srv.Close()
	to, _ := url.Parse(srv.URL)
	now := time.Now().UTC()
	type put struct {
		key  string
		body []byte
		meta map[string]string
	}
	var puts []put
	svc := &Service{DB: db, Sealer: plainSealer{}, HTTP: &http.Client{Transport: redirect{to}},
		Now: func() time.Time { return now },
		PutObject: func(_ context.Context, st S3Settings, keys secrets, key string, body []byte, meta map[string]string) error {
			assert.Equal(t, "cle-secrete", keys.SecretKey)
			puts = append(puts, put{st.Bucket + "/" + key, body, meta})
			return nil
		}}
	src := &fakeSource{}
	sender := &Sender{Service: svc, Source: src}

	// Création : secret montré une fois, jamais dans la liste.
	c, err := svc.Create(ctx, org, "user:awa", CreateRequest{Name: " SIEM ", Kind: KindConfiguration, DestinationType: DestWebhook,
		Webhook: &WebhookInput{URL: "https://siem.example.com/hooks/bisonet"}})
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(c.SigningSecret, "whsec_"))
	assert.Equal(t, "SIEM", c.Name)
	assert.Equal(t, "siem.example.com/…onet", c.Webhook.URLHint)
	l, err := svc.List(ctx, org)
	require.NoError(t, err)
	b, _ := json.Marshal(l)
	assert.NotContains(t, string(b), c.SigningSecret)
	assert.NotContains(t, string(b), "hooks/bisonet")

	_, err = svc.Create(ctx, org, "", CreateRequest{Name: "n", Kind: KindNetwork, DestinationType: DestWebhook,
		Webhook: &WebhookInput{URL: "https://siem.example.com/x"}})
	assert.ErrorIs(t, err, ErrNetwork)
	_, err = svc.Create(ctx, org, "", CreateRequest{Name: "n", Kind: KindConfiguration, DestinationType: DestWebhook,
		Webhook: &WebhookInput{URL: "https://127.0.0.1/x"}})
	assert.ErrorIs(t, err, ErrWebhook)

	// Premier tour : trois événements, un lot signé, position avancée.
	src.add(org, 5, 7, 9)
	sender.Cycle(ctx)
	require.Len(t, got, 1)
	r := got[0]
	assert.Equal(t, c.ID, r.body.StreamID)
	assert.Equal(t, KindConfiguration, r.body.Kind)
	assert.False(t, r.body.Gap)
	require.Len(t, r.body.Events, 3)
	assert.Equal(t, int64(9), r.body.Events[2].Seq)
	assert.JSONEq(t, `{"name":"srv"}`, string(r.body.Events[0].Payload))
	m := hmac.New(sha256.New, []byte(c.SigningSecret))
	m.Write([]byte(r.ts + "." + string(r.raw)))
	assert.Equal(t, "sha256="+hex.EncodeToString(m.Sum(nil)), r.sig, "signature vérifiable avec le secret montré")
	st := streamOf(t, svc, org, c.ID)
	assert.True(t, st.CaughtUp)
	assert.NotNil(t, st.LastSuccessAt)
	var after int64
	require.NoError(t, db.Raw(`SELECT after_seq FROM bisonet_log_streams WHERE id = ?`, c.ID).Scan(&after).Error)
	assert.Equal(t, int64(9), after)

	// Échec : rien n'avance, nouvel essai après l'attente.
	src.add(org, 11)
	status = http.StatusInternalServerError
	sender.Cycle(ctx)
	require.Len(t, got, 2)
	st = streamOf(t, svc, org, c.ID)
	assert.Equal(t, "HTTP 500", st.LastError)
	assert.False(t, st.CaughtUp)
	assert.InDelta(t, 60, st.LagSeconds, 2, "retard : âge de l'événement en attente (1 min), pas du dernier envoyé")
	sender.Cycle(ctx)
	assert.Len(t, got, 2, "pas de nouvel essai avant l'attente")
	status = http.StatusNoContent
	now = now.Add(11 * time.Second)
	sender.Cycle(ctx)
	require.Len(t, got, 3)
	assert.Equal(t, int64(11), got[2].body.Events[0].Seq, "le lot en échec est renvoyé")
	d, err := svc.Deliveries(ctx, org, c.ID)
	require.NoError(t, err)
	require.Len(t, d.Deliveries, 3)
	assert.Equal(t, []string{"ok", "HTTP 500", "ok"}, []string{d.Deliveries[0].Status, d.Deliveries[1].Status, d.Deliveries[2].Status})

	// Trou : la rétention a purgé après la position.
	src.purged = 20
	src.add(org, 21)
	sender.Cycle(ctx)
	require.Len(t, got, 4)
	assert.True(t, got[3].body.Gap)
	d, _ = svc.Deliveries(ctx, org, c.ID)
	assert.True(t, d.Deliveries[0].Gap)

	// 24 h d'échecs : suspendu ; une réactivation reprend.
	status = http.StatusBadGateway
	src.add(org, 22)
	sender.Cycle(ctx)
	now = now.Add(25 * time.Hour)
	sender.Cycle(ctx)
	st = streamOf(t, svc, org, c.ID)
	assert.Equal(t, PausedFailing, st.PausedReason)
	n := len(got)
	now = now.Add(time.Hour)
	sender.Cycle(ctx)
	assert.Len(t, got, n, "suspendu : plus d'envoi")
	enabled := true
	status = http.StatusOK
	up, err := svc.Update(ctx, org, c.ID, UpdateRequest{Enabled: &enabled})
	require.NoError(t, err)
	assert.Equal(t, "", up.PausedReason)
	sender.Cycle(ctx)
	assert.Len(t, got, n+1)

	// Essai : événement LogStreamTest, la position ne bouge pas.
	res, err := svc.Test(ctx, org, c.ID)
	require.NoError(t, err)
	assert.True(t, res.OK)
	last := got[len(got)-1]
	assert.True(t, last.body.Test)
	assert.Equal(t, "LogStreamTest", last.body.Events[0].Type)
	require.NoError(t, db.Raw(`SELECT after_seq FROM bisonet_log_streams WHERE id = ?`, c.ID).Scan(&after).Error)
	assert.Equal(t, int64(22), after)

	// S3 : NDJSON compressé, clé par heure et numéros.
	s3c, err := svc.Create(ctx, org, "", CreateRequest{Name: "archive", Kind: KindConfiguration, DestinationType: DestS3,
		S3: &S3Input{Bucket: ptr("journal"), Prefix: ptr("bisonet"), AccessKeyID: ptr("AKIAXXXX1234"), SecretAccessKey: ptr("cle-secrete")}})
	require.NoError(t, err)
	assert.Empty(t, s3c.SigningSecret)
	assert.Equal(t, "…1234", s3c.S3.AccessKeyHint)
	sender.Cycle(ctx)
	require.Len(t, puts, 1)
	assert.True(t, strings.HasPrefix(puts[0].key, "journal/bisonet/configuration/"), puts[0].key)
	assert.True(t, strings.HasSuffix(puts[0].key, "/5-22.ndjson.gz"), puts[0].key)
	zr, err := gzip.NewReader(bytes.NewReader(puts[0].body))
	require.NoError(t, err)
	lines, _ := io.ReadAll(zr)
	assert.Equal(t, 6, strings.Count(string(lines), "\n"), "une ligne par événement")
	assert.Equal(t, s3c.ID.String(), puts[0].meta["stream-id"])

	// Plafond de 5 par organisation.
	for i := range 3 {
		_, err := svc.Create(ctx, org, "", CreateRequest{Name: "x" + string(rune('a'+i)), Kind: KindConfiguration, DestinationType: DestWebhook,
			Webhook: &WebhookInput{URL: "https://siem.example.com/x"}})
		require.NoError(t, err)
	}
	_, err = svc.Create(ctx, org, "", CreateRequest{Name: "trop", Kind: KindConfiguration, DestinationType: DestWebhook,
		Webhook: &WebhookInput{URL: "https://siem.example.com/x"}})
	assert.ErrorIs(t, err, ErrLimit)

	// Autre organisation : ne voit ni ne touche rien.
	other := uuid.New()
	_, err = svc.Deliveries(ctx, other, c.ID)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.ErrorIs(t, svc.Delete(ctx, other, c.ID), ErrNotFound)

	// Suppression : les lots partent avec.
	require.NoError(t, svc.Delete(ctx, org, c.ID))
	var left int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM bisonet_log_deliveries WHERE stream_id = ?`, c.ID).Scan(&left).Error)
	assert.Zero(t, left)
}

func ptr(s string) *string { return &s }

func streamOf(t *testing.T, s *Service, org, id uuid.UUID) Stream {
	t.Helper()
	l, err := s.List(context.Background(), org)
	require.NoError(t, err)
	for _, x := range l.Streams {
		if x.ID == id {
			return x
		}
	}
	t.Fatalf("destination %s absente", id)
	return Stream{}
}

// Journal des flux réseau (ADR 0031 de Bisonet, lot 3) : refusé tant que
// l'organisation ne l'a pas activé ; activé, chaque flux part en événement
// NetworkFlow.
func TestE2E_NetworkFlowStream(t *testing.T) {
	db := e2eDB(t)
	ctx := context.Background()
	org := uuid.New()
	require.NoError(t, db.Exec(`INSERT INTO organizations (id, display_name) VALUES (?, 'flux')`, org).Error)
	t.Cleanup(func() { db.Exec(`DELETE FROM organizations WHERE id = ?`, org) })

	var mu sync.Mutex
	var got []webhookBody
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b webhookBody
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		got = append(got, b)
		mu.Unlock()
	}))
	defer srv.Close()
	to, _ := url.Parse(srv.URL)
	enabled := false
	svc := &Service{DB: db, Sealer: plainSealer{}, HTTP: &http.Client{Transport: redirect{to}}, Now: time.Now}
	in := CreateRequest{Name: "flux", Kind: KindNetwork, DestinationType: DestWebhook,
		Webhook: &WebhookInput{URL: "https://siem.example.com/flux"}}

	_, err := svc.Create(ctx, org, "", in)
	assert.ErrorIs(t, err, ErrNetwork, "sans lien vers Bisonet : refusé")
	svc.FlowLogs = func(_ context.Context, o uuid.UUID, by string) (bool, error) {
		assert.Equal(t, org, o)
		assert.Equal(t, "user:awa", by)
		return enabled, nil
	}
	_, err = svc.Create(ctx, org, "user:awa", in)
	assert.ErrorIs(t, err, ErrNetwork, "désactivé : refusé")
	enabled = true
	c, err := svc.Create(ctx, org, "user:awa", in)
	require.NoError(t, err)
	assert.Equal(t, KindNetwork, c.Kind)

	start := time.Now().Add(-2 * time.Minute).UTC().Truncate(time.Second)
	src := &fakeSource{flows: []*bisonetv2.FlowLog{{
		Seq: 4, Id: uuid.NewString(), TenantId: org.String(), ReporterNodeId: "n-a", SrcNodeId: "n-a", DstNodeId: "n-b",
		SrcAddr: "100.64.0.1", DstAddr: "100.64.0.2", Protocol: 6, DstPort: 443,
		TxBytes: 1200, TxPackets: 10, RxBytes: 5400, RxPackets: 8, Path: "relay", Dropped: 3,
		WindowStart: timestamppb.New(start), WindowEnd: timestamppb.New(start.Add(time.Minute)),
	}}}
	(&Sender{Service: svc, Source: src}).Cycle(ctx)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, got, 1)
	assert.Equal(t, KindNetwork, got[0].Kind)
	require.Len(t, got[0].Events, 1)
	e := got[0].Events[0]
	assert.Equal(t, EventNetworkFlow, e.Type)
	assert.Equal(t, int64(4), e.Seq)
	assert.Equal(t, "n-a", e.NodeID)
	assert.True(t, e.OccurredAt.Equal(start.Add(time.Minute)), "date : fin de la fenêtre")
	require.NotNil(t, e.Flow)
	assert.Equal(t, Flow{SrcNodeID: "n-a", DstNodeID: "n-b", SrcAddr: "100.64.0.1", DstAddr: "100.64.0.2",
		Protocol: "tcp", ProtocolNumber: 6, DstPort: 443, TxBytes: 1200, TxPackets: 10, RxBytes: 5400, RxPackets: 8,
		Path: "relay", WindowStart: e.Flow.WindowStart, WindowEnd: e.Flow.WindowEnd, Dropped: 3}, *e.Flow)
	assert.True(t, e.Flow.WindowStart.Equal(start))
}

// Destinations du lot 4 : création (migration 109), modification partielle,
// et lot partiellement refusé qui fait quand même avancer la position.
func TestE2E_MoreDestinations(t *testing.T) {
	db := e2eDB(t)
	ctx := context.Background()
	org := uuid.New()
	require.NoError(t, db.Exec(`INSERT INTO organizations (id, display_name) VALUES (?, 'outils')`, org).Error)
	t.Cleanup(func() { db.Exec(`DELETE FROM organizations WHERE id = ?`, org) })

	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"errors":true,"items":[{"create":{"status":201}},{"create":{"status":400,"error":{"type":"mapper_parsing_exception"}}}]}`))
	}))
	defer srv.Close()
	to, _ := url.Parse(srv.URL)
	svc := &Service{DB: db, Sealer: plainSealer{}, HTTP: &http.Client{Transport: redirect{to}}, Now: time.Now}

	for _, in := range []CreateRequest{
		{Name: "splunk", Kind: KindConfiguration, DestinationType: DestSplunk, Splunk: &SplunkInput{URL: ptr("https://splunk.example.com"), Token: ptr("hec-1234")}},
		{Name: "datadog", Kind: KindConfiguration, DestinationType: DestDatadog, Datadog: &DatadogInput{Site: ptr("datadoghq.eu"), APIKey: ptr("dd-5678")}},
		{Name: "axiom", Kind: KindConfiguration, DestinationType: DestAxiom, Axiom: &AxiomInput{Dataset: ptr("bisonet"), Token: ptr("xaat-9012")}},
	} {
		c, err := svc.Create(ctx, org, "user:awa", in)
		require.NoError(t, err, in.Name)
		assert.Empty(t, c.SigningSecret)
	}
	_, err := svc.Create(ctx, org, "", CreateRequest{Name: "x", Kind: KindConfiguration, DestinationType: DestSplunk,
		Datadog: &DatadogInput{Site: ptr("datadoghq.com"), APIKey: ptr("k")}})
	assert.ErrorIs(t, err, ErrDestination)

	es, err := svc.Create(ctx, org, "", CreateRequest{Name: "elastic", Kind: KindConfiguration, DestinationType: DestElasticsearch,
		Elasticsearch: &ElasticsearchInput{URL: ptr("https://es.example.com"), Index: ptr("bisonet"), APIKey: ptr("api-3456")}})
	require.NoError(t, err)
	assert.Equal(t, "…3456", es.Elasticsearch.APIKeyHint)
	l, err := svc.List(ctx, org)
	require.NoError(t, err)
	b, _ := json.Marshal(l)
	for _, secret := range []string{"hec-1234", "dd-5678", "xaat-9012", "api-3456"} {
		assert.NotContains(t, string(b), secret, "jamais de secret dans la liste")
	}

	// Modification : index changé, clé gardée ; une autre sorte refusée.
	up, err := svc.Update(ctx, org, es.ID, UpdateRequest{Elasticsearch: &ElasticsearchInput{Index: ptr("bisonet-v2")}})
	require.NoError(t, err)
	assert.Equal(t, "bisonet-v2", up.Elasticsearch.Index)
	assert.Equal(t, "…3456", up.Elasticsearch.APIKeyHint)
	_, err = svc.Update(ctx, org, es.ID, UpdateRequest{Splunk: &SplunkInput{Token: ptr("t")}})
	assert.ErrorIs(t, err, ErrDestination)

	// Envoi : seule la destination Elasticsearch est active.
	require.NoError(t, db.Exec(`UPDATE bisonet_log_streams SET enabled = false WHERE organization_id = ? AND id <> ?`, org, es.ID).Error)
	src := &fakeSource{}
	src.add(org, 3, 4)
	(&Sender{Service: svc, Source: src}).Cycle(ctx)
	mu.Lock()
	require.Len(t, bodies, 1)
	assert.Contains(t, bodies[0], `"_index":"bisonet-v2"`)
	mu.Unlock()
	d, err := svc.Deliveries(ctx, org, es.ID)
	require.NoError(t, err)
	require.Len(t, d.Deliveries, 1)
	assert.Equal(t, "partial", d.Deliveries[0].Status)
	assert.Equal(t, "1 event(s) rejected: mapper_parsing_exception", d.Deliveries[0].Error)
	var after int64
	require.NoError(t, db.Raw(`SELECT after_seq FROM bisonet_log_streams WHERE id = ?`, es.ID).Scan(&after).Error)
	assert.Equal(t, int64(4), after, "la position avance malgré le refus")
	st := streamOf(t, svc, org, es.ID)
	assert.Empty(t, st.LastError)
}
