// Package domain : applications en un clic (ADR 0023).
//
// Une application = une instance d'un modèle fermé du code, qui compose des
// objets ordinaires : un conteneur web avec disque, un service MariaDB
// sauvegardé chaque nuit, une tâche planifiée. Chacun est marqué
// managed_by = app/<modèle>/<id> : il ne se modifie que par l'application.
// Rien de nouveau n'est facturé : les ressources sont comptées à l'usage.
package domain

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// DefaultMaxPerProject : applications au plus par projet.
const DefaultMaxPerProject = 3

// Le nom sert aux objets créés (<nom>, <nom>-db, <nom>-kv, <nom>-cron), dont le nom
// est limité à 30 caractères : 25 au plus.
var nameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,23}[a-z0-9]$`)

// ValidName : nom de l'application, aussi celui de son conteneur web.
func ValidName(n string) bool { return nameRe.MatchString(n) }

var (
	ErrUnavailable     = errors.New("applications are not available on this platform")
	ErrUnknownTemplate = errors.New("unknown application: see the catalog")
	ErrInvalidName     = errors.New("invalid application name: 3 to 25 lowercase letters, digits and hyphens, starting with a letter")
	ErrInvalidVersion  = errors.New("this version is not offered for this application")
	ErrInvalidSize     = errors.New("invalid size: see the sizes of the catalog")
	ErrInvalidDisk     = errors.New("invalid disk size: see the disks of the catalog")
	ErrNameTaken       = errors.New("a container, service or application already uses this name (or its -db, -kv, -cron variants) in the project")
	ErrLimitReached    = errors.New("the project has reached its maximum number of applications")
	ErrNotFound        = errors.New("application not found")
	ErrNoSetup         = errors.New("this application has no installation page")
	ErrNotReachable    = errors.New("the application has no address yet: wait until it is running")
)

// App : une instance enregistrée (table project_apps).
type App struct {
	ID             uuid.UUID  `gorm:"type:uuid;primaryKey"`
	ProjectID      uuid.UUID  `gorm:"type:uuid;not null"`
	Name           string     `gorm:"not null"`
	Template       string     `gorm:"not null"`
	Version        string     `gorm:"not null"`
	Size           string     `gorm:"not null"`
	Disk           string     `gorm:"not null"`
	WebWorkloadID  *uuid.UUID `gorm:"type:uuid"`
	CronWorkloadID *uuid.UUID `gorm:"type:uuid"`
	AddonID        *uuid.UUID `gorm:"type:uuid"`
	// DatabaseID : base PostgreSQL gérée (module databases), à la place
	// d'un service du catalogue.
	DatabaseID *uuid.UUID `gorm:"type:uuid"`
	// CacheAddonID : Valkey de l'application (service du catalogue).
	CacheAddonID *uuid.UUID `gorm:"type:uuid"`
	CreatedBy    string     `gorm:"not null"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (App) TableName() string { return "project_apps" }

// ManagedBy : marque posée sur les objets de l'application.
func (a App) ManagedBy() string { return ManagedBy(a.Template, a.ID) }

// ProtectedVariables : variables posées par l'application sur son
// conteneur web (base, Valkey, clés, jeton, adresse) ; le client ajoute les
// siennes à côté (SMTP…). ok faux : pas un conteneur web d'application
// connue, ses variables restent verrouillées.
func ProtectedVariables(managedBy, kind string) (map[string]bool, bool) {
	rest, found := strings.CutPrefix(managedBy, "app/")
	if !found || kind != "web" {
		return nil, false
	}
	id, _, _ := strings.Cut(rest, "/")
	t, ok := TemplateByID(id)
	if !ok || t.wiring == nil {
		return nil, false
	}
	gen := make(map[string]string, len(t.SecretNames))
	for _, k := range t.SecretNames {
		gen[k] = "x"
	}
	env, secrets := t.Wire(Wiring{Generated: gen})
	out := make(map[string]bool, len(env)+len(secrets))
	for k := range env {
		out[k] = true
	}
	for k := range secrets {
		out[k] = true
	}
	return out, true
}

// ManagedBy : « app/<modèle>/<id> ».
func ManagedBy(template string, id uuid.UUID) string { return "app/" + template + "/" + id.String() }

//  API

type ProjectPath struct {
	ProjectID string `path:"id" binding:"required" description:"ID du projet"`
}

type AppPath struct {
	ProjectID string `path:"id" binding:"required" description:"ID du projet"`
	AppID     string `path:"appID" binding:"required" description:"ID de l'application"`
}

type CreateAppRequest struct {
	ProjectID string `path:"id" binding:"required" description:"ID du projet"`
	Template  string `json:"template" binding:"required" description:"Application du catalogue : wordpress"`
	Name      string `json:"name" binding:"required" description:"Nom de l'application, aussi celui de son conteneur web (3 à 25 caractères : minuscules, chiffres, tirets)"`
	Version   string `json:"version" description:"Version (défaut : la recommandée)"`
	Size      string `json:"size" description:"Taille du conteneur web : small (défaut) ou medium (WooCommerce)"`
	Disk      string `json:"disk" description:"Disque des fichiers (images, extensions) : 5Gi (défaut), 10Gi ou 20Gi"`
}

// Part : un objet créé par l'application, avec son état.
type Part struct {
	Role   string `json:"role"` // web, database, cache, cron
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Phase  string `json:"phase,omitempty"`
}

// AppView : une application, sans secret.
type AppView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Template string `json:"template"`
	Title    string `json:"title"`
	Logo     string `json:"logo"`
	Version  string `json:"version"`
	Size     string `json:"size"`
	Disk     string `json:"disk"`
	// Status : celui du conteneur web (RUNNING, STARTING…).
	Status string `json:"status"`
	// URL : adresse https du site (vide tant qu'elle n'est pas connue).
	URL       string    `json:"url,omitempty"`
	Parts     []Part    `json:"parts"`
	CreatedAt time.Time `json:"created_at"`
}

// SetupLink : lien d'installation (jeton compris), à ouvrir par le client.
type SetupLink struct {
	URL string `json:"url"`
}

// AppList : applications du projet et plafond.
type AppList struct {
	Apps []AppView `json:"apps"`
	Max  int       `json:"max"`
	// Room : place encore libre dans les quotas du projet (absente si
	// inconnue).
	Room *Footprint `json:"room,omitempty"`
}
