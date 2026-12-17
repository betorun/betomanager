package configs

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/spf13/viper"
	"github.com/thekrauss/beto-shared/pkg/logger"
)

type GlobalConfig struct {
	// Env : "production" active les réglages par défaut et le refus de démarrer
	// d'une configuration incomplète (production.go). Variable KUBEMANAGER_ENV.
	Env         string         `mapstructure:"env"`
	ServiceName string         `mapstructure:"service_name"`
	ProjectID   string         `mapstructure:"project_id"`
	Logger      logger.Config  `mapstructure:"logger"`
	Server      ServerConfig   `mapstructure:"server"`
	Database    DBConfig       `mapstructure:"database"`
	Redis       RedisConfig    `mapstructure:"redis"`
	RabbitMQ    RabbitConfig   `mapstructure:"rabbitmq"`
	Metrics     MetricsConfig  `mapstructure:"metrics"`
	Tracing     TracingConfig  `mapstructure:"tracing"`
	Temporal    TemporalConfig `mapstructure:"temporal"`
	Mail        MailConfig     `mapstructure:"mail"`
	Swagger     SwaggerConfig  `mapstructure:"swagger"`
	JWT         JWTConfig      `mapstructure:"jwt"`
	Frontend    FrontendConfig `mapstructure:"frontend"`
	// Social : connexion avec Google / GitHub (applications OAuth de betorun).
	Social SocialConfig `mapstructure:"social"`
	// SSO : connexion d'entreprise par organisation (iam.md §9.2).
	SSO          SSOConfig          `mapstructure:"sso"`
	Roles        RolesConfig        `mapstructure:"roles"`
	Kubernetes   KubernetesConfig   `mapstructure:"kubernetes"`
	Vps          Vps                `mapstructure:"vps"`
	Multitenancy MultitenancyConfig `mapstructure:"multitenancy"`
	Centrifugo   CentrifugoConfig   `mapstructure:"centrifugo"`
	Keycloak     KeycloakConfig     `mapstructure:"keycloak"`
	Audit        AuditConfig        `mapstructure:"audit"`
	RateLimit    RateLimitConfig    `mapstructure:"rate_limit"`
	ObjectStore  ObjectStoreConfig  `mapstructure:"object_store"`
	// StorageS3 : stockage objet des clients (ADR 0015). Vide : indisponible.
	StorageS3 StorageS3Config `mapstructure:"storage_s3"`
	Sites     SitesConfig     `mapstructure:"sites"`
	Builds    BuildsConfig    `mapstructure:"builds"`
	IAM       IAMConfig       `mapstructure:"iam"`
	// GitHubApp : connexion GitHub des conteneurs (dépôts privés, déploiement
	// à chaque push). Désactivée tant qu'elle est incomplète.
	GitHubApp GitHubAppConfig `mapstructure:"github_app"`
	// LLM : modèles de langage (Copilot). Désactivé par défaut.
	LLM LLMConfig `mapstructure:"llm"`
	// Databases : bases Postgres gérées (CloudNativePG).
	Databases DatabasesConfig `mapstructure:"databases"`
	// Billing : facturation (ADR 0012). Aucun montant ici : les grilles
	// sont en base, modifiables depuis l'administration.
	Billing BillingConfig `mapstructure:"billing"`
	// Domains : revente de noms de domaine (registraire). Prod :
	// KUBEMANAGER_DOMAINS_OVH_*.
	Domains DomainsConfig `mapstructure:"domains"`
	// Compute : VPS revendus (docs/modules/compute.md).
	Compute ComputeConfig `mapstructure:"compute"`
	// VPC : réseau privé des projets étendu à leurs VPS (ADR 0019).
	VPC VPCConfig `mapstructure:"vpc"`
	// Bisonet : lecture des événements du réseau maillé (CloudSyncService.WatchEvents).
	// Endpoint vide : désactivé.
	Bisonet BisonetConfig `mapstructure:"bisonet"`
}

// BisonetConfig : client du plan de contrôle Bisonet (mTLS, identité de
// service Bisocloud). Seul le worker l'utilise.
type BisonetConfig struct {
	// Endpoint : hôte:port gRPC du control (vide : désactivé).
	Endpoint string `mapstructure:"endpoint"`
	// ServerName : nom attendu dans le certificat du control (défaut : l'hôte de Endpoint).
	ServerName string `mapstructure:"server_name"`
	// CAFile : AC qui signe le certificat du control ; vide : autorités du
	// système (certificat public, Let's Encrypt en production).
	CAFile string `mapstructure:"ca_file"`
	// CertFile, KeyFile : certificat client de Bisocloud.
	CertFile string `mapstructure:"cert_file"`
	KeyFile  string `mapstructure:"key_file"`
	// PlatformCertFile, PlatformKeyFile : certificat de service propre au
	// back-office (« bisocloud-ops », pki.platform_services du control),
	// pour les gestes réservés à l'exploitation : suspension d'une adresse
	// publique, recherche entre organisations, changement d'offre. Vides :
	// le certificat de la console (développement, ou control sans
	// platform_services).
	PlatformCertFile string `mapstructure:"platform_cert_file"`
	PlatformKeyFile  string `mapstructure:"platform_key_file"`
	// RenewDir : dossier inscriptible où l'API garde ses certificats
	// renouvelés (RenewServiceCertificate, ADR 0014 de Bisonet), un couple
	// <service>.crt / <service>.key par identité ; partagé par les processus
	// qui ont la même identité. Vide : pas de renouvellement automatique.
	RenewDir string `mapstructure:"renew_dir"`
	// EventTypes : types d'événements lus, séparés par des virgules (vide : tous).
	EventTypes string `mapstructure:"event_types"`
	// Insecure : connexion en clair, développement seulement (refusé en production).
	Insecure bool `mapstructure:"insecure"`
	// Plans : débit relayé de chaque offre Bisonet (free, standard, premium ;
	// ADR 0013 de Bisonet). Valeurs fixées par l'exploitant, jamais en dur ;
	// une offre absente ou à zéro garde le débit par défaut du relais.
	// Par l'environnement : KUBEMANAGER_BISONET_PLANS, en JSON
	// ({"standard":{"max_public_nodes":1,…},…}).
	Plans map[string]BisonetPlan `mapstructure:"plans"`
}

// BisonetPlan : débit relayé d'une offre, en octets (0 : valeur par défaut du
// relais). Bisonet vérifie les bornes (0 ou au moins 64 Kio/s, plafond du
// control ; plafond de l'organisation pas sous le débit par session).
type BisonetPlan struct {
	RelayBytesPerSecond       int64 `mapstructure:"relay_bytes_per_second" json:"relay_bytes_per_second"`
	RelayBurstBytes           int64 `mapstructure:"relay_burst_bytes" json:"relay_burst_bytes"`
	RelayTenantBytesPerSecond int64 `mapstructure:"relay_tenant_bytes_per_second" json:"relay_tenant_bytes_per_second"`
	// MaxPublicNodes : appareils qui peuvent avoir une adresse publique
	// (ADR 0021 de Bisonet). Toujours 0 pour l'offre gratuite, quelle que
	// soit la configuration (offres payantes seulement).
	MaxPublicNodes int32 `mapstructure:"max_public_nodes" json:"max_public_nodes"`
}

