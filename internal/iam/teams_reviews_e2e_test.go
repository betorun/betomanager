package iam_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Équipes et revue des accès de l'exploitant (ADR 0021 §7.4 et §8, lot 7),
// sur une vraie base.

func TestE2E_OperatorTeams(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	admin := env.join(t, env.owner, "secadm@betorun.app", sb(iam.RolePlatformSecurityAdmin, iam.Platform))
	ana := env.join(t, env.owner, "ana@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))
	bob := env.join(t, env.owner, "bob@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))
	outsider := newUser(t, env.db, "client@ex.sn")
	adminP, anaP := iam.UserPrincipal(admin), iam.UserPrincipal(ana)
	teams := &iam.TeamService{DB: env.db, Engine: env.engine, Hooks: env.hooks}
	slug := "sre-dkr-" + uuid.NewString()[:6]

	// ── Création ──
	_, err := teams.Create(ctx, adminP, iam.TeamInput{TeamID: "X", DisplayName: "SRE"})
	assert.ErrorIs(t, err, iam.ErrInvalidTeamID)
	_, err = teams.Create(ctx, adminP, iam.TeamInput{TeamID: slug, DisplayName: " "})
	assert.ErrorIs(t, err, iam.ErrTeamDisplayName)
	team, err := teams.Create(ctx, adminP, iam.TeamInput{TeamID: slug, DisplayName: "SRE Dakar", Description: "astreinte N2"})
	require.NoError(t, err)
	assert.Equal(t, iam.GroupPrincipal(team.ID), team.Principal)
	_, err = teams.Create(ctx, adminP, iam.TeamInput{TeamID: slug, DisplayName: "bis"})
	assert.ErrorIs(t, err, iam.ErrTeamIDTaken)

	// ── Rôles puis membres : le rôle de l'équipe vaut pour chaque membre ──
	assert.False(t, allowed(t, env.engine, ana, iam.ClustersCreate, iam.Platform))
	_, err = teams.SetBindings(ctx, anaP, team.ID, []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.Platform)})
	assert.ErrorIs(t, err, iam.ErrStaffEscalation, "l'astreinte ne donne pas de rôle")
	_, err = teams.SetBindings(ctx, adminP, team.ID, []iam.StaffBinding{sb(iam.RolePlatformOwner, iam.Platform)})
	assert.ErrorIs(t, err, iam.ErrStaffRoleNotGrantable)
	team, err = teams.SetBindings(ctx, adminP, team.ID, []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.Platform)})
	require.NoError(t, err)
	require.Len(t, team.Bindings, 1)

	_, err = teams.SetMembers(ctx, adminP, team.ID, []uuid.UUID{ana, admin})
	assert.ErrorIs(t, err, iam.ErrStaffSelf, "on ne s'ajoute pas soi-même")
	_, err = teams.SetMembers(ctx, adminP, team.ID, []uuid.UUID{outsider})
	assert.ErrorIs(t, err, iam.ErrTeamMemberNotStaff)
	_, err = teams.SetMembers(ctx, iam.UserPrincipal(bob), team.ID, []uuid.UUID{ana})
	assert.ErrorIs(t, err, iam.ErrStaffEscalation, "il faut setIamPolicy sur les ressources des rôles de l'équipe")
	team, err = teams.SetMembers(ctx, adminP, team.ID, []uuid.UUID{ana, bob, ana})
	require.NoError(t, err)
	require.Len(t, team.Members, 2)
	assert.True(t, allowed(t, env.engine, ana, iam.ClustersCreate, iam.Platform), "rôle de l'équipe")

	m, err := env.svc.Get(ctx, ana)
	require.NoError(t, err)
	require.Len(t, m.Teams, 1)
	assert.Equal(t, slug, m.Teams[0].TeamID)
	assert.Equal(t, iam.RolePlatformSRE, m.Teams[0].Bindings[0].Role)

	// Élévation : les gestes « É » du rôle de l'équipe sont activables.
	elev := &iam.ElevationService{DB: env.db, Engine: env.engine}
	mine, err := elev.Mine(ctx, ana)
	require.NoError(t, err)
	found := false
	for _, e := range mine.Eligible {
		for _, p := range e.Permissions {
			found = found || p.Name == iam.ClustersDelete
		}
	}
	assert.True(t, found, "éligible par son équipe")

	// Un membre ne change ni les rôles ni l'existence de son équipe.
	env.grant(t, ana, sb(iam.RolePlatformSecurityAdmin, iam.Platform))
	_, err = teams.SetBindings(ctx, anaP, team.ID, nil)
	assert.ErrorIs(t, err, iam.ErrStaffSelf)
	assert.ErrorIs(t, teams.Delete(ctx, anaP, team.ID), iam.ErrStaffSelf)
	_, err = teams.SetMembers(ctx, anaP, team.ID, []uuid.UUID{bob})
	assert.ErrorIs(t, err, iam.ErrStaffSelf, "ni ne s'en retire")

	// ── Suspension : la personne sort de ses équipes ──
	_, err = env.svc.Suspend(ctx, iam.UserPrincipal(env.owner), bob, "départ de l'équipe")
	require.NoError(t, err)
	assert.False(t, allowed(t, env.engine, bob, iam.ClustersCreate, iam.Platform))
	team, err = teams.Get(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, team.Members, 1)

	// ── Suppression : rôles et membres retirés ──
	require.NoError(t, teams.Delete(ctx, adminP, team.ID))
	assert.False(t, allowed(t, env.engine, ana, iam.ClustersCreate, iam.Platform))
	_, err = teams.Get(ctx, team.ID)
	assert.ErrorIs(t, err, iam.ErrTeamNotFound)
	assert.Contains(t, env.hooks.events, "iam.teams.setMembers")
	assert.Contains(t, env.hooks.events, "iam.teams.delete")
}

