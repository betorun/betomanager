// Package service : cycle de vie des applications en un clic (ADR 0023).
package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/thekrauss/kubemanager/internal/modules/apps/domain"
	dauth "github.com/thekrauss/kubemanager/internal/modules/auth/domain"
	"github.com/thekrauss/kubemanager/internal/modules/utils"
)

// Projects : projet par identifiant (état).
type Projects interface {
	GetProjectByID(ctx context.Context, id string) (*dauth.Project, error)
}

// Repository : applications enregistrées.
type Repository interface {
	Create(ctx context.Context, a *domain.App) error
	List(ctx context.Context, projectID uuid.UUID) ([]domain.App, error)
	Get(ctx context.Context, projectID, id uuid.UUID) (*domain.App, error)
	Count(ctx context.Context, projectID uuid.UUID) (int64, error)
	Delete(ctx context.Context, id uuid.UUID) error
}

// Database : base créée pour l'application.
type Database struct {
	ID       uuid.UUID
	Password string
	// Host : nom joignable dans le projet ("" : <nom>-db, service du catalogue).
	Host string
	// Managed : base PostgreSQL gérée (module databases), pas un conteneur.
	Managed bool
}

// DatabaseSpec : demande au module des services.
type DatabaseSpec struct {
	ProjectID uuid.UUID
	Name      string
	Template  string
	Size      string
	Disk      string
	ManagedBy string
	Caller    string
	// Extensions : extensions PostgreSQL (base gérée).
	Extensions []string
}

// Databases : services de base (module addons) et bases gérées (module
// databases, choisi par le moteur postgresql).
type Databases interface {
	Create(ctx context.Context, spec DatabaseSpec) (*Database, error)
	Delete(ctx context.Context, projectID, id uuid.UUID, owner string, managed bool) error
	// States : état des bases gérées du projet, par identifiant.
	States(ctx context.Context, projectID uuid.UUID) (map[uuid.UUID]ContainerState, error)
}

// Container : conteneur créé pour l'application (web ou cron).
type Container struct {
	ProjectID      uuid.UUID
	Name           string
	Kind           string // web, cron
	Image          string
	Port           int
	Command        []string
	Schedule       string
	CPURequest     string
	CPULimit       string
	Memory         string
	Disk           string
	DiskPath       string
	RunAsUser      int64
	HealthPath     string
	StartupTimeout int
	Env            map[string]string
	Secrets        map[string]string
	WaitFor        []string
	ManagedBy      string
	Caller         string
}

// ContainerState : état d'un conteneur, et son adresse publique.
type ContainerState struct {
	Name   string
	Status string
	Phase  string
	URL    string
}

// Workloads : les conteneurs vus par ce module (câblés au module workloads).
type Workloads interface {
	Deploy(ctx context.Context, c Container) (uuid.UUID, error)
	Delete(ctx context.Context, id uuid.UUID) error
	States(ctx context.Context, projectID uuid.UUID) (map[uuid.UUID]ContainerState, error)
	NameTaken(ctx context.Context, projectID uuid.UUID, name string) (bool, error)
	// Secret : valeur d'une variable secrète (lue côté serveur).
	Secret(ctx context.Context, id uuid.UUID, name string) (string, error)
	// PublicURL : adresse https qu'aura le conteneur web <name> ("" : aucune).
	PublicURL(ctx context.Context, projectID uuid.UUID, name string) (string, error)
	// Room : place libre dans les quotas du projet (limites moins usage).
	Room(ctx context.Context, projectID uuid.UUID) (domain.Footprint, error)
}

// Service : applications. Workloads ou Databases nil = indisponible.
type Service struct {
	Repo      Repository
	Projects  Projects
	Workloads Workloads
	Databases Databases
	Logger    *zap.SugaredLogger
}

func (s *Service) available() error {
	if s.Workloads == nil || s.Databases == nil {
		return domain.ErrUnavailable
	}
	return nil
}

// Catalog : applications ouvertes.
func (s *Service) Catalog() []domain.Template {
	out := make([]domain.Template, len(domain.Catalog))
	for i, t := range domain.Catalog {
		out[i] = t.WithNeeds()
	}
	return out
}

// Names : noms des objets créés pour l'application <name>.
func dbName(name string) string   { return name + "-db" }
func kvName(name string) string   { return name + "-kv" }
func cronName(name string) string { return name + "-cron" }

