package staffapi

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Équipes de l'exploitant (ADR 0021 §8, lot 7). Les règles sont dans
// iam.TeamService.

type TeamList struct {
	Teams []iam.Team `json:"teams"`
}

func (ctrl *Controller) ListTeams(c *gin.Context) (*TeamList, error) {
	out, err := ctrl.Teams.List(c.Request.Context())
	return &TeamList{Teams: out}, err
}

type TeamPath struct {
	TeamID uuid.UUID `path:"teamID" binding:"required"`
}

func (ctrl *Controller) GetTeam(c *gin.Context, in *TeamPath) (*iam.Team, error) {
	t, err := ctrl.Teams.Get(c.Request.Context(), in.TeamID)
	return &t, err
}

type CreateTeamInput struct {
	TeamID      string `json:"team_id" binding:"required" description:"Identifiant (3 à 63 caractères : minuscules, chiffres, tirets), ex. sre-dakar"`
	DisplayName string `json:"display_name" binding:"required" description:"Nom affiché (100 caractères au plus)"`
	Description string `json:"description" description:"À quoi sert l'équipe (500 caractères au plus)"`
}

func (ctrl *Controller) CreateTeam(c *gin.Context, in *CreateTeamInput) (*iam.Team, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	t, err := ctrl.Teams.Create(c.Request.Context(), p, iam.TeamInput{TeamID: in.TeamID, DisplayName: in.DisplayName,
		Description: in.Description})
	return &t, err
}

type UpdateTeamInput struct {
	TeamID      uuid.UUID `path:"teamID" binding:"required"`
	DisplayName string    `json:"display_name" binding:"required" description:"Nom affiché (100 caractères au plus)"`
	Description string    `json:"description" description:"À quoi sert l'équipe (500 caractères au plus)"`
}

func (ctrl *Controller) UpdateTeam(c *gin.Context, in *UpdateTeamInput) (*iam.Team, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	t, err := ctrl.Teams.Update(c.Request.Context(), p, in.TeamID, in.DisplayName, in.Description)
	return &t, err
}

func (ctrl *Controller) DeleteTeam(c *gin.Context, in *TeamPath) error {
	p, err := caller(c)
	if err != nil {
		return err
	}
	return ctrl.Teams.Delete(c.Request.Context(), p, in.TeamID)
}

type SetTeamMembersInput struct {
	TeamID  uuid.UUID   `path:"teamID" binding:"required"`
	Members []uuid.UUID `json:"members" description:"Personnes de l'équipe Bisorun (user_id), en entier ; 200 au plus"`
}

func (ctrl *Controller) SetTeamMembers(c *gin.Context, in *SetTeamMembersInput) (*iam.Team, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	t, err := ctrl.Teams.SetMembers(c.Request.Context(), p, in.TeamID, in.Members)
	return &t, err
}

type SetTeamBindingsInput struct {
	TeamID   uuid.UUID          `path:"teamID" binding:"required"`
	Bindings []iam.StaffBinding `json:"bindings" description:"Rôles de l'équipe, en entier (50 au plus)"`
}

func (ctrl *Controller) SetTeamBindings(c *gin.Context, in *SetTeamBindingsInput) (*iam.Team, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	t, err := ctrl.Teams.SetBindings(c.Request.Context(), p, in.TeamID, in.Bindings)
	return &t, err
}
