package bisonetlogs

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	alerts "github.com/thekrauss/kubemanager/internal/modules/alerts/service"
)

// WebhookInput : adresse du webhook (https:// publique).
type WebhookInput struct {
	URL string `json:"url" description:"Adresse https:// publique qui reçoit les lots (POST JSON signé)"`
}

// S3Input : stockage compatible S3. Clés jamais renvoyées.
type S3Input struct {
	Endpoint        *string `json:"endpoint" description:"Point d'accès, nom d'hôte public (ex. s3.fr-par.scw.cloud) ; vide : AWS"`
	Region          *string `json:"region" description:"Région (ex. eu-west-3) ; vide : celle du bucket"`
	Bucket          *string `json:"bucket" description:"Bucket existant"`
	Prefix          *string `json:"prefix" description:"Préfixe des objets (ex. bisonet) ; vide : à la racine"`
	AccessKeyID     *string `json:"access_key_id" description:"Clé d'accès (droit d'écriture sur le bucket), jamais renvoyée"`
	SecretAccessKey *string `json:"secret_access_key" description:"Clé secrète, jamais renvoyée"`
}

// CreateRequest : nouvelle destination.
type CreateRequest struct {
	Name            string              `json:"name" binding:"required" description:"Nom affiché (1 à 60 caractères)"`
	Kind            string              `json:"kind" binding:"required" enum:"configuration,network" description:"Journal exporté : configuration (journal de l'organisation) ; network (flux réseau, une fois activés par network-flow-logs)"`
	DestinationType string              `json:"destination_type" binding:"required" enum:"webhook,s3,splunk,datadog,axiom,elasticsearch"`
	Webhook         *WebhookInput       `json:"webhook" description:"Pour destination_type webhook"`
	S3              *S3Input            `json:"s3" description:"Pour destination_type s3"`
	Splunk          *SplunkInput        `json:"splunk" description:"Pour destination_type splunk"`
	Datadog         *DatadogInput       `json:"datadog" description:"Pour destination_type datadog"`
	Axiom           *AxiomInput         `json:"axiom" description:"Pour destination_type axiom"`
	Elasticsearch   *ElasticsearchInput `json:"elasticsearch" description:"Pour destination_type elasticsearch"`
}

// inputs : réglages donnés, une sorte au plus.
type inputs struct {
	Webhook       *WebhookInput
	S3            *S3Input
	Splunk        *SplunkInput
	Datadog       *DatadogInput
	Axiom         *AxiomInput
	Elasticsearch *ElasticsearchInput
}

// only : la sorte des réglages donnés ("" : aucun ; "?" : plusieurs).
func (in inputs) only() string {
	kind := ""
	for t, set := range map[string]bool{DestWebhook: in.Webhook != nil, DestS3: in.S3 != nil, DestSplunk: in.Splunk != nil,
		DestDatadog: in.Datadog != nil, DestAxiom: in.Axiom != nil, DestElasticsearch: in.Elasticsearch != nil} {
		if !set {
			continue
		}
		if kind != "" {
			return "?"
		}
		kind = t
	}
	return kind
}

// apply : réglages de la sorte typ, in par-dessus st et sec. Une adresse
// de webhook validée ici ; son secret de signature est créé par Create.
func apply(typ string, st *Settings, sec *secrets, in inputs) error {
	if k := in.only(); k != typ {
		switch {
		case k == "" && typ == DestWebhook:
			return ErrWebhook
		case k == "" && typ == DestS3:
			return ErrS3Bucket
		}
		return ErrDestination
	}
	var err error
	switch typ {
	case DestWebhook:
		u, masked, e := alerts.PublicURL(in.Webhook.URL)
		if e != nil {
			return ErrWebhook
		}
		sec.URL, st.Webhook = u.String(), &WebhookSettings{URLHint: masked}
	case DestS3:
		cur := S3Settings{}
		if st.S3 != nil {
			cur = *st.S3
		}
		var v S3Settings
		v, *sec, err = applyS3(cur, *sec, in.S3)
		st.S3 = &v
	case DestSplunk:
		cur := SplunkSettings{}
		if st.Splunk != nil {
			cur = *st.Splunk
		}
		var v SplunkSettings
		v, *sec, err = applySplunk(cur, *sec, in.Splunk)
		st.Splunk = &v
	case DestDatadog:
		cur := DatadogSettings{}
		if st.Datadog != nil {
			cur = *st.Datadog
		}
		var v DatadogSettings
		v, *sec, err = applyDatadog(cur, *sec, in.Datadog)
		st.Datadog = &v
	case DestAxiom:
		cur := AxiomSettings{}
		if st.Axiom != nil {
			cur = *st.Axiom
		}
		var v AxiomSettings
		v, *sec, err = applyAxiom(cur, *sec, in.Axiom)
		st.Axiom = &v
	case DestElasticsearch:
		cur := ElasticsearchSettings{}
		if st.Elasticsearch != nil {
			cur = *st.Elasticsearch
		}
		var v ElasticsearchSettings
		v, *sec, err = applyElasticsearch(cur, *sec, in.Elasticsearch)
		st.Elasticsearch = &v
	default:
		return ErrDestination
	}
	return err
}

