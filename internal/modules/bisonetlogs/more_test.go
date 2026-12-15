package bisonetlogs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyMoreValidation(t *testing.T) {
	s := func(v string) *string { return &v }

	sp, sec, err := applySplunk(SplunkSettings{}, secrets{}, &SplunkInput{URL: s("https://http-inputs-acme.splunkcloud.com"), Token: s(" 1234-abcd-wxyz ")})
	require.NoError(t, err)
	assert.Equal(t, "https://http-inputs-acme.splunkcloud.com/services/collector/event", sec.URL, "chemin HEC par défaut")
	assert.Equal(t, "1234-abcd-wxyz", sec.Token)
	assert.Equal(t, "…wxyz", sp.TokenHint)
	sp2, sec2, err := applySplunk(sp, sec, &SplunkInput{Index: s("bisonet")})
	require.NoError(t, err)
	assert.Equal(t, "bisonet", sp2.Index)
	assert.Equal(t, sec, sec2, "jeton gardé s'il est absent")
	_, sec3, err := applySplunk(SplunkSettings{}, secrets{}, &SplunkInput{URL: s("https://splunk.example.com:8088/services/collector"), Token: s("t")})
	require.NoError(t, err)
	assert.Equal(t, "https://splunk.example.com:8088/services/collector", sec3.URL, "chemin donné gardé")

	dd, sec, err := applyDatadog(DatadogSettings{}, secrets{}, &DatadogInput{Site: s("DatadogHQ.eu"), APIKey: s("abcdef0123")})
	require.NoError(t, err)
	assert.Equal(t, "datadoghq.eu", dd.Site)
	assert.Equal(t, "…0123", dd.APIKeyHint)
	assert.Equal(t, "abcdef0123", sec.Token)

	ax, _, err := applyAxiom(AxiomSettings{}, secrets{}, &AxiomInput{Dataset: s("bisonet-logs"), Token: s("xaat-1")})
	require.NoError(t, err)
	assert.Equal(t, "us-east-1", ax.Region, "région par défaut")

	es, sec, err := applyElasticsearch(ElasticsearchSettings{}, secrets{}, &ElasticsearchInput{URL: s("https://acme.es.europe-west1.gcp.cloud.es.io:443/"),
		Index: s("bisonet-logs"), APIKey: s("VnVhQ2ZHY0JDZGJrUW0tZTVhT3g6dWkybHAyYXhUTm1zeWFrdzl0dk5udw==")})
	require.NoError(t, err)
	assert.Equal(t, "https://acme.es.europe-west1.gcp.cloud.es.io:443", sec.URL)
	assert.Equal(t, "bisonet-logs", es.Index)

	for name, tc := range map[string]struct {
		err  error
		want error
	}{
		"splunk http":         {err2(applySplunk(SplunkSettings{}, secrets{}, &SplunkInput{URL: s("http://splunk.example.com"), Token: s("t")})), ErrSplunkURL},
		"splunk privé":        {err2(applySplunk(SplunkSettings{}, secrets{}, &SplunkInput{URL: s("https://10.0.0.4:8088"), Token: s("t")})), ErrSplunkURL},
		"splunk sans adresse": {err2(applySplunk(SplunkSettings{}, secrets{}, &SplunkInput{Token: s("t")})), ErrSplunkURL},
		"splunk index":        {err2(applySplunk(SplunkSettings{}, secrets{}, &SplunkInput{URL: s("https://s.example.com"), Index: s("Main Index"), Token: s("t")})), ErrSplunkIndex},
		"splunk jeton":        {err2(applySplunk(SplunkSettings{}, secrets{}, &SplunkInput{URL: s("https://s.example.com")})), ErrToken},
		"datadog site":        {err2(applyDatadog(DatadogSettings{}, secrets{}, &DatadogInput{Site: s("evil.example.com"), APIKey: s("k")})), ErrDatadogSite},
		"datadog clé":         {err2(applyDatadog(DatadogSettings{}, secrets{}, &DatadogInput{Site: s("datadoghq.com"), APIKey: s("a\nb")})), ErrToken},
		"axiom région":        {err2(applyAxiom(AxiomSettings{}, secrets{}, &AxiomInput{Region: s("mars-1"), Dataset: s("d"), Token: s("t")})), ErrAxiomRegion},
		"axiom dataset":       {err2(applyAxiom(AxiomSettings{}, secrets{}, &AxiomInput{Dataset: s("../x"), Token: s("t")})), ErrAxiomData},
		"elastic index":       {err2(applyElasticsearch(ElasticsearchSettings{}, secrets{}, &ElasticsearchInput{URL: s("https://e.example.com"), Index: s("Logs"), APIKey: s("k")})), ErrElasticIdx},
		"elastic local":       {err2(applyElasticsearch(ElasticsearchSettings{}, secrets{}, &ElasticsearchInput{URL: s("https://localhost:9200"), Index: s("l"), APIKey: s("k")})), ErrElasticURL},
	} {
		assert.ErrorIs(t, tc.err, tc.want, name)
	}

	// Réglages d'une autre sorte, ou de plusieurs : refusés.
	var st Settings
	var sk secrets
	assert.ErrorIs(t, apply(DestSplunk, &st, &sk, inputs{Datadog: &DatadogInput{}}), ErrDestination)
	assert.ErrorIs(t, apply(DestSplunk, &st, &sk, inputs{}), ErrDestination)
	assert.ErrorIs(t, apply(DestAxiom, &st, &sk, inputs{Axiom: &AxiomInput{}, S3: &S3Input{}}), ErrDestination)
}

