package staffapi

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
)

// Élévation temporaire (ADR 0021 §7.1, lot 5) : page « Mon accès » de la
// personne connectée. Rien ici ne vise une autre personne.

func me(c *gin.Context) (uuid.UUID, error) {
	id, ok := security.InternalUserID(c)
	if !ok {
		return uuid.Nil, iam.ErrInvalidPrincipal
	}
	return id, nil
}

// MyAccess : éligibilités, élévations en cours et récentes.
func (ctrl *Controller) MyAccess(c *gin.Context) (*iam.MyAccess, error) {
	id, err := me(c)
	if err != nil {
		return nil, err
	}
	out, err := ctrl.Elevations.Mine(c.Request.Context(), id)
	return &out, err
}

type ActivateElevationInput struct {
	Resource        string `json:"resource" binding:"required" description:"Ressource de l'exploitant où la personne a un rôle (platform, platform/regions/{code}, platform/clusters/{id})"`
	DurationMinutes int    `json:"duration_minutes" description:"15, 60 ou 240 (60 par défaut)"`
	Reason          string `json:"reason" binding:"required" description:"Motif, 10 à 300 caractères"`
	Ticket          string `json:"ticket" description:"Lien du ticket ou de l'incident (http ou https)"`
}

// Activate : élévation sur une ressource ; remplace celle en cours sur la
// même ressource. Second facteur récent exigé par la route.
func (ctrl *Controller) Activate(c *gin.Context, in *ActivateElevationInput) (*iam.Elevation, error) {
	id, err := me(c)
	if err != nil {
		return nil, err
	}
	e, err := ctrl.Elevations.Activate(c.Request.Context(), id, iam.ActivateInput{
		Resource: iam.ResourceName(in.Resource), Duration: time.Duration(in.DurationMinutes) * time.Minute,
		Reason: in.Reason, Ticket: in.Ticket})
	return &e, err
}

type ElevationPath struct {
	ElevationID string `path:"elevationID" validate:"uuid"`
}

// Release : rendre son élévation avant le terme.
func (ctrl *Controller) Release(c *gin.Context, in *ElevationPath) (*iam.Elevation, error) {
	id, err := me(c)
	if err != nil {
		return nil, err
	}
	e, err := ctrl.Elevations.Release(c.Request.Context(), id, uuid.MustParse(in.ElevationID))
	return &e, err
}