// Create : vérifie la demande, crée la base, le conteneur web puis la tâche
// planifiée, et enregistre l'application. Un échec en route défait ce qui a
// été créé : rien d'orphelin ne reste facturé.
func (s *Service) Create(ctx context.Context, projectID uuid.UUID, in domain.CreateAppRequest, creator string) (*domain.AppView, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	t, ok := domain.TemplateByID(in.Template)
	if !ok {
		return nil, domain.ErrUnknownTemplate
	}
	name := strings.TrimSpace(in.Name)
	if !domain.ValidName(name) {
		return nil, domain.ErrInvalidName
	}
	version, ok := t.Version(strings.TrimSpace(in.Version))
	if !ok {
		return nil, domain.ErrInvalidVersion
	}
	size, ok := t.Size(strings.TrimSpace(in.Size))
	if !ok {
		return nil, domain.ErrInvalidSize
	}
	disk, ok := t.Disk(strings.TrimSpace(in.Disk))
	if !ok {
		return nil, domain.ErrInvalidDisk
	}

	project, err := s.Projects.GetProjectByID(ctx, projectID.String())
	if err != nil {
		return nil, err
	}
	if project.Status != utils.ProjectStatusReady {
		return nil, fmt.Errorf("project is not ready (%s)", project.Status)
	}
	if n, err := s.Repo.Count(ctx, projectID); err != nil {
		return nil, err
	} else if n >= domain.DefaultMaxPerProject {
		return nil, domain.ErrLimitReached
	}
	// Place vérifiée avant toute création : pas de base créée puis défaite
	// pour un quota dépassé par le site.
	room, err := s.Workloads.Room(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if err := t.Footprint(size, disk).Fits(room); err != nil {
		return nil, err
	}
	for _, n := range []string{name, dbName(name), kvName(name), cronName(name)} {
		if taken, err := s.Workloads.NameTaken(ctx, projectID, n); err != nil {
			return nil, err
		} else if taken {
			return nil, domain.ErrNameTaken
		}
	}

	generated := map[string]string{}
	for _, k := range t.SecretNames {
		v, err := randomHex(32)
		if err != nil {
			return nil, err
		}
		generated[k] = v
	}

	app := &domain.App{ID: uuid.New(), ProjectID: projectID, Name: name, Template: t.ID,
		Version: version.ID, Size: size.ID, Disk: disk, CreatedBy: creator}
	owner := app.ManagedBy()
	var undo []func(context.Context)
	rollback := func() {
		c := context.WithoutCancel(ctx)
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i](c)
		}
	}

	wiring := domain.Wiring{Generated: generated}
	var waitFor []string
	// Base de l'application (aucune pour un modèle sans Database.Template).
	if t.Database.Template != "" {
		db, err := s.Databases.Create(ctx, DatabaseSpec{ProjectID: projectID, Name: dbName(name), Template: t.Database.Template,
			Size: t.Database.Size, Disk: t.Database.Disk, ManagedBy: owner, Caller: creator, Extensions: t.Database.Extensions})
		if err != nil {
			return nil, err
		}
		if db.Managed {
			app.DatabaseID = &db.ID
		} else {
			app.AddonID = &db.ID
		}
		undo = append(undo, func(c context.Context) {
			if err := s.Databases.Delete(c, projectID, db.ID, owner, db.Managed); err != nil {
				s.warn("app: database left after failed creation", "addon", db.ID, "error", err)
			}
		})
		host := db.Host
		if host == "" {
			host = dbName(name)
		}
		dbHost := host + ":" + strconv.Itoa(t.Database.Port)
		wiring.DatabaseHost, wiring.DatabaseUser = dbHost, t.Database.User
		wiring.DatabaseName, wiring.DatabasePassword = t.Database.Name, db.Password
		waitFor = append(waitFor, dbHost)
	}

	if t.Cache != nil {
		kv, err := s.Databases.Create(ctx, DatabaseSpec{ProjectID: projectID, Name: kvName(name), Template: t.Cache.Template,
			Size: t.Cache.Size, Disk: t.Cache.Disk, ManagedBy: owner, Caller: creator})
		if err != nil {
			rollback()
			return nil, err
		}
		app.CacheAddonID = &kv.ID
		undo = append(undo, func(c context.Context) {
			if err := s.Databases.Delete(c, projectID, kv.ID, owner, false); err != nil {
				s.warn("app: cache left after failed creation", "addon", kv.ID, "error", err)
			}
		})
		wiring.CacheHost = kvName(name) + ":" + strconv.Itoa(t.Cache.Port)
		wiring.CachePassword = kv.Password
		waitFor = append(waitFor, wiring.CacheHost)
	}
	url, err := s.Workloads.PublicURL(ctx, projectID, name)
	if err != nil {
		rollback()
		return nil, err
	}
	wiring.PublicURL = url
	env, secrets := t.Wire(wiring)
	web, err := s.Workloads.Deploy(ctx, Container{
		ProjectID: projectID, Name: name, Kind: "web", Image: version.Image, Port: t.Port,
		CPURequest: size.CPURequest, CPULimit: size.CPULimit, Memory: size.Memory,
		Disk: disk, DiskPath: t.DiskPath, RunAsUser: t.RunAsUser, HealthPath: t.HealthPath,
		StartupTimeout: t.StartupTimeout, Env: env, Secrets: secrets, WaitFor: waitFor,
		ManagedBy: owner, Caller: creator,
	})
	if err != nil {
		rollback()
		return nil, err
	}
	app.WebWorkloadID = &web
	undo = append(undo, s.undoWorkload(web))

	if t.CronSchedule != "" {
		cron, err := s.Workloads.Deploy(ctx, Container{
			ProjectID: projectID, Name: cronName(name), Kind: "cron", Image: version.Image,
			Command: t.CronCommand(name), Schedule: t.CronSchedule,
			// Le réseau d'un pod neuf s'ouvre après quelques secondes : le
			// cron attend le site avant de l'appeler.
			WaitFor:    []string{name + ":80"},
			Secrets:    cronSecrets(t, generated),
			CPURequest: domain.CronCPURequest, CPULimit: domain.CronCPULimit, Memory: domain.CronMemory, ManagedBy: owner, Caller: creator,
		})
		if err != nil {
			rollback()
			return nil, err
		}
		app.CronWorkloadID = &cron
		undo = append(undo, s.undoWorkload(cron))
	}

	if err := s.Repo.Create(ctx, app); err != nil {
		rollback()
		return nil, err
	}
	v := s.view(*app, nil)
	return &v, nil
}

