package workloads

import (
	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/core/ginhttp"
	"github.com/thekrauss/kubemanager/internal/core/httpheader"
	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
	"net/http"

	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
	"github.com/thekrauss/kubemanager/internal/modules/workloads/service"
)

type IWorkloadController interface {
	// CRUD
	CreateWorkload(c *gin.Context, in *domain.CreateWorkloadRequest) (*domain.WorkloadResponse, error)
	GetWorkload(c *gin.Context, in *WorkloadIDRequest) (*domain.Workload, error)
	ListWorkloads(c *gin.Context, in *ListWorkloadsRequest) ([]domain.Workload, error)
	UpdateWorkload(c *gin.Context, in *UpdateWorkloadParams) error
	ListVariables(c *gin.Context, in *WorkloadIDRequest) (*domain.VariablesResponse, error)
	ListDomains(c *gin.Context, in *WorkloadIDRequest) ([]domain.DomainResponse, error)
	ListPublicPorts(c *gin.Context, in *WorkloadIDRequest) (*domain.PublicPortsResponse, error)
	SetPublicPorts(c *gin.Context, in *SetPublicPortsParams) (*domain.PublicPortsResponse, error)
	SetOrganizationPublicPorts(c *gin.Context, in *SetOrganizationPublicPortsRequest) (*OrganizationPublicPortsResponse, error)
	SetProjectMaxPublicPorts(c *gin.Context, in *SetProjectMaxPublicPortsRequest) (*ProjectMaxPublicPortsResponse, error)
	AdminListPublicPorts(c *gin.Context, in *AdminListPublicPortsRequest) (*domain.AdminPublicPortsResponse, error)
	CutPublicPort(c *gin.Context, in *CutPublicPortRequest) (*domain.PublicPort, error)
	GetOrganizationPublicPorts(c *gin.Context, in *OrganizationIDRequest) (*domain.OrganizationPublicPorts, error)
	AddDomain(c *gin.Context, in *AddDomainParams) (*domain.DomainResponse, error)
	VerifyDomain(c *gin.Context, in *DomainPath) (*domain.DomainResponse, error)
	RemoveDomain(c *gin.Context, in *DomainPath) error
	PatchVariables(c *gin.Context, in *PatchVariablesParams) (*domain.VariablesResponse, error)
	DeleteWorkload(c *gin.Context, in *WorkloadIDRequest) error

	// Lifecycle K8s
	StopWorkload(c *gin.Context, in *WorkloadIDRequest) error
	StartWorkload(c *gin.Context, in *WorkloadIDRequest) error
	RestartWorkload(c *gin.Context, in *WorkloadIDRequest) error
	DuplicateWorkload(c *gin.Context, in *DuplicateWorkloadRequest) (*domain.WorkloadResponse, error)
	RollbackWorkload(c *gin.Context, in *RollbackRequest) error

	// Observabilité
	GetWorkloadStatus(c *gin.Context, in *WorkloadIDRequest) (*domain.LiveStatus, error)
	GetWorkloadLogs(c *gin.Context, in *LogsRequest)
	GetWorkloadEvents(c *gin.Context, in *WorkloadIDRequest) ([]domain.WorkloadEvent, error)
	GetWorkloadMetrics(c *gin.Context, in *WorkloadIDRequest) (*domain.WorkloadMetrics, error)
}

type WorkloadController struct {
	WorkloadService service.IWorkloadService
	// ProtectedVariables : pour un conteneur géré (managed_by), les noms de
	// variables posés par son module ; ok faux : variables verrouillées.
	// nil : tout conteneur géré est verrouillé.
	ProtectedVariables func(managedBy, kind string) (names map[string]bool, ok bool)
}

func NewWorkloadHandler(svc service.IWorkloadService) *WorkloadController {
	return &WorkloadController{WorkloadService: svc}
}

//  DTOs d'entrée

type WorkloadIDRequest struct {
	ID string `path:"id" binding:"required" description:"ID du conteneur"`
}

type ListWorkloadsRequest struct {
	ProjectID string `query:"project_id" binding:"required" description:"ID du projet parent"`
}

