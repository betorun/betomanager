package router

import (
	"context"
	"math"
	"net/http"

	"github.com/google/uuid"
	"github.com/loopfz/gadgeto/tonic"

	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
	addonsDomain "github.com/thekrauss/kubemanager/internal/modules/addons/domain"
	addonsSvc "github.com/thekrauss/kubemanager/internal/modules/addons/service"
	"github.com/thekrauss/kubemanager/internal/modules/apps"
	appsDomain "github.com/thekrauss/kubemanager/internal/modules/apps/domain"
	appsRepo "github.com/thekrauss/kubemanager/internal/modules/apps/repository"
	appsSvc "github.com/thekrauss/kubemanager/internal/modules/apps/service"
	"github.com/thekrauss/kubemanager/internal/modules/copilot/tools"
	databasesDomain "github.com/thekrauss/kubemanager/internal/modules/databases/domain"
	databasesSvc "github.com/thekrauss/kubemanager/internal/modules/databases/service"
	"github.com/thekrauss/kubemanager/internal/modules/utils"
	workloadsDomain "github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
	workloadsRepo "github.com/thekrauss/kubemanager/internal/modules/workloads/repository"
	workloadsSvc "github.com/thekrauss/kubemanager/internal/modules/workloads/service"
)

// newAppsController : applications en un clic (ADR 0023). Elles s'appuient
// sur les conteneurs et sur les services (MariaDB) ; sans eux, le contrôleur
// existe mais répond « indisponible ».
func (a *App) newAppsController(addons *addonsSvc.Service, managed *databasesSvc.Service) *apps.Controller {
	s := &appsSvc.Service{Repo: &appsRepo.GormRepository{DB: a.DB}, Projects: a.Repos.Project, Logger: a.Logger}
	if a.Services != nil && a.Services.Workload != nil && a.Variables != nil && addons != nil && addons.Workloads != nil {
		s.Workloads = &appWorkloads{svc: a.Services.Workload, vars: a.Variables, usage: a.Repos.Workload, projects: a.Repos.Project}
		s.Databases = &appDatabases{addons: addons, vars: a.Variables, managed: managed}
	}
	return apps.NewController(s)
}

// appWorkloads : conteneurs d'une application, par le même chemin que la
// console (quotas, variables chiffrées, saga de déploiement).
type appWorkloads struct {
	svc      workloadsSvc.IWorkloadService
	vars     workloadsRepo.VariableStore
	usage    workloadsRepo.WorkloadRepository
	projects appsSvc.Projects
}

// Room : limites du projet moins ce que ses conteneurs comptent déjà (même
// calcul que le contrôle de quota du déploiement).
func (w *appWorkloads) Room(ctx context.Context, projectID uuid.UUID) (appsDomain.Footprint, error) {
	if w.usage == nil || w.projects == nil {
		return appsDomain.Footprint{CPUm: math.MaxInt64, MemoryMi: math.MaxInt64, StorageMi: math.MaxInt64}, nil
	}
	cpu, mem, storage, err := w.usage.GetTotalUsageByProject(ctx, projectID)
	if err != nil {
		return appsDomain.Footprint{}, err
	}
	p, err := w.projects.GetProjectByID(ctx, projectID.String())
	if err != nil {
		return appsDomain.Footprint{}, err
	}
	return appsDomain.Footprint{
		CPUm:      appsDomain.MilliCPU(p.CpuLimit) - cpu,
		MemoryMi:  appsDomain.Mebi(p.MemoryLimit) - mem,
		StorageMi: appsDomain.Mebi(p.StorageLimit) - storage,
	}, nil
}

// PublicURL : adresse https automatique du futur conteneur web.
func (w *appWorkloads) PublicURL(ctx context.Context, projectID uuid.UUID, name string) (string, error) {
	if p, ok := w.svc.(interface {
		PublicURL(context.Context, uuid.UUID, string) (string, error)
	}); ok {
		return p.PublicURL(ctx, projectID, name)
	}
	return "", nil
}

// Secret : valeur en clair d'une variable (lue côté serveur).
func (w *appWorkloads) Secret(ctx context.Context, id uuid.UUID, name string) (string, error) {
	values, err := w.vars.Values(ctx, id)
	if err != nil {
		return "", err
	}
	return values[name], nil
}

