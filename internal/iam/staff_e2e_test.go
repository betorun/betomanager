package iam_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Personnel de l'exploitant (ADR 0021 §8, lot 3), sur une vraie base.

type fakeStaffHooks struct {
	mu        sync.Mutex
	tokens    map[string]string // email → dernier jeton
	suspended []uuid.UUID
	events    []string
}

func (h *fakeStaffHooks) InvitationCreated(_ context.Context, inv iam.StaffInvitation, token string, _ iam.Principal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tokens[inv.Email] = token
}

func (h *fakeStaffHooks) StaffSuspended(_ context.Context, id uuid.UUID, _ iam.Principal) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.suspended = append(h.suspended, id)
	return nil
}

func (h *fakeStaffHooks) Record(_ context.Context, e iam.StaffEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e.Action)
}

func userEmail(t *testing.T, db *gorm.DB, id uuid.UUID) string {
	t.Helper()
	var email string
	require.NoError(t, db.Raw(`SELECT email FROM users WHERE id = ?`, id).Row().Scan(&email))
	return email
}

func verify(t *testing.T, db *gorm.DB, id uuid.UUID) {
	t.Helper()
	require.NoError(t, db.Exec(`UPDATE users SET is_verified = TRUE WHERE id = ?`, id).Error)
}

type staffEnv struct {
	db     *gorm.DB
	engine *iam.Engine
	hooks  *fakeStaffHooks
	svc    *iam.StaffService
	owner  uuid.UUID
}

func newStaffEnv(t *testing.T) *staffEnv {
	db := e2eDB(t)
	engine := iam.NewEngine(&iam.GormStore{DB: db}, 0)
	hooks := &fakeStaffHooks{tokens: map[string]string{}}
	env := &staffEnv{db: db, engine: engine, hooks: hooks,
		svc: &iam.StaffService{DB: db, Engine: engine, Hooks: hooks}, owner: newUser(t, db, "owner@betorun.app")}
	_, err := iam.ReconcilePlatformRoles(context.Background(), db, []iam.PlatformRoleAssignment{
		{Role: iam.RolePlatformOwner, Emails: []string{userEmail(t, db, env.owner)}},
	}, iam.ConfigActor)
	require.NoError(t, err)
	return env
}

// join : invitation par inviter, acceptée par la personne ; rend son id.
func (env *staffEnv) join(t *testing.T, inviter uuid.UUID, name string, bindings ...iam.StaffBinding) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := newUser(t, env.db, name)
	verify(t, env.db, id)
	email := userEmail(t, env.db, id)
	_, err := env.svc.Invite(ctx, iam.UserPrincipal(inviter), email, bindings, "")
	require.NoError(t, err)
	_, err = env.svc.Accept(ctx, id, env.hooks.tokens[email])
	require.NoError(t, err)
	return id
}

func sb(role string, r iam.ResourceName) iam.StaffBinding {
	return iam.StaffBinding{Role: role, Resource: r}
}

func TestE2E_Staff_InvitationFlow(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	owner := iam.UserPrincipal(env.owner)

	alice, mallory := newUser(t, env.db, "alice@betorun.app"), newUser(t, env.db, "mallory@betorun.app")
	aliceEmail := userEmail(t, env.db, alice)

	inv, err := env.svc.Invite(ctx, owner, "  "+aliceEmail+" ", []iam.StaffBinding{
		sb(iam.RolePlatformSRE, iam.Platform), sb(iam.RolePlatformSRE, iam.Platform)}, "Bienvenue")
	require.NoError(t, err)
	assert.Len(t, inv.Bindings, 1, "doublons retirés")
	assert.WithinDuration(t, time.Now().Add(72*time.Hour), inv.ExpiresAt, time.Minute)
	token := env.hooks.tokens[aliceEmail]
	require.NotEmpty(t, token)

	// Rien n'est accordé avant l'acceptation.
	assert.False(t, allowed(t, env.engine, alice, iam.ClustersUpdate, iam.Platform))

	_, err = env.svc.Accept(ctx, mallory, token)
	assert.ErrorIs(t, err, iam.ErrInvitationWrongUser, "un autre compte ne peut pas l'accepter")
	_, err = env.svc.Accept(ctx, alice, token)
	assert.ErrorIs(t, err, iam.ErrInvitationUnverified)
	_, err = env.svc.Accept(ctx, alice, "faux")
	assert.ErrorIs(t, err, iam.ErrInvitationInvalid)

	verify(t, env.db, alice)
	m, err := env.svc.Accept(ctx, alice, token)
	require.NoError(t, err)
	assert.Equal(t, iam.StaffActive, m.State)
	assert.Equal(t, iam.StaffFromInvite, m.Source)
	require.Len(t, m.Bindings, 1)
	assert.Equal(t, string(owner), m.Bindings[0].GrantedBy)
	assert.True(t, allowed(t, env.engine, alice, iam.ClustersUpdate, iam.Platform))
	assert.False(t, allowed(t, env.engine, alice, iam.IAMStaffInvite, iam.Platform))

	_, err = env.svc.Accept(ctx, alice, token)
	assert.ErrorIs(t, err, iam.ErrInvitationInvalid, "un lien ne sert qu'une fois")
	_, err = env.svc.Invite(ctx, owner, aliceEmail, []iam.StaffBinding{sb(iam.RolePlatformOncall, iam.Platform)}, "")
	assert.ErrorIs(t, err, iam.ErrStaffAlreadyMember)
}