// UpdateWorkloadParams : corps embarqué (encoding/json ignore « inline » :
// avec un champ Body nommé, le corps n'était jamais lu).
type UpdateWorkloadParams struct {
	ID string `path:"id" binding:"required"`
	domain.UpdateWorkloadRequest
}

// PatchVariablesParams : corps embarqué, comme UpdateWorkloadParams.
type PatchVariablesParams struct {
	ID string `path:"id" binding:"required"`
	domain.PatchVariablesRequest
}

// AddDomainParams : corps embarqué.
type AddDomainParams struct {
	ID string `path:"id" binding:"required"`
	domain.AddDomainRequest
}

// SetPublicPortsParams : corps embarqué.
type SetPublicPortsParams struct {
	ID string `path:"id" binding:"required"`
	domain.SetPublicPortsRequest
}

// DomainPath : un domaine d'un conteneur.
type DomainPath struct {
	ID       string `path:"id" binding:"required"`
	DomainID string `path:"domainID" binding:"required"`
}

type RollbackRequest struct {
	ID       string `path:"id" binding:"required"`
	Revision int    `json:"revision" description:"Révision cible (0 = la précédente)"`
}

type LogsRequest struct {
	ID           string `path:"id" binding:"required"`
	Follow       bool   `query:"follow"     description:"Suivre le flux en direct"`
	Previous     bool   `query:"previous"   description:"Journaux de l'instance précédente (après un redémarrage)"`
	TailLines    int64  `query:"tail"       description:"Nombre de lignes depuis la fin (défaut : 500)"`
	SinceSeconds int64  `query:"since"      description:"Période à remonter, en secondes (défaut : 24 h)"`
	Timestamps   bool   `query:"timestamps" description:"Préfixer chaque ligne de son horodatage"`
}

//  CRUD

func (h *WorkloadController) CreateWorkload(c *gin.Context, in *domain.CreateWorkloadRequest) (*domain.WorkloadResponse, error) {
	caller, _ := security.PrincipalFromContext(c)
	workload, err := h.WorkloadService.Deploy(c.Request.Context(), &service.WorkloadServiceRequest{
		CreateWorkloadRequest: *in,
		Caller:                caller,
	})
	if err != nil {
		return nil, err
	}
	return &domain.WorkloadResponse{
		WorkloadID: workload.ID.String(),
		Status:     workload.Status,
		Namespace:  workload.Namespace,
		Message:    "Deployment initiated successfully",
	}, nil
}

// DuplicateWorkloadRequest : copie d'un conteneur sous un autre nom.
type DuplicateWorkloadRequest struct {
	ID   string `path:"id" binding:"required" description:"ID du conteneur à copier"`
	Name string `json:"name" binding:"required" description:"Nom de la copie"`
}

// DuplicateWorkload : même image, réglages, variables et secrets (copiés côté serveur).
func (h *WorkloadController) DuplicateWorkload(c *gin.Context, in *DuplicateWorkloadRequest) (*domain.WorkloadResponse, error) {
	id, err := parseWorkload(in.ID)
	if err != nil {
		return nil, err
	}
	if err := h.ensureNotManaged(c, id); err != nil {
		return nil, err
	}
	caller, _ := security.PrincipalFromContext(c)
	workload, err := h.WorkloadService.Duplicate(c.Request.Context(), id, in.Name, caller)
	if err != nil {
		return nil, err
	}
	return &domain.WorkloadResponse{WorkloadID: workload.ID.String(), Status: workload.Status, Namespace: workload.Namespace,
		Message: "Deployment initiated successfully"}, nil
}

// ensureNotManaged : un conteneur porteur d'un service (Redis…) ne se
// modifie, ne se supprime, ne se duplique et ne revient en arrière que par la
// page Services : changer son image, sa commande ou son mot de passe
// casserait le service et les conteneurs qui y sont branchés. Arrêter,
// démarrer, redémarrer et lire ses journaux restent permis.
func (h *WorkloadController) ensureNotManaged(c *gin.Context, id uuid.UUID) error {
	w, err := h.WorkloadService.Get(c.Request.Context(), id)
	if err != nil {
		return err
	}
	if w.ManagedBy != "" {
		return domain.ErrManaged
	}
	return nil
}

