// Package apps : routes /projects/:id/apps (ADR 0023).
package apps

import (
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"

	"github.com/thekrauss/kubemanager/internal/middleware/security"
	"github.com/thekrauss/kubemanager/internal/modules/apps/domain"
	"github.com/thekrauss/kubemanager/internal/modules/apps/service"
)

// Controller : routes /projects/:id/apps.
type Controller struct {
	Service *service.Service
}

func NewController(s *service.Service) *Controller { return &Controller{Service: s} }

// apiError : erreurs du service → statut HTTP et message stable.
func apiError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrUnknownTemplate), errors.Is(err, domain.ErrInvalidName), errors.Is(err, domain.ErrInvalidVersion),
		errors.Is(err, domain.ErrInvalidSize), errors.Is(err, domain.ErrInvalidDisk):
		return betoerrors.New(betoerrors.CodeInvalidInput, err.Error())
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrNoSetup):
		return betoerrors.New(betoerrors.CodeNotFound, err.Error())
	case errors.Is(err, domain.ErrNameTaken), errors.Is(err, domain.ErrNotReachable):
		return betoerrors.New(betoerrors.CodeConflict, err.Error())
	case errors.Is(err, domain.ErrLimitReached), errors.Is(err, domain.ErrNoCPU), errors.Is(err, domain.ErrNoMemory),
		errors.Is(err, domain.ErrNoStorage):
		return betoerrors.New(betoerrors.CodeUnprocessable, err.Error())
	case errors.Is(err, domain.ErrUnavailable):
		return betoerrors.New(betoerrors.CodeServiceUnavailable, err.Error())
	case strings.HasPrefix(err.Error(), "project is not ready"):
		return betoerrors.New(betoerrors.CodeUnprocessable, err.Error())
	}
	return err
}

func ids(project, app string) (uuid.UUID, uuid.UUID, error) {
	p, err := uuid.Parse(project)
	if err != nil {
		return uuid.Nil, uuid.Nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid project id")
	}
	if app == "" {
		return p, uuid.Nil, nil
	}
	a, err := uuid.Parse(app)
	if err != nil {
		return uuid.Nil, uuid.Nil, betoerrors.New(betoerrors.CodeNotFound, domain.ErrNotFound.Error())
	}
	return p, a, nil
}

// Templates : applications ouvertes (versions, tailles, disques).
func (h *Controller) Templates(_ *gin.Context, _ *domain.ProjectPath) (*domain.CatalogView, error) {
	return &domain.CatalogView{Templates: h.Service.Catalog()}, nil
}

// List : applications du projet.
func (h *Controller) List(c *gin.Context, in *domain.ProjectPath) (*domain.AppList, error) {
	p, _, err := ids(in.ProjectID, "")
	if err != nil {
		return nil, err
	}
	out, err := h.Service.List(c.Request.Context(), p)
	return out, apiError(err)
}

// Create : installe une application (base, conteneur web, tâche planifiée).
func (h *Controller) Create(c *gin.Context, in *domain.CreateAppRequest) (*domain.AppView, error) {
	p, _, err := ids(in.ProjectID, "")
	if err != nil {
		return nil, err
	}
	creator := ""
	if principal, ok := security.PrincipalFromContext(c); ok {
		creator = string(principal)
	}
	out, err := h.Service.Create(c.Request.Context(), p, *in, creator)
	return out, apiError(err)
}

// Get : une application et l'état de ses objets.
func (h *Controller) Get(c *gin.Context, in *domain.AppPath) (*domain.AppView, error) {
	p, a, err := ids(in.ProjectID, in.AppID)
	if err != nil {
		return nil, err
	}
	out, err := h.Service.Get(c.Request.Context(), p, a)
	return out, apiError(err)
}

// Setup : lien d'installation (jeton compris).
func (h *Controller) Setup(c *gin.Context, in *domain.AppPath) (*domain.SetupLink, error) {
	p, a, err := ids(in.ProjectID, in.AppID)
	if err != nil {
		return nil, err
	}
	out, err := h.Service.SetupLink(c.Request.Context(), p, a)
	return out, apiError(err)
}

// Delete : supprime l'application, ses conteneurs, sa base et leurs disques.
func (h *Controller) Delete(c *gin.Context, in *domain.AppPath) error {
	p, a, err := ids(in.ProjectID, in.AppID)
	if err != nil {
		return err
	}
	return apiError(h.Service.Delete(c.Request.Context(), p, a))
}
