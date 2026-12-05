package domain

import (
	"strings"
)

// Catalogue fermé, maintenu dans le code (ADR 0023) : chaque version fige
// une image publiée par la CI (workflow app-images.yml), jamais « latest ».

// Version : une version maintenue d'une application.
type Version struct {
	ID    string `json:"id"`
	Image string `json:"-"`
}

// Size : ressources du conteneur web (comptées dans le quota du projet).
type Size struct {
	ID         string `json:"id"`
	CPURequest string `json:"cpu_request"`
	CPULimit   string `json:"cpu_limit"`
	Memory     string `json:"memory"`
	// Hint : pour qui (« WooCommerce »), vide sinon.
	Hint string `json:"hint,omitempty"`
	// Need : besoin total dans le quota du projet (site, base du catalogue,
	// Valkey, tâche planifiée ; hors disque des fichiers). Rempli pour le
	// catalogue servi.
	Need *Footprint `json:"need,omitempty"`
}

// Database : service de base créé avec l'application (modèle du module
// des services, sauvegardé chaque nuit).
type Database struct {
	Template string `json:"template"` // moteur : mariadb…
	Size     string `json:"-"`
	Disk     string `json:"disk"`
	Port     int    `json:"-"`
	User     string `json:"-"`
	Name     string `json:"-"`
	// Extensions : extensions PostgreSQL créées à l'initialisation (base gérée).
	Extensions []string `json:"-"`
}

// Managed : base PostgreSQL gérée (CloudNativePG, sauvegardes continues),
// pas un service du catalogue.
func (d Database) Managed() bool { return d.Template == "postgresql" }

// Template : une application du catalogue.
type Template struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Logo : clé du logo côté console.
	Logo        string    `json:"logo"`
	Versions    []Version `json:"versions"` // la recommandée d'abord
	Recommended string    `json:"recommended_version"`
	Sizes       []Size    `json:"sizes"` // la recommandée d'abord
	Disks       []string  `json:"disks"` // le défaut d'abord
	// Conteneur web.
	Port           int      `json:"-"`
	DiskPath       string   `json:"-"`
	RunAsUser      int64    `json:"-"`
	HealthPath     string   `json:"-"`
	StartupTimeout int      `json:"-"`
	Database       Database `json:"database"`
	// Cache : Valkey du catalogue des services (nil : aucun).
	Cache *Database `json:"cache,omitempty"`
	// Cron : tâche planifiée (horaire, commande selon le nom du conteneur web).
	CronSchedule string                    `json:"-"`
	cronCommand  func(web string) []string `json:"-"`
	// CronSecretNames : variables secrètes générées données aussi au cron
	// (clé qui l'authentifie auprès du site).
	CronSecretNames []string `json:"-"`
	// wiring : variables du conteneur web (non secrètes, puis secrètes).
	wiring func(w Wiring) (env, secrets map[string]string) `json:"-"`
	// SecretNames : variables secrètes générées (clés de salage…).
	SecretNames []string `json:"-"`
	// SetupToken / SetupPath : variable secrète qui ouvre la page
	// d'installation, et adresse de cette page (le jeton est ajouté au bout).
	SetupToken string `json:"-"`
	SetupPath  string `json:"-"`
}

// Wiring : ce que la plateforme connaît au moment de la création.
type Wiring struct {
	DatabaseHost     string // nom:port dans le projet
	DatabaseUser     string
	DatabaseName     string
	DatabasePassword string
	// CacheHost / CachePassword : Valkey (nom:port), si le modèle en a un.
	CacheHost     string
	CachePassword string
	// PublicURL : adresse https du site, connue avant le déploiement ("" : aucune).
	PublicURL string
	// Generated : une valeur aléatoire par nom de SecretNames.
	Generated map[string]string
}

// CronCommand : commande de la tâche planifiée.
func (t Template) CronCommand(web string) []string { return t.cronCommand(web) }

// Wire : variables du conteneur web.
func (t Template) Wire(w Wiring) (env, secrets map[string]string) { return t.wiring(w) }