func parseWorkload(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, betoerrors.New(betoerrors.CodeNotFound, "workload not found")
	}
	return id, nil
}

func parseDomain(in *DomainPath) (uuid.UUID, uuid.UUID, error) {
	w, err := parseWorkload(in.ID)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	d, err := uuid.Parse(in.DomainID)
	if err != nil {
		return uuid.Nil, uuid.Nil, domain.ErrDomainNotFound
	}
	return w, d, nil
}

// ListDomains : domaines et enregistrements DNS à créer.
func (h *WorkloadController) ListDomains(c *gin.Context, in *WorkloadIDRequest) ([]domain.DomainResponse, error) {
	id, err := parseWorkload(in.ID)
	if err != nil {
		return nil, err
	}
	return h.WorkloadService.ListDomains(c.Request.Context(), id)
}

// ListPublicPorts : ports TCP et UDP publiés (ADR 0027).
func (h *WorkloadController) ListPublicPorts(c *gin.Context, in *WorkloadIDRequest) (*domain.PublicPortsResponse, error) {
	id, err := parseWorkload(in.ID)
	if err != nil {
		return nil, err
	}
	return h.WorkloadService.ListPublicPorts(c.Request.Context(), id)
}

// SetPublicPorts : remplace la liste des ports publiés. Un conteneur porteur
// d'un service ou d'une application ne publie rien (page Services).
func (h *WorkloadController) SetPublicPorts(c *gin.Context, in *SetPublicPortsParams) (*domain.PublicPortsResponse, error) {
	id, err := parseWorkload(in.ID)
	if err != nil {
		return nil, err
	}
	if err := h.ensureNotManaged(c, id); err != nil {
		return nil, err
	}
	caller, _ := security.PrincipalFromContext(c)
	return h.WorkloadService.SetPublicPorts(c.Request.Context(), id, in.SetPublicPortsRequest, string(caller))
}

// SetOrganizationPublicPortsRequest : autorisation d'une organisation (équipe).
type SetOrganizationPublicPortsRequest struct {
	OrganizationID string `path:"id" binding:"required" description:"ID de l'organisation"`
	Enabled        *bool  `json:"enabled" binding:"required" description:"true : l'organisation peut publier des ports ; false : toutes ses publications sont coupées"`
	Reason         string `json:"reason" binding:"required,min=3,max=500" description:"Motif (demande du client, abus…), noté au journal"`
}

// OrganizationPublicPortsResponse : résultat du geste.
type OrganizationPublicPortsResponse struct {
	Enabled bool `json:"enabled"`
	// CutWorkloads : conteneurs dont les ports ont été coupés.
	CutWorkloads int `json:"cut_workloads"`
}

// SetOrganizationPublicPorts : réservé à l'équipe (garde de la route).
func (h *WorkloadController) SetOrganizationPublicPorts(c *gin.Context, in *SetOrganizationPublicPortsRequest) (*OrganizationPublicPortsResponse, error) {
	org, err := uuid.Parse(in.OrganizationID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
	}
	audit.Annotate(c.Request.Context(), "reason", in.Reason)
	caller, _ := security.PrincipalFromContext(c)
	cut, err := h.WorkloadService.SetOrganizationPublicPorts(c.Request.Context(), org, *in.Enabled, string(caller))
	if err != nil {
		return nil, err
	}
	return &OrganizationPublicPortsResponse{Enabled: *in.Enabled, CutWorkloads: cut}, nil
}

// SetProjectMaxPublicPortsRequest : plafond d'un projet (équipe).
type SetProjectMaxPublicPortsRequest struct {
	ProjectID      string `path:"id" binding:"required" description:"ID du projet"`
	MaxPublicPorts *int   `json:"max_public_ports" binding:"required,min=0,max=100" description:"Nombre maximal de ports publiés du projet, de 0 à 100 (abaisser ne coupe rien)"`
}