func TestE2E_Staff_InvitationReplacedAndExpired(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	owner := iam.UserPrincipal(env.owner)
	bob := newUser(t, env.db, "bob@betorun.app")
	verify(t, env.db, bob)
	email := userEmail(t, env.db, bob)

	_, err := env.svc.Invite(ctx, owner, email, []iam.StaffBinding{sb(iam.RolePlatformSupport, iam.Platform)}, "")
	require.NoError(t, err)
	first := env.hooks.tokens[email]
	second, err := env.svc.Invite(ctx, owner, email, []iam.StaffBinding{sb(iam.RolePlatformOncall, iam.Platform)}, "")
	require.NoError(t, err)
	_, err = env.svc.Accept(ctx, bob, first)
	assert.ErrorIs(t, err, iam.ErrInvitationInvalid, "remplacée par la nouvelle")

	_, invs, err := env.svc.List(ctx)
	require.NoError(t, err)
	found := false
	for _, i := range invs {
		found = found || i.ID == second.ID
	}
	assert.True(t, found)

	late := &iam.StaffService{DB: env.db, Engine: env.engine, Hooks: env.hooks,
		Now: func() time.Time { return time.Now().Add(73 * time.Hour) }}
	_, err = late.Accept(ctx, bob, env.hooks.tokens[email])
	assert.ErrorIs(t, err, iam.ErrInvitationInvalid, "expirée après 72 h")

	require.NoError(t, env.svc.RevokeInvitation(ctx, owner, second.ID))
	_, err = env.svc.Accept(ctx, bob, env.hooks.tokens[email])
	assert.ErrorIs(t, err, iam.ErrInvitationInvalid, "retirée")
	assert.ErrorIs(t, env.svc.RevokeInvitation(ctx, owner, second.ID), iam.ErrInvitationNotFound)
}

func TestE2E_Staff_Rules(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	owner := iam.UserPrincipal(env.owner)
	ownerEmail := userEmail(t, env.db, env.owner)

	for _, role := range []string{iam.RolePlatformOwner, iam.RolePlatformAdmin, iam.RoleClusterAgent, iam.RoleOwner, "roles/inconnu"} {
		_, err := env.svc.Invite(ctx, owner, "x@betorun.app", []iam.StaffBinding{sb(role, iam.Platform)}, "")
		assert.ErrorIs(t, err, iam.ErrStaffRoleNotGrantable, role)
	}
	_, err := env.svc.Invite(ctx, owner, "x@betorun.app", []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.ProjectName(uuid.New()))}, "")
	assert.ErrorIs(t, err, iam.ErrInvalidBinding, "jamais sur une ressource client")
	_, err = env.svc.Invite(ctx, owner, "x@betorun.app", nil, "")
	assert.ErrorIs(t, err, iam.ErrStaffNoBinding)
	_, err = env.svc.Invite(ctx, owner, "pas-une-adresse", []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.Platform)}, "")
	assert.ErrorIs(t, err, iam.ErrStaffInvalidEmail)

	// Les propriétaires ne se gèrent que par la configuration.
	_, err = env.svc.Invite(ctx, owner, ownerEmail, []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.Platform)}, "")
	assert.ErrorIs(t, err, iam.ErrStaffSelf)
	sec := env.join(t, env.owner, "sec@betorun.app", sb(iam.RolePlatformSecurityAdmin, iam.Platform))
	_, err = env.svc.SetBindings(ctx, iam.UserPrincipal(sec), env.owner, []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.Platform)})
	assert.ErrorIs(t, err, iam.ErrStaffManagedByConfig)
	_, err = env.svc.Suspend(ctx, iam.UserPrincipal(sec), env.owner, "tentative de suspension du propriétaire")
	assert.ErrorIs(t, err, iam.ErrStaffManagedByConfig)

	// Personne ne change ses propres accès.
	_, err = env.svc.SetBindings(ctx, iam.UserPrincipal(sec), sec, []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.Platform)})
	assert.ErrorIs(t, err, iam.ErrStaffSelf)
	_, err = env.svc.Suspend(ctx, iam.UserPrincipal(sec), sec, "je me suspends moi-même")
	assert.ErrorIs(t, err, iam.ErrStaffSelf)

	// Sans iam.staff.setIamPolicy : refusé.
	sre := env.join(t, env.owner, "sre@betorun.app", sb(iam.RolePlatformSRE, iam.Platform))
	_, err = env.svc.Invite(ctx, iam.UserPrincipal(sre), "y@betorun.app", []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.Platform)}, "")
	assert.ErrorIs(t, err, iam.ErrStaffEscalation)
}

