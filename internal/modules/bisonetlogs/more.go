package bisonetlogs

// Destinations du lot 4 (ADR 0031 de Bisonet) : Splunk HEC, Datadog Logs,
// Axiom et Elasticsearch. Même envoi par lots que le webhook ; le jeton ou
// la clé est chiffré avec les autres secrets et seule sa fin est montrée.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	alerts "github.com/thekrauss/kubemanager/internal/modules/alerts/service"
)

// Erreurs des destinations du lot 4 (catalogue bisonet.json).
var (
	ErrSplunkURL   = errors.New("the Splunk HEC address must be a public https:// address")
	ErrSplunkIndex = errors.New("the Splunk index name is not valid")
	ErrDatadogSite = errors.New("the Datadog site is not valid")
	ErrAxiomRegion = errors.New("the Axiom region must be us-east-1 or eu-central-1")
	ErrAxiomData   = errors.New("the Axiom dataset name is not valid")
	ErrElasticURL  = errors.New("the Elasticsearch address must be a public https:// address")
	ErrElasticIdx  = errors.New("the Elasticsearch index name is not valid")
	ErrToken       = errors.New("the token or API key is required (at most 512 characters)")
)

// SplunkSettings : Splunk HTTP Event Collector, tel que montré.
type SplunkSettings struct {
	URLHint   string `json:"url_hint" description:"Adresse masquée du collecteur HEC"`
	Index     string `json:"index" description:"Index Splunk (vide : celui du jeton)"`
	TokenHint string `json:"token_hint" description:"4 derniers caractères du jeton HEC"`
}

// DatadogSettings : API Logs de Datadog, tel que montré.
type DatadogSettings struct {
	Site       string `json:"site" description:"Site Datadog (datadoghq.com, datadoghq.eu…)"`
	APIKeyHint string `json:"api_key_hint" description:"4 derniers caractères de la clé d'API"`
}

// AxiomSettings : ingestion Axiom, tel que montré.
type AxiomSettings struct {
	Region    string `json:"region" enum:"us-east-1,eu-central-1" description:"Région (edge deployment) du compte Axiom"`
	Dataset   string `json:"dataset" description:"Jeu de données (dataset) existant"`
	TokenHint string `json:"token_hint" description:"4 derniers caractères du jeton d'API"`
}

// ElasticsearchSettings : API _bulk d'Elasticsearch, tel que montré.
type ElasticsearchSettings struct {
	URLHint    string `json:"url_hint" description:"Adresse masquée du cluster"`
	Index      string `json:"index" description:"Index ou flux de données (data stream)"`
	APIKeyHint string `json:"api_key_hint" description:"4 derniers caractères de la clé d'API"`
}

// SplunkInput : réglages Splunk ; champ absent inchangé.
type SplunkInput struct {
	URL   *string `json:"url" description:"Adresse https:// publique du collecteur HEC (ex. https://http-inputs-acme.splunkcloud.com) ; sans chemin : /services/collector/event"`
	Index *string `json:"index" description:"Index Splunk ; vide : celui du jeton"`
	Token *string `json:"token" description:"Jeton HEC, jamais renvoyé"`
}

// DatadogInput : réglages Datadog ; champ absent inchangé.
type DatadogInput struct {
	Site   *string `json:"site" enum:"datadoghq.com,us3.datadoghq.com,us5.datadoghq.com,datadoghq.eu,ap1.datadoghq.com,ap2.datadoghq.com,ddog-gov.com" description:"Site Datadog du compte"`
	APIKey *string `json:"api_key" description:"Clé d'API Datadog, jamais renvoyée"`
}

// AxiomInput : réglages Axiom ; champ absent inchangé.
type AxiomInput struct {
	Region  *string `json:"region" enum:"us-east-1,eu-central-1" description:"Région du compte Axiom ; vide : us-east-1"`
	Dataset *string `json:"dataset" description:"Jeu de données existant"`
	Token   *string `json:"token" description:"Jeton d'API Axiom (droit d'ingestion), jamais renvoyé"`
}