// grant : ajoute un rôle à une personne (par le propriétaire).
func (env *staffEnv) grant(t *testing.T, user uuid.UUID, b iam.StaffBinding) {
	t.Helper()
	m, err := env.svc.Get(context.Background(), user)
	require.NoError(t, err)
	list := []iam.StaffBinding{b}
	for _, v := range m.Bindings {
		list = append(list, v.StaffBinding)
	}
	_, err = env.svc.SetBindings(context.Background(), iam.UserPrincipal(env.owner), user, list)
	require.NoError(t, err)
}

type fakeReviewHooks struct {
	mu      sync.Mutex
	events  []string
	due     [][]iam.AccessReview
	lapsed  []bool
	revoked []uuid.UUID
}

func (h *fakeReviewHooks) Record(_ context.Context, e iam.StaffEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e.Action)
}

func (h *fakeReviewHooks) ReviewsDue(_ context.Context, _ []uuid.UUID, items []iam.AccessReview) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.due = append(h.due, items)
}

func (h *fakeReviewHooks) AccessLapsed(_ context.Context, _ iam.AccessReview, _ []uuid.UUID, removed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lapsed = append(h.lapsed, removed)
}

func (h *fakeReviewHooks) AccessRevoked(_ context.Context, v iam.AccessReview, _ iam.Principal, _ string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revoked = append(h.revoked, v.BindingID)
}

func findReview(list []iam.AccessReview, p iam.Principal) *iam.AccessReview {
	for i := range list {
		if list[i].Principal == p {
			return &list[i]
		}
	}
	return nil
}

func dueHas(items []iam.AccessReview, id uuid.UUID) bool {
	for _, v := range items {
		if v.BindingID == id {
			return true
		}
	}
	return false
}

