package bisonetlogs

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	bisonetv2 "github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
	alerts "github.com/thekrauss/kubemanager/internal/modules/alerts/service"
)

// Event : un événement du journal tel qu'envoyé (JSON, une ligne par
// événement dans S3). id : identifiant stable pour le dédoublonnage.
type Event struct {
	ID             string          `json:"id"`
	Seq            int64           `json:"seq"`
	OrganizationID string          `json:"organization_id"`
	Type           string          `json:"type"`
	OccurredAt     time.Time       `json:"occurred_at"`
	ActorType      string          `json:"actor_type,omitempty"`
	Actor          string          `json:"actor,omitempty"`
	NodeID         string          `json:"node_id,omitempty"`
	ResourceType   string          `json:"resource_type,omitempty"`
	ResourceID     string          `json:"resource_id,omitempty"`
	Result         string          `json:"result,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	ClientIP       string          `json:"client_ip,omitempty"`
	CorrelationID  string          `json:"correlation_id,omitempty"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	// Flow : journal network seulement (type NetworkFlow).
	Flow *Flow `json:"flow,omitempty"`
}

// Flow : un flux pendant une fenêtre, vu par l'appareil node_id (chaque
// côté rapporte le sien). tx : de la source vers la destination ; rx :
// l'inverse. Appareils vides : l'adresse n'est pas un appareil du réseau.
type Flow struct {
	SrcNodeID      string    `json:"src_node_id,omitempty"`
	DstNodeID      string    `json:"dst_node_id,omitempty"`
	SrcAddr        string    `json:"src_addr"`
	DstAddr        string    `json:"dst_addr"`
	Protocol       string    `json:"protocol"`
	ProtocolNumber uint32    `json:"protocol_number"`
	DstPort        uint32    `json:"dst_port"`
	TxBytes        int64     `json:"tx_bytes"`
	TxPackets      int64     `json:"tx_packets"`
	RxBytes        int64     `json:"rx_bytes"`
	RxPackets      int64     `json:"rx_packets"`
	Path           string    `json:"path,omitempty"`
	WindowStart    time.Time `json:"window_start"`
	WindowEnd      time.Time `json:"window_end"`
	Dropped        int64     `json:"dropped,omitempty"`
}

// EventNetworkFlow : type des événements du journal network.
const EventNetworkFlow = "NetworkFlow"

func fromFlow(f *bisonetv2.FlowLog) Event {
	end := f.GetWindowEnd().AsTime().UTC()
	return Event{ID: f.GetId(), Seq: f.GetSeq(), OrganizationID: f.GetTenantId(), Type: EventNetworkFlow, OccurredAt: end,
		NodeID: f.GetReporterNodeId(), Flow: &Flow{SrcNodeID: f.GetSrcNodeId(), DstNodeID: f.GetDstNodeId(),
			SrcAddr: f.GetSrcAddr(), DstAddr: f.GetDstAddr(), Protocol: protocolName(f.GetProtocol()), ProtocolNumber: f.GetProtocol(),
			DstPort: f.GetDstPort(), TxBytes: f.GetTxBytes(), TxPackets: f.GetTxPackets(), RxBytes: f.GetRxBytes(), RxPackets: f.GetRxPackets(),
			Path: f.GetPath(), WindowStart: f.GetWindowStart().AsTime().UTC(), WindowEnd: end, Dropped: f.GetDropped()}}
}

func protocolName(p uint32) string {
	switch p {
	case 1:
		return "icmp"
	case 6:
		return "tcp"
	case 17:
		return "udp"
	case 58:
		return "icmpv6"
	}
	return strconv.FormatUint(uint64(p), 10)
}

func fromAudit(e *bisonetv2.AuditEvent) Event {
	out := Event{ID: e.GetEventId(), Seq: e.GetSeq(), OrganizationID: e.GetTenantId(), Type: e.GetEventType(),
		OccurredAt: e.GetOccurredAt().AsTime().UTC(), ActorType: e.GetActorType(), Actor: e.GetActorId(),
		NodeID: e.GetNodeId(), ResourceType: e.GetResourceType(), ResourceID: e.GetResourceId(), Result: e.GetResult(),
		Reason: e.GetReason(), ClientIP: e.GetClientIp(), CorrelationID: e.GetCorrelationId()}
	if p := e.GetPayloadJson(); p != "" && json.Valid([]byte(p)) {
		out.Payload = json.RawMessage(p)
	}
	return out
}

