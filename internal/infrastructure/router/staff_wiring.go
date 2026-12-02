package router

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/loopfz/gadgeto/tonic"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/auth"
	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
	alertsSvc "github.com/thekrauss/kubemanager/internal/modules/alerts/service"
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
		Elevations: a.elevations(hooks), Approvals: a.approvals(hooks),
		Teams:       &iam.TeamService{DB: a.DB, Engine: a.IAM, Hooks: hooks},
		CustomRoles: &iam.CustomOperatorRoleService{DB: a.DB, Engine: a.IAM, Hooks: hooks},
		Reviews: &iam.AccessReviewService{DB: a.DB, Engine: a.IAM, Hooks: hooks,
			Enforce: a.Config.IAM.OperatorAccessReviewMode() == configs.OperatorMFAEnforce}}
}

// startAccessReviews : rappels et échéances de la revue des accès (ADR 0021
// §7.4), toutes les heures, dans le processus API (une seule instance).
func (a *App) startAccessReviews(ctx context.Context) {
	if a.Controllers == nil || a.Controllers.Staff == nil || a.Controllers.Staff.Reviews == nil {
		return
	}
	svc := a.Controllers.Staff.Reviews
	a.goWith(ctx, "access-reviews", func(ctx context.Context) {
		svc.Run(ctx, iam.AccessReviewSweepEvery, func(err error) {
			a.Logger.Errorw("access review sweep failed", "error", err)
		})
	})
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

// approvalThresholds : seuils des gestes « 2> » (crédit, ajustement), en
// unités de la monnaie du compte (ADR 0021 §7.2).
var approvalThresholds = map[string]int64{"XAF": 50_000, "XOF": 50_000}

// approvals : service de validation à deux, branché aussi sur le middleware.
func (a *App) approvals(hooks iam.ApprovalHooks) *iam.ApprovalService {
	svc := &iam.ApprovalService{DB: a.DB, Engine: a.IAM, Hooks: hooks, AllowSoloBreakglass: a.Config.IAM.AllowSoloBreakglass}
	a.Security.Middleware.SetApproval(security.ApprovalConfig{Gate: svc, Mode: a.Config.IAM.OperatorApprovalMode(),
		Amount: a.approvalAmount, Thresholds: approvalThresholds, APIPrefix: PathAPIRoot,
		Conditional: a.approvalConditional})
	return svc
}

// approvalConditional : un geste « 2? » n'exige la validation à deux que
// s'il donne un rôle qui porte lui-même un geste à validation (inviter,
// changer les rôles ou les membres d'une équipe, ADR 0021 §5), ou s'il
// change le pays de résidence d'une personne (§9). Retirer ne l'exige pas.
// Chaque route ne lit que son champ, décodé comme le handler ; un corps
// illisible exige la validation (échec fermé : jamais « non » faute de lire).
func (a *App) approvalConditional(c *gin.Context, _ iam.Permission, body []byte) (bool, error) {
	ctx := c.Request.Context()
	path, method := c.FullPath(), c.Request.Method
	param := func(name string) (uuid.UUID, bool) {
		id, err := uuid.Parse(c.Param(name))
		return id, err == nil
	}
	switch {
	case method == http.MethodPost && strings.HasSuffix(path, "/admin/staff"):
		var in struct {
			Bindings []iam.StaffBinding `json:"bindings"`
		}
		if !decodeLikeHandler(body, &in) {
			return true, nil
		}
		return iam.GrantNeedsApproval(ctx, a.DB, "", in.Bindings)
	case method == http.MethodPut && strings.HasSuffix(path, "/admin/staff/:userID/bindings"),
		method == http.MethodPut && strings.HasSuffix(path, "/admin/teams/:teamID/bindings"):
		var in struct {
			Bindings []iam.StaffBinding `json:"bindings"`
		}
		if !decodeLikeHandler(body, &in) {
			return true, nil
		}
		if id, ok := param("userID"); ok {
			return iam.GrantNeedsApproval(ctx, a.DB, iam.UserPrincipal(id), in.Bindings)
		}
		if id, ok := param("teamID"); ok {
			return iam.GrantNeedsApproval(ctx, a.DB, iam.GroupPrincipal(id), in.Bindings)
		}
		return true, nil
	case method == http.MethodPut && strings.HasSuffix(path, "/admin/teams/:teamID/members"):
		var in struct {
			Members []uuid.UUID `json:"members"`
		}
		id, ok := param("teamID")
		if !ok || !decodeLikeHandler(body, &in) {
			return true, nil
		}
		return iam.TeamMembersNeedApproval(ctx, a.DB, id, in.Members)
	case method == http.MethodPut && strings.HasSuffix(path, "/admin/staff/:userID/attributes"):
		var in struct {
			Location string `json:"location"`
		}
		id, ok := param("userID")
		if !ok || !decodeLikeHandler(body, &in) {
			return true, nil
		}
		return iam.LocationChangeNeedsApproval(ctx, a.DB, id, in.Location)
	}
	return false, nil
}

// decodeLikeHandler : décodage du corps comme gin (encoding/json, première
// valeur) ; faux si le corps est illisible, ou s'il porte autre chose après
// la première valeur (le handler l'ignorerait).
func decodeLikeHandler(body []byte, v any) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(v); err != nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}