// ProjectMaxPublicPortsResponse : plafond enregistré.
type ProjectMaxPublicPortsResponse struct {
	MaxPublicPorts int `json:"max_public_ports"`
}

// SetProjectMaxPublicPorts : réservé à l'équipe (garde de la route).
func (h *WorkloadController) SetProjectMaxPublicPorts(c *gin.Context, in *SetProjectMaxPublicPortsRequest) (*ProjectMaxPublicPortsResponse, error) {
	id, err := uuid.Parse(in.ProjectID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid project id")
	}
	if err := h.WorkloadService.SetProjectMaxPublicPorts(c.Request.Context(), id, *in.MaxPublicPorts); err != nil {
		return nil, err
	}
	return &ProjectMaxPublicPortsResponse{MaxPublicPorts: *in.MaxPublicPorts}, nil
}

// AdminListPublicPortsRequest : filtres de la liste de l'équipe.
type AdminListPublicPortsRequest struct {
	Cluster        string `query:"cluster" binding:"omitempty,max=100" description:"Clé du cluster (« default » pour le cluster par défaut) ; vide : tous"`
	OrganizationID string `query:"organization_id" description:"ID de l'organisation ; vide : toutes"`
}

// AdminListPublicPorts : ports publiés de tous les clients et occupation de
// la plage de chaque cluster (ADR 0027). Réservé à l'équipe.
func (h *WorkloadController) AdminListPublicPorts(c *gin.Context, in *AdminListPublicPortsRequest) (*domain.AdminPublicPortsResponse, error) {
	var org *uuid.UUID
	if in.OrganizationID != "" {
		id, err := uuid.Parse(in.OrganizationID)
		if err != nil {
			return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
		}
		org = &id
	}
	return h.WorkloadService.AdminListPublicPorts(c.Request.Context(), in.Cluster, org)
}

// CutPublicPortRequest : coupure d'un port par l'équipe, avec motif.
type CutPublicPortRequest struct {
	ID     string `path:"id" binding:"required" description:"ID du port public"`
	Reason string `json:"reason" binding:"required,min=3,max=500" description:"Motif (abus, attaque, incident…), noté au journal"`
}

// CutPublicPort : retire un port publié ; les autres ports du conteneur restent.
func (h *WorkloadController) CutPublicPort(c *gin.Context, in *CutPublicPortRequest) (*domain.PublicPort, error) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid public port id")
	}
	audit.Annotate(c.Request.Context(), "reason", in.Reason)
	caller, _ := security.PrincipalFromContext(c)
	cut, err := h.WorkloadService.CutPublicPort(c.Request.Context(), id, string(caller))
	if err != nil {
		return nil, err
	}
	// Entrée rattachée au conteneur du client : visible dans son journal,
	// comme tout accès de l'équipe, avec le motif.
	if cut.ProjectID != nil && cut.WorkloadID != nil {
		security.RecordAudit(c, iam.NetworkPublicPortsCut, iam.ProjectName(*cut.ProjectID).Child("workloads", *cut.WorkloadID), *cut.ProjectID)
		audit.Annotate(c.Request.Context(), "staff_access", true)
		audit.Annotate(c.Request.Context(), "justification", in.Reason)
	}
	return cut, nil
}

// OrganizationIDRequest : organisation dans le chemin.
type OrganizationIDRequest struct {
	OrganizationID string `path:"id" binding:"required" description:"ID de l'organisation"`
}

// GetOrganizationPublicPorts : autorisation d'une organisation et ses ports publiés.
func (h *WorkloadController) GetOrganizationPublicPorts(c *gin.Context, in *OrganizationIDRequest) (*domain.OrganizationPublicPorts, error) {
	org, err := uuid.Parse(in.OrganizationID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
	}
	return h.WorkloadService.OrganizationPublicPorts(c.Request.Context(), org)
}

// AddDomain : nouvelle demande, sans effet sur le routage.
func (h *WorkloadController) AddDomain(c *gin.Context, in *AddDomainParams) (*domain.DomainResponse, error) {
	id, err := parseWorkload(in.ID)
	if err != nil {
		return nil, err
	}
	if err := h.ensureNotManaged(c, id); err != nil {
		return nil, err
	}
	return h.WorkloadService.AddDomain(c.Request.Context(), id, in.Hostname, in.Path)
}