func TestE2E_AccessReviews(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	admin := env.join(t, env.owner, "rev-admin@betorun.app", sb(iam.RolePlatformSecurityAdmin, iam.Platform))
	ana := env.join(t, env.owner, "rev-ana@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))
	adminP, anaP := iam.UserPrincipal(admin), iam.UserPrincipal(ana)
	start := time.Now()
	now := start
	hooks := &fakeReviewHooks{}
	svc := &iam.AccessReviewService{DB: env.db, Engine: env.engine, Hooks: hooks, Now: func() time.Time { return now }}

	list, err := svc.List(ctx, adminP)
	require.NoError(t, err)
	assert.Nil(t, findReview(list, iam.UserPrincipal(env.owner)), "propriétaire : la configuration est sa revue")
	item := findReview(list, anaP)
	require.NotNil(t, item)
	assert.Equal(t, iam.ReviewOK, item.State)
	assert.Equal(t, "person", item.Kind)
	assert.True(t, item.CanDecide)
	assert.False(t, item.Dormant)
	assert.WithinDuration(t, item.GrantedAt.Add(iam.AccessReviewPeriod), item.DueAt, time.Second)
	binding := item.BindingID

	// Indépendance : personne ne revoit ses propres accès.
	own := findReview(list, adminP)
	require.NotNil(t, own)
	assert.True(t, own.Self)
	assert.False(t, own.CanDecide)
	_, err = svc.Confirm(ctx, adminP, own.BindingID, "")
	assert.ErrorIs(t, err, iam.ErrReviewSelf)
	_, err = svc.Confirm(ctx, anaP, own.BindingID, "")
	assert.ErrorIs(t, err, iam.ErrReviewScope, "l'astreinte ne mène pas la revue")

	// ── 80 jours : rappel, une seule fois par période ──
	now = start.Add(80 * 24 * time.Hour)
	_, err = svc.Sweep(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, hooks.due)
	assert.True(t, dueHas(hooks.due[len(hooks.due)-1], binding))
	n := len(hooks.due)
	_, err = svc.Sweep(ctx)
	require.NoError(t, err)
	for _, batch := range hooks.due[n:] {
		assert.False(t, dueHas(batch, binding), "pas de second rappel")
	}

	// ── 91 jours, mode warn : signalé une fois, gardé ──
	now = start.Add(91 * 24 * time.Hour)
	list, err = svc.List(ctx, adminP)
	require.NoError(t, err)
	item = findReview(list, anaP)
	require.NotNil(t, item)
	assert.Equal(t, iam.ReviewOverdue, item.State)
	assert.True(t, item.Dormant, "aucune permission utilisée depuis 90 jours")
	res, err := svc.Sweep(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Lapsed, 1)
	assert.True(t, allowed(t, env.engine, ana, iam.StatusIncidentsManage, iam.Platform), "warn : accès gardé")
	lapsedBefore := len(hooks.lapsed)
	_, err = svc.Sweep(ctx)
	require.NoError(t, err)
	assert.Equal(t, lapsedBefore, len(hooks.lapsed), "signalé une seule fois")

	// ── Confirmer : nouvelle période ──
	confirmed, err := svc.Confirm(ctx, adminP, binding, "toujours d'astreinte")
	require.NoError(t, err)
	assert.Equal(t, iam.ReviewOK, confirmed.State)
	assert.WithinDuration(t, now.Add(iam.AccessReviewPeriod), confirmed.DueAt, time.Second)
	assert.Nil(t, confirmed.LapsedAt)

	// ── Échéance suivante, mode enforce : retiré ──
	now = now.Add(iam.AccessReviewPeriod + time.Hour)
	// La responsable de la revue garde son accès (confirmé par le propriétaire).
	_, err = svc.Confirm(ctx, iam.UserPrincipal(env.owner), own.BindingID, "")
	require.NoError(t, err)
	svc.Enforce = true
	res, err = svc.Sweep(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Removed, 1)
	assert.False(t, allowed(t, env.engine, ana, iam.StatusIncidentsManage, iam.Platform), "enforce : accès retiré")
	assert.Contains(t, hooks.events, "iam.accessReviews.expire")
	_, err = svc.Confirm(ctx, adminP, binding, "")
	assert.ErrorIs(t, err, iam.ErrReviewNotFound)

	// ── Retirer : aussitôt ──
	now = time.Now()
	svc.Enforce = false
	env.grant(t, ana, sb(iam.RolePlatformSupport, iam.Platform))
	list, err = svc.List(ctx, adminP)
	require.NoError(t, err)
	item = findReview(list, anaP)
	require.NotNil(t, item)
	assert.Equal(t, iam.RolePlatformSupport, item.Role)
	require.NoError(t, svc.Revoke(ctx, adminP, item.BindingID, "plus au support"))
	assert.False(t, allowed(t, env.engine, ana, iam.SupportQueueManage, iam.Platform))
	assert.Contains(t, hooks.revoked, item.BindingID)
}