func err2[A, B any](_ A, _ B, err error) error { return err }

// capture : récepteur local ; toute requête y est redirigée.
type capture struct {
	t      *testing.T
	reqs   []*http.Request
	bodies [][]byte
	reply  func(w http.ResponseWriter, body []byte)
}

func (c *capture) service() *Service {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.reqs, c.bodies = append(c.reqs, r), append(c.bodies, b)
		if c.reply != nil {
			c.reply(w, b)
		}
	}))
	c.t.Cleanup(srv.Close)
	to, _ := url.Parse(srv.URL)
	return &Service{Sealer: plainSealer{}, HTTP: &http.Client{Transport: redirect{to}}}
}

func streamRow(t *testing.T, s *Service, typ string, st Settings, sec secrets) *row {
	t.Helper()
	r := &row{ID: uuid.New(), OrganizationID: uuid.New(), Kind: KindConfiguration, DestinationType: typ}
	var err error
	r.Settings, err = json.Marshal(st)
	require.NoError(t, err)
	r.SecretsSealed, err = s.seal(r.ID, sec)
	require.NoError(t, err)
	return r
}

func sampleBatch() batch {
	at := time.Date(2026, 12, 15, 10, 0, 0, 500e6, time.UTC)
	return batch{Events: []Event{
		{ID: "e1", Seq: 1, Type: "NodeRenamed", OccurredAt: at, NodeID: "n1", Payload: json.RawMessage(`{"name":"srv"}`)},
		{ID: "e2", Seq: 2, Type: "PolicyUpdated", OccurredAt: at.Add(time.Second), Payload: json.RawMessage(`{"version":3}`)},
	}}
}

func TestDeliverSplunk(t *testing.T) {
	c := &capture{t: t}
	s := c.service()
	r := streamRow(t, s, DestSplunk, Settings{Splunk: &SplunkSettings{Index: "bisonet"}},
		secrets{URL: "https://splunk.example.com:8088/services/collector/event", Token: "hec-token"})
	require.NoError(t, s.deliver(context.Background(), r, sampleBatch(), false))
	require.Len(t, c.reqs, 1)
	assert.Equal(t, "/services/collector/event", c.reqs[0].URL.Path)
	assert.Equal(t, "Splunk hec-token", c.reqs[0].Header.Get("Authorization"))
	sc := bufio.NewScanner(bytes.NewReader(c.bodies[0]))
	var lines []map[string]any
	for sc.Scan() {
		var m map[string]any
		require.NoError(t, json.Unmarshal(sc.Bytes(), &m))
		lines = append(lines, m)
	}
	require.Len(t, lines, 2, "un objet HEC par événement")
	assert.InDelta(t, 1797328800.5, lines[0]["time"], 0.001)
	assert.Equal(t, "bisonet:configuration", lines[0]["sourcetype"])
	assert.Equal(t, "bisonet", lines[0]["index"])
	assert.Equal(t, "e1", lines[0]["event"].(map[string]any)["id"])

	c.reply = func(w http.ResponseWriter, _ []byte) { w.WriteHeader(http.StatusForbidden) }
	err := s.deliver(context.Background(), r, sampleBatch(), false)
	assert.EqualError(t, err, "HTTP 403")
}

func TestDeliverDatadog(t *testing.T) {
	c := &capture{t: t, reply: func(w http.ResponseWriter, _ []byte) { w.WriteHeader(http.StatusAccepted) }}
	s := c.service()
	r := streamRow(t, s, DestDatadog, Settings{Datadog: &DatadogSettings{Site: "datadoghq.eu"}}, secrets{Token: "dd-key"})
	require.NoError(t, s.deliver(context.Background(), r, sampleBatch(), false))
	require.Len(t, c.reqs, 1)
	assert.Equal(t, "http-intake.logs.datadoghq.eu", c.reqs[0].Host)
	assert.Equal(t, "/api/v2/logs", c.reqs[0].URL.Path)
	assert.Equal(t, "dd-key", c.reqs[0].Header.Get("DD-API-KEY"))
	var logs []map[string]any
	require.NoError(t, json.Unmarshal(c.bodies[0], &logs))
	require.Len(t, logs, 2)
	assert.Equal(t, "bisonet", logs[0]["ddsource"])
	assert.Equal(t, "n1", logs[0]["hostname"])
	assert.Equal(t, "bisonet", logs[1]["hostname"], "sans appareil : bisonet")
	assert.Equal(t, "NodeRenamed", logs[0]["message"])
	assert.EqualValues(t, 1797328800500, logs[0]["timestamp"])
	assert.Contains(t, logs[0]["ddtags"], "kind:configuration")
}