// Version : version demandée ("" : la recommandée).
func (t Template) Version(id string) (Version, bool) {
	if id == "" {
		id = t.Recommended
	}
	for _, v := range t.Versions {
		if v.ID == id {
			return v, true
		}
	}
	return Version{}, false
}

// Size : taille demandée ("" : la recommandée).
func (t Template) Size(id string) (Size, bool) {
	if id == "" {
		return t.Sizes[0], true
	}
	for _, s := range t.Sizes {
		if s.ID == id {
			return s, true
		}
	}
	return Size{}, false
}

// Disk : disque demandé ("" : le défaut).
func (t Template) Disk(d string) (string, bool) {
	if d == "" {
		return t.Disks[0], true
	}
	for _, x := range t.Disks {
		if x == d {
			return d, true
		}
	}
	return "", false
}

// wordPressSalts : clés de salage lues par wp-config-docker.php.
var wordPressSalts = []string{
	"WORDPRESS_AUTH_KEY", "WORDPRESS_SECURE_AUTH_KEY", "WORDPRESS_LOGGED_IN_KEY", "WORDPRESS_NONCE_KEY",
	"WORDPRESS_AUTH_SALT", "WORDPRESS_SECURE_AUTH_SALT", "WORDPRESS_LOGGED_IN_SALT", "WORDPRESS_NONCE_SALT",
}

// WordPress : notre image (docker/apps/wordpress) : Apache sur 8080 en
// www-data (33), wp-cli, sonde hors du site. Le nom « WordPress » reste
// descriptif (politique de marque de la Fondation WordPress).
var WordPress = Template{
	ID:          "wordpress",
	Title:       "WordPress",
	Logo:        "wordpress",
	Recommended: "7.1",
	Versions: []Version{
		{ID: "7.1", Image: "ghcr.io/betorun/wordpress:7.1.5-php8.4-20261204-690fa4b"},
	},
	Sizes: []Size{
		{ID: "small", CPURequest: "100m", CPULimit: "500m", Memory: "512Mi"},
		{ID: "medium", CPURequest: "200m", CPULimit: "1000m", Memory: "1Gi", Hint: "WooCommerce"},
	},
	Disks:          []string{"2Gi", "5Gi", "10Gi", "20Gi"}, // 2 Gi + base 1 Gi : trois applications dans 10 Gi
	Port:           8080,
	DiskPath:       "/var/www/html",
	RunAsUser:      33, // www-data : propriétaire de /var/www/html (fsGroup 33)
	HealthPath:     "/_bisorun/health",
	StartupTimeout: 300, // premier démarrage : WordPress est copié sur le disque
	Database:       Database{Template: "mariadb", Size: "mini", Disk: "1Gi", Port: 3306, User: "app", Name: "app"},
	// Toutes les 5 minutes, par le réseau du projet (port 80 du service) :
	// les tâches tournent même sans visiteurs ; le cron ne monte pas le disque.
	CronSchedule: "*/5 * * * *",
	cronCommand: func(web string) []string {
		return []string{"curl", "-fsS", "-m", "240", "--retry", "3", "--retry-connrefused", "--retry-delay", "5",
			"-o", "/dev/null", "http://" + web + "/wp-cron.php?doing_wp_cron"}
	},
	SecretNames: append(append([]string{}, wordPressSalts...), "BISORUN_SETUP_TOKEN"),
	// Installation fermée sans le jeton (réglage Apache de notre image).
	SetupToken: "BISORUN_SETUP_TOKEN",
	SetupPath:  "/wp-admin/install.php?bisorun_setup=",
	wiring: func(w Wiring) (map[string]string, map[string]string) {
		env := map[string]string{
			"WORDPRESS_DB_HOST": w.DatabaseHost,
			"WORDPRESS_DB_USER": w.DatabaseUser,
			"WORDPRESS_DB_NAME": w.DatabaseName,
			// Le cron de la plateforme remplace celui déclenché par les visites.
			"WORDPRESS_CONFIG_EXTRA": "define('DISABLE_WP_CRON', true);",
		}
		secrets := map[string]string{"WORDPRESS_DB_PASSWORD": w.DatabasePassword}
		for _, k := range wordPressSalts {
			secrets[k] = w.Generated[k]
		}
		secrets["BISORUN_SETUP_TOKEN"] = w.Generated["BISORUN_SETUP_TOKEN"]
		return env, secrets
	},
}