// Enabled : un control Bisonet est configuré.
func (b BisonetConfig) Enabled() bool { return strings.TrimSpace(b.Endpoint) != "" }

// Types : EventTypes en liste.
func (b BisonetConfig) Types() []string {
	var out []string
	for _, t := range strings.Split(b.EventTypes, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ComputeConfig : VPS. Les clés du fournisseur ne sont posées que sur le
// process APP_MODE=compute (seul à les charger) ; l'API et le worker n'en ont
// pas besoin : ils écrivent des demandes, le mode compute les exécute.
// VPCConfig : mise en œuvre « tunnel » du réseau privé (ADR 0019, lot 2).
type VPCConfig struct {
	// GatewayImage : image de la passerelle (thekrauss/vpc-gateway:<sha>) ;
	// vide : rattachement indisponible (VPC_UNAVAILABLE).
	GatewayImage string `mapstructure:"gateway_image"`
	// PublicAPIURL : URL publique de l'API (…/kmanager/v1) appelée par les
	// VPS pour s'inscrire ; vide : déduite de iam.sts_issuer.
	PublicAPIURL string `mapstructure:"public_api_url"`
	// ClusterRoutes : plages joignables depuis les VPS, séparées par des
	// virgules (défaut : pods et services k3s, 10.42.0.0/16,10.43.0.0/16).
	ClusterRoutes string `mapstructure:"cluster_routes"`
}

// VPCAPIURL : URL publique de l'API pour les VPS ("" si inconnue).
func (c *GlobalConfig) VPCAPIURL() string {
	if u := strings.TrimRight(strings.TrimSpace(c.VPC.PublicAPIURL), "/"); u != "" {
		return u
	}
	iss := strings.TrimRight(strings.TrimSpace(c.IAM.STSIssuer), "/")
	if strings.HasSuffix(iss, "/iam") {
		return strings.TrimSuffix(iss, "/iam")
	}
	return ""
}

type ComputeConfig struct {
	// Enabled : relais de l'outbox actif (worker) et routes des offres.
	Enabled bool `mapstructure:"enabled"`
	// OrderingEnabled : commandes réelles ouvertes (sinon offres et prix
	// seulement). À poser sur l'API (commande) ; le mode compute exécute.
	OrderingEnabled bool `mapstructure:"ordering_enabled"`
	// TaskQueue : file Temporal du mode compute (défaut « compute »).
	TaskQueue string `mapstructure:"task_queue"`
	// IMAP : boîte technique du compte du fournisseur (identifiants du mode
	// secours), lue par le mode compute seulement.
	IMAP ComputeIMAPConfig `mapstructure:"imap"`
	// OVH : compte du fournisseur des VPS (clé limitée à /vps/*, /order/*, /ip/*, /me, /services/*).
	OVH ComputeOVHConfig `mapstructure:"ovh"`
}

// ComputeIMAPConfig : boîte e-mail technique (secrets, mode compute seulement).
type ComputeIMAPConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	Mailbox  string `mapstructure:"mailbox"`
}

// ComputeOVHConfig : identifiants OVH des VPS (secrets, mode compute seulement).
type ComputeOVHConfig struct {
	Endpoint          string `mapstructure:"endpoint"`
	ApplicationKey    string `mapstructure:"application_key"`
	ApplicationSecret string `mapstructure:"application_secret"`
	ConsumerKey       string `mapstructure:"consumer_key"`
	// Subsidiary : filiale des commandes (FR).
	Subsidiary string `mapstructure:"subsidiary"`
}

// DomainsConfig : registraires.
type DomainsConfig struct {
	// StoreEnabled : boutique de domaines ouverte aux clients (pendant de
	// NEXT_PUBLIC_DOMAIN_STORE=1 dans la console). Faux : le Copilot ne
	// propose ni la recherche ni l'achat d'un domaine (la console cache la page).
	StoreEnabled bool `mapstructure:"store_enabled"`
	// SuggestTLDs : extensions proposées en suggestion de recherche (vide : liste par défaut).
	SuggestTLDs []string  `mapstructure:"suggest_tlds"`
	OVH         OVHConfig `mapstructure:"ovh"`
}

// OVHConfig : API OVH (https://eu.api.ovh.com/createToken/). Clé limitée à
// /order/* et /domain/*. Vide : revente de domaines fermée.
type OVHConfig struct {
	// Endpoint : défaut https://eu.api.ovh.com/1.0.
	Endpoint          string `mapstructure:"endpoint"`
	ApplicationKey    string `mapstructure:"application_key"`
	ApplicationSecret string `mapstructure:"application_secret"`
	ConsumerKey       string `mapstructure:"consumer_key"`
	// Subsidiary : filiale OVH des commandes (ex. FR), qui fixe la devise.
	Subsidiary string `mapstructure:"subsidiary"`
	// OrderingEnabled : achats réels permis (payés par le moyen de paiement
	// par défaut du compte OVH). Faux : recherche et prix seulement.
	OrderingEnabled bool `mapstructure:"ordering_enabled"`
}

// BillingConfig : rail de paiement des recharges.
type BillingConfig struct {
	XYKPay XYKPayConfig `mapstructure:"xykpay"`
	// Issuer : entité qui facture (factures et reçus). Nom et adresse vides :
	// aucun document émis. Prod : KUBEMANAGER_BILLING_ISSUER_*.
	Issuer BillingIssuerConfig `mapstructure:"issuer"`
}

// BillingIssuerConfig : mentions légales des factures.
type BillingIssuerConfig struct {
	Name    string `mapstructure:"name"`
	Address string `mapstructure:"address"`
	TaxID   string `mapstructure:"tax_id"`
	Country string `mapstructure:"country"`
	// VATRateBP : taux de TVA en points de base (1890 = 18,90 %) ; les prix
	// de la grille sont TTC.
	VATRateBP int `mapstructure:"vat_rate_bp"`
	// PaymentInstructions : comment régler une facture postpayée (RIB, banque…),
	// imprimé sur la facture.
	PaymentInstructions string `mapstructure:"payment_instructions"`
	// InvoicePrefix / ReceiptPrefix : défaut BTR / REC.
	InvoicePrefix string `mapstructure:"invoice_prefix"`
	ReceiptPrefix string `mapstructure:"receipt_prefix"`
}

// XYKPayConfig : compte marchand betorun chez XYKPay. Vide : recharges
// fermées. Prod : KUBEMANAGER_BILLING_XYKPAY_*.
type XYKPayConfig struct {
	// BaseURL : ex. https://pay.sykedu.com (sans /api/v1).
	BaseURL string `mapstructure:"base_url"`
	// APIKey : clé secrète (xyk_sk_…).
	APIKey string `mapstructure:"api_key"`
	// WebhookSecret : secret de signature des webhooks (XYK-Signature).
	WebhookSecret string `mapstructure:"webhook_secret"`
}

// DatabasesConfig : bases gérées.
type DatabasesConfig struct {
	// StorageClass : classe des disques (vide : celle par défaut du cluster).
	StorageClass string `mapstructure:"storage_class"`
	// Backup : sauvegardes continues (plugin Barman Cloud) vers un stockage
	// S3 JOIGNABLE DEPUIS LE CLUSTER (les pods des bases y écrivent).
	// Désactivées tant que Endpoint ou Bucket est vide.
	Backup DatabaseBackupConfig `mapstructure:"backup"`
	// ImportFetchImage : image avec curl qui télécharge un dump à importer
	// (défaut curlimages/curl, version figée).
	ImportFetchImage string `mapstructure:"import_fetch_image"`
	// ImportMaxBytes : taille maximale d'un dump (défaut 2 Gio).
	ImportMaxBytes int64 `mapstructure:"import_max_bytes"`
}

// DatabaseBackupConfig : destination des sauvegardes des bases.
type DatabaseBackupConfig struct {
	// Endpoint : URL S3 complète, ex. https://s3.eu-central-003.backblazeb2.com
	// ou https://storage.betorun.app (SeaweedFS de la plateforme).
	Endpoint string `mapstructure:"endpoint"`
	Bucket   string `mapstructure:"bucket"`
	Region   string `mapstructure:"region"`
	// AccessKey / SecretKey : secrets. Prod : KUBEMANAGER_DATABASES_BACKUP_*.
	AccessKey string `mapstructure:"access_key"`
	SecretKey string `mapstructure:"secret_key"`
	// Retention : durée de conservation, ex. 7d, 4w, 3m (défaut 7d).
	Retention string `mapstructure:"retention"`
	// Schedule : sauvegarde complète, cron à 6 champs avec secondes
	// (défaut « 0 0 3 * * * », chaque nuit à 3 h UTC).
	Schedule string `mapstructure:"schedule"`
}

// LLMConfig : accès aux modèles de langage (internal/infrastructure/llm,
// docs/adr/0008-llm-provider-layer.md). Deux emplacements fixes plutôt
// qu'une liste : chaque champ reste réglable par une variable
// KUBEMANAGER_LLM_PRIMARY_* / KUBEMANAGER_LLM_FALLBACK_* (la prod se règle
// par l'environnement, et viper ne lie pas les listes).
type LLMConfig struct {
	Enabled bool `mapstructure:"enabled"`
	// Primary est obligatoire si Enabled ; Fallback est facultatif (BaseURL
	// et Kind vides = absent).
	Primary  LLMProviderConfig `mapstructure:"primary"`
	Fallback LLMProviderConfig `mapstructure:"fallback"`
	// DailyBudgetMicroUSD : plafond de dépense par organisation et par jour
	// (UTC), en micro-dollars. 2 000 000 = 2 $.
	DailyBudgetMicroUSD int64 `mapstructure:"daily_budget_micro_usd"`
	// BreakerFailures / BreakerCooldown : disjoncteur par fournisseur.
	BreakerFailures int           `mapstructure:"breaker_failures"`
	BreakerCooldown time.Duration `mapstructure:"breaker_cooldown"`
}

// LLMProviderConfig : un fournisseur compatible OpenAI (OpenAI, vLLM, Groq,
// Gemini, Mistral…), ou l'API Claude native (Kind "anthropic").
type LLMProviderConfig struct {
	// Name : nom court et stable (labels de métriques), ex. "qwen", "groq".
	Name string `mapstructure:"name"`
	// Kind : "openai" (défaut, API compatible) ou "anthropic" (API Claude,
	// SDK officiel ; BaseURL facultative).
	Kind    string `mapstructure:"kind"`
	BaseURL string `mapstructure:"base_url"`
	// APIKey : secret. Prod : KUBEMANAGER_LLM_PRIMARY_API_KEY.
	APIKey  string        `mapstructure:"api_key"`
	Model   string        `mapstructure:"model"`
	Timeout time.Duration `mapstructure:"timeout"`
	// MaxTokensField : "max_tokens" (défaut) ou "max_completion_tokens".
	MaxTokensField string `mapstructure:"max_tokens_field"`
	// ExtraBodyJSON : objet JSON fusionné dans chaque requête, ex.
	// {"chat_template_kwargs":{"enable_thinking":false}} pour Qwen sur vLLM.
	ExtraBodyJSON string `mapstructure:"extra_body_json"`
	// Effort : anthropic seulement ; "low", "medium", "high", "xhigh" ou
	// "max" (vide = défaut de l'API).
	Effort string `mapstructure:"effort"`
	// CAFile : autorité du certificat de BaseURL (fichier PEM), seule
	// acceptée ; vide : autorités du système. Passerelle Bisonet vers les
	// modèles : /etc/bisonet/root.crt, et APIKey vide (la passerelle garde
	// la clé du fournisseur).
	CAFile string `mapstructure:"ca_file"`
	// Prix en micro-dollars par million de jetons (budget). Un modèle
	// auto-hébergé reçoit un prix interne, sinon rien n'est plafonné.
	InputMicroUSDPerMTok  int64 `mapstructure:"input_micro_usd_per_mtok"`
	OutputMicroUSDPerMTok int64 `mapstructure:"output_micro_usd_per_mtok"`
}

// GitHubAppConfig : application GitHub de betorun.
// Les secrets viennent de l'environnement ; la clé privée d'un fichier, hors
// du code et de la base.
type GitHubAppConfig struct {
	AppID          string `mapstructure:"app_id"`
	Slug           string `mapstructure:"slug"`
	PrivateKeyFile string `mapstructure:"private_key_file"`
	WebhookSecret  string `mapstructure:"webhook_secret"`
	ClientID       string `mapstructure:"client_id"`
	ClientSecret   string `mapstructure:"client_secret"`
	// APIURL et WebURL : surchargeables pour les tests (ou GitHub Enterprise).
	// WebURL sert aussi à construire l'adresse de clonage des dépôts : c'est
	// une valeur de l'opérateur, elle échappe au contrôle des URL saisies par
	// les utilisateurs (builds/domain.NormalizeGitURL).
	APIURL string `mapstructure:"api_url"`
	WebURL string `mapstructure:"web_url"`
}

// Complete : tous les réglages obligatoires sont renseignés.
func (c GitHubAppConfig) Complete() bool {
	return c.AppID != "" && c.Slug != "" && c.PrivateKeyFile != "" && c.WebhookSecret != "" && c.ClientID != "" && c.ClientSecret != ""
}

// WithDefaults : adresses de github.com si elles ne sont pas renseignées.
func (c GitHubAppConfig) WithDefaults() GitHubAppConfig {
	if c.APIURL == "" {
		c.APIURL = "https://api.github.com"
	}
	if c.WebURL == "" {
		c.WebURL = "https://github.com"
	}
	return c
}

// IAMConfig : secrets de l'IAM (docs/architecture/iam.md).
type IAMConfig struct {
	// APIKeyPepper : secret serveur des clés API v2 (HMAC). ≥ 32 octets, hors
	// base de données (env KUBEMANAGER_IAM_API_KEY_PEPPER en prod). Le changer
	// invalide toutes les clés existantes.
	APIKeyPepper string `mapstructure:"api_key_pepper"`
	// PlatformOwners : propriétaires de la plateforme (ADR 0021 §8),
	// roles/platform.owner. La configuration est leur seule source : le
	// back-office ne peut ni les suspendre ni changer leurs rôles. Un email
	// retiré perd son rôle à la réconciliation suivante (≤ 10 min).
	PlatformOwners []string `mapstructure:"platform_owners"`
	// PlatformAdmins : ancien nom de PlatformOwners, toujours lu (les deux
	// listes sont réunies).
	PlatformAdmins []string `mapstructure:"platform_admins"`
	// PlatformSupport : support déclaré en configuration (roles/platform.support).
	// Le reste de l'équipe s'invite depuis le back-office.
	PlatformSupport []string `mapstructure:"platform_support"`
	// STSIssuer : URL publique du STS (émetteur des jetons machine), c'est-à-
	// dire <URL publique de l'API>/kmanager/v1/iam. Le endpoint de jeton est
	// <STSIssuer>/token et les clés publiques <STSIssuer>/.well-known/jwks.json.
	STSIssuer string `mapstructure:"sts_issuer"`
	// STSKeyEncryptionKey : 32 octets en base64 ; chiffre (AES-256-GCM) les
	// clés de signature du STS stockées en base. Secret (env
	// KUBEMANAGER_IAM_STS_KEY_ENCRYPTION_KEY en prod), remplaçable par un KMS.
	STSKeyEncryptionKey string `mapstructure:"sts_key_encryption_key"`
	// OperatorJournalKeys : clés publiques Ed25519 (32 octets en base64) de
	// l'Opérateur, qui signe la recopie de son journal dans l'audit (ADR
	// 0016). Deux pour une rotation. Vide : route fermée (404). Env
	// KUBEMANAGER_IAM_OPERATOR_JOURNAL_KEYS, séparées par des espaces.
	OperatorJournalKeys []string `mapstructure:"operator_journal_keys"`
	// MFAACRValues : valeurs du claim acr (Keycloak, mapping ACR → niveau
	// d'authentification du realm) qui attestent une double authentification,
	// ex. ["gold"]. Vide : MFA non configuré (pas de step-up, organisation
	// ne peut pas exiger le MFA).
	MFAACRValues []string `mapstructure:"mfa_acr_values"`
	// StepUpMaxAge : fraîcheur exigée de l'authentification MFA pour les
	// actions sensibles (défaut 10 min).
	StepUpMaxAge time.Duration `mapstructure:"step_up_max_age"`
	// OperatorMFA : second facteur de l'équipe sur le plan exploitant (ADR
	// 0021 §7.3) : "warn" (défaut : la requête passe, le journal note ce qui
	// aurait été refusé) ou "enforce" (refus sans session MFA). Env
	// KUBEMANAGER_IAM_OPERATOR_MFA. Une semaine en "warn" avant "enforce".
	OperatorMFA string `mapstructure:"operator_mfa"`
	// OperatorElevation : élévation temporaire de l'équipe (ADR 0021 §7.1) :
	// "warn" (défaut : le geste passe, le journal note l'élévation absente)
	// ou "enforce". Env KUBEMANAGER_IAM_OPERATOR_ELEVATION.
	OperatorElevation string `mapstructure:"operator_elevation"`
	// OperatorApproval : validation à deux de l'équipe (ADR 0021 §7.2) :
	// "warn" (défaut : le geste passe, le journal note la validation
	// absente) ou "enforce". Env KUBEMANAGER_IAM_OPERATOR_APPROVAL.
	OperatorApproval string `mapstructure:"operator_approval"`
	// AllowSoloBreakglass : un accès de secours sans autre approbateur
	// possible passe, marqué « sans validation » (faux par défaut).
	AllowSoloBreakglass bool `mapstructure:"allow_solo_breakglass"`
	// OperatorAccessReview : revue périodique des accès de l'équipe (ADR
	// 0021 §7.4) : "warn" (défaut : rappels, une liaison échue est signalée
	// mais gardée) ou "enforce" (retirée à l'échéance). Env
	// KUBEMANAGER_IAM_OPERATOR_ACCESS_REVIEW.
	OperatorAccessReview string `mapstructure:"operator_access_review"`
}

// Modes du second facteur de l'équipe (IAMConfig.OperatorMFA).
const (
	OperatorMFAWarn    = "warn"
	OperatorMFAEnforce = "enforce"
)

// OperatorMFAMode : mode retenu ("warn" si vide).
func (c IAMConfig) OperatorMFAMode() string {
	if c.OperatorMFA == "" {
		return OperatorMFAWarn
	}
	return c.OperatorMFA
}

// OperatorElevationMode : mode retenu ("warn" si vide) ; mêmes valeurs
// que OperatorMFA.
func (c IAMConfig) OperatorElevationMode() string {
	if c.OperatorElevation == "" {
		return OperatorMFAWarn
	}
	return c.OperatorElevation
}

// OperatorApprovalMode : mode retenu ("warn" si vide).
func (c IAMConfig) OperatorApprovalMode() string {
	if c.OperatorApproval == "" {
		return OperatorMFAWarn
	}
	return c.OperatorApproval
}

// OperatorAccessReviewMode : mode retenu ("warn" si vide).
func (c IAMConfig) OperatorAccessReviewMode() string {
	if c.OperatorAccessReview == "" {
		return OperatorMFAWarn
	}
	return c.OperatorAccessReview
}

// ObjectStoreConfig : stockage S3-compatible (SeaweedFS en dev) des sites statiques.
type ObjectStoreConfig struct {
	Endpoint  string `mapstructure:"endpoint"` // host:port, sans schéma
	AccessKey string `mapstructure:"access_key"`
	SecretKey string `mapstructure:"secret_key"`
	Bucket    string `mapstructure:"bucket"`
	Region    string `mapstructure:"region"`
	UseSSL    bool   `mapstructure:"use_ssl"`
}

// StorageS3Config : S3 des buckets clients et identité d'administration du
// module (jamais celle des sites). Prod : KUBEMANAGER_STORAGE_S3_*.
type StorageS3Config struct {
	Endpoint  string `mapstructure:"endpoint"` // host:port vu par l'API, sans schéma
	UseSSL    bool   `mapstructure:"use_ssl"`
	Region    string `mapstructure:"region"`
	AccessKey string `mapstructure:"access_key"`
	SecretKey string `mapstructure:"secret_key"`
	// PublicEndpoint : URL donnée aux applications (ex. https://s3.<domaine>).
	PublicEndpoint string `mapstructure:"public_endpoint"`
}

// SitesConfig : hébergement de sites statiques.
type SitesConfig struct {
	Enabled bool `mapstructure:"enabled"`
	// BaseDomain : chaque site est servi sur <subdomain>.<base_domain>.
	BaseDomain string `mapstructure:"base_domain"`
	// EdgeTarget : cible CNAME à donner aux utilisateurs pour un domaine perso.
	EdgeTarget string `mapstructure:"edge_target"`
	// Limites d'une archive de déploiement (0 = défaut du service).
	MaxArchiveBytes   int64 `mapstructure:"max_archive_bytes"`
	MaxExtractedBytes int64 `mapstructure:"max_extracted_bytes"`
	MaxFiles          int   `mapstructure:"max_files"`
	// EdgeIngress : static-edge dans le cluster (production). Chaque domaine
	// personnalisé vérifié y reçoit un Ingress et son certificat.
	EdgeIngress EdgeIngressConfig `mapstructure:"edge_ingress"`
}

// EdgeIngressConfig : Ingress des domaines personnalisés des sites, vers
// static-edge (deploy/k8s/static-edge.yaml).
type EdgeIngressConfig struct {
	Enabled bool `mapstructure:"enabled"`
	// Namespace et Service de static-edge (défauts : betorun-edge, static-edge:80).
	Namespace string `mapstructure:"namespace"`
	Service   string `mapstructure:"service"`
	Port      int    `mapstructure:"port"`
	// Issuer : ClusterIssuer cert-manager en HTTP-01 (défaut letsencrypt-prod).
	Issuer string `mapstructure:"issuer"`
}

// WithDefaults : valeurs de deploy/k8s/static-edge.yaml pour les champs vides.
func (c EdgeIngressConfig) WithDefaults() EdgeIngressConfig {
	if c.Namespace == "" {
		c.Namespace = "betorun-edge"
	}
	if c.Service == "" {
		c.Service = "static-edge"
	}
	if c.Port == 0 {
		c.Port = 80
	}
	if c.Issuer == "" {
		c.Issuer = "letsencrypt-prod"
	}
	return c
}

// BuildsConfig : construction d'images depuis le code et registre de la
// plateforme. Désactivé tant que le registre n'est pas configuré.
type BuildsConfig struct {
	Enabled   bool   `mapstructure:"enabled"`
	Namespace string `mapstructure:"namespace"`
	// BuildkitImage : image BuildKit sans root, en version figée.
	BuildkitImage string `mapstructure:"buildkit_image"`
	// RegistryHost : registre vu par les Jobs et les nœuds (ex. registry.betorun.app).
	RegistryHost string `mapstructure:"registry_host"`
	// RegistryInsecure : registre en HTTP, développement uniquement.
	RegistryInsecure bool `mapstructure:"registry_insecure"`
	// RegistryAPIURL : registre vu par l'API et le worker (taille et ménage des
	// images) ; défaut : https://<registry_host> (http si registry_insecure).
	RegistryAPIURL string `mapstructure:"registry_api_url"`
	// KeepImages : images gardées par dépôt, en plus de celles en ligne (défaut 5).
	KeepImages int `mapstructure:"keep_images"`
	// ProjectImageQuota : espace d'images par projet, quantité Kubernetes
	// (défaut 5Gi ; "0" : sans quota).
	ProjectImageQuota string `mapstructure:"project_image_quota"`
	RegistryService   string `mapstructure:"registry_service"`
	TokenIssuer       string `mapstructure:"token_issuer"`
	// Certificat et clé ECDSA P-256 des jetons du registre (rootcertbundle
	// du registre = ce certificat).
	TokenCertFile string `mapstructure:"token_cert_file"`
	TokenKeyFile  string `mapstructure:"token_key_file"`
	// Secret : dérive les identifiants du registre et signe les URL des
	// archives (≥ 32 octets). Le changer invalide les Secrets de pull existants.
	Secret string `mapstructure:"secret"`
	// PublicAPIURL : URL de l'API vue depuis les pods (…/kmanager/v1).
	PublicAPIURL    string        `mapstructure:"public_api_url"`
	MaxArchiveBytes int64         `mapstructure:"max_archive_bytes"`
	MaxConcurrent   int64         `mapstructure:"max_concurrent"`
	Timeout         time.Duration `mapstructure:"timeout"`
	CPURequest      string        `mapstructure:"cpu_request"`
	CPULimit        string        `mapstructure:"cpu_limit"`
	MemoryRequest   string        `mapstructure:"memory_request"`
	MemoryLimit     string        `mapstructure:"memory_limit"`
	DiskLimit       string        `mapstructure:"disk_limit"`
	// EgressAllowCIDRs : adresses privées qu'un build peut joindre (registre
	// et API s'ils sont sur un réseau privé).
	EgressAllowCIDRs []string `mapstructure:"egress_allow_cidrs"`
	// RuntimeClass : runtime isolé des builds en production (gVisor, Kata).
	RuntimeClass string            `mapstructure:"runtime_class"`
	NodeSelector map[string]string `mapstructure:"node_selector"`
}

// WithDefaults : réglages non renseignés remplacés par leur valeur par défaut.
func (c BuildsConfig) WithDefaults() BuildsConfig {
	str := func(v *string, def string) {
		if *v == "" {
			*v = def
		}
	}
	str(&c.Namespace, "betorun-builds")
	str(&c.BuildkitImage, "moby/buildkit:v0.23.2-rootless")
	str(&c.RegistryService, "betorun-registry")
	str(&c.TokenIssuer, "betorun")
	str(&c.CPURequest, "250m")
	str(&c.CPULimit, "2")
	str(&c.MemoryRequest, "512Mi")
	str(&c.MemoryLimit, "4Gi")
	str(&c.DiskLimit, "10Gi")
	if c.MaxArchiveBytes == 0 {
		c.MaxArchiveBytes = 200 << 20
	}
	if c.MaxConcurrent == 0 {
		c.MaxConcurrent = 2
	}
	if c.RegistryAPIURL == "" && c.RegistryHost != "" {
		scheme := "https://"
		if c.RegistryInsecure {
			scheme = "http://"
		}
		c.RegistryAPIURL = scheme + c.RegistryHost
	}
	if c.Timeout == 0 {
		c.Timeout = 30 * time.Minute
	}
	return c
}

// AuditConfig : contrôle le sampling des logs d'audit (fix P1).
// Les events de sécurité critiques (failed/revoked/permission_denied/creates)
// sont TOUJOURS loggés quel que soit le sampling.
type AuditConfig struct {
	// SampleRate : 1 sur N events "normaux" (success, apikey_used) est loggé.
	// 0 ou 1 → pas de sampling, tout est loggé (défaut en dev).
	// Ex : 100 → 1% des success. En prod haut trafic, recommandé : 50-1000.
	SampleRate int `mapstructure:"sample_rate"`
}

type KeycloakConfig struct {
	Enabled           bool   `mapstructure:"enabled"`
	IssuerURL         string `mapstructure:"issuer_url"`
	JWKSURL           string `mapstructure:"jwks_url"`
	Audience          string `mapstructure:"audience"`
	ClientID          string `mapstructure:"client_id"`
	ClientSecret      string `mapstructure:"client_secret"`
	Realm             string `mapstructure:"realm"`
	AdminBaseURL      string `mapstructure:"admin_base_url"`
	AdminRealm        string `mapstructure:"admin_realm"`
	AdminClientID     string `mapstructure:"admin_client_id"`
	AdminClientSecret string `mapstructure:"admin_client_secret"`
	StrictAudience    bool   `mapstructure:"strict_audience"`
	// AcceptUserTokens : accepter un jeton Keycloak en Bearer. Faux par
	// défaut : les humains n'utilisent que des sessions betorun
	// (docs/architecture/auth.md §11). Vrai seulement pour les tests locaux.
	AcceptUserTokens  bool          `mapstructure:"accept_user_tokens"`
	HTTPTimeout       time.Duration `mapstructure:"http_timeout"`
	SocialRedirectURI string        `mapstructure:"social_redirect_uri"`
	// AuthClientID / AuthClientSecret : client confidentiel réservé au
	// backend, qui vérifie les mots de passe (docs/architecture/auth.md §5).
	// Jamais exposé : le navigateur et la CLI ne parlent qu'à l'API betorun.
	AuthClientID     string `mapstructure:"auth_client_id"`
	AuthClientSecret string `mapstructure:"auth_client_secret"`
}

type JWTConfig struct {
	Secret            string        `mapstructure:"secret"`
	RefreshSecret     string        `mapstructure:"refresh_secret"`
	AccessExpiration  time.Duration `mapstructure:"access_expiration"`
	RefreshExpiration time.Duration `mapstructure:"refresh_expiration"`
}

type RateLimitConfig struct {
	Enabled bool          `mapstructure:"enabled"`
	Limit   int           `mapstructure:"limit"` // max requests per Window
	Burst   int           `mapstructure:"burst"` // legacy, ignored (fixed window)
	Window  time.Duration `mapstructure:"window"`
}

type MailConfig struct {
	SMTPHost     string `mapstructure:"smtp_host"`
	SMTPPort     int    `mapstructure:"smtp_port"`
	SMTPUser     string `mapstructure:"smtp_user"`
	SMTPPassword string `mapstructure:"smtp_password"`
	FromEmail    string `mapstructure:"from_email"`
	FromName     string `mapstructure:"from_name"`
	Enabled      bool   `mapstructure:"enabled"`
	// SendGridWebhookPublicKey : clé de vérification du webhook d'événements
	// SendGrid (base64, tableau de bord SendGrid) ; vide : webhook désactivé.
	SendGridWebhookPublicKey string `mapstructure:"sendgrid_webhook_public_key"`
	// QueueConcurrency : envois menés en parallèle par le worker (défaut 10).
	QueueConcurrency int `mapstructure:"queue_concurrency"`
}

type ServerConfig struct {
	GRPCPort        int           `mapstructure:"grpc_port"`
	HTTPPort        int           `mapstructure:"http_port"`
	ShutdownTimeout time.Duration `mapstructure:"shutdown_timeout"`
	AllowedOrigins  []string      `mapstructure:"allowed_origins"`
	// TrustedProxies : adresses ou CIDR des proxies dont les en-têtes
	// X-Forwarded-For sont crus (ingress, BFF de la console). Vide : boucle
	// locale seulement. Sinon un client choisirait son IP et contournerait
	// les limites de tentatives. Derrière Caddy en conteneur : les IP fixes de
	// Caddy et de la console sur le réseau interne (docker-compose.prod.yaml),
	// jamais 0.0.0.0/0. Le rate limit et les limites de connexion en dépendent :
	// sans cette liste, tous les clients partagent l'IP de Caddy.
	TrustedProxies []string `mapstructure:"trusted_proxies"`
	// Standby : copie de secours de l'API (docker-compose.prod.yaml,
	// api-standby). Elle sert les routes, mais ne lance aucune boucle de
	// fond du mode server (purges, usage du stockage, revues d'accès,
	// sauvegardes des services) : celles-ci gardent leurs envois et verrous
	// en mémoire et ne doivent tourner que dans l'API principale. Caddy ne
	// l'emploie que si la principale ne répond plus.
	Standby bool `mapstructure:"standby"`
}

type DBConfig struct {
	Driver   string `mapstructure:"driver"`
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	User     string `mapstructure:"user"`
	Password string `mapstructure:"password"`
	Name     string `mapstructure:"name"`
	SSLMode  string `mapstructure:"sslmode"`
	// Pool par processus (0 : défauts de database.PoolDefaults). La somme des
	// processus doit rester sous max_connections de Postgres.
	MaxOpenConns    int           `mapstructure:"max_open_conns"`
	MaxIdleConns    int           `mapstructure:"max_idle_conns"`
	ConnMaxLifetime time.Duration `mapstructure:"conn_max_lifetime"`
	ConnMaxIdleTime time.Duration `mapstructure:"conn_max_idle_time"`
	MigrationsPath  string        `mapstructure:"migrations_path"`
	// SkipMigrations : ce processus n'applique pas les migrations. En
	// production, seule l'API les lance et le worker démarre après elle.
	SkipMigrations bool `mapstructure:"skip_migrations"`
	// LogLevel : journal SQL de GORM, distinct du journal de l'application.
	// warn (défaut) : erreurs et requêtes lentes ; error ; silent ; info :
	// toutes les requêtes (développement). Jamais les valeurs des paramètres.
	LogLevel string `mapstructure:"log_level"`
}

type CentrifugoConfig struct {
	Enabled         bool     `mapstructure:"enabled"`
	URL             string   `mapstructure:"url"`
	APIURL          string   `mapstructure:"api_url"`
	APIKey          string   `mapstructure:"api_key"`
	TokenHMACSecret string   `mapstructure:"token_hmac_secret"`
	AllowedOrigins  []string `mapstructure:"allowed_origins"`
	AdminEnabled    bool     `mapstructure:"admin_enabled"`
	AdminPassword   string   `mapstructure:"admin_password"`
	AdminSecret     string   `mapstructure:"admin_secret"`
}

type MultitenancyConfig struct {
	BaseDomain     string `mapstructure:"base_domain"`
	AllowCustomDom bool   `mapstructure:"allow_custom_dom"`
}

type RedisConfig struct {
	Enabled  bool   `mapstructure:"enabled"`
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
}

type SwaggerConfig struct {
	User     string `mapstructure:"user"`
	Password string `mapstructure:"password"`
}

type RabbitConfig struct {
	URL      string `mapstructure:"url"`
	Exchange string `mapstructure:"exchange"`
	Queue    string `mapstructure:"queue"`
}

type TemporalConfig struct {
	Host              string        `mapstructure:"host"`
	Namespace         string        `mapstructure:"namespace"`
	TaskQueue         string        `mapstructure:"task_queue"`
	ConnectionTimeout time.Duration `mapstructure:"connection_timeout"`
	// Bornes du worker (0 : défauts ci-dessous). Sans borne, le SDK accepte
	// 1000 activités simultanées et garde 10 000 workflows en cache.
	MaxConcurrentActivities    int           `mapstructure:"max_concurrent_activities"`
	MaxConcurrentWorkflowTasks int           `mapstructure:"max_concurrent_workflow_tasks"`
	StickyCacheSize            int           `mapstructure:"sticky_cache_size"`
	WorkerStopTimeout          time.Duration `mapstructure:"worker_stop_timeout"`
}

// Défauts du worker Temporal, prévus pour une petite machine.
const (
	DefaultMaxConcurrentActivities    = 6
	DefaultMaxConcurrentWorkflowTasks = 8
	DefaultStickyCacheSize            = 256
	DefaultWorkerStopTimeout          = 30 * time.Second
)

// WithWorkerDefaults : réglages du worker non renseignés remplacés par leur
// valeur par défaut.
func (c TemporalConfig) WithWorkerDefaults() TemporalConfig {
	if c.MaxConcurrentActivities <= 0 {
		c.MaxConcurrentActivities = DefaultMaxConcurrentActivities
	}
	if c.MaxConcurrentWorkflowTasks <= 0 {
		c.MaxConcurrentWorkflowTasks = DefaultMaxConcurrentWorkflowTasks
	}
	if c.StickyCacheSize <= 0 {
		c.StickyCacheSize = DefaultStickyCacheSize
	}
	if c.WorkerStopTimeout <= 0 {
		c.WorkerStopTimeout = DefaultWorkerStopTimeout
	}
	return c
}

type MetricsConfig struct {
	PrometheusPort int `mapstructure:"prometheus_port"`
	// ListenAddr : si renseigné, /metrics est exposé sur un listener dédié
	// (ex: ":9100") au lieu de l'engine public. Permet une NetworkPolicy
	// serrée "monitoring namespace → :9100" sans exposer les metrics aux
	// utilisateurs finaux.
	ListenAddr string `mapstructure:"listen_addr"`
}

type TracingConfig struct {
	Exporter       string `mapstructure:"exporter"`
	JaegerEndpoint string `mapstructure:"jaeger_endpoint"`
	// SampleRatio : ratio de sampling OTEL (0.0 → 1.0). Défaut 1.0 en dev,
	// recommandé 0.01 (1%) en prod pour économiser Jaeger + CPU.
	SampleRatio float64 `mapstructure:"sample_ratio"`
}

type Vps struct {
	// AdressIp : IP publique du point d'entrée des conteneurs (URL
	// <release>-<projet>.<ip>.sslip.io). Clé vps.vps_ip (env
	// KUBEMANAGER_VPS_VPS_IP) ; vide : conteneurs sans URL publique.
	AdressIp string `mapstructure:"vps_ip"`
}

// SocialConfig : un fournisseur n'est proposé que si son client_id est
// renseigné. Les adresses ont des valeurs par défaut (réglables pour les tests).
type SocialConfig struct {
	Google SocialProviderConfig `mapstructure:"google"`
	GitHub SocialProviderConfig `mapstructure:"github"`
}

// SSOConfig : fournisseurs d'identité des organisations.
type SSOConfig struct {
	// AllowInsecureIssuers : accepter http et les adresses internes
	// (Keycloak local). Jamais en production : protection SSRF.
	AllowInsecureIssuers bool `mapstructure:"allow_insecure_issuers"`
}

type SocialProviderConfig struct {
	ClientID     string `mapstructure:"client_id"`
	ClientSecret string `mapstructure:"client_secret"`
	AuthURL      string `mapstructure:"auth_url"`
	TokenURL     string `mapstructure:"token_url"`
	APIURL       string `mapstructure:"api_url"`
	JWKSURL      string `mapstructure:"jwks_url"`
	Issuer       string `mapstructure:"issuer"`
}

type FrontendConfig struct {
	BaseURL string `mapstructure:"url"`
	// PlatformURL : console de l'équipe (back-office), pour les liens des
	// e-mails envoyés à l'équipe. Vide : celle du process en mode platform,
	// aucun e-mail à l'équipe depuis les autres modes.
	PlatformURL string `mapstructure:"platform_url"`
	// MobileRedirectURIs : adresses de retour exactes de l'application mobile
	// du back-office (ADR 0020) : lien d'app vérifié en production
	// (https://<console plateforme>/mobile/callback), schéma de l'app en
	// local. Vide : connexion mobile fermée.
	MobileRedirectURIs []string `mapstructure:"mobile_redirect_uris"`
	// MobilePasskeyOrigins : origines WebAuthn de l'application mobile, pour
	// ses passkeys (Android : « android:apk-key-hash:<empreinte> »).
	MobilePasskeyOrigins []string `mapstructure:"mobile_passkey_origins"`
	// Apps : applications web qui reçoivent les liens des e-mails et les
	// retours Google/GitHub/SSO (ADR 0004 de Bisonet), par nom (« console »,
	// « mesh »). La console vaut frontend.url si elle n'y figure pas. Par
	// l'environnement : KUBEMANAGER_FRONTEND_APPS en JSON, par exemple
	// {"mesh":{"base_url":"https://mesh.bisocloud.com","name":"Bisonet"}}.
	Apps map[string]FrontendApp `mapstructure:"apps"`
	// DefaultApp : application d'une requête qui n'en nomme pas (défaut : console).
	DefaultApp string `mapstructure:"default_app"`
}

// FrontendApp : une application web connue de l'API.
type FrontendApp struct {
	BaseURL string `mapstructure:"base_url" json:"base_url"`
	// Name : nom affiché en tête des e-mails (défaut : Bisorun).
	Name string `mapstructure:"name" json:"name"`
}

// AppConsole : nom de l'application console.
const AppConsole = "console"

// FrontendApps : applications connues, la console comprise (frontend.url
// si elle n'est pas nommée) ; noms en minuscules, adresses sans « / » final.
// Une application sans adresse est ignorée.
func (f FrontendConfig) FrontendApps() map[string]FrontendApp {
	out := map[string]FrontendApp{}
	for name, app := range f.Apps {
		name = strings.ToLower(strings.TrimSpace(name))
		app.BaseURL = strings.TrimRight(strings.TrimSpace(app.BaseURL), "/")
		app.Name = strings.TrimSpace(app.Name)
		if name != "" && app.BaseURL != "" {
			out[name] = app
		}
	}
	if _, ok := out[AppConsole]; !ok {
		if base := strings.TrimRight(strings.TrimSpace(f.BaseURL), "/"); base != "" {
			out[AppConsole] = FrontendApp{BaseURL: base}
		}
	}
	return out
}

// DefaultAppName : application par défaut (console si non réglée).
func (f FrontendConfig) DefaultAppName() string {
	if d := strings.ToLower(strings.TrimSpace(f.DefaultApp)); d != "" {
		return d
	}
	return AppConsole
}

type RolesConfig struct {
	PlatformAdmin string `mapstructure:"platform_admin"`
}

type KubernetesConfig struct {
	// IngressTarget : nom ou adresse vers laquelle les domaines personnalisés
	// doivent pointer (défaut : vps_ip).
	IngressTarget string `mapstructure:"ingress_target"`
	// AppsDomain : domaine des adresses automatiques des conteneurs
	// (<nom>-<projet>.<apps_domain>, toujours en https, certificat joker par
	// défaut de Traefik : deploy/k8s/apps-wildcard.yaml). Vide : adresses
	// <nom>-<projet>.<ip>.sslip.io (développement).
	AppsDomain string `mapstructure:"apps_domain"`
	// DomainDNSServer : résolveurs (hôte:port, séparés par des virgules) des
	// vérifications de domaine ; vide : 1.1.1.1 puis 8.8.8.8 ; « system » :
	// celui de la machine (cache négatif possible).
	DomainDNSServer string `mapstructure:"domain_dns_server"`
	// CustomDomainInsecure : pas de certificat pour les domaines (développement).
	CustomDomainInsecure bool `mapstructure:"custom_domain_insecure"`
	// PublicPortsEnabled : ports publics TCP et UDP des conteneurs (ADR 0027).
	// Faux tant que la plage 31000-32767 n'est pas ouverte vers le serveur du
	// cluster (pare-feu de la machine et de l'hébergeur).
	PublicPortsEnabled bool `mapstructure:"public_ports_enabled"`

	KubeConfigPath string `mapstructure:"kubeconfig_path"`
	// ClusterID : identifiant (celui de son watcher) du cluster où tournent
	// les workloads. Vide : identité des workloads désactivée.
	ClusterID string `mapstructure:"cluster_id"`
	// IngressClass : classe d'ingress des conteneurs exposés (défaut nginx ;
	// traefik sur un k3s/k3d nu, obligatoire en production sous k3s).
	IngressClass string `mapstructure:"ingress_class"`
	// IngressNamespace : espace de noms du contrôleur d'ingress, seul autorisé
	// par la NetworkPolicy à joindre les conteneurs (défaut ingress-nginx ;
	// kube-system pour le traefik de k3s).
	IngressNamespace string `mapstructure:"ingress_namespace"`
	// AgentImage : image du watcher posé par la plateforme sur chaque
	// cluster préparé depuis le back-office (ex. thekrauss/watcher:<sha>) ;
	// l'équipe peut en donner une autre à chaque installation.
	AgentImage string `mapstructure:"agent_image"`
	// EgressAgentImage : image de l'agent réseau des IP de sortie dédiées
	// (ex. thekrauss/egress-agent:<sha>), posé par « Préparer le cluster » ;
	// vide : IP montées à la main sur le nœud passerelle.
	EgressAgentImage string `mapstructure:"egress_agent_image"`
}

// EnvPrefix est le préfixe utilisé pour les variables d'environnement (ex: KUBEMANAGER_DATABASE_HOST).
const EnvPrefix = "KUBEMANAGER"

// DefaultShutdownTimeout : arrêt gracieux si server.shutdown_timeout est absent
// (sans cela, les requêtes en cours étaient coupées immédiatement).
const DefaultShutdownTimeout = 15 * time.Second

var AppConfig GlobalConfig

func Load(path string) (*GlobalConfig, error) {
	v := viper.New()
	v.SetConfigType("yaml")

	if path != "" {
		v.SetConfigFile(path)
	} else {
		v.SetConfigName("config")
		v.AddConfigPath("./internal/core/configs")
		v.AddConfigPath(".")
		v.AddConfigPath("..")
		v.AddConfigPath("./config")
	}

	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	// AutomaticEnv ne sert à Unmarshal que pour les clés déjà connues de
	// viper (présentes dans le fichier) : sans liaison explicite, une
	// variable comme KUBEMANAGER_IAM_API_KEY_PEPPER serait ignorée si le
	// fichier n'a pas de section iam (cas de la prod, configurée par l'env).
	if err := bindEnvs(v, reflect.TypeOf(GlobalConfig{}), ""); err != nil {
		return nil, err
	}

	if err := v.ReadInConfig(); err != nil {
		// En production, tout peut venir de l'environnement : l'image n'embarque
		// aucun fichier et ValidateProduction signale ce qui manque. En
		// développement, un fichier absent reste une erreur.
		if !isProductionEnv(v.GetString(envKey)) || !isConfigFileMissing(err) {
			return nil, fmt.Errorf("erreur de chargement du fichier de configuration: %w", err)
		}
	}

	var config GlobalConfig
	if err := v.Unmarshal(&config); err != nil {
		return nil, fmt.Errorf("erreur d'analyse du fichier de configuration: %w", err)
	}
	if err := envMaps(&config); err != nil {
		return nil, err
	}

	if config.Server.ShutdownTimeout <= 0 {
		config.Server.ShutdownTimeout = DefaultShutdownTimeout
	}

	if config.IsProduction() {
		config.applyProductionDefaults()
		if err := config.ValidateProduction(); err != nil {
			return nil, err
		}
	}

	AppConfig = config
	return &AppConfig, nil
}

// isConfigFileMissing : fichier introuvable, recherché (nom + répertoires) ou
// désigné par son chemin.
func isConfigFileMissing(err error) bool {
	var notFound viper.ConfigFileNotFoundError
	return errors.As(err, &notFound) || errors.Is(err, fs.ErrNotExist)
}

// bindEnvs lie chaque clé de la configuration (tags mapstructure, récursif) à
// sa variable KUBEMANAGER_<CLÉ>.
func bindEnvs(v *viper.Viper, t reflect.Type, prefix string) error {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := strings.Split(f.Tag.Get("mapstructure"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		key := tag
		if prefix != "" {
			key = prefix + "." + tag
		}
		if f.Type.Kind() == reflect.Struct && f.Type != reflect.TypeOf(time.Duration(0)) && f.Type.PkgPath() != "time" {
			if err := bindEnvs(v, f.Type, key); err != nil {
				return err
			}
			continue
		}
		// Une table d'objets ne se lit pas depuis une variable : voir envMaps.
		if f.Type.Kind() == reflect.Map && f.Type.Elem().Kind() == reflect.Struct {
			continue
		}
		if err := v.BindEnv(key); err != nil {
			return fmt.Errorf("config: bind env %s: %w", key, err)
		}
	}
	return nil
}

// envMaps : tables données par l'environnement, en JSON (elles remplacent
// celles du fichier).
func envMaps(c *GlobalConfig) error {
	if raw := strings.TrimSpace(os.Getenv(EnvPrefix + "_FRONTEND_APPS")); raw != "" {
		apps := map[string]FrontendApp{}
		if err := json.Unmarshal([]byte(raw), &apps); err != nil {
			return fmt.Errorf("config: %s_FRONTEND_APPS: invalid JSON: %w", EnvPrefix, err)
		}
		c.Frontend.Apps = apps
	}
	if raw := strings.TrimSpace(os.Getenv(EnvPrefix + "_BISONET_PLANS")); raw != "" {
		plans := map[string]BisonetPlan{}
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&plans); err != nil {
			return fmt.Errorf("config: %s_BISONET_PLANS: invalid JSON: %w", EnvPrefix, err)
		}
		c.Bisonet.Plans = plans
	}
	return nil
}

// Owners : propriétaires de la plateforme, platform_owners et l'ancien
// platform_admins réunis, sans doublon (casse ignorée).
func (c IAMConfig) Owners() []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{c.PlatformOwners, c.PlatformAdmins} {
		for _, e := range list {
			k := strings.ToLower(strings.TrimSpace(e))
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}