func TestDeliverAxiom(t *testing.T) {
	c := &capture{t: t, reply: func(w http.ResponseWriter, _ []byte) {
		_, _ = w.Write([]byte(`{"ingested":2,"failed":0,"failures":[]}`))
	}}
	s := c.service()
	r := streamRow(t, s, DestAxiom, Settings{Axiom: &AxiomSettings{Region: "eu-central-1", Dataset: "bisonet"}}, secrets{Token: "xaat-1"})
	require.NoError(t, s.deliver(context.Background(), r, sampleBatch(), false))
	assert.Equal(t, "eu-central-1.aws.edge.axiom.co", c.reqs[0].Host)
	assert.Equal(t, "/v1/ingest/bisonet", c.reqs[0].URL.Path)
	assert.Equal(t, "Bearer xaat-1", c.reqs[0].Header.Get("Authorization"))
	var evs []map[string]any
	require.NoError(t, json.Unmarshal(c.bodies[0], &evs))
	assert.Equal(t, "2026-12-15T10:00:00.5Z", evs[0]["_time"])
	assert.Equal(t, map[string]any{"name": "srv"}, evs[0]["payload"])

	c.reply = func(w http.ResponseWriter, _ []byte) {
		_, _ = w.Write([]byte(`{"ingested":1,"failed":1,"failures":[{"error":"field too long"}]}`))
	}
	err := s.deliver(context.Background(), r, sampleBatch(), false)
	var pe *partialError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, "1 event(s) rejected: field too long", pe.Error())
}

func TestDeliverElasticsearch(t *testing.T) {
	c := &capture{t: t, reply: func(w http.ResponseWriter, _ []byte) {
		_, _ = w.Write([]byte(`{"errors":false,"items":[{"create":{"status":201}},{"create":{"status":201}}]}`))
	}}
	s := c.service()
	r := streamRow(t, s, DestElasticsearch, Settings{Elasticsearch: &ElasticsearchSettings{Index: "bisonet-logs"}},
		secrets{URL: "https://es.example.com:9243", Token: "a2V5"})
	require.NoError(t, s.deliver(context.Background(), r, sampleBatch(), false))
	assert.Equal(t, "/_bulk", c.reqs[0].URL.Path)
	assert.Equal(t, "ApiKey a2V5", c.reqs[0].Header.Get("Authorization"))
	assert.Equal(t, "application/x-ndjson", c.reqs[0].Header.Get("Content-Type"))
	lines := bytes.Split(bytes.TrimSpace(c.bodies[0]), []byte("\n"))
	require.Len(t, lines, 4)
	assert.JSONEq(t, `{"create":{"_index":"bisonet-logs","_id":"e1"}}`, string(lines[0]))
	var doc map[string]any
	require.NoError(t, json.Unmarshal(lines[1], &doc))
	assert.Equal(t, "2026-12-15T10:00:00.5Z", doc["@timestamp"])
	assert.Equal(t, `{"name":"srv"}`, doc["payload"], "payload en texte")

	// Renvoi (409) : reçu ; mapping (400) : refusé, la position avance.
	c.reply = func(w http.ResponseWriter, _ []byte) {
		_, _ = w.Write([]byte(`{"errors":true,"items":[{"create":{"status":409,"error":{"type":"version_conflict_engine_exception"}}},
			{"create":{"status":400,"error":{"type":"document_parsing_exception","reason":"secret content"}}}]}`))
	}
	err := s.deliver(context.Background(), r, sampleBatch(), false)
	var pe *partialError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, "1 event(s) rejected: document_parsing_exception", pe.Error(), "le type, pas la raison (contenu)")

	// Surcharge : le lot est renvoyé plus tard.
	c.reply = func(w http.ResponseWriter, _ []byte) {
		_, _ = w.Write([]byte(`{"errors":true,"items":[{"create":{"status":201}},{"create":{"status":429,"error":{"type":"es_rejected_execution_exception"}}}]}`))
	}
	err = s.deliver(context.Background(), r, sampleBatch(), false)
	assert.EqualError(t, err, "elasticsearch: es_rejected_execution_exception")
	assert.NotErrorAs(t, err, &pe)
}
