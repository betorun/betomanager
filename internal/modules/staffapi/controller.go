// Package staffapi : personnel de l'exploitant (ADR 0021 §8, lot 3) —
// annuaire, invitations, rôles, suspension — et catalogue des rôles de
// l'équipe. Les règles sont dans iam.StaffService ; ici, le transport.
package staffapi

import (
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
)

// Controller : routes /admin/staff, /admin/operator-roles, /admin/auditLogs,
// /admin/elevations, /admin/approvals, /admin/teams, /admin/access-reviews.
type Controller struct {
	Staff      *iam.StaffService
	Elevations *iam.ElevationService
	Approvals  *iam.ApprovalService
	Teams      *iam.TeamService
	Reviews    *iam.AccessReviewService
	// CustomRoles : rôles sur mesure (lot 8) ; nil : catalogue prédéfini seul.
	CustomRoles *iam.CustomOperatorRoleService
	DB          *gorm.DB
}

func caller(c *gin.Context) (iam.Principal, error) {
	p, ok := security.PrincipalFromContext(c)
	if !ok {
		return "", iam.ErrInvalidPrincipal
	}
	return p, nil
}

// ── Annuaire ─────────────────────────────────────────────────────────────

type StaffList struct {
	Members     []iam.StaffMember     `json:"members"`
	Invitations []iam.StaffInvitation `json:"invitations"`
}

func (ctrl *Controller) List(c *gin.Context) (*StaffList, error) {
	m, inv, err := ctrl.Staff.List(c.Request.Context())
	if err != nil {
		return nil, err
	}
	return &StaffList{Members: m, Invitations: inv}, nil
}

type StaffPath struct {
	UserID string `path:"userID" validate:"uuid"`
}

func (ctrl *Controller) Get(c *gin.Context, in *StaffPath) (*iam.StaffMember, error) {
	m, err := ctrl.Staff.Get(c.Request.Context(), uuid.MustParse(in.UserID))
	return &m, err
}

// ── Invitations ──────────────────────────────────────────────────────────

type InviteInput struct {
	Email    string             `json:"email" binding:"required" description:"Adresse du compte Bisorun de la personne (elle le crée si besoin)"`
	Bindings []iam.StaffBinding `json:"bindings" binding:"required" description:"Rôles proposés, posés à l'acceptation (au moins un, 50 au plus)"`
	Note     string             `json:"note" description:"Mot d'accueil repris dans l'e-mail (500 caractères au plus)"`
}

func (ctrl *Controller) Invite(c *gin.Context, in *InviteInput) (*iam.StaffInvitation, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	inv, err := ctrl.Staff.Invite(c.Request.Context(), p, in.Email, in.Bindings, in.Note)
	return &inv, err
}

type InvitationPath struct {
	InvitationID string `path:"invitationID" validate:"uuid"`
}

func (ctrl *Controller) RevokeInvitation(c *gin.Context, in *InvitationPath) error {
	p, err := caller(c)
	if err != nil {
		return err
	}
	return ctrl.Staff.RevokeInvitation(c.Request.Context(), p, uuid.MustParse(in.InvitationID))
}

type AcceptInput struct {
	Token string `json:"token" binding:"required" description:"Jeton du lien reçu par e-mail"`
}

func (ctrl *Controller) Accept(c *gin.Context, in *AcceptInput) (*iam.StaffMember, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	kind, id, err := p.Parse()
	if err != nil || kind != iam.KindUser {
		return nil, iam.ErrInvitationInvalid
	}
	m, err := ctrl.Staff.Accept(c.Request.Context(), id, in.Token)
	return &m, err
}

// ── Rôles et suspension ──────────────────────────────────────────────────

type SetBindingsInput struct {
	UserID   string             `path:"userID" validate:"uuid"`
	Bindings []iam.StaffBinding `json:"bindings" description:"Rôles donnés depuis le back-office, en entier (ceux de la configuration ne changent pas)"`
}

func (ctrl *Controller) SetBindings(c *gin.Context, in *SetBindingsInput) (*iam.StaffMember, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	m, err := ctrl.Staff.SetBindings(c.Request.Context(), p, uuid.MustParse(in.UserID), in.Bindings)
	return &m, err
}

type SuspendInput struct {
	UserID string `path:"userID" validate:"uuid"`
	Reason string `json:"reason" binding:"required" description:"Motif, 10 à 500 caractères (gardé au journal)"`
}

func (ctrl *Controller) Suspend(c *gin.Context, in *SuspendInput) (*iam.StaffMember, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	m, err := ctrl.Staff.Suspend(c.Request.Context(), p, uuid.MustParse(in.UserID), in.Reason)
	return &m, err
}

// ── Catalogue des rôles ──────────────────────────────────────────────────

// PermissionView : une permission et ses garde-fous, en clair.
type PermissionView struct {
	Name         string `json:"name"`
	Title        string `json:"title"`
	Service      string `json:"service"`
	Sensitive    bool   `json:"sensitive"`
	Irreversible bool   `json:"irreversible"`
	// Guard : none, elevation, approval, approval_above (appliqués aux lots 5 et 6).
	Guard string `json:"guard"`
	// DataAccess : none, metadata, content.
	DataAccess string `json:"data_access"`
}