// Created : la destination, et le secret de signature (webhook) montré
// seulement ici.
type Created struct {
	Stream
	SigningSecret string `json:"signing_secret,omitempty" description:"Secret de signature HMAC-SHA256 (webhook), montré une seule fois"`
}

// UpdateRequest : champs absents inchangés ; un secret absent reste le même.
type UpdateRequest struct {
	Name          *string             `json:"name"`
	Enabled       *bool               `json:"enabled" description:"false : envoi suspendu (la position est gardée) ; true : reprise, et fin d'une suspension après échecs"`
	Webhook       *WebhookInput       `json:"webhook"`
	S3            *S3Input            `json:"s3"`
	Splunk        *SplunkInput        `json:"splunk"`
	Datadog       *DatadogInput       `json:"datadog"`
	Axiom         *AxiomInput         `json:"axiom"`
	Elasticsearch *ElasticsearchInput `json:"elasticsearch"`
}

// StreamList : destinations de l'organisation.
type StreamList struct {
	Streams []Stream `json:"streams"`
	Max     int      `json:"max"`
}

// DeliveryList : derniers lots d'une destination, du plus récent au plus ancien.
type DeliveryList struct {
	Deliveries []Delivery `json:"deliveries"`
}

// applyS3 : réglages et clés S3, in par-dessus cur.
func applyS3(cur S3Settings, keys secrets, in *S3Input) (S3Settings, secrets, error) {
	if in.Endpoint != nil {
		e, err := endpoint(*in.Endpoint)
		if err != nil {
			return cur, keys, err
		}
		cur.Endpoint = e
	}
	if in.Region != nil {
		r := strings.TrimSpace(*in.Region)
		if !regionRe.MatchString(r) {
			return cur, keys, ErrS3Region
		}
		cur.Region = r
	}
	if in.Bucket != nil {
		cur.Bucket = strings.TrimSpace(*in.Bucket)
	}
	if !bucketRe.MatchString(cur.Bucket) || strings.Contains(cur.Bucket, "..") {
		return cur, keys, ErrS3Bucket
	}
	if in.Prefix != nil {
		p := strings.Trim(strings.TrimSpace(*in.Prefix), "/")
		if !prefixRe.MatchString(p) || strings.Contains(p, "..") || strings.Contains(p, "//") {
			return cur, keys, ErrS3Prefix
		}
		cur.Prefix = p
	}
	if in.AccessKeyID != nil {
		keys.AccessKeyID = strings.TrimSpace(*in.AccessKeyID)
	}
	if in.SecretAccessKey != nil {
		keys.SecretKey = strings.TrimSpace(*in.SecretAccessKey)
	}
	if keys.AccessKeyID == "" || keys.SecretKey == "" || len(keys.AccessKeyID) > 256 || len(keys.SecretKey) > 512 {
		return cur, keys, ErrS3Keys
	}
	cur.AccessKeyHint = hint4(keys.AccessKeyID)
	return cur, keys, nil
}

// List : destinations de l'organisation.
func (s *Service) List(ctx context.Context, org uuid.UUID) (*StreamList, error) {
	var rows []row
	if err := s.DB.WithContext(ctx).Where("organization_id = ?", org).Order("created_at").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := &StreamList{Streams: []Stream{}, Max: MaxStreams}
	now := s.now()
	for i := range rows {
		out.Streams = append(out.Streams, rows[i].stream(now))
	}
	return out, nil
}