// ElasticsearchInput : réglages Elasticsearch ; champ absent inchangé.
type ElasticsearchInput struct {
	URL    *string `json:"url" description:"Adresse https:// publique du cluster (ex. Elastic Cloud)"`
	Index  *string `json:"index" description:"Index ou flux de données (minuscules)"`
	APIKey *string `json:"api_key" description:"Clé d'API encodée (champ encoded d'Elasticsearch), jamais renvoyée"`
}

var (
	splunkIndexRe = regexp.MustCompile(`^[a-z0-9_][a-z0-9_-]{0,79}$`)
	axiomDataRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	elasticIdxRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,199}$`)
	datadogSites  = map[string]bool{"datadoghq.com": true, "us3.datadoghq.com": true, "us5.datadoghq.com": true,
		"datadoghq.eu": true, "ap1.datadoghq.com": true, "ap2.datadoghq.com": true, "ddog-gov.com": true}
	axiomRegions = map[string]string{"us-east-1": "us-east-1.aws.edge.axiom.co", "eu-central-1": "eu-central-1.aws.edge.axiom.co"}
)

// token : jeton donné (nil : celui gardé) ; obligatoire au bout du compte.
func token(cur string, in *string) (string, error) {
	if in != nil {
		cur = strings.TrimSpace(*in)
	}
	if cur == "" || len(cur) > 512 || strings.ContainsAny(cur, "\r\n") {
		return "", ErrToken
	}
	return cur, nil
}

func applySplunk(cur SplunkSettings, sec secrets, in *SplunkInput) (SplunkSettings, secrets, error) {
	if in.URL != nil {
		u, masked, err := alerts.PublicURL(*in.URL)
		if err != nil || u.RawQuery != "" || u.Fragment != "" {
			return cur, sec, ErrSplunkURL
		}
		if p := strings.TrimRight(u.Path, "/"); p == "" {
			u.Path = "/services/collector/event"
		}
		sec.URL, cur.URLHint = u.String(), masked
	}
	if sec.URL == "" {
		return cur, sec, ErrSplunkURL
	}
	if in.Index != nil {
		cur.Index = strings.TrimSpace(*in.Index)
	}
	if cur.Index != "" && !splunkIndexRe.MatchString(cur.Index) {
		return cur, sec, ErrSplunkIndex
	}
	t, err := token(sec.Token, in.Token)
	if err != nil {
		return cur, sec, err
	}
	sec.Token, cur.TokenHint = t, hint4(t)
	return cur, sec, nil
}

func applyDatadog(cur DatadogSettings, sec secrets, in *DatadogInput) (DatadogSettings, secrets, error) {
	if in.Site != nil {
		cur.Site = strings.ToLower(strings.TrimSpace(*in.Site))
	}
	if !datadogSites[cur.Site] {
		return cur, sec, ErrDatadogSite
	}
	t, err := token(sec.Token, in.APIKey)
	if err != nil {
		return cur, sec, err
	}
	sec.Token, cur.APIKeyHint = t, hint4(t)
	return cur, sec, nil
}

func applyAxiom(cur AxiomSettings, sec secrets, in *AxiomInput) (AxiomSettings, secrets, error) {
	if in.Region != nil {
		cur.Region = strings.TrimSpace(*in.Region)
	}
	if cur.Region == "" {
		cur.Region = "us-east-1"
	}
	if axiomRegions[cur.Region] == "" {
		return cur, sec, ErrAxiomRegion
	}
	if in.Dataset != nil {
		cur.Dataset = strings.TrimSpace(*in.Dataset)
	}
	if !axiomDataRe.MatchString(cur.Dataset) {
		return cur, sec, ErrAxiomData
	}
	t, err := token(sec.Token, in.Token)
	if err != nil {
		return cur, sec, err
	}
	sec.Token, cur.TokenHint = t, hint4(t)
	return cur, sec, nil
}

func applyElasticsearch(cur ElasticsearchSettings, sec secrets, in *ElasticsearchInput) (ElasticsearchSettings, secrets, error) {
	if in.URL != nil {
		u, masked, err := alerts.PublicURL(*in.URL)
		if err != nil || u.RawQuery != "" || u.Fragment != "" {
			return cur, sec, ErrElasticURL
		}
		u.Path = strings.TrimRight(u.Path, "/")
		sec.URL, cur.URLHint = u.String(), masked
	}
	if sec.URL == "" {
		return cur, sec, ErrElasticURL
	}
	if in.Index != nil {
		cur.Index = strings.TrimSpace(*in.Index)
	}
	if !elasticIdxRe.MatchString(cur.Index) || cur.Index == "." || cur.Index == ".." {
		return cur, sec, ErrElasticIdx
	}
	t, err := token(sec.Token, in.APIKey)
	if err != nil {
		return cur, sec, err
	}
	sec.Token, cur.APIKeyHint = t, hint4(t)
	return cur, sec, nil
}

// ── Envoi ──

// partialError : lot accepté, mais la destination a refusé certains
// événements (Axiom, Elasticsearch : erreur propre à l'événement, qu'un
// nouvel essai ne corrigerait pas). La position avance ; le lot est noté
// « partial » avec la raison.
type partialError struct {
	rejected int
	reason   string
}

func (e *partialError) Error() string {
	return fmt.Sprintf("%d event(s) rejected: %s", e.rejected, e.reason)
}

// post : envoi HTTP commun ; rend le corps de la réponse (1 Mo au plus).
func (s *Service) post(ctx context.Context, target string, header http.Header, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, &sendError{status: "error", err: err}
	}
	req.Header = header
	req.Header.Set("User-Agent", "bisonet-log-stream/1")
	client := s.HTTP
	if client == nil {
		client = alerts.PublicHTTPClient()
	}
	res, err := client.Do(req)
	if err != nil {
		if strings.Contains(err.Error(), alerts.ErrWebhookPrivate.Error()) {
			return nil, &sendError{status: "private address refused"}
		}
		return nil, &sendError{status: "unreachable"}
	}
	defer func() { _ = res.Body.Close() }()
	out, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return out, &sendError{status: "HTTP " + strconv.Itoa(res.StatusCode)}
	}
	return out, nil
}

// fields : l'événement en objet JSON, pour y ajouter les champs propres à
// la destination.
func fields(e Event) map[string]any {
	b, _ := json.Marshal(e)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return m
}

// splunk : un objet par événement, à la suite (format HEC « event »).
func (s *Service) splunk(ctx context.Context, r *row, st SplunkSettings, sec secrets, b batch) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, e := range b.Events {
		ev := map[string]any{"time": float64(e.OccurredAt.UnixMilli()) / 1000, "host": "bisonet", "source": "bisonet",
			"sourcetype": "bisonet:" + r.Kind, "event": e}
		if st.Index != "" {
			ev["index"] = st.Index
		}
		if err := enc.Encode(ev); err != nil {
			return &sendError{status: "error", err: err}
		}
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Authorization", "Splunk "+sec.Token)
	h.Set("X-Splunk-Request-Channel", r.ID.String())
	_, err := s.post(ctx, sec.URL, h, buf.Bytes())
	return err
}

// datadog : tableau de journaux (1 000 au plus, 5 Mo : un lot y tient).
func (s *Service) datadog(ctx context.Context, r *row, st DatadogSettings, sec secrets, b batch) error {
	logs := make([]map[string]any, 0, len(b.Events))
	for _, e := range b.Events {
		host := e.NodeID
		if host == "" {
			host = "bisonet"
		}
		logs = append(logs, map[string]any{"ddsource": "bisonet", "service": "bisonet", "hostname": host,
			"ddtags":  "kind:" + r.Kind + ",organization:" + r.OrganizationID.String() + ",stream:" + r.ID.String(),
			"message": e.Type, "timestamp": e.OccurredAt.UnixMilli(), "bisonet": e})
	}
	body, err := json.Marshal(logs)
	if err != nil {
		return &sendError{status: "error", err: err}
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("DD-API-KEY", sec.Token)
	_, err = s.post(ctx, "https://http-intake.logs."+st.Site+"/api/v2/logs", h, body)
	return err
}

// axiom : tableau d'événements, date dans _time ; Axiom garde les
// événements valides et compte les autres dans failed.
func (s *Service) axiom(ctx context.Context, st AxiomSettings, sec secrets, b batch) error {
	evs := make([]map[string]any, 0, len(b.Events))
	for _, e := range b.Events {
		m := fields(e)
		m["_time"] = e.OccurredAt.Format(time.RFC3339Nano)
		evs = append(evs, m)
	}
	body, err := json.Marshal(evs)
	if err != nil {
		return &sendError{status: "error", err: err}
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("Authorization", "Bearer "+sec.Token)
	out, err := s.post(ctx, "https://"+axiomRegions[st.Region]+"/v1/ingest/"+url.PathEscape(st.Dataset), h, body)
	if err != nil {
		return err
	}
	var res struct {
		Failed   int `json:"failed"`
		Failures []struct {
			Error string `json:"error"`
		} `json:"failures"`
	}
	if json.Unmarshal(out, &res) == nil && res.Failed > 0 {
		reason := "rejected by Axiom"
		if len(res.Failures) > 0 && res.Failures[0].Error != "" {
			reason = res.Failures[0].Error
		}
		return &partialError{rejected: res.Failed, reason: reason}
	}
	return nil
}

// elasticsearch : _bulk en « create » avec l'id de l'événement (un
// renvoi est refusé en 409, compté comme reçu). payload part en texte :
// d'un type d'événement à l'autre, sa forme change et casserait le
// mapping de l'index.
func (s *Service) elasticsearch(ctx context.Context, st ElasticsearchSettings, sec secrets, b batch) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, e := range b.Events {
		m := fields(e)
		m["@timestamp"] = e.OccurredAt.Format(time.RFC3339Nano)
		if len(e.Payload) > 0 {
			m["payload"] = string(e.Payload)
		}
		if err := enc.Encode(map[string]any{"create": map[string]any{"_index": st.Index, "_id": e.ID}}); err != nil {
			return &sendError{status: "error", err: err}
		}
		if err := enc.Encode(m); err != nil {
			return &sendError{status: "error", err: err}
		}
	}
	h := http.Header{}
	h.Set("Content-Type", "application/x-ndjson")
	h.Set("Authorization", "ApiKey "+sec.Token)
	out, err := s.post(ctx, sec.URL+"/_bulk", h, buf.Bytes())
	if err != nil {
		return err
	}
	var res struct {
		Errors bool `json:"errors"`
		Items  []map[string]struct {
			Status int `json:"status"`
			Error  *struct {
				Type   string `json:"type"`
				Reason string `json:"reason"`
			} `json:"error"`
		} `json:"items"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return &sendError{status: "elasticsearch", err: errors.New("unexpected response")}
	}
	if !res.Errors {
		return nil
	}
	rejected, reason := 0, ""
	for _, it := range res.Items {
		for _, v := range it {
			switch {
			case v.Status == http.StatusConflict || v.Status < 300:
				// déjà reçu (renvoi) ou créé
			case v.Status == http.StatusTooManyRequests || v.Status >= 500 || v.Status == 401 || v.Status == 403 || v.Status == 404:
				// surcharge, panne, droits ou index absent : nouvel essai du lot
				typ := "error"
				if v.Error != nil {
					typ = v.Error.Type
				}
				return &sendError{status: "elasticsearch", err: errors.New(typ)}
			default:
				rejected++
				if reason == "" && v.Error != nil {
					reason = v.Error.Type
				}
			}
		}
	}
	if rejected > 0 {
		return &partialError{rejected: rejected, reason: reason}
	}
	return nil
}