func (w *appWorkloads) Deploy(ctx context.Context, c appsSvc.Container) (uuid.UUID, error) {
	req := workloadsDomain.CreateWorkloadRequest{
		ProjectID: c.ProjectID.String(), Name: c.Name, Image: c.Image, Replicas: 1, Kind: c.Kind,
		Command: c.Command, Schedule: c.Schedule,
		CPURequest: c.CPURequest, CPULimit: c.CPULimit, MemoryRequest: c.Memory, MemoryLimit: c.Memory,
		EnvVars: c.Env, SecretData: c.Secrets, WaitFor: c.WaitFor, ManagedBy: c.ManagedBy,
	}
	if c.Kind == workloadsDomain.KindWeb {
		req.TargetPort, req.ServiceType, req.TLSEnabled = c.Port, "ClusterIP", true
		req.HealthPath, req.ReadinessPath = c.HealthPath, c.HealthPath
		req.StartupTimeoutSeconds = c.StartupTimeout
	}
	if c.Disk != "" {
		req.PersistenceEnabled, req.StorageSize, req.MountPath = true, c.Disk, c.DiskPath
	}
	if c.RunAsUser > 0 {
		// Utilisateur de l'image, et groupe du disque (fsGroup) pour qu'il y écrive.
		req.RunAsUser, req.RunAsGroup = c.RunAsUser, c.RunAsUser
	}
	wl, err := w.svc.Deploy(ctx, &workloadsSvc.WorkloadServiceRequest{CreateWorkloadRequest: req, Caller: iam.Principal(c.Caller)})
	if err != nil {
		return uuid.Nil, err
	}
	return wl.ID, nil
}

func (w *appWorkloads) Delete(ctx context.Context, id uuid.UUID) error { return w.svc.Delete(ctx, id) }

func (w *appWorkloads) States(ctx context.Context, projectID uuid.UUID) (map[uuid.UUID]appsSvc.ContainerState, error) {
	list, err := w.svc.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]appsSvc.ContainerState, len(list))
	for _, wl := range list {
		url := wl.PrimaryURL
		if url == "" {
			url = wl.ExternalURL
		}
		out[wl.ID] = appsSvc.ContainerState{Name: wl.Name, Status: wl.Status, Phase: wl.CurrentPhase, URL: url}
	}
	return out, nil
}