// Dolibarr : notre image (docker/apps/dolibarr) : Apache sur 8080 en
// www-data (33), code en lecture seule, configuration et documents sur le
// disque. L'assistant d'installation de Dolibarr trouve la base imposée ;
// le client n'y choisit que son compte administrateur.
var Dolibarr = Template{
	ID:          "dolibarr",
	Title:       "Dolibarr",
	Logo:        "dolibarr",
	Recommended: "23.0",
	Versions: []Version{
		{ID: "23.0", Image: "ghcr.io/betorun/dolibarr:23.0.4-php8.4-20261204-eab3187"},
	},
	Sizes: []Size{
		{ID: "small", CPURequest: "100m", CPULimit: "500m", Memory: "512Mi"},
		{ID: "medium", CPURequest: "200m", CPULimit: "1000m", Memory: "1Gi"},
	},
	Disks:          []string{"2Gi", "5Gi", "10Gi", "20Gi"}, // 2 Gi + base 1 Gi : trois applications dans 10 Gi
	Port:           8080,
	DiskPath:       "/var/www/documents",
	RunAsUser:      33,
	HealthPath:     "/_bisorun/health",
	StartupTimeout: 120,
	Database:       Database{Template: "mariadb", Size: "mini", Disk: "1Gi", Port: 3306, User: "app", Name: "app"},
	// Toutes les 5 minutes, par le réseau du projet : /_bisorun/cron lance
	// les tâches planifiées de Dolibarr. La clé passe par l'entrée standard
	// (ni dans la commande ni dans l'adresse).
	CronSchedule: "*/5 * * * *",
	cronCommand: func(web string) []string {
		return []string{"sh", "-c", `printf 'X-Bisorun-Cron: %s\n' "$BISORUN_CRON_TOKEN" | ` +
			"curl -fsS -m 240 --retry 3 --retry-connrefused --retry-delay 5 -o /dev/null -H @- http://" + web + "/_bisorun/cron"}
	},
	CronSecretNames: []string{"BISORUN_CRON_TOKEN"},
	SecretNames:     []string{"DOLI_INSTANCE_UNIQUE_ID", "BISORUN_SETUP_TOKEN", "BISORUN_CRON_TOKEN"},
	SetupToken:      "BISORUN_SETUP_TOKEN",
	SetupPath:       "/install/?bisorun_setup=",
	wiring: func(w Wiring) (map[string]string, map[string]string) {
		host, port, _ := strings.Cut(w.DatabaseHost, ":")
		env := map[string]string{
			"DOLI_DB_HOST": host,
			"DOLI_DB_PORT": port,
			"DOLI_DB_NAME": w.DatabaseName,
			"DOLI_DB_USER": w.DatabaseUser,
		}
		secrets := map[string]string{"DOLI_DB_PASSWORD": w.DatabasePassword}
		for _, k := range []string{"DOLI_INSTANCE_UNIQUE_ID", "BISORUN_SETUP_TOKEN", "BISORUN_CRON_TOKEN"} {
			secrets[k] = w.Generated[k]
		}
		return env, secrets
	},
}