// batch : lot prêt à envoyer.
type batch struct {
	Events []Event
	Gap    bool
}

func (b batch) first() int64 { return b.Events[0].Seq }
func (b batch) last() int64  { return b.Events[len(b.Events)-1].Seq }

// split : lots de BatchEvents événements et BatchBytes octets au plus (un
// événement plus gros part seul).
func split(evs []Event, gap bool) []batch {
	var out []batch
	cur, size := batch{Gap: gap}, 0
	for _, e := range evs {
		b, _ := json.Marshal(e)
		if len(cur.Events) > 0 && (len(cur.Events) >= BatchEvents || size+len(b)+1 > BatchBytes) {
			out = append(out, cur)
			cur, size = batch{}, 0
		}
		cur.Events = append(cur.Events, e)
		size += len(b) + 1
	}
	if len(cur.Events) > 0 {
		out = append(out, cur)
	}
	return out
}

// webhookBody : corps POST d'un lot.
type webhookBody struct {
	StreamID       uuid.UUID `json:"stream_id"`
	OrganizationID uuid.UUID `json:"organization_id"`
	Kind           string    `json:"kind"`
	Test           bool      `json:"test,omitempty"`
	Gap            bool      `json:"gap"`
	SentAt         time.Time `json:"sent_at"`
	Events         []Event   `json:"events"`
}

// sendError : échec d'envoi, avec le libellé montré dans la console.
type sendError struct {
	status string
	err    error
}

func (e *sendError) Error() string {
	if e.err != nil {
		return e.status + ": " + e.err.Error()
	}
	return e.status
}

// deliver : un lot vers la destination de r.
func (s *Service) deliver(ctx context.Context, r *row, b batch, test bool) error {
	sec, err := s.open(r)
	if err != nil {
		return &sendError{status: "error", err: errors.New("secrets unreadable")}
	}
	switch r.DestinationType {
	case DestWebhook:
		return s.postWebhook(ctx, r, sec, b, test)
	case DestS3:
		var st Settings
		_ = json.Unmarshal(r.Settings, &st)
		if st.S3 == nil {
			return &sendError{status: "error", err: errors.New("no S3 settings")}
		}
		return s.putBatch(ctx, r, *st.S3, sec, b, test)
	}
	var st Settings
	_ = json.Unmarshal(r.Settings, &st)
	switch {
	case r.DestinationType == DestSplunk && st.Splunk != nil:
		return s.splunk(ctx, r, *st.Splunk, sec, b)
	case r.DestinationType == DestDatadog && st.Datadog != nil:
		return s.datadog(ctx, r, *st.Datadog, sec, b)
	case r.DestinationType == DestAxiom && st.Axiom != nil:
		return s.axiom(ctx, *st.Axiom, sec, b)
	case r.DestinationType == DestElasticsearch && st.Elasticsearch != nil:
		return s.elasticsearch(ctx, *st.Elasticsearch, sec, b)
	}
	return &sendError{status: "error", err: ErrDestination}
}