// VerifyDomain : vérifie la preuve TXT et, si elle est là, route le domaine.
func (h *WorkloadController) VerifyDomain(c *gin.Context, in *DomainPath) (*domain.DomainResponse, error) {
	w, d, err := parseDomain(in)
	if err != nil {
		return nil, err
	}
	return h.WorkloadService.VerifyDomain(c.Request.Context(), w, d)
}

// RemoveDomain : retire le domaine et sa route.
func (h *WorkloadController) RemoveDomain(c *gin.Context, in *DomainPath) error {
	w, d, err := parseDomain(in)
	if err != nil {
		return err
	}
	return h.WorkloadService.RemoveDomain(c.Request.Context(), w, d)
}

// ListVariables : variables et secrets, sans la valeur des secrets.
func (h *WorkloadController) ListVariables(c *gin.Context, in *WorkloadIDRequest) (*domain.VariablesResponse, error) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeNotFound, "workload not found")
	}
	views, err := h.WorkloadService.ListVariables(c.Request.Context(), id)
	if err != nil {
		return nil, err
	}
	return &domain.VariablesResponse{Variables: views}, nil
}

// PatchVariables : modifie variables et secrets, et redéploie si besoin.
func (h *WorkloadController) PatchVariables(c *gin.Context, in *PatchVariablesParams) (*domain.VariablesResponse, error) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeNotFound, "workload not found")
	}
	w, err := h.WorkloadService.Get(c.Request.Context(), id)
	if err != nil {
		return nil, err
	}
	if err := h.variablesOpen(w, in.PatchVariablesRequest); err != nil {
		return nil, err
	}
	return h.WorkloadService.PatchVariables(c.Request.Context(), id, in.PatchVariablesRequest)
}

// variablesOpen : un conteneur ordinaire accepte toute modification. Celui
// d'une application (ADR 0023) accepte les variables du client (SMTP…), pas
// celles posées par l'application ; les autres conteneurs gérés (porteurs
// d'un service) restent verrouillés.
func (h *WorkloadController) variablesOpen(w *domain.Workload, req domain.PatchVariablesRequest) error {
	if w.ManagedBy == "" {
		return nil
	}
	if h.ProtectedVariables == nil {
		return domain.ErrManaged
	}
	protected, ok := h.ProtectedVariables(w.ManagedBy, kindOf(w))
	if !ok {
		return domain.ErrManaged
	}
	names := make([]string, 0, len(req.Env)+len(req.Secrets)+len(req.Unset))
	for k := range req.Env {
		names = append(names, k)
	}
	for k := range req.Secrets {
		names = append(names, k)
	}
	names = append(names, req.Unset...)
	for _, n := range names {
		if protected[n] {
			return domain.ErrProtectedVariable
		}
	}
	return nil
}

func (h *WorkloadController) GetWorkload(c *gin.Context, in *WorkloadIDRequest) (*domain.Workload, error) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid workload id")
	}
	return h.WorkloadService.Get(c.Request.Context(), id)
}

func (h *WorkloadController) ListWorkloads(c *gin.Context, in *ListWorkloadsRequest) ([]domain.Workload, error) {
	projectID, err := uuid.Parse(in.ProjectID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid project id")
	}
	return h.WorkloadService.List(c.Request.Context(), projectID)
}

func (h *WorkloadController) UpdateWorkload(c *gin.Context, in *UpdateWorkloadParams) error {
	id, err := parseWorkload(in.ID)
	if err != nil {
		return err
	}
	if err := h.ensureNotManaged(c, id); err != nil {
		return err
	}
	if in.StorageSize != "" {
		// local-path n'agrandit pas un disque : le redéploiement échouerait.
		// L'agrandissement passe par une copie (POST /workloads/:id/disk).
		w, err := h.WorkloadService.Get(c.Request.Context(), id)
		if err != nil {
			return err
		}
		if w.PersistenceEnabled && in.StorageSize != w.StorageSize {
			return domain.ErrDiskResizeRoute
		}
	}
	return h.WorkloadService.Update(c.Request.Context(), in.ID, in.UpdateWorkloadRequest)
}