// Odoo : notre image (docker/apps/odoo) : Odoo Community sur 8069 en odoo
// (100), base PostgreSQL gérée (propriétaire « app », sans superutilisateur),
// gestionnaire de bases fermé. Au premier démarrage la base est initialisée
// (français, module bisorun_setup) ; la page /bisorun/setup, ouverte par le
// jeton, fait choisir au client sa société et son compte administrateur.
var Odoo = Template{
	ID:          "odoo",
	Title:       "Odoo",
	Logo:        "odoo",
	Recommended: "20.0",
	Versions: []Version{
		{ID: "20.0", Image: OdooImage},
	},
	Sizes: []Size{
		{ID: "small", CPURequest: "250m", CPULimit: "1000m", Memory: "1Gi"},
		{ID: "medium", CPURequest: "500m", CPULimit: "2000m", Memory: "2Gi"},
	},
	Disks:      []string{"2Gi", "5Gi", "10Gi", "20Gi"}, // pièces jointes (filestore)
	Port:       8069,
	DiskPath:   "/var/lib/odoo",
	RunAsUser:  100, // odoo
	HealthPath: "/web/health",
	// Premier démarrage : la base attend son instance, puis l'initialisation
	// (base + français) prend quelques minutes.
	StartupTimeout: 600,
	// 2 Gi : PostgreSQL garde ses journaux (WAL) sur le même disque.
	Database:    Database{Template: "postgresql", Disk: "2Gi", Port: 5432, User: "app", Name: "app"},
	SecretNames: []string{"BISORUN_SETUP_TOKEN"},
	SetupToken:  "BISORUN_SETUP_TOKEN",
	SetupPath:   "/bisorun/setup?bisorun_setup=",
	wiring: func(w Wiring) (map[string]string, map[string]string) {
		host, port, _ := strings.Cut(w.DatabaseHost, ":")
		env := map[string]string{"HOST": host, "PORT": port, "USER": w.DatabaseUser}
		secrets := map[string]string{"PASSWORD": w.DatabasePassword, "BISORUN_SETUP_TOKEN": w.Generated["BISORUN_SETUP_TOKEN"]}
		return env, secrets
	},
}

// OdooImage : image publiée par la CI (workflow app-images.yml).
const OdooImage = "ghcr.io/betorun/odoo:20.0-20261203-20261204-4ca1464"

// chatwootExtensions : extensions déclarées par le schéma de Chatwoot,
// créées par la plateforme (le propriétaire « app » n'en a pas le droit).
var chatwootExtensions = []string{"vector", "pg_trgm", "pgcrypto", "pg_stat_statements"}

// Chatwoot : notre image (docker/apps/chatwoot) : édition communautaire,
// Rails et Sidekiq dans le même conteneur (ils partagent le disque des
// pièces jointes) sur 3000 en chatwoot (1000). Base PostgreSQL gérée (avec
// pgvector), Valkey du catalogue pour les files de Sidekiq. La page de
// mise en service (/installation/onboarding), ouverte par le jeton, fait
// créer au client son compte et son administrateur.
var Chatwoot = Template{
	ID:          "chatwoot",
	Title:       "Chatwoot",
	Logo:        "chatwoot",
	Recommended: "4.20",
	Versions: []Version{
		{ID: "4.20", Image: ChatwootImage},
	},
	Sizes: []Size{
		{ID: "small", CPURequest: "250m", CPULimit: "1500m", Memory: "1536Mi"},
		{ID: "medium", CPURequest: "500m", CPULimit: "2000m", Memory: "3Gi"},
	},
	Disks:      []string{"2Gi", "5Gi", "10Gi", "20Gi"}, // pièces jointes des conversations
	Port:       3000,
	DiskPath:   "/app/storage",
	RunAsUser:  1000, // chatwoot
	HealthPath: "/health",
	// Premier démarrage : la base attend son instance, puis le schéma est chargé.
	StartupTimeout: 600,
	Database: Database{Template: "postgresql", Disk: "2Gi", Port: 5432, User: "app", Name: "app",
		Extensions: chatwootExtensions},
	// Files de Sidekiq et état de la mise en service : Valkey persistant.
	Cache:       &Database{Template: "redis", Size: "mini", Disk: "1Gi", Port: 6379},
	SecretNames: []string{"SECRET_KEY_BASE", "BISORUN_SETUP_TOKEN"},
	SetupToken:  "BISORUN_SETUP_TOKEN",
	SetupPath:   "/installation/onboarding?bisorun_setup=",
	wiring: func(w Wiring) (map[string]string, map[string]string) {
		host, port, _ := strings.Cut(w.DatabaseHost, ":")
		env := map[string]string{
			"POSTGRES_HOST": host, "POSTGRES_PORT": port,
			"POSTGRES_USERNAME": w.DatabaseUser, "POSTGRES_DATABASE": w.DatabaseName,
			"REDIS_URL": "redis://" + w.CacheHost,
			// Adresse des liens (e-mails, widget) : l'adresse automatique.
			"FRONTEND_URL": w.PublicURL,
		}
		secrets := map[string]string{
			"POSTGRES_PASSWORD": w.DatabasePassword, "REDIS_PASSWORD": w.CachePassword,
			"SECRET_KEY_BASE": w.Generated["SECRET_KEY_BASE"], "BISORUN_SETUP_TOKEN": w.Generated["BISORUN_SETUP_TOKEN"],
		}
		return env, secrets
	},
}