// Un responsable des accès cantonné à Dakar ne donne ni ne retire de rôle
// ailleurs (ADR 0021 §2).
func TestE2E_Staff_RegionScoped(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	dkr, gra := iam.RegionName("af-west-dkr"), iam.RegionName("eu-west-gra")
	sec := env.join(t, env.owner, "sec-dkr@betorun.app", sb(iam.RolePlatformSecurityAdmin, dkr))
	ops := env.join(t, env.owner, "ops@betorun.app", sb(iam.RolePlatformOncall, gra))
	by := iam.UserPrincipal(sec)

	m, err := env.svc.SetBindings(ctx, by, ops, []iam.StaffBinding{sb(iam.RolePlatformOncall, gra), sb(iam.RolePlatformSRE, dkr)})
	require.NoError(t, err)
	assert.Len(t, m.Bindings, 2)
	assert.True(t, allowed(t, env.engine, ops, iam.ClustersUpdate, dkr))
	assert.False(t, allowed(t, env.engine, ops, iam.ClustersUpdate, gra))

	_, err = env.svc.SetBindings(ctx, by, ops, []iam.StaffBinding{sb(iam.RolePlatformSRE, dkr)})
	assert.ErrorIs(t, err, iam.ErrStaffEscalation, "retirer un rôle à Gravelines : hors de sa portée")
	_, err = env.svc.SetBindings(ctx, by, ops, []iam.StaffBinding{sb(iam.RolePlatformOncall, gra), sb(iam.RolePlatformSRE, dkr), sb(iam.RolePlatformSRE, iam.Platform)})
	assert.ErrorIs(t, err, iam.ErrStaffEscalation, "donner un rôle sur platform : hors de sa portée")
	m, err = env.svc.SetBindings(ctx, by, ops, []iam.StaffBinding{sb(iam.RolePlatformOncall, gra)})
	require.NoError(t, err, "retirer à Dakar : dans sa portée")
	assert.Len(t, m.Bindings, 1)
}