// RoleView : un rôle de l'exploitant et ce qu'il permet.
type RoleView struct {
	Name        string           `json:"name"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
	Kind        string           `json:"kind" description:"business, service, system ou custom (sur mesure)"`
	Service     string           `json:"service,omitempty" description:"Service d'un rôle par service"`
	Assignable  bool             `json:"assignable" description:"Peut être donné depuis le back-office"`
	Permissions []PermissionView `json:"permissions"`
	// Champs d'un rôle sur mesure (kind custom).
	RoleID    string     `json:"role_id,omitempty"`
	Etag      string     `json:"etag,omitempty" description:"À renvoyer pour modifier (PATCH)"`
	Holders   *int       `json:"holders,omitempty" description:"Personnes et équipes qui portent ce rôle"`
	CreatedBy string     `json:"created_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// ServiceView : un service du plan exploitant.
type ServiceView struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

type RolesCatalog struct {
	Roles    []RoleView    `json:"roles"`
	Services []ServiceView `json:"services"`
	// CustomPermissions : permissions qu'un rôle sur mesure peut contenir.
	CustomPermissions []PermissionView `json:"custom_permissions"`
}

func permissionView(p iam.Permission) PermissionView {
	info, _ := iam.Info(p)
	return PermissionView{Name: string(p), Title: info.Title, Service: p.Service(),
		Sensitive: info.Sensitive, Irreversible: info.Irreversible, Guard: guardNames[info.Guard],
		DataAccess: dataNames[info.DataAccess]}
}

var guardNames = map[iam.Guard]string{iam.GuardNone: "none", iam.GuardElevation: "elevation",
	iam.GuardApproval: "approval", iam.GuardApprovalAbove: "approval_above", iam.GuardApprovalIf: "approval_if"}
var dataNames = map[iam.DataAccess]string{iam.DataAccessNone: "none", iam.DataAccessMetadata: "metadata",
	iam.DataAccessContent: "content"}

func (ctrl *Controller) Roles(c *gin.Context) (*RolesCatalog, error) {
	out := &RolesCatalog{}
	services := map[string]bool{}
	for _, r := range iam.OperatorRoles() {
		kind := iam.OperatorRoleKindOf(r.Name)
		v := RoleView{Name: r.Name, Title: r.Title, Description: r.Description, Kind: string(kind),
			Assignable: iam.StaffAssignable(r.Name), Permissions: make([]PermissionView, 0, len(r.Permissions))}
		for _, p := range r.Permissions {
			v.Permissions = append(v.Permissions, permissionView(p))
			services[p.Service()] = true
		}
		if kind == iam.OperatorRoleService && len(r.Permissions) > 0 {
			v.Service = r.Permissions[0].Service()
		}
		out.Roles = append(out.Roles, v)
	}
	if ctrl.CustomRoles != nil {
		custom, err := ctrl.CustomRoles.List(c.Request.Context())
		if err != nil {
			return nil, err
		}
		for _, r := range custom {
			out.Roles = append(out.Roles, customRoleView(r))
		}
	}
	out.CustomPermissions = []PermissionView{}
	for _, p := range iam.AllPermissions() {
		if iam.OperatorCustomRoleAllowed(p) {
			out.CustomPermissions = append(out.CustomPermissions, permissionView(p))
			services[p.Service()] = true
		}
	}
	for svc := range services {
		out.Services = append(out.Services, ServiceView{Name: svc, Title: iam.OperatorServiceTitle(svc)})
	}
	sortServices(out.Services)
	return out, nil
}

// ── Journal de la plateforme ─────────────────────────────────────────────

type AuditLogsRequest struct {
	Resource string `query:"resource" binding:"required" description:"platform (actions de l'équipe), une ressource de l'exploitant, ou celle d'un client"`
	BeforeID int64  `query:"before_id" description:"Curseur : entrées plus anciennes que cet id"`
	Limit    int    `query:"limit" description:"1 à 200 (défaut 50)"`
}

type AuditLogsResponse struct {
	Entries      []audit.Entry `json:"entries"`
	NextBeforeID int64         `json:"next_before_id,omitempty"`
}

func (ctrl *Controller) AuditLogs(c *gin.Context, in *AuditLogsRequest) (*AuditLogsResponse, error) {
	r := iam.ResourceName(in.Resource)
	if err := r.Validate(); err != nil {
		return nil, err
	}
	entries, err := audit.List(c.Request.Context(), ctrl.DB, audit.Query{Resource: string(r), BeforeID: in.BeforeID, Limit: in.Limit})
	if err != nil {
		return nil, err
	}
	resp := &AuditLogsResponse{Entries: entries}
	limit := in.Limit
	if limit <= 0 || limit > audit.MaxPageSize {
		limit = audit.DefaultPageSize
	}
	if len(entries) == limit {
		resp.NextBeforeID = entries[len(entries)-1].ID
	}
	return resp, nil
}

func sortServices(list []ServiceView) {
	sort.Slice(list, func(i, j int) bool { return list[i].Title < list[j].Title })
}