// cronSecrets : variables secrètes données au cron (nil : aucune).
func cronSecrets(t domain.Template, generated map[string]string) map[string]string {
	if len(t.CronSecretNames) == 0 {
		return nil
	}
	out := make(map[string]string, len(t.CronSecretNames))
	for _, k := range t.CronSecretNames {
		out[k] = generated[k]
	}
	return out
}

func (s *Service) undoWorkload(id uuid.UUID) func(context.Context) {
	return func(c context.Context) {
		if err := s.Workloads.Delete(c, id); err != nil {
			s.warn("app: container left after failed creation", "workload", id, "error", err)
		}
	}
}

// List : applications du projet, avec l'état de leurs objets.
func (s *Service) List(ctx context.Context, projectID uuid.UUID) (*domain.AppList, error) {
	out := &domain.AppList{Apps: []domain.AppView{}, Max: domain.DefaultMaxPerProject}
	if s.Workloads != nil {
		if room, err := s.Workloads.Room(ctx, projectID); err == nil {
			out.Room = &room
		} else {
			s.warn("app: project room unknown", "project", projectID, "error", err)
		}
	}
	rows, err := s.Repo.List(ctx, projectID)
	if err != nil || len(rows) == 0 {
		return out, err
	}
	states, err := s.states(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, a := range rows {
		out.Apps = append(out.Apps, s.view(a, states))
	}
	return out, nil
}

// Get : une application du projet.
func (s *Service) Get(ctx context.Context, projectID, id uuid.UUID) (*domain.AppView, error) {
	a, err := s.Repo.Get(ctx, projectID, id)
	if err != nil {
		return nil, err
	}
	states, err := s.states(ctx, projectID)
	if err != nil {
		return nil, err
	}
	v := s.view(*a, states)
	return &v, nil
}

// SetupLink : adresse de la page d'installation, avec le jeton qui
// l'ouvre. Seul le client la reçoit : il y choisit son identifiant et son
// mot de passe, que Bisorun ne connaît jamais.
func (s *Service) SetupLink(ctx context.Context, projectID, id uuid.UUID) (*domain.SetupLink, error) {
	if err := s.available(); err != nil {
		return nil, err
	}
	a, err := s.Repo.Get(ctx, projectID, id)
	if err != nil {
		return nil, err
	}
	t, ok := domain.TemplateByID(a.Template)
	if !ok || t.SetupToken == "" || a.WebWorkloadID == nil {
		return nil, domain.ErrNoSetup
	}
	states, err := s.states(ctx, projectID)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(states[*a.WebWorkloadID].URL, "/")
	if base == "" {
		return nil, domain.ErrNotReachable
	}
	token, err := s.Workloads.Secret(ctx, *a.WebWorkloadID, t.SetupToken)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, domain.ErrNoSetup
	}
	return &domain.SetupLink{URL: base + t.SetupPath + token}, nil
}