func TestE2E_Staff_Suspend(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	owner := iam.UserPrincipal(env.owner)
	sec := env.join(t, env.owner, "sec2@betorun.app", sb(iam.RolePlatformSecurityAdmin, iam.Platform))
	eve := env.join(t, sec, "eve@betorun.app", sb(iam.RolePlatformBilling, iam.Platform), sb(iam.RolePlatformOncall, iam.RegionName("af-west-dkr")))
	require.True(t, allowed(t, env.engine, eve, iam.BillingCreditsGrant, iam.Platform))

	_, err := env.svc.Suspend(ctx, owner, eve, "court")
	assert.ErrorIs(t, err, iam.ErrStaffReason)
	m, err := env.svc.Suspend(ctx, owner, eve, "départ de l'équipe le 2026-12-02")
	require.NoError(t, err)
	assert.Equal(t, iam.StaffSuspended, m.State)
	assert.Empty(t, m.Bindings)
	assert.Contains(t, env.hooks.suspended, eve)
	assert.False(t, allowed(t, env.engine, eve, iam.BillingCreditsGrant, iam.Platform))
	assert.False(t, allowed(t, env.engine, eve, iam.ClustersGet, iam.ClusterName("dkr-1")))
	_, err = env.svc.Suspend(ctx, owner, eve, "déjà suspendue, deuxième fois")
	assert.ErrorIs(t, err, iam.ErrStaffSuspended)
	_, err = env.svc.SetBindings(ctx, owner, eve, []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.Platform)})
	assert.ErrorIs(t, err, iam.ErrStaffSuspended)

	// Une invitation dont l'auteur a perdu ses droits ne vaut plus rien.
	frank := newUser(t, env.db, "frank@betorun.app")
	verify(t, env.db, frank)
	frankEmail := userEmail(t, env.db, frank)
	_, err = env.svc.Invite(ctx, iam.UserPrincipal(sec), frankEmail, []iam.StaffBinding{sb(iam.RolePlatformSupport, iam.Platform)}, "")
	require.NoError(t, err)
	_, err = env.svc.Suspend(ctx, owner, sec, "accès retirés pour test")
	require.NoError(t, err)
	_, err = env.svc.Accept(ctx, frank, env.hooks.tokens[frankEmail])
	assert.ErrorIs(t, err, iam.ErrInvitationStale)

	// Réinvitée, la personne suspendue redevient active.
	eveEmail := userEmail(t, env.db, eve)
	_, err = env.svc.Invite(ctx, owner, eveEmail, []iam.StaffBinding{sb(iam.RolePlatformSupport, iam.Platform)}, "")
	require.NoError(t, err)
	m, err = env.svc.Accept(ctx, eve, env.hooks.tokens[eveEmail])
	require.NoError(t, err)
	assert.Equal(t, iam.StaffActive, m.State)
	assert.Empty(t, m.SuspendReason)
	assert.True(t, allowed(t, env.engine, eve, iam.SupportQueueGet, iam.Platform))
	assert.False(t, allowed(t, env.engine, eve, iam.BillingCreditsGrant, iam.Platform), "les anciens rôles ne reviennent pas")
}

// La réconciliation ne touche qu'à ce que la configuration a posé.
func TestE2E_Staff_ConfigReconcile(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	ownerEmail := userEmail(t, env.db, env.owner)

	m, err := env.svc.Get(ctx, env.owner)
	require.NoError(t, err)
	assert.True(t, m.Owner)
	assert.Equal(t, iam.StaffFromConfig, m.Source)
	assert.True(t, allowed(t, env.engine, env.owner, iam.IAMStaffInvite, iam.Platform))

	// Ancien administrateur posé par la configuration : retiré une fois le
	// propriétaire en place.
	require.NoError(t, iam.AddBinding(ctx, env.db, iam.Binding{Resource: iam.Platform, Role: iam.RolePlatformAdmin,
		Principal: iam.UserPrincipal(env.owner)}, iam.ConfigActor))
	sup := env.join(t, env.owner, "sup@betorun.app", sb(iam.RolePlatformSupport, iam.Platform))
	desired := []iam.PlatformRoleAssignment{
		{Role: iam.RolePlatformOwner, Emails: []string{ownerEmail}},
		{Role: iam.RolePlatformSupport},
		{Role: iam.RolePlatformAdmin},
	}
	_, err = iam.ReconcilePlatformRoles(ctx, env.db, desired, iam.ConfigActor)
	require.NoError(t, err)
	var admins int64
	env.db.Table("iam_bindings").Where("principal = ? AND role = ?", string(iam.UserPrincipal(env.owner)), iam.RolePlatformAdmin).Count(&admins)
	assert.Zero(t, admins)
	assert.True(t, allowed(t, env.engine, sup, iam.SupportQueueGet, iam.Platform), "un rôle du back-office survit à la réconciliation")

	// Retiré de la configuration : suspendu.
	_, err = iam.ReconcilePlatformRoles(ctx, env.db, []iam.PlatformRoleAssignment{{Role: iam.RolePlatformOwner}}, iam.ConfigActor)
	require.NoError(t, err)
	m, err = env.svc.Get(ctx, env.owner)
	require.NoError(t, err)
	assert.Equal(t, iam.StaffSuspended, m.State)
	assert.False(t, m.Owner)
	assert.Equal(t, iam.StaffReasonRemovedFromConfig, m.SuspendReason)
}
