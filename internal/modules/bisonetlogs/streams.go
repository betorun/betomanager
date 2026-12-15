// Package bisonetlogs : export du journal Bisonet en continu (ADR 0031 de
// Bisonet, lots 2 à 4). Une organisation choisit des destinations (webhook
// JSON signé, stockage compatible S3, Splunk HEC, Datadog, Axiom,
// Elasticsearch) ; l'envoyeur du worker lit le journal dans
// l'ordre (CloudSyncService.ReadLogStream) et l'y envoie par lots, au moins
// une fois (la destination dédoublonne par id).
package bisonetlogs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	alerts "github.com/thekrauss/kubemanager/internal/modules/alerts/service"
)

// Journaux et destinations.
const (
	KindConfiguration = "configuration"
	KindNetwork       = "network"

	DestWebhook       = "webhook"
	DestS3            = "s3"
	DestSplunk        = "splunk"
	DestDatadog       = "datadog"
	DestAxiom         = "axiom"
	DestElasticsearch = "elasticsearch"
)

// Plafonds (ADR 0031 § 4).
const (
	MaxStreams     = 5
	MaxDeliveries  = 50
	BatchEvents    = 1000
	BatchBytes     = 1 << 20
	PausedFailing  = "failing" // 24 h d'échecs sans interruption
	FailingTimeout = 24 * time.Hour
)

// Erreurs (messages traduits par le catalogue bisonet.json).
var (
	ErrName        = errors.New("log stream name must be 1 to 60 characters")
	ErrKind        = errors.New("log kind must be configuration or network")
	ErrNetwork     = errors.New("the network flow log is not enabled for this organization")
	ErrDestination = errors.New("destination type must be webhook, s3, splunk, datadog, axiom or elasticsearch, with its settings")
	ErrWebhook     = alerts.ErrWebhookURL
	ErrS3Endpoint  = errors.New("the S3 endpoint must be a public host name (empty: AWS)")
	ErrS3Bucket    = errors.New("the S3 bucket name is not valid")
	ErrS3Prefix    = errors.New("the S3 prefix must be at most 200 characters, letters, digits and - _ . /")
	ErrS3Region    = errors.New("the S3 region is not valid")
	ErrS3Keys      = errors.New("the S3 access key and secret key are required")
	ErrLimit       = errors.New("the maximum number of log streams is already reached")
	ErrNotFound    = errors.New("log stream not found")
)

// Sealer : chiffrement des secrets (auth.Sealer).
type Sealer interface {
	Seal(plain []byte, associated string) ([]byte, error)
	Open(sealed []byte, associated string) ([]byte, error)
}

// WebhookSettings : tel que montré (jamais l'adresse complète).
type WebhookSettings struct {
	URLHint string `json:"url_hint" description:"Adresse masquée (hôte et fin du chemin)"`
}

// S3Settings : tel que montré (jamais la clé secrète).
type S3Settings struct {
	Endpoint      string `json:"endpoint" description:"Point d'accès (vide : AWS)"`
	Region        string `json:"region"`
	Bucket        string `json:"bucket"`
	Prefix        string `json:"prefix" description:"Préfixe des objets (vide : à la racine)"`
	AccessKeyHint string `json:"access_key_hint" description:"4 derniers caractères de la clé d'accès"`
}

// Settings : réglages non secrets d'une destination (colonne settings).
type Settings struct {
	Webhook       *WebhookSettings       `json:"webhook,omitempty"`
	S3            *S3Settings            `json:"s3,omitempty"`
	Splunk        *SplunkSettings        `json:"splunk,omitempty"`
	Datadog       *DatadogSettings       `json:"datadog,omitempty"`
	Axiom         *AxiomSettings         `json:"axiom,omitempty"`
	Elasticsearch *ElasticsearchSettings `json:"elasticsearch,omitempty"`
}

// secrets : partie chiffrée (colonne secrets_sealed).
type secrets struct {
	URL           string `json:"url,omitempty"`
	SigningSecret string `json:"signing_secret,omitempty"`
	AccessKeyID   string `json:"access_key_id,omitempty"`
	SecretKey     string `json:"secret_access_key,omitempty"`
	// Token : jeton HEC (Splunk), clé d'API (Datadog, Elasticsearch) ou
	// jeton d'API (Axiom).
	Token string `json:"token,omitempty"`
}

// Stream : une destination, telle que montrée dans la console.
type Stream struct {
	ID              uuid.UUID              `json:"id"`
	Kind            string                 `json:"kind" enum:"configuration,network" description:"Journal exporté"`
	DestinationType string                 `json:"destination_type" enum:"webhook,s3,splunk,datadog,axiom,elasticsearch"`
	Name            string                 `json:"name"`
	Enabled         bool                   `json:"enabled"`
	Webhook         *WebhookSettings       `json:"webhook,omitempty"`
	S3              *S3Settings            `json:"s3,omitempty"`
	Splunk          *SplunkSettings        `json:"splunk,omitempty"`
	Datadog         *DatadogSettings       `json:"datadog,omitempty"`
	Axiom           *AxiomSettings         `json:"axiom,omitempty"`
	Elasticsearch   *ElasticsearchSettings `json:"elasticsearch,omitempty"`
	CreatedAt       time.Time              `json:"created_at"`
	LastSuccessAt   *time.Time             `json:"last_success_at"`
	LastErrorAt     *time.Time             `json:"last_error_at"`
	LastError       string                 `json:"last_error" description:"Dernière erreur d'envoi (ok si last_success_at est plus récent)"`
	CaughtUp        bool                   `json:"caught_up" description:"Tout le journal disponible a été envoyé"`
	LagSeconds      int64                  `json:"lag_seconds" description:"Âge du plus ancien événement pas encore envoyé (approché pendant un rattrapage) ; 0 à jour"`
	PausedReason    string                 `json:"paused_reason" enum:"failing," description:"failing : 24 h d'échecs, envoi suspendu jusqu'à une modification ou une réactivation"`
}

