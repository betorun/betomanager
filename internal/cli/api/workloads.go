package api

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	githubdomain "github.com/thekrauss/kubemanager/internal/modules/github/domain"
	workloadsdomain "github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
)

// Types de l'API des conteneurs.
type (
	Workload              = workloadsdomain.Workload
	CreateWorkloadRequest = workloadsdomain.CreateWorkloadRequest
	WorkloadResponse      = workloadsdomain.WorkloadResponse
	UpdateWorkloadRequest = workloadsdomain.UpdateWorkloadRequest
	ExtraPort             = workloadsdomain.ExtraPort
)

func (c *Client) ListWorkloads(ctx context.Context, project string) ([]Workload, error) {
	var out []Workload
	return out, c.Do(ctx, http.MethodGet, pathWorkloads+"?"+queryProjectID+"="+url.QueryEscape(project), nil, &out)
}

func (c *Client) GetWorkload(ctx context.Context, id string) (*Workload, error) {
	var out Workload
	return &out, c.Do(ctx, http.MethodGet, pathWorkloads+"/"+url.PathEscape(id), nil, &out)
}

// PullFailure : pourquoi l'image d'un conteneur ne se récupère pas.
type PullFailure struct {
	Cause    string `json:"cause"`
	Registry string `json:"registry"`
	Image    string `json:"image"`
}

// LiveStatus : état en direct d'un conteneur (sous-ensemble utile à la CLI).
type LiveStatus struct {
	PullFailure *PullFailure `json:"pull_failure,omitempty"`
}

// WorkloadLiveStatus : état lu dans le cluster.
func (c *Client) WorkloadLiveStatus(ctx context.Context, id string) (*LiveStatus, error) {
	var out LiveStatus
	return &out, c.Do(ctx, http.MethodGet, pathWorkloads+"/"+url.PathEscape(id)+"/status", nil, &out)
}

func (c *Client) CreateWorkload(ctx context.Context, req CreateWorkloadRequest) (*WorkloadResponse, error) {
	var out WorkloadResponse
	return &out, c.Do(ctx, http.MethodPost, pathWorkloads, req, &out)
}

// UpdateWorkload : nouvelle version (image, variables).
func (c *Client) UpdateWorkload(ctx context.Context, id string, req UpdateWorkloadRequest) error {
	return c.Do(ctx, http.MethodPatch, pathWorkloads+"/"+url.PathEscape(id), req, nil)
}

// WorkloadAction : stop, start, restart (corps vide).
func (c *Client) WorkloadAction(ctx context.Context, id, action string) error {
	return c.Do(ctx, http.MethodPost, pathWorkloads+"/"+url.PathEscape(id)+"/"+action, nil, nil)
}

func (c *Client) DeleteWorkload(ctx context.Context, id string) error {
	return c.Do(ctx, http.MethodDelete, pathWorkloads+"/"+url.PathEscape(id), nil, nil)
}

// LogsOptions : paramètres de GET /workloads/:id/logs.
type LogsOptions struct {
	Follow     bool
	Previous   bool
	Tail       int64
	Since      int64 // secondes
	Timestamps bool
}

// StreamLogs : copie les logs vers w jusqu'à la fin du flux (ou Ctrl-C en mode suivi).
func (c *Client) StreamLogs(ctx context.Context, id string, o LogsOptions, w io.Writer) error {
	q := url.Values{}
	q.Set("follow", strconv.FormatBool(o.Follow))
	q.Set("previous", strconv.FormatBool(o.Previous))
	q.Set("timestamps", strconv.FormatBool(o.Timestamps))
	if o.Tail > 0 {
		q.Set("tail", strconv.FormatInt(o.Tail, 10))
	}
	if o.Since > 0 {
		q.Set("since", strconv.FormatInt(o.Since, 10))
	}
	return c.Stream(ctx, pathWorkloads+"/"+url.PathEscape(id)+segLogs+"?"+q.Encode(), w)
}