// approvalAmount : montant d'un crédit ou d'un ajustement (champ amount du
// corps, en valeur absolue) et monnaie du compte de l'organisation (:id).
func (a *App) approvalAmount(c *gin.Context, _ iam.Permission, body []byte) (int64, string, bool) {
	var in struct {
		Amount *int64 `json:"amount"`
	}
	if err := json.Unmarshal(body, &in); err != nil || in.Amount == nil {
		return 0, "", false
	}
	org, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return 0, "", false
	}
	var currency string
	if err := a.DB.WithContext(c.Request.Context()).Raw(`SELECT currency FROM billing_accounts WHERE organization_id = ?`, org).
		Row().Scan(&currency); err != nil {
		return 0, "", false
	}
	amount := *in.Amount
	if amount < 0 {
		amount = -amount
	}
	return amount, currency, true
}

// ApprovalRequested : e-mail aux personnes qui peuvent approuver.
func (h *staffHooks) ApprovalRequested(ctx context.Context, ap iam.Approval, approvers []uuid.UUID) {
	n := h.app.alertNotifier()
	if n == nil {
		return
	}
	who := h.app.principalLabel(ctx, iam.UserPrincipal(ap.RequesterID))
	link := h.approvalsLink()
	for _, id := range approvers {
		var email string
		if err := h.app.DB.WithContext(ctx).Raw(`SELECT email FROM users WHERE id = ?`, id).Row().Scan(&email); err != nil || email == "" {
			continue
		}
		n.StaffApprovalRequested(ctx, email, who, ap.Title, string(ap.Resource), ap.Reason, ap.Amount, ap.Currency, ap.ExpiresAt, link)
	}
}

// ApprovalDecided : e-mail à la personne qui a demandé.
func (h *staffHooks) ApprovalDecided(ctx context.Context, ap iam.Approval) {
	n := h.app.alertNotifier()
	if n == nil {
		return
	}
	var email string
	if err := h.app.DB.WithContext(ctx).Raw(`SELECT email FROM users WHERE id = ?`, ap.RequesterID).Row().Scan(&email); err != nil || email == "" {
		return
	}
	by := ""
	if ap.DecidedByID != nil {
		by = h.app.principalLabel(ctx, iam.UserPrincipal(*ap.DecidedByID))
	}
	n.StaffApprovalDecided(ctx, email, ap.Title, ap.State == iam.ApprovalApproved, by, ap.DecisionNote, ap.ExpiresAt, h.approvalsLink())
}

// ── Revue des accès ──────────────────────────────────────────────────────

func (h *staffHooks) reviewItem(ctx context.Context, v iam.AccessReview) alertsSvc.StaffReviewItem {
	who := v.Label
	if who == "" {
		who = h.app.principalLabel(ctx, v.Principal)
	}
	return alertsSvc.StaffReviewItem{Who: who, Role: v.RoleTitle, Resource: string(v.Resource), Due: v.DueAt, Dormant: v.Dormant}
}

func (h *staffHooks) emailOf(ctx context.Context, id uuid.UUID) string {
	var email string
	if err := h.app.DB.WithContext(ctx).Raw(`SELECT email FROM users WHERE id = ?`, id).Row().Scan(&email); err != nil {
		return ""
	}
	return email
}