// row : ligne de bisonet_log_streams.
type row struct {
	ID              uuid.UUID
	OrganizationID  uuid.UUID
	Kind            string
	DestinationType string
	Name            string
	Enabled         bool
	Settings        []byte `gorm:"type:jsonb"`
	SecretsSealed   []byte
	AfterSeq        int64
	LastEventAt     *time.Time
	PendingSince    *time.Time
	CaughtUp        bool
	Attempts        int
	NextAttemptAt   time.Time
	FailingSince    *time.Time
	PausedReason    string
	LastSuccessAt   *time.Time
	LastErrorAt     *time.Time
	LastError       string
	CreatedBy       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func (row) TableName() string { return "bisonet_log_streams" }

// Delivery : un lot envoyé (ou tenté).
type Delivery struct {
	At       time.Time `json:"at"`
	Events   int       `json:"events"`
	FirstSeq int64     `json:"first_seq"`
	LastSeq  int64     `json:"last_seq"`
	Status   string    `json:"status" description:"ok, partial (événements refusés par la destination, la position avance), HTTP <code>, unreachable, private address refused, s3, elasticsearch…"`
	Error    string    `json:"error"`
	Gap      bool      `json:"gap" description:"Des événements plus anciens ont été purgés par la rétention avant d'être envoyés"`
}

type deliveryRow struct {
	ID       int64 `gorm:"primaryKey"`
	StreamID uuid.UUID
	Delivery
}

func (deliveryRow) TableName() string { return "bisonet_log_deliveries" }

// Service : destinations en base, essai et envoi.
type Service struct {
	DB     *gorm.DB
	Sealer Sealer
	// HTTP : appels aux webhooks (alerts.PublicHTTPClient : adresses privées
	// refusées à la connexion).
	HTTP *http.Client
	// PutObject : envoi d'un objet S3 (putS3 par défaut).
	PutObject func(ctx context.Context, s S3Settings, keys secrets, key string, body []byte, meta map[string]string) error
	Now       func() time.Time
	// FlowLogs : journal des flux réseau activé pour l'organisation
	// (AdminService.GetFlowLogs, pour la personne by) ; nil : jamais.
	FlowLogs func(ctx context.Context, org uuid.UUID, by string) (bool, error)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func sealContext(id uuid.UUID) string { return "bisonet-log-stream:" + id.String() }

func (r *row) stream(now time.Time) Stream {
	out := Stream{ID: r.ID, Kind: r.Kind, DestinationType: r.DestinationType, Name: r.Name, Enabled: r.Enabled,
		CreatedAt: r.CreatedAt, LastSuccessAt: r.LastSuccessAt, LastErrorAt: r.LastErrorAt, LastError: r.LastError,
		CaughtUp: r.CaughtUp, PausedReason: r.PausedReason}
	var st Settings
	_ = json.Unmarshal(r.Settings, &st)
	out.Webhook, out.S3, out.Splunk, out.Datadog, out.Axiom, out.Elasticsearch = st.Webhook, st.S3, st.Splunk, st.Datadog, st.Axiom, st.Elasticsearch
	switch {
	case r.CaughtUp:
	case r.PendingSince != nil: // lot en échec : âge de son plus ancien événement
		out.LagSeconds = int64(now.Sub(*r.PendingSince) / time.Second)
	case r.LastEventAt != nil: // rattrapage en cours
		out.LagSeconds = int64(now.Sub(*r.LastEventAt) / time.Second)
	}
	out.LagSeconds = max(out.LagSeconds, 0)
	return out
}

func (s *Service) open(r *row) (secrets, error) {
	var sec secrets
	plain, err := s.Sealer.Open(r.SecretsSealed, sealContext(r.ID))
	if err != nil {
		return sec, err
	}
	return sec, json.Unmarshal(plain, &sec)
}

func (s *Service) seal(id uuid.UUID, sec secrets) ([]byte, error) {
	plain, err := json.Marshal(sec)
	if err != nil {
		return nil, err
	}
	return s.Sealer.Seal(plain, sealContext(id))
}

// ── Validation ──

var (
	bucketRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	prefixRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{0,200}$`)
	regionRe = regexp.MustCompile(`^[a-z0-9-]{0,40}$`)
)

func validName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if l := len([]rune(n)); l == 0 || l > 60 {
		return "", ErrName
	}
	return n, nil
}

// endpoint : « host[:port] » public ; une adresse https:// est acceptée et
// réduite à son hôte. Vide : AWS.
func endpoint(raw string) (string, error) {
	e := strings.TrimSpace(raw)
	e = strings.TrimPrefix(e, "https://")
	e = strings.TrimRight(e, "/")
	if e == "" {
		return "", nil
	}
	if strings.ContainsAny(e, "/?#@ ") || strings.HasPrefix(e, "http:") || !alerts.PublicHost(e) {
		return "", ErrS3Endpoint
	}
	return e, nil
}

func hint4(s string) string {
	if len(s) <= 4 {
		return "…"
	}
	return "…" + s[len(s)-4:]
}

func newSigningSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "whsec_" + hex.EncodeToString(b), nil
}