func (w *appWorkloads) NameTaken(ctx context.Context, projectID uuid.UUID, name string) (bool, error) {
	list, err := w.svc.List(ctx, projectID)
	if err != nil {
		return false, err
	}
	for _, wl := range list {
		if wl.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// appDatabases : base d'une application = service du catalogue (MariaDB),
// ou base PostgreSQL gérée (CloudNativePG, sauvegardée) ; marquée par
// l'application, elle ne se supprime pas depuis la console.
type appDatabases struct {
	addons  *addonsSvc.Service
	vars    workloadsRepo.VariableStore
	managed *databasesSvc.Service
}

// managedEngine : moteur servi par le module des bases gérées.
const managedEngine = "postgresql"

func (d *appDatabases) Create(ctx context.Context, spec appsSvc.DatabaseSpec) (*appsSvc.Database, error) {
	if spec.Template == managedEngine {
		return d.createManaged(ctx, spec)
	}
	v, err := d.addons.Create(ctx, spec.ProjectID, addonsDomain.CreateAddonRequest{
		Template: spec.Template, Name: spec.Name, Size: spec.Size, Disk: spec.Disk, ManagedBy: spec.ManagedBy,
	}, spec.Caller)
	if err != nil {
		return nil, err
	}
	id, _ := uuid.Parse(v.ID)
	carrier, _ := uuid.Parse(v.WorkloadID)
	// Le mot de passe est lu côté serveur, jamais renvoyé par l'API.
	values, err := d.vars.Values(ctx, carrier)
	if err == nil && values[addonsDomain.PasswordVariable] == "" {
		err = addonsDomain.ErrNotReady
	}
	if err != nil {
		_ = d.addons.DeleteManaged(context.WithoutCancel(ctx), spec.ProjectID, id, spec.ManagedBy)
		return nil, err
	}
	return &appsSvc.Database{ID: id, Password: values[addonsDomain.PasswordVariable]}, nil
}

// createManaged : base PostgreSQL gérée ; le mot de passe est choisi ici,
// le conteneur est câblé sans attendre que la base soit prête.
func (d *appDatabases) createManaged(ctx context.Context, spec appsSvc.DatabaseSpec) (*appsSvc.Database, error) {
	if d.managed == nil {
		return nil, appsDomain.ErrUnavailable
	}
	pw, err := appsSvc.RandomSecret()
	if err != nil {
		return nil, err
	}
	v, err := d.managed.CreateManaged(ctx, spec.ProjectID, databasesSvc.ManagedSpec{
		Name: spec.Name, Storage: spec.Disk, Owner: spec.ManagedBy, Password: pw, Creator: spec.Caller,
		Extensions: spec.Extensions})
	if err != nil {
		return nil, err
	}
	id, _ := uuid.Parse(v.ID)
	// Hôte court (même espace de noms) : celui que voient les conteneurs.
	host := databasesDomain.Database{Name: spec.Name}.ClusterName() + "-rw"
	return &appsSvc.Database{ID: id, Password: pw, Host: host, Managed: true}, nil
}

func (d *appDatabases) Delete(ctx context.Context, projectID, id uuid.UUID, owner string, managed bool) error {
	if managed {
		if d.managed == nil {
			return appsDomain.ErrUnavailable
		}
		return d.managed.DeleteManaged(ctx, projectID, id, owner)
	}
	return d.addons.DeleteManaged(ctx, projectID, id, owner)
}

// States : état des bases gérées du projet (celles du catalogue sont des
// conteneurs, vus par Workloads.States).
func (d *appDatabases) States(ctx context.Context, projectID uuid.UUID) (map[uuid.UUID]appsSvc.ContainerState, error) {
	out := map[uuid.UUID]appsSvc.ContainerState{}
	if d.managed == nil {
		return out, nil
	}
	list, err := d.managed.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, v := range list {
		if v.ManagedBy == "" {
			continue
		}
		id, err := uuid.Parse(v.ID)
		if err != nil {
			continue
		}
		out[id] = appsSvc.ContainerState{Name: v.Name, Status: databaseStatus(v.Status), Phase: v.Phase}
	}
	return out, nil
}

// databaseStatus : état d'une base gérée dans le vocabulaire des conteneurs.
func databaseStatus(s string) string {
	switch s {
	case databasesDomain.StatusReady:
		return utils.WorkloadRunning
	case databasesDomain.StatusProvisioning:
		return utils.WorkloadStarting
	default:
		return s // FAILED, STOPPED, DELETING
	}
}

// openedApps : applications ouvertes, pour servir les « Me prévenir »
// déposés quand elles étaient annoncées sur la page Services.
func openedApps() []addonsSvc.Opened {
	out := make([]addonsSvc.Opened, 0, len(appsDomain.Catalog))
	for _, t := range appsDomain.Catalog {
		out = append(out, addonsSvc.Opened{ID: t.ID, Title: t.Title})
	}
	return out
}

func addAppRoutes(app *App) {
	r := app.Controllers.Apps
	if r == nil {
		return
	}
	g := newGuards(app)
	grp := RootGroup.NewGroup("/projects/:id/apps", "Applications").
		Named("Applications", "Applications en un clic (WordPress) : un site prêt à l'emploi, avec sa base sauvegardée chaque nuit et ses tâches planifiées, maintenu par Bisorun.")
	project := security.ProjectParam("id")
	one := security.ProjectChild("id", "apps", "appID")

	grp.AddRoute("/templates", http.MethodGet, "Catalogue des applications : versions, tailles et disques proposés",
		g.Perm(iam.AppsList, project), tonic.Handler(r.Templates, http.StatusOK))
	grp.AddRoute("", http.MethodGet, "Lister les applications du projet (avec le plafond)", g.Perm(iam.AppsList, project),
		tonic.Handler(r.List, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_apps"})
	grp.AddRoute("", http.MethodPost, "Installer une application (WordPress) : conteneur web avec disque, base MariaDB sauvegardée, tâches planifiées",
		g.Perm(iam.AppsCreate, project), tonic.Handler(r.Create, http.StatusCreated)).
		ForCopilot(CopilotTool{Name: "create_app", Write: true, Risk: tools.RiskLow, Only: []string{"template", "name", "version", "size", "disk"},
			Hint: "Installs a ready-to-use application: \"wordpress\" creates a web container <name> with a disk, a MariaDB service <name>-db backed up every night and a cron <name>-cron. The user then finishes the WordPress installation from the site's address."})
	grp.AddRoute("/:appID", http.MethodGet, "Détails et état d'une application (jamais ses secrets)", g.Perm(iam.AppsGet, one),
		tonic.Handler(r.Get, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_app"})
	grp.AddRoute("/:appID/setup", http.MethodGet, "Lien d'installation de l'application (jeton compris) : le client y choisit son identifiant et son mot de passe",
		g.Perm(iam.AppsCreate, one), tonic.Handler(r.Setup, http.StatusOK))
	grp.AddRoute("/:appID", http.MethodDelete, "Supprimer une application, sa base et ses disques (données perdues)",
		g.Perm(iam.AppsDelete, one), tonic.Handler(r.Delete, http.StatusNoContent))
}