// ReviewsDue : la liste, à chaque responsable de la revue, sans ses propres
// accès (il ne peut pas les confirmer).
func (h *staffHooks) ReviewsDue(ctx context.Context, reviewers []uuid.UUID, items []iam.AccessReview) {
	n := h.app.alertNotifier()
	if n == nil {
		return
	}
	link := h.staffLink("/admin/access-reviews")
	for _, id := range reviewers {
		email := h.emailOf(ctx, id)
		if email == "" {
			continue
		}
		var list []alertsSvc.StaffReviewItem
		for _, v := range items {
			if slices.Contains(v.Members, id) {
				continue
			}
			list = append(list, h.reviewItem(ctx, v))
		}
		n.StaffReviewsDue(ctx, email, list, link)
	}
}

// AccessLapsed : aux responsables de la revue et aux personnes concernées.
func (h *staffHooks) AccessLapsed(ctx context.Context, v iam.AccessReview, reviewers []uuid.UUID, removed bool) {
	n := h.app.alertNotifier()
	if n == nil {
		return
	}
	item := h.reviewItem(ctx, v)
	link := h.staffLink("/admin/access-reviews")
	seen := map[uuid.UUID]bool{}
	for _, id := range append(append([]uuid.UUID{}, reviewers...), v.Members...) {
		if seen[id] {
			continue
		}
		seen[id] = true
		if email := h.emailOf(ctx, id); email != "" {
			n.StaffAccessLapsed(ctx, email, item, removed, link)
		}
	}
}

// AccessRevoked : aux personnes qui perdent l'accès.
func (h *staffHooks) AccessRevoked(ctx context.Context, v iam.AccessReview, by iam.Principal, note string) {
	n := h.app.alertNotifier()
	if n == nil {
		return
	}
	who := h.app.principalLabel(ctx, by)
	link := h.staffLink("/admin/access")
	for _, id := range v.Members {
		if email := h.emailOf(ctx, id); email != "" {
			n.StaffAccessRevoked(ctx, email, v.RoleTitle, string(v.Resource), who, note, link)
		}
	}
}

func (h *staffHooks) staffLink(path string) string {
	if base := strings.TrimRight(h.app.staffConsoleURL(), "/"); base != "" {
		return base + path
	}
	return ""
}