// Types des variables d'un conteneur.
type (
	VariableView          = workloadsdomain.VariableView
	VariablesResponse     = workloadsdomain.VariablesResponse
	PatchVariablesRequest = workloadsdomain.PatchVariablesRequest
)

// ListVariables : variables et secrets, sans la valeur des secrets.
func (c *Client) ListVariables(ctx context.Context, id string) (*VariablesResponse, error) {
	var out VariablesResponse
	return &out, c.Do(ctx, http.MethodGet, pathWorkloads+"/"+url.PathEscape(id)+"/variables", nil, &out)
}

// PatchVariables : applique les modifications (redéploiement si une valeur change).
func (c *Client) PatchVariables(ctx context.Context, id string, req PatchVariablesRequest) (*VariablesResponse, error) {
	var out VariablesResponse
	return &out, c.Do(ctx, http.MethodPatch, pathWorkloads+"/"+url.PathEscape(id)+"/variables", req, &out)
}

// Types des domaines d'un conteneur.
type (
	WorkloadDomainView = workloadsdomain.DomainResponse
	AddDomainRequest   = workloadsdomain.AddDomainRequest
)

func workloadDomainsPath(id string) string {
	return pathWorkloads + "/" + url.PathEscape(id) + segDomains
}

// ListWorkloadDomains : domaines et enregistrements DNS à créer.
func (c *Client) ListWorkloadDomains(ctx context.Context, id string) ([]WorkloadDomainView, error) {
	var out []WorkloadDomainView
	return out, c.Do(ctx, http.MethodGet, workloadDomainsPath(id), nil, &out)
}

// AddWorkloadDomain : nouvelle demande.
func (c *Client) AddWorkloadDomain(ctx context.Context, id, host, path string) (*WorkloadDomainView, error) {
	var out WorkloadDomainView
	return &out, c.Do(ctx, http.MethodPost, workloadDomainsPath(id), AddDomainRequest{Hostname: host, Path: path}, &out)
}

// VerifyWorkloadDomain : vérifie la preuve de propriété.
func (c *Client) VerifyWorkloadDomain(ctx context.Context, id, domainID string) (*WorkloadDomainView, error) {
	var out WorkloadDomainView
	return &out, c.Do(ctx, http.MethodPost, workloadDomainsPath(id)+"/"+url.PathEscape(domainID)+segVerify, nil, &out)
}

// RemoveWorkloadDomain : retire le domaine et sa route.
func (c *Client) RemoveWorkloadDomain(ctx context.Context, id, domainID string) error {
	return c.Do(ctx, http.MethodDelete, workloadDomainsPath(id)+"/"+url.PathEscape(domainID), nil, nil)
}

// GitLinkView : dépôt GitHub lié à un conteneur.
type GitLinkView = githubdomain.LinkView

func gitLinkPath(id string) string { return pathWorkloads + "/" + url.PathEscape(id) + "/github" }

// GetGitLink : dépôt lié, dernier commit déployé, dernier build.
func (c *Client) GetGitLink(ctx context.Context, id string) (*GitLinkView, error) {
	var out GitLinkView
	return &out, c.Do(ctx, http.MethodGet, gitLinkPath(id), nil, &out)
}

// DeployGitLink : construit et déploie le dernier commit de la branche suivie.
func (c *Client) DeployGitLink(ctx context.Context, id string) (*Build, error) {
	var out Build
	return &out, c.Do(ctx, http.MethodPost, gitLinkPath(id)+"/deploy", struct{}{}, &out)
}