// Create : nouvelle destination ; l'envoi commence au plus ancien événement
// gardé par Bisonet (rétention de l'organisation).
func (s *Service) Create(ctx context.Context, org uuid.UUID, by string, in CreateRequest) (*Created, error) {
	name, err := validName(in.Name)
	if err != nil {
		return nil, err
	}
	switch in.Kind {
	case KindConfiguration:
	case KindNetwork:
		// Les flux ne remontent que si l'organisation les a activés.
		if s.FlowLogs == nil {
			return nil, ErrNetwork
		}
		on, err := s.FlowLogs(ctx, org, by)
		if err != nil {
			return nil, err
		}
		if !on {
			return nil, ErrNetwork
		}
	default:
		return nil, ErrKind
	}
	now := s.now()
	r := row{ID: uuid.New(), OrganizationID: org, Kind: in.Kind, DestinationType: in.DestinationType, Name: name,
		Enabled: true, NextAttemptAt: now, CreatedBy: by, CreatedAt: now, UpdatedAt: now}
	var st Settings
	var sec secrets
	out := &Created{}
	if err := apply(in.DestinationType, &st, &sec, inputs{in.Webhook, in.S3, in.Splunk, in.Datadog, in.Axiom, in.Elasticsearch}); err != nil {
		return nil, err
	}
	if in.DestinationType == DestWebhook {
		if sec.SigningSecret, err = newSigningSecret(); err != nil {
			return nil, err
		}
		out.SigningSecret = sec.SigningSecret
	}
	if r.Settings, err = json.Marshal(st); err != nil {
		return nil, err
	}
	if r.SecretsSealed, err = s.seal(r.ID, sec); err != nil {
		return nil, err
	}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Verrou de l'organisation : deux créations simultanées ne passent
		// pas toutes deux sous le plafond.
		if err := tx.Exec(`SELECT 1 FROM organizations WHERE id = ? FOR UPDATE`, org).Error; err != nil {
			return err
		}
		var n int64
		if err := tx.Model(&row{}).Where("organization_id = ?", org).Count(&n).Error; err != nil {
			return err
		}
		if n >= MaxStreams {
			return ErrLimit
		}
		return tx.Create(&r).Error
	})
	if err != nil {
		return nil, err
	}
	out.Stream = r.stream(now)
	return out, nil
}

func (s *Service) get(ctx context.Context, org, id uuid.UUID) (*row, error) {
	var r row
	err := s.DB.WithContext(ctx).Where("organization_id = ? AND id = ?", org, id).Take(&r).Error
	if err == gorm.ErrRecordNotFound {
		return nil, ErrNotFound
	}
	return &r, err
}

// Update : nom, activation, réglages. Une modification lève la suspension
// après échecs et relance l'envoi tout de suite.
func (s *Service) Update(ctx context.Context, org, id uuid.UUID, in UpdateRequest) (*Stream, error) {
	r, err := s.get(ctx, org, id)
	if err != nil {
		return nil, err
	}
	now := s.now()
	set := map[string]any{"updated_at": now, "paused_reason": "", "attempts": 0, "next_attempt_at": now, "failing_since": nil}
	if in.Name != nil {
		n, err := validName(*in.Name)
		if err != nil {
			return nil, err
		}
		set["name"] = n
	}
	if in.Enabled != nil {
		set["enabled"] = *in.Enabled
	}
	if ins := (inputs{in.Webhook, in.S3, in.Splunk, in.Datadog, in.Axiom, in.Elasticsearch}); ins.only() != "" {
		var st Settings
		_ = json.Unmarshal(r.Settings, &st)
		sec, err := s.open(r)
		if err != nil {
			return nil, err
		}
		if err := apply(r.DestinationType, &st, &sec, ins); err != nil {
			return nil, err
		}
		b, err := json.Marshal(st)
		if err != nil {
			return nil, err
		}
		sealed, err := s.seal(r.ID, sec)
		if err != nil {
			return nil, err
		}
		set["settings"], set["secrets_sealed"] = b, sealed
	}
	if err := s.DB.WithContext(ctx).Model(&row{}).Where("id = ?", r.ID).Updates(set).Error; err != nil {
		return nil, err
	}
	if r, err = s.get(ctx, org, id); err != nil {
		return nil, err
	}
	out := r.stream(now)
	return &out, nil
}

// Delete : retire une destination (et ses lots).
func (s *Service) Delete(ctx context.Context, org, id uuid.UUID) error {
	res := s.DB.WithContext(ctx).Where("organization_id = ? AND id = ?", org, id).Delete(&row{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// Deliveries : derniers lots d'une destination.
func (s *Service) Deliveries(ctx context.Context, org, id uuid.UUID) (*DeliveryList, error) {
	if _, err := s.get(ctx, org, id); err != nil {
		return nil, err
	}
	var rows []deliveryRow
	if err := s.DB.WithContext(ctx).Where("stream_id = ?", id).Order("id DESC").Limit(MaxDeliveries).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := &DeliveryList{Deliveries: []Delivery{}}
	for _, d := range rows {
		out.Deliveries = append(out.Deliveries, d.Delivery)
	}
	return out, nil
}