func (h *WorkloadController) DeleteWorkload(c *gin.Context, in *WorkloadIDRequest) error {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return betoerrors.New(betoerrors.CodeInvalidInput, "invalid workload id")
	}
	if err := h.ensureNotManaged(c, id); err != nil {
		return err
	}
	return h.WorkloadService.Delete(c.Request.Context(), id)
}

//  Lifecycle

func (h *WorkloadController) StopWorkload(c *gin.Context, in *WorkloadIDRequest) error {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return betoerrors.New(betoerrors.CodeInvalidInput, "invalid workload id")
	}
	return h.WorkloadService.Stop(c.Request.Context(), id)
}

func (h *WorkloadController) StartWorkload(c *gin.Context, in *WorkloadIDRequest) error {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return betoerrors.New(betoerrors.CodeInvalidInput, "invalid workload id")
	}
	return h.WorkloadService.Start(c.Request.Context(), id)
}

func (h *WorkloadController) RestartWorkload(c *gin.Context, in *WorkloadIDRequest) error {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return betoerrors.New(betoerrors.CodeInvalidInput, "invalid workload id")
	}
	return h.WorkloadService.Restart(c.Request.Context(), id)
}

func (h *WorkloadController) RollbackWorkload(c *gin.Context, in *RollbackRequest) error {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return betoerrors.New(betoerrors.CodeInvalidInput, "invalid workload id")
	}
	if err := h.ensureNotManaged(c, id); err != nil {
		return err
	}
	return h.WorkloadService.Rollback(c.Request.Context(), id, in.Revision)
}

//  Observabilité

// GetWorkloadStatus : fix A6 — stub remplacé par un merge DB + K8s runtime.
func (h *WorkloadController) GetWorkloadStatus(c *gin.Context, in *WorkloadIDRequest) (*domain.LiveStatus, error) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid workload id")
	}
	return h.WorkloadService.LiveStatus(c.Request.Context(), id)
}

// GetWorkloadLogs : stream via HTTP chunked. Ne retourne rien via tonic
// — on écrit directement sur c.Writer (pattern Gin natif pour streaming).
func (h *WorkloadController) GetWorkloadLogs(c *gin.Context, in *LogsRequest) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid workload id"})
		return
	}
	opts := service.LogOptions{
		Follow:       in.Follow,
		Previous:     in.Previous,
		TailLines:    in.TailLines,
		SinceSeconds: in.SinceSeconds,
		Timestamps:   in.Timestamps,
	}
	if opts.TailLines == 0 && opts.SinceSeconds == 0 {
		// Seulement la fenêtre : follow et previous restent ceux de la requête.
		def := service.DefaultLogOptions()
		opts.TailLines, opts.SinceSeconds = def.TailLines, def.SinceSeconds
	}

	stream, err := h.WorkloadService.Logs(c.Request.Context(), id, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer stream.Close()

	c.Writer.Header().Set(httpheader.ContentType, httpheader.MIMETextPlainUTF8)
	c.Writer.Header().Set(httpheader.CacheControl, httpheader.NoCache)
	c.Writer.WriteHeader(http.StatusOK)
	ginhttp.CopyFlushing(c, stream)
}

func (h *WorkloadController) GetWorkloadEvents(c *gin.Context, in *WorkloadIDRequest) ([]domain.WorkloadEvent, error) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid workload id")
	}
	return h.WorkloadService.Events(c.Request.Context(), id)
}

func (h *WorkloadController) GetWorkloadMetrics(c *gin.Context, in *WorkloadIDRequest) (*domain.WorkloadMetrics, error) {
	id, err := uuid.Parse(in.ID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid workload id")
	}
	return h.WorkloadService.Metrics(c.Request.Context(), id)
}

// kindOf : sorte enregistrée (vide : conteneur antérieur, donc web).
func kindOf(w *domain.Workload) string {
	if w.Kind == "" {
		return domain.KindWeb
	}
	return w.Kind
}
