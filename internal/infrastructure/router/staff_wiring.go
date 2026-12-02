package router

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/loopfz/gadgeto/tonic"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/auth"
	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
	"github.com/thekrauss/kubemanager/internal/modules/assistance"
	"github.com/thekrauss/kubemanager/internal/modules/staffapi"
)

// Personnel de l'exploitant (ADR 0021 §8, lot 3).

func (a *App) newStaffController() *staffapi.Controller {
	if a.DB == nil || a.IAM == nil {
		return nil
	}
	hooks := &staffHooks{app: a, sessions: &auth.Sessions{DB: a.DB}, audit: &audit.GormWriter{DB: a.DB}}
	if as := a.Controllers.Assistance; as != nil {
		hooks.assistance = as.Service
	}
	return &staffapi.Controller{DB: a.DB, Staff: &iam.StaffService{DB: a.DB, Engine: a.IAM, Hooks: hooks},
		Elevations: a.elevations(hooks)}
}

// staffAcceptPath : page de la console de l'équipe qui accepte une
// invitation ; le jeton suit dans le fragment.
const staffAcceptPath = "/admin/staff/accept"

type staffHooks struct {
	app        *App
	sessions   *auth.Sessions
	assistance *assistance.Service
	audit      *audit.GormWriter
}

func (h *staffHooks) InvitationCreated(ctx context.Context, inv iam.StaffInvitation, token string, by iam.Principal) {
	base := strings.TrimRight(h.app.staffConsoleURL(), "/")
	n := h.app.alertNotifier()
	if base == "" || n == nil {
		h.app.Logger.Warnw("staff invitation not emailed: no team console URL or no mail sender", "invitation", inv.ID)
		return
	}
	roles := make([]string, 0, len(inv.Bindings))
	for _, b := range inv.Bindings {
		roles = append(roles, iam.RoleTitle(ctx, h.app.DB, b.Role))
	}
	n.StaffInvitation(ctx, inv.Email, roles, inv.Note, h.app.principalLabel(ctx, by), base+staffAcceptPath+"#"+token)
}