func (s *Service) postWebhook(ctx context.Context, r *row, sec secrets, b batch, test bool) error {
	now := s.now()
	body, err := json.Marshal(webhookBody{StreamID: r.ID, OrganizationID: r.OrganizationID, Kind: r.Kind, Test: test,
		Gap: b.Gap, SentAt: now, Events: b.Events})
	if err != nil {
		return &sendError{status: "error", err: err}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sec.URL, bytes.NewReader(body))
	if err != nil {
		return &sendError{status: "error", err: err}
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	m := hmac.New(sha256.New, []byte(sec.SigningSecret))
	m.Write([]byte(ts + "." + string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "bisonet-log-stream/1")
	req.Header.Set("X-Betorun-Stream", r.ID.String())
	req.Header.Set("X-Betorun-Timestamp", ts)
	req.Header.Set("X-Betorun-Signature", "sha256="+hex.EncodeToString(m.Sum(nil)))
	client := s.HTTP
	if client == nil {
		client = alerts.PublicHTTPClient()
	}
	res, err := client.Do(req)
	if err != nil {
		if strings.Contains(err.Error(), alerts.ErrWebhookPrivate.Error()) {
			return &sendError{status: "private address refused"}
		}
		return &sendError{status: "unreachable"}
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return &sendError{status: "HTTP " + strconv.Itoa(res.StatusCode)}
	}
	return nil
}

// objectKey : <préfixe>/<journal>/AAAA/MM/JJ/HH/<premier>-<dernier>.ndjson.gz,
// heure de l'envoi (UTC) ; essai : <préfixe>/<journal>/test/<horodatage>.ndjson.gz.
func objectKey(prefix, kind string, at time.Time, b batch, test bool) string {
	var k string
	if test {
		k = fmt.Sprintf("%s/test/%s.ndjson.gz", kind, at.UTC().Format("20060102T150405Z"))
	} else {
		k = fmt.Sprintf("%s/%s/%d-%d.ndjson.gz", kind, at.UTC().Format("2006/01/02/15"), b.first(), b.last())
	}
	if prefix != "" {
		k = prefix + "/" + k
	}
	return k
}

func (s *Service) putBatch(ctx context.Context, r *row, st S3Settings, sec secrets, b batch, test bool) error {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	enc := json.NewEncoder(zw)
	for _, e := range b.Events {
		if err := enc.Encode(e); err != nil {
			return &sendError{status: "error", err: err}
		}
	}
	if err := zw.Close(); err != nil {
		return &sendError{status: "error", err: err}
	}
	meta := map[string]string{"stream-id": r.ID.String(), "gap": strconv.FormatBool(b.Gap)}
	put := s.PutObject
	if put == nil {
		put = putS3
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if err := put(ctx, st, sec, objectKey(st.Prefix, r.Kind, s.now(), b, test), buf.Bytes(), meta); err != nil {
		return &sendError{status: "s3", err: s3Reason(err)}
	}
	return nil
}

// s3Reason : erreur S3 lisible, sans adresse ni clé.
func s3Reason(err error) error {
	var resp minio.ErrorResponse
	if errors.As(err, &resp) && resp.Code != "" {
		return errors.New(resp.Code)
	}
	if strings.Contains(err.Error(), alerts.ErrWebhookPrivate.Error()) {
		return errors.New("private address refused")
	}
	return errors.New("unreachable")
}

// putS3 : objet envoyé par minio-go, connexion par le client qui refuse
// les adresses privées.
func putS3(ctx context.Context, st S3Settings, sec secrets, key string, body []byte, meta map[string]string) error {
	ep := st.Endpoint
	if ep == "" {
		ep = "s3.amazonaws.com"
	}
	cl, err := minio.New(ep, &minio.Options{Creds: credentials.NewStaticV4(sec.AccessKeyID, sec.SecretKey, ""),
		Secure: true, Region: st.Region, Transport: alerts.PublicHTTPClient().Transport})
	if err != nil {
		return err
	}
	_, err = cl.PutObject(ctx, st.Bucket, key, bytes.NewReader(body), int64(len(body)), minio.PutObjectOptions{
		// Archive .gz telle quelle : pas de Content-Encoding (un client HTTP
		// la décompresserait à la lecture).
		ContentType: "application/gzip", UserMetadata: meta})
	return err
}

// TestResult : réponse de la destination à un lot d'essai.
type TestResult struct {
	OK     bool   `json:"ok"`
	Status string `json:"status" description:"ok, partial (événements refusés par la destination), HTTP <code>, unreachable, private address refused, s3 ou elasticsearch (détail dans error)"`
	Error  string `json:"error"`
}

// Test : envoie un événement d'essai (type LogStreamTest, seq 0) ; la
// position de l'export ne bouge pas.
func (s *Service) Test(ctx context.Context, org, id uuid.UUID) (*TestResult, error) {
	r, err := s.get(ctx, org, id)
	if err != nil {
		return nil, err
	}
	ev := Event{ID: "test-" + uuid.NewString(), OrganizationID: org.String(), Type: "LogStreamTest",
		OccurredAt: s.now(), ActorType: "system", Actor: "bisorun", Result: "success"}
	err = s.deliver(ctx, r, batch{Events: []Event{ev}}, true)
	if err == nil {
		return &TestResult{OK: true, Status: "ok"}, nil
	}
	var pe *partialError
	if errors.As(err, &pe) {
		return &TestResult{Status: "partial", Error: pe.Error()}, nil
	}
	var se *sendError
	if errors.As(err, &se) {
		out := &TestResult{Status: se.status}
		if se.err != nil {
			out.Error = se.err.Error()
		}
		return out, nil
	}
	return nil, err
}