// WorkloadJSON : forme stable de --json (snake_case), sans les champs
// internes (Helm, spec, workflow) que l'API renvoie sous leurs noms Go.
type WorkloadJSON struct {
	ID             string       `json:"id"`
	ProjectID      string       `json:"project_id"`
	Name           string       `json:"name"`
	Kind           string       `json:"kind"`
	Image          string       `json:"image"`
	Status         string       `json:"status"`
	Phase          string       `json:"phase"`
	Replicas       int          `json:"replicas"`
	URL            string       `json:"url,omitempty"`
	Port           int          `json:"port"`
	CPULimit       string       `json:"cpu_limit"`
	MemoryLimit    string       `json:"memory_limit"`
	ServiceAccount string       `json:"service_account_id,omitempty"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at"`
	PullFailure    *PullFailure `json:"pull_failure,omitempty"`
	// ExtraPorts / InternalAddresses : ports internes supplémentaires et leur
	// adresse nom:port (jamais null).
	ExtraPorts        []ExtraPort `json:"extra_ports"`
	InternalAddresses []string    `json:"internal_addresses"`
}

// ToJSON : vue --json d'un conteneur.
func ToJSON(w Workload) WorkloadJSON {
	out := WorkloadJSON{
		ID: w.ID.String(), ProjectID: w.ProjectID.String(), Name: w.Name, Kind: w.Kind, Image: w.Image,
		Status: w.Status, Phase: w.CurrentPhase, Replicas: w.Replicas, URL: PublicURL(&w), Port: w.TargetPort,
		CPULimit: w.CPULimit, MemoryLimit: w.MemoryLimit, CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt,
		ExtraPorts: w.ExtraPorts, InternalAddresses: w.InternalAddresses,
	}
	if len(w.Spec) > 0 || out.ExtraPorts == nil {
		out.ExtraPorts = workloadsdomain.SpecExtraPorts(w.Spec)
		out.InternalAddresses = workloadsdomain.InternalAddresses(w.Name, out.ExtraPorts)
	}
	if out.InternalAddresses == nil {
		out.InternalAddresses = []string{}
	}
	if w.ServiceAccountID != nil {
		out.ServiceAccount = w.ServiceAccountID.String()
	}
	return out
}

// PublicURL : domaine personnalisé vérifié d'abord (PrimaryURL,
// calculée par l'API), sinon l'adresse de la plateforme.
func PublicURL(w *Workload) string {
	if w.PrimaryURL != "" {
		return w.PrimaryURL
	}
	return w.ExternalURL
}

// ── Ports publics (ADR 0027) ────────────────────────────────────────────

// PublicPortSpec : port du conteneur à publier (tcp ou udp).
type PublicPortSpec struct {
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
}

// PublicPortView : port publié, avec le port public attribué.
type PublicPortView struct {
	Protocol      string    `json:"protocol"`
	ContainerPort int       `json:"container_port"`
	PublicPort    int       `json:"public_port"`
	Address       string    `json:"address"`
	CreatedAt     time.Time `json:"created_at"`
}

// PublicPortsResponse : ports publiés d'un conteneur et cadre d'usage.
type PublicPortsResponse struct {
	Ports          []PublicPortView `json:"ports"`
	Host           string           `json:"host"`
	Enabled        bool             `json:"enabled"`
	MaxPerWorkload int              `json:"max_per_workload"`
	ProjectMax     int              `json:"project_max"`
	ProjectUsed    int              `json:"project_used"`
}

func workloadPublicPortsPath(id string) string {
	return pathWorkloads + "/" + url.PathEscape(id) + "/public-ports"
}

// ListPublicPorts : ports publiés du conteneur.
func (c *Client) ListPublicPorts(ctx context.Context, id string) (*PublicPortsResponse, error) {
	var out PublicPortsResponse
	return &out, c.Do(ctx, http.MethodGet, workloadPublicPortsPath(id), nil, &out)
}

// SetPublicPorts : remplace la liste publiée ; un port gardé garde son port public.
func (c *Client) SetPublicPorts(ctx context.Context, id string, ports []PublicPortSpec) (*PublicPortsResponse, error) {
	if ports == nil {
		ports = []PublicPortSpec{}
	}
	var out PublicPortsResponse
	return &out, c.Do(ctx, http.MethodPut, workloadPublicPortsPath(id), map[string]any{"ports": ports}, &out)
}