func (h *staffHooks) approvalsLink() string {
	if base := strings.TrimRight(h.app.staffConsoleURL(), "/"); base != "" {
		return base + "/admin/approvals"
	}
	return ""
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
	// Attributs (ADR 0021 §9) : pays de résidence, contrôlé par les
	// organisations qui limitent les pays de l'équipe, et habilitations.
	staff.AddRoute("/:userID/attributes", http.MethodPut, "Pays de résidence et habilitations d'une personne (jamais les siens)",
		g.Perm(iam.IAMStaffSetIamPolicy, platform), tonic.Handler(r.SetAttributes, http.StatusOK))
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
	// Rôles sur mesure (ADR 0021 §6) : validation à deux (garde des
	// permissions) ; le service exige de détenir chaque permission ajoutée.
	roles.AddRoute("", http.MethodPost, "Créer un rôle sur mesure platform/roles/{id} (permissions de l'exploitant, jamais celles qui gèrent les accès)",
		g.Perm(iam.IAMOperatorRolesCreate, platform), tonic.Handler(r.CreateOperatorRole, http.StatusCreated))
	roles.AddRoute("/:roleID", http.MethodPatch, "Modifier un rôle sur mesure (etag exigé) : vaut aussitôt pour tous ses titulaires",
		g.Perm(iam.IAMOperatorRolesUpdate, platform), tonic.Handler(r.UpdateOperatorRole, http.StatusOK))
	roles.AddRoute("/:roleID", http.MethodDelete, "Supprimer un rôle sur mesure : retiré à tous ses titulaires",
		g.Perm(iam.IAMOperatorRolesDelete, platform), tonic.Handler(r.DeleteOperatorRole, http.StatusNoContent))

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

	// Validation à deux (ADR 0021 §7.2) : décider exige le geste lui-même
	// sur la même ressource (vérifié par le service) et un second facteur
	// récent (permission sensible).
	appr := RootGroup.NewGroup("/admin/approvals", "Admin — validation à deux de l'équipe").Internal()
	appr.AddRoute("", http.MethodGet, "Demandes de validation à deux de l'équipe, avec ce que la personne qui lit peut décider",
		g.Perm(iam.IAMApprovalsList, platform), tonic.Handler(r.ListApprovals, http.StatusOK))
	appr.AddRoute("/mine", http.MethodGet, "Mes demandes de validation à deux",
		Authenticated(), tonic.Handler(r.MyApprovals, http.StatusOK))
	appr.AddRoute("/:approvalID/approve", http.MethodPost, "Approuver la demande d'une autre personne (geste détenu sur la même ressource, second facteur récent)",
		g.Perm(iam.IAMApprovalsApprove, platform), tonic.Handler(r.ApproveApproval, http.StatusOK))
	appr.AddRoute("/:approvalID/reject", http.MethodPost, "Refuser la demande d'une autre personne",
		g.Perm(iam.IAMApprovalsApprove, platform), tonic.Handler(r.RejectApproval, http.StatusOK))
	appr.AddRoute("/:approvalID/cancel", http.MethodPost, "Retirer sa propre demande (en attente ou approuvée, pas encore exécutée)",
		Authenticated(), tonic.Handler(r.CancelApproval, http.StatusOK))

	// Équipes (ADR 0021 §8) : lire avec l'annuaire ; composer exige
	// iam.staff.setIamPolicy, sur platform pour la route, et sur chaque
	// ressource des rôles concernés pour le service.
	teams := RootGroup.NewGroup("/admin/teams", "Admin — équipes de l'équipe Bisorun").Internal()
	teams.AddRoute("", http.MethodGet, "Équipes, leurs membres et leurs rôles",
		g.Perm(iam.IAMStaffList, platform), tonic.Handler(r.ListTeams, http.StatusOK))
	teams.AddRoute("", http.MethodPost, "Créer une équipe vide (sans rôle, elle ne donne rien)",
		g.Perm(iam.IAMStaffSetIamPolicy, platform), tonic.Handler(r.CreateTeam, http.StatusCreated))
	teams.AddRoute("/:teamID", http.MethodGet, "Une équipe, ses membres et ses rôles",
		g.Perm(iam.IAMStaffGet, platform), tonic.Handler(r.GetTeam, http.StatusOK))
	teams.AddRoute("/:teamID", http.MethodPatch, "Renommer une équipe ou changer sa description",
		g.Perm(iam.IAMStaffSetIamPolicy, platform), tonic.Handler(r.UpdateTeam, http.StatusOK))
	teams.AddRoute("/:teamID", http.MethodDelete, "Supprimer une équipe : ses rôles et ses membres sont retirés (jamais une équipe dont on est membre)",
		g.Perm(iam.IAMStaffSetIamPolicy, platform), tonic.Handler(r.DeleteTeam, http.StatusNoContent))
	teams.AddRoute("/:teamID/members", http.MethodPut, "Remplacer les membres (personnes actives ; jamais soi-même)",
		g.Perm(iam.IAMStaffSetIamPolicy, platform), tonic.Handler(r.SetTeamMembers, http.StatusOK))
	teams.AddRoute("/:teamID/bindings", http.MethodPut, "Remplacer les rôles de l'équipe (jamais ceux d'une équipe dont on est membre)",
		g.Perm(iam.IAMStaffSetIamPolicy, platform), tonic.Handler(r.SetTeamBindings, http.StatusOK))

	// Revue des accès (ADR 0021 §7.4) : décider exige le geste sur la
	// ressource de l'accès (vérifié par le service) et un second facteur
	// récent (permission sensible) ; jamais ses propres accès.
	reviews := RootGroup.NewGroup("/admin/access-reviews", "Admin — revue des accès de l'équipe").Internal()
	reviews.AddRoute("", http.MethodGet, "Accès soumis à la revue (90 jours) : échéance, dernière utilisation, élévations, accès dormants",
		g.Perm(iam.IAMAccessReviewsList, platform), tonic.Handler(r.ListAccessReviews, http.StatusOK))
	reviews.AddRoute("/:bindingID/confirm", http.MethodPost, "Confirmer un accès : nouvelle période de 90 jours",
		g.Perm(iam.IAMAccessReviewsManage, platform), tonic.Handler(r.ConfirmAccess, http.StatusOK))
	reviews.AddRoute("/:bindingID/revoke", http.MethodPost, "Retirer un accès aussitôt",
		g.Perm(iam.IAMAccessReviewsManage, platform), tonic.Handler(r.RevokeAccess, http.StatusNoContent))

	logs := RootGroup.NewGroup("/admin/auditLogs", "Admin — journal d'audit de la plateforme").Internal()
	logs.AddRoute("", http.MethodGet, "Journal d'audit d'une ressource et de ses descendantes : platform pour les actions de l'équipe, ou une ressource d'un client",
		g.Perm(iam.LoggingPlatformAuditLogsRead, platform), tonic.Handler(r.AuditLogs, http.StatusOK))
}