// ChatwootImage : image publiée par la CI (workflow app-images.yml).
const ChatwootImage = "ghcr.io/betorun/chatwoot:4.20.3-20261204-40707df"

// Keycloak : notre image (docker/apps/keycloak) : Keycloak sur 8080 en
// keycloak (1000), une seule instance (cache local), base PostgreSQL gérée.
// Adresse déduite de la requête (en-têtes du cluster) : l'adresse
// automatique et le domaine du client marchent sans reconfiguration. Aucun
// compte au démarrage : la page /realms/master/bisorun-setup, ouverte par le
// jeton, fait choisir au client son administrateur. Le nom « Keycloak » est
// descriptif (projet de la CNCF, licence Apache 2.0).
var Keycloak = Template{
	ID:          "keycloak",
	Title:       "Keycloak",
	Logo:        "keycloak",
	Recommended: "26.8",
	Versions: []Version{
		{ID: "26.8", Image: KeycloakImage},
	},
	// Java : 1 Gi au moins.
	Sizes: []Size{
		{ID: "small", CPURequest: "250m", CPULimit: "1000m", Memory: "1Gi"},
		{ID: "medium", CPURequest: "500m", CPULimit: "2000m", Memory: "2Gi"},
	},
	// Fichiers temporaires de Keycloak : tout le reste est dans la base.
	Disks:     []string{"1Gi"},
	Port:      8080,
	DiskPath:  "/opt/keycloak/data",
	RunAsUser: 1000, // keycloak
	// La sonde officielle (/health/ready) est sur le port de gestion 9000 ;
	// le realm master répond 200 une fois le démarrage fini.
	HealthPath: "/realms/master",
	// Premier démarrage : la base attend son instance, puis le schéma est créé.
	StartupTimeout: 600,
	Database:       Database{Template: "postgresql", Disk: "2Gi", Port: 5432, User: "app", Name: "app"},
	SecretNames:    []string{"BISORUN_SETUP_TOKEN"},
	SetupToken:     "BISORUN_SETUP_TOKEN",
	SetupPath:      "/realms/master/bisorun-setup?bisorun_setup=",
	wiring: func(w Wiring) (map[string]string, map[string]string) {
		host, port, _ := strings.Cut(w.DatabaseHost, ":")
		env := map[string]string{
			"KC_DB_URL_HOST": host, "KC_DB_URL_PORT": port,
			"KC_DB_URL_DATABASE": w.DatabaseName, "KC_DB_USERNAME": w.DatabaseUser,
		}
		secrets := map[string]string{"KC_DB_PASSWORD": w.DatabasePassword, "BISORUN_SETUP_TOKEN": w.Generated["BISORUN_SETUP_TOKEN"]}
		return env, secrets
	},
}

// KeycloakImage : image publiée par la CI (workflow app-images.yml).
const KeycloakImage = "ghcr.io/betorun/keycloak:26.8.2-20261204-9f132e4"