// Delete : supprime la tâche planifiée, le conteneur web (et son disque),
// la base (et son disque) puis l'application. Relancer après un échec
// reprend là où la suppression s'est arrêtée.
func (s *Service) Delete(ctx context.Context, projectID, id uuid.UUID) error {
	if err := s.available(); err != nil {
		return err
	}
	a, err := s.Repo.Get(ctx, projectID, id)
	if err != nil {
		return err
	}
	for _, w := range []*uuid.UUID{a.CronWorkloadID, a.WebWorkloadID} {
		if w == nil {
			continue
		}
		if err := s.Workloads.Delete(ctx, *w); err != nil && !isNotFound(err) {
			return err
		}
	}
	for _, db := range []struct {
		id      *uuid.UUID
		managed bool
	}{{a.AddonID, false}, {a.DatabaseID, true}, {a.CacheAddonID, false}} {
		if db.id == nil {
			continue
		}
		if err := s.Databases.Delete(ctx, projectID, *db.id, a.ManagedBy(), db.managed); err != nil && !isNotFound(err) {
			return err
		}
	}
	return s.Repo.Delete(ctx, a.ID)
}

func (s *Service) states(ctx context.Context, projectID uuid.UUID) (map[uuid.UUID]ContainerState, error) {
	if s.Workloads == nil {
		return map[uuid.UUID]ContainerState{}, nil
	}
	out, err := s.Workloads.States(ctx, projectID)
	if err != nil || s.Databases == nil {
		return out, err
	}
	dbs, err := s.Databases.States(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = map[uuid.UUID]ContainerState{}
	}
	for id, st := range dbs {
		out[id] = st
	}
	return out, nil
}

func (s *Service) view(a domain.App, states map[uuid.UUID]ContainerState) domain.AppView {
	v := domain.AppView{ID: a.ID.String(), Name: a.Name, Template: a.Template, Version: a.Version,
		Size: a.Size, Disk: a.Disk, Status: utils.WorkloadStarting, Parts: []domain.Part{}, CreatedAt: a.CreatedAt}
	if t, ok := domain.TemplateByID(a.Template); ok {
		v.Title, v.Logo = t.Title, t.Logo
	}
	part := func(role string, id *uuid.UUID, fallback string) {
		if id == nil {
			return
		}
		p := domain.Part{Role: role, ID: id.String(), Name: fallback, Status: utils.WorkloadStarting}
		if st, ok := states[*id]; ok {
			p.Name, p.Status, p.Phase = st.Name, st.Status, st.Phase
			if role == "web" {
				v.Status, v.URL = st.Status, st.URL
			}
		} else if states != nil {
			p.Status = "UNKNOWN"
		}
		v.Parts = append(v.Parts, p)
	}
	part("web", a.WebWorkloadID, a.Name)
	part("cron", a.CronWorkloadID, cronName(a.Name))
	dbID := a.AddonID
	if a.DatabaseID != nil {
		dbID = a.DatabaseID
	}
	if dbID != nil {
		p := domain.Part{Role: "database", ID: dbID.String(), Name: dbName(a.Name), Status: "UNKNOWN"}
		if st, ok := states[*dbID]; ok {
			// Base gérée : son état, par son identifiant.
			p.Status, p.Phase = st.Status, st.Phase
		} else {
			// Service du catalogue : le conteneur porteur, retrouvé par son nom.
			for _, st := range states {
				if st.Name == p.Name {
					p.Status, p.Phase = st.Status, st.Phase
				}
			}
		}
		v.Parts = append(v.Parts, p)
	}
	if a.CacheAddonID != nil {
		// Valkey : le conteneur porteur, retrouvé par son nom.
		p := domain.Part{Role: "cache", ID: a.CacheAddonID.String(), Name: kvName(a.Name), Status: "UNKNOWN"}
		for _, st := range states {
			if st.Name == p.Name {
				p.Status, p.Phase = st.Status, st.Phase
			}
		}
		v.Parts = append(v.Parts, p)
	}
	return v
}

func isNotFound(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "not found")
}

// RandomSecret : secret aléatoire (64 caractères hexadécimaux).
func RandomSecret() (string, error) { return randomHex(32) }

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("app secret: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func (s *Service) warn(msg string, kv ...any) {
	if s.Logger != nil {
		s.Logger.Warnw(msg, kv...)
	}
}
