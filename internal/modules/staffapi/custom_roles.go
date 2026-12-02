package staffapi

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Rôles sur mesure de l'exploitant (ADR 0021 §6, lot 8) et attributs du
// personnel (§9). Les règles sont dans iam.CustomOperatorRoleService et
// iam.StaffService.

func customRoleView(r iam.OperatorCustomRole) RoleView {
	v := RoleView{Name: r.Name, Title: r.Title, Description: r.Description, Kind: "custom", Assignable: true,
		Permissions: make([]PermissionView, 0, len(r.Permissions)), RoleID: r.RoleID, Etag: r.Etag,
		CreatedBy: r.CreatedBy}
	holders, at := r.Holders, r.UpdatedAt
	v.Holders, v.UpdatedAt = &holders, &at
	for _, p := range r.Permissions {
		v.Permissions = append(v.Permissions, permissionView(iam.Permission(p)))
	}
	return v
}

type CreateOperatorRoleInput struct {
	RoleID string `json:"role_id" binding:"required" description:"Identifiant : 3 à 63 caractères, minuscules, chiffres et tirets, commençant par une lettre (donne platform/roles/{role_id})"`
	iam.CustomRoleInput
}

func (ctrl *Controller) CreateOperatorRole(c *gin.Context, in *CreateOperatorRoleInput) (*RoleView, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	r, err := ctrl.CustomRoles.Create(c.Request.Context(), p, in.RoleID, in.CustomRoleInput)
	if err != nil {
		return nil, err
	}
	v := customRoleView(r)
	return &v, nil
}

type UpdateOperatorRoleInput struct {
	RoleID string `path:"roleID" binding:"required"`
	Etag   string `json:"etag" binding:"required" description:"Etag lu (GET /admin/operator-roles) : refus si le rôle a changé depuis"`
	iam.CustomRoleInput
}

func (ctrl *Controller) UpdateOperatorRole(c *gin.Context, in *UpdateOperatorRoleInput) (*RoleView, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	r, err := ctrl.CustomRoles.Update(c.Request.Context(), p, in.RoleID, in.Etag, in.CustomRoleInput)
	if err != nil {
		return nil, err
	}
	v := customRoleView(r)
	return &v, nil
}

type OperatorRolePath struct {
	RoleID string `path:"roleID" binding:"required"`
}

func (ctrl *Controller) DeleteOperatorRole(c *gin.Context, in *OperatorRolePath) error {
	p, err := caller(c)
	if err != nil {
		return err
	}
	return ctrl.CustomRoles.Delete(c.Request.Context(), p, in.RoleID)
}

type SetAttributesInput struct {
	UserID     string   `path:"userID" validate:"uuid"`
	Location   string   `json:"location" description:"Pays de résidence, code ISO à deux lettres (ex. SN) ; vide : inconnu (refusé par les organisations qui limitent les pays)"`
	Clearances []string `json:"clearances" description:"Habilitations (20 au plus, minuscules, chiffres, . _ -), en entier"`
}

func (ctrl *Controller) SetAttributes(c *gin.Context, in *SetAttributesInput) (*iam.StaffMember, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	m, err := ctrl.Staff.SetAttributes(c.Request.Context(), p, uuid.MustParse(in.UserID), in.Location, in.Clearances)
	return &m, err
}