// UptimeKuma : notre image (docker/apps/uptime-kuma), surveillance des
// sites et API, pages de statut, alertes. Node en utilisateur 1000, port
// 8080, MariaDB d'application imposée par l'environnement (pas d'écran de
// choix de base). Tout est fermé tant que l'administrateur n'est pas créé,
// sauf au lien de la console (porte de notre image, cookie signé).
var UptimeKuma = Template{
	ID:          "uptime-kuma",
	Title:       "Uptime Kuma",
	Logo:        "uptime-kuma",
	Recommended: "2.5",
	Versions: []Version{
		{ID: "2.5", Image: UptimeKumaImage},
	},
	Sizes: []Size{
		{ID: "small", CPURequest: "100m", CPULimit: "500m", Memory: "512Mi"},
		{ID: "medium", CPURequest: "250m", CPULimit: "1000m", Memory: "1Gi"},
	},
	// Configuration et logos des pages de statut : l'historique est dans la base.
	Disks:          []string{"1Gi", "2Gi"},
	Port:           8080,
	DiskPath:       "/app/data",
	RunAsUser:      1000, // node
	HealthPath:     "/_bisorun/health",
	StartupTimeout: 300, // premier démarrage : schéma créé dans MariaDB
	Database:       Database{Template: "mariadb", Size: "mini", Disk: "1Gi", Port: 3306, User: "app", Name: "app"},
	SecretNames:    []string{"BISORUN_SETUP_TOKEN"},
	SetupToken:     "BISORUN_SETUP_TOKEN",
	SetupPath:      "/?bisorun_setup=",
	wiring: func(w Wiring) (map[string]string, map[string]string) {
		host, port, _ := strings.Cut(w.DatabaseHost, ":")
		env := map[string]string{
			"UPTIME_KUMA_DB_HOSTNAME": host, "UPTIME_KUMA_DB_PORT": port,
			"UPTIME_KUMA_DB_NAME": w.DatabaseName, "UPTIME_KUMA_DB_USERNAME": w.DatabaseUser,
		}
		secrets := map[string]string{
			"UPTIME_KUMA_DB_PASSWORD": w.DatabasePassword,
			"BISORUN_SETUP_TOKEN":     w.Generated["BISORUN_SETUP_TOKEN"],
		}
		return env, secrets
	},
}

// UptimeKumaImage : image publiée par la CI (workflow app-images.yml).
const UptimeKumaImage = "ghcr.io/betorun/uptime-kuma:2.5.13-20261204-350c5bd"

// Grafana : notre image (docker/apps/grafana), tableaux de bord et alertes.
// Point d'entrée bisorun-grafana en utilisateur 472 sur 8080 (Grafana
// derrière lui sur 127.0.0.1:3000), PostgreSQL gérée. L'administrateur
// initial a un mot de passe aléatoire tiré dans le conteneur ; le client
// choisit son identifiant et son mot de passe sur /_bisorun/setup (jeton).
var Grafana = Template{
	ID:          "grafana",
	Title:       "Grafana",
	Logo:        "grafana",
	Recommended: "13.3",
	Versions: []Version{
		{ID: "13.3", Image: GrafanaImage},
	},
	Sizes: []Size{
		{ID: "small", CPURequest: "100m", CPULimit: "500m", Memory: "512Mi"},
		{ID: "medium", CPURequest: "250m", CPULimit: "1000m", Memory: "1Gi"},
	},
	// Greffons installés par le client, images des rapports : les tableaux
	// de bord et les alertes sont dans la base.
	Disks:          []string{"1Gi", "2Gi"},
	Port:           8080,
	DiskPath:       "/var/lib/grafana",
	RunAsUser:      472, // grafana
	HealthPath:     "/_bisorun/health",
	StartupTimeout: 300, // premier démarrage : migrations du schéma
	Database:       Database{Template: "postgresql", Disk: "1Gi", Port: 5432, User: "app", Name: "app"},
	SecretNames:    []string{"BISORUN_SETUP_TOKEN"},
	SetupToken:     "BISORUN_SETUP_TOKEN",
	SetupPath:      "/_bisorun/setup?bisorun_setup=",
	wiring: func(w Wiring) (map[string]string, map[string]string) {
		env := map[string]string{
			"GF_DATABASE_TYPE": "postgres", "GF_DATABASE_HOST": w.DatabaseHost,
			"GF_DATABASE_NAME": w.DatabaseName, "GF_DATABASE_USER": w.DatabaseUser,
			"GF_DATABASE_SSL_MODE": "require",
		}
		if w.PublicURL != "" {
			env["GF_SERVER_ROOT_URL"] = strings.TrimSuffix(w.PublicURL, "/") + "/"
		}
		secrets := map[string]string{
			"GF_DATABASE_PASSWORD": w.DatabasePassword,
			"BISORUN_SETUP_TOKEN":  w.Generated["BISORUN_SETUP_TOKEN"],
		}
		return env, secrets
	},
}