func (h *staffHooks) StaffSuspended(ctx context.Context, userID uuid.UUID, by iam.Principal) error {
	var errs []error
	if h.assistance != nil {
		if _, err := h.assistance.CloseAllForStaff(ctx, userID, string(by), "suspension de la personne"); err != nil {
			errs = append(errs, err)
		}
	}
	// Toutes ses sessions : jetons délégués (Opérateur, application mobile)
	// compris, qui dérivent d'une session.
	if err := h.sessions.RevokeAll(ctx, userID, uuid.Nil, "staff_suspended"); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// ElevationActivated : e-mail aux propriétaires (sauf la personne), qui
// tient lieu d'alerte de l'équipe.
func (h *staffHooks) ElevationActivated(ctx context.Context, e iam.Elevation) {
	n := h.app.alertNotifier()
	if n == nil {
		return
	}
	who := h.app.principalLabel(ctx, iam.UserPrincipal(e.UserID))
	var self string
	_ = h.app.DB.WithContext(ctx).Raw(`SELECT email FROM users WHERE id = ?`, e.UserID).Row().Scan(&self)
	perms := make([]string, 0, len(e.Permissions))
	for _, p := range e.Permissions {
		perms = append(perms, iam.PermissionTitle(p))
	}
	link := ""
	if base := strings.TrimRight(h.app.staffConsoleURL(), "/"); base != "" {
		link = base + "/admin/staff/" + e.UserID.String()
	}
	for _, owner := range h.app.Config.IAM.Owners() {
		if strings.EqualFold(owner, self) {
			continue
		}
		n.StaffElevation(ctx, owner, who, string(e.Resource), perms, e.Reason, e.Ticket, e.ExpiresAt, link)
	}
}

func (h *staffHooks) Record(ctx context.Context, e iam.StaffEvent) {
	meta := map[string]any{"target": e.Target}
	for k, v := range e.Metadata {
		meta[k] = v
	}
	if err := h.audit.Write(ctx, &audit.Entry{Principal: string(e.Actor), Action: e.Action, Resource: string(e.Resource),
		Decision: audit.DecisionAllow, Metadata: meta}); err != nil {
		h.app.Logger.Errorw("audit write failed", "action", e.Action, "error", err)
	}
}

// elevations : service d'élévation, branché aussi sur le middleware.
func (a *App) elevations(hooks iam.ElevationHooks) *iam.ElevationService {
	svc := &iam.ElevationService{DB: a.DB, Engine: a.IAM, Hooks: hooks}
	a.Security.Middleware.SetElevation(security.ElevationConfig{Checker: svc, Mode: a.Config.IAM.OperatorElevationMode()})
	return svc
}

func addStaffRoutes(app *App) {
	r := app.Controllers.Staff
	if r == nil {
		return
	}
	g := newGuards(app)
	platform := security.PlatformResource

	staff := RootGroup.NewGroup("/admin/staff", "Admin — personnel de l'équipe").Internal()
	staff.AddRoute("", http.MethodGet, "Annuaire de l'équipe (actifs, suspendus) et invitations en attente",
		g.Perm(iam.IAMStaffList, platform), tonic.Handler(r.List, http.StatusOK))
	// Inviter et changer des rôles : la route exige le geste sur platform ;
	// le service exige en plus iam.staff.setIamPolicy sur la ressource de
	// chaque rôle donné ou retiré.
	staff.AddRoute("", http.MethodPost, "Inviter une personne avec des rôles (lien de 72 h par e-mail, rôles posés à l'acceptation)",
		g.Perm(iam.IAMStaffInvite, platform), tonic.Handler(r.Invite, http.StatusCreated))
	staff.AddRoute("/:userID", http.MethodGet, "Une personne de l'équipe et ses rôles (origine : configuration ou back-office)",
		g.Perm(iam.IAMStaffGet, platform), tonic.Handler(r.Get, http.StatusOK))
	staff.AddRoute("/:userID/bindings", http.MethodPut, "Remplacer les rôles donnés depuis le back-office (jamais les siens, jamais un propriétaire)",
		g.Perm(iam.IAMStaffSetIamPolicy, platform), tonic.Handler(r.SetBindings, http.StatusOK))
	staff.AddRoute("/:userID/suspend", http.MethodPost, "Suspendre : tous les accès de l'équipe retirés, accès d'assistance clos, sessions fermées (motif exigé)",
		g.Perm(iam.IAMStaffSuspend, platform), tonic.Handler(r.Suspend, http.StatusOK))
	staff.AddRoute("/invitations/:invitationID", http.MethodDelete, "Retirer une invitation en attente",
		g.Perm(iam.IAMStaffInvite, platform), tonic.Handler(r.RevokeInvitation, http.StatusNoContent))
	// La personne invitée n'a encore aucun droit : sa session et un second
	// facteur récent suffisent ; le service vérifie l'adresse.
	staff.AddRoute("/invitations/accept", http.MethodPost, "Accepter une invitation reçue par e-mail (compte de cette adresse, second facteur récent)",
		g.PersonWithRecentMFA(), tonic.Handler(r.Accept, http.StatusOK))

	roles := RootGroup.NewGroup("/admin/operator-roles", "Admin — rôles de l'équipe").Internal()
	roles.AddRoute("", http.MethodGet, "Rôles de l'équipe (métier, par service, système) et ce que chacun permet, avec ses garde-fous",
		g.Perm(iam.IAMOperatorRolesList, platform), tonic.Handler(r.Roles, http.StatusOK))

	// Élévation (ADR 0021 §7.1) : la personne elle-même, jamais l'agent
	// (Authenticated refuse les jetons délégués) ; activer exige un second
	// facteur récent.
	elev := RootGroup.NewGroup("/admin/elevations", "Admin — élévation temporaire de l'équipe").Internal()
	elev.AddRoute("", http.MethodGet, "Mon accès : permissions activables par ressource, élévations en cours et récentes",
		Authenticated(), tonic.Handler(r.MyAccess, http.StatusOK))
	elev.AddRoute("", http.MethodPost, "Activer une élévation (15 min, 1 h ou 4 h, motif exigé, second facteur récent) ; remplace celle en cours sur la même ressource",
		g.PersonWithRecentMFA(), tonic.Handler(r.Activate, http.StatusCreated))
	elev.AddRoute("/:elevationID/release", http.MethodPost, "Rendre son élévation avant le terme",
		Authenticated(), tonic.Handler(r.Release, http.StatusOK))

	logs := RootGroup.NewGroup("/admin/auditLogs", "Admin — journal d'audit de la plateforme").Internal()
	logs.AddRoute("", http.MethodGet, "Journal d'audit d'une ressource et de ses descendantes : platform pour les actions de l'équipe, ou une ressource d'un client",
		g.Perm(iam.LoggingPlatformAuditLogsRead, platform), tonic.Handler(r.AuditLogs, http.StatusOK))
}