// GrafanaImage : image publiée par la CI (workflow app-images.yml).
const GrafanaImage = "ghcr.io/betorun/grafana:13.3.2-20261204-7bf6d96"

// VictoriaMetrics : notre image (docker/apps/victoria-metrics), base de
// métriques compatible Prometheus (PromQL, remote_write, import), source
// de données de Grafana. Aucune base d'application : les séries sont sur le
// disque. Point d'entrée bisorun-vm en utilisateur 1000 sur 8080
// (VictoriaMetrics derrière lui sur 127.0.0.1:8428) : authentification
// Basic obligatoire, identifiants générés dans le conteneur sur
// /_bisorun/setup (jeton), affichés une fois, régénérables par le même lien.
var VictoriaMetrics = Template{
	ID:          "victoria-metrics",
	Title:       "VictoriaMetrics",
	Logo:        "victoria-metrics",
	Recommended: "1.157",
	Versions: []Version{
		{ID: "1.157", Image: VictoriaMetricsImage},
	},
	Sizes: []Size{
		{ID: "small", CPURequest: "100m", CPULimit: "500m", Memory: "256Mi"}, // ~10 Mi au repos
		{ID: "medium", CPURequest: "250m", CPULimit: "1000m", Memory: "1Gi"},
	},
	// Les séries elles-mêmes : environ 1 octet par point une fois compressé.
	Disks:          []string{"2Gi", "5Gi", "10Gi", "20Gi"},
	Port:           8080,
	DiskPath:       "/storage",
	RunAsUser:      1000,
	HealthPath:     "/_bisorun/health",
	StartupTimeout: 120,
	SecretNames:    []string{"BISORUN_SETUP_TOKEN"},
	SetupToken:     "BISORUN_SETUP_TOKEN",
	SetupPath:      "/_bisorun/setup?bisorun_setup=",
	wiring: func(w Wiring) (map[string]string, map[string]string) {
		return map[string]string{}, map[string]string{"BISORUN_SETUP_TOKEN": w.Generated["BISORUN_SETUP_TOKEN"]}
	},
}

// VictoriaMetricsImage : image publiée par la CI (workflow app-images.yml).
const VictoriaMetricsImage = "ghcr.io/betorun/victoria-metrics:1.157.0-20261204-20f395a"

// Catalog : applications ouvertes, des plus connues aux plus spécialisées
// (ordre d'affichage ; la console les montre après les services).
var Catalog = []Template{WordPress, Grafana, Keycloak, Odoo, UptimeKuma, Dolibarr, Chatwoot, VictoriaMetrics}

// TemplateByID : modèle par identifiant.
func TemplateByID(id string) (Template, bool) {
	id = strings.TrimSpace(id)
	for _, t := range Catalog {
		if t.ID == id {
			return t, true
		}
	}
	return Template{}, false
}

// CatalogView : applications ouvertes.
type CatalogView struct {
	Templates []Template `json:"templates"`
}
