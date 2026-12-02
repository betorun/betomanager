package iam_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Corrections de l'audit des lots 1 à 8 (ADR 0021), sur une vraie base.

func TestE2E_Audit_ConditionalApprovalFailsClosed(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	ana := env.join(t, env.owner, "ana-cond@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))

	// Espaces autour du rôle : le service les retire, la condition aussi.
	need, err := iam.GrantNeedsApproval(ctx, env.db, "", []iam.StaffBinding{{Role: "  " + iam.RolePlatformSecurityAdmin + " ", Resource: " platform "}})
	require.NoError(t, err)
	assert.True(t, need, "rôle sensible entouré d'espaces")
	// Rôle inconnu : validation exigée (échec fermé).
	need, err = iam.GrantNeedsApproval(ctx, env.db, "", []iam.StaffBinding{{Role: "roles/platform.inconnu", Resource: iam.Platform}})
	require.NoError(t, err)
	assert.True(t, need)
	// Rôle déjà détenu, écrit avec des espaces : rien de nouveau.
	need, err = iam.GrantNeedsApproval(ctx, env.db, iam.UserPrincipal(ana), []iam.StaffBinding{{Role: " " + iam.RolePlatformOncall, Resource: iam.Platform}})
	require.NoError(t, err)
	assert.False(t, need)

	// Pays de résidence : un changement exige la validation, pas le même pays.
	need, err = iam.LocationChangeNeedsApproval(ctx, env.db, ana, "sn")
	require.NoError(t, err)
	assert.True(t, need, "pays posé")
	_, err = env.svc.SetAttributes(ctx, iam.UserPrincipal(env.owner), ana, "SN", nil)
	require.NoError(t, err)
	need, err = iam.LocationChangeNeedsApproval(ctx, env.db, ana, " sn ")
	require.NoError(t, err)
	assert.False(t, need, "même pays : habilitations seules")
	need, err = iam.LocationChangeNeedsApproval(ctx, env.db, ana, "")
	require.NoError(t, err)
	assert.True(t, need, "pays retiré")
}

func TestE2E_Audit_ConfigRemovalSuspendsEverything(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	ownerP := iam.UserPrincipal(env.owner)
	cfg := newUser(t, env.db, "cfg@betorun.app")
	verify(t, env.db, cfg)
	desired := func(extra ...string) []iam.PlatformRoleAssignment {
		return []iam.PlatformRoleAssignment{
			{Role: iam.RolePlatformOwner, Emails: []string{userEmail(t, env.db, env.owner)}},
			{Role: iam.RolePlatformSupport, Emails: extra},
		}
	}
	_, err := iam.ReconcilePlatformRoles(ctx, env.db, desired(userEmail(t, env.db, cfg)), iam.ConfigActor)
	require.NoError(t, err)
	// Un rôle donné depuis le back-office et une équipe en plus.
	require.NoError(t, iam.AddBinding(ctx, env.db, iam.Binding{Resource: iam.Platform, Role: iam.RolePlatformSRE,
		Principal: iam.UserPrincipal(cfg)}, string(ownerP)))
	teams := &iam.TeamService{DB: env.db, Engine: env.engine, Hooks: env.hooks}
	team, err := teams.Create(ctx, ownerP, iam.TeamInput{TeamID: "cfg-" + uuid.NewString()[:6], DisplayName: "Cfg"})
	require.NoError(t, err)
	_, err = teams.SetMembers(ctx, ownerP, team.ID, []uuid.UUID{cfg})
	require.NoError(t, err)
	assert.True(t, allowed(t, env.engine, cfg, iam.ClustersCreate, iam.Platform))

	res, err := iam.ReconcilePlatformRoles(ctx, env.db, desired(), iam.ConfigActor)
	require.NoError(t, err)
	require.Len(t, res.Suspended, 1)
	assert.Equal(t, cfg, res.Suspended[0].UserID)
	assert.False(t, allowed(t, env.engine, cfg, iam.ClustersCreate, iam.Platform), "rôle du back-office retiré")
	assert.False(t, allowed(t, env.engine, cfg, iam.SupportQueueGet, iam.Platform), "rôle de configuration retiré")
	m, err := env.svc.Get(ctx, cfg)
	require.NoError(t, err)
	assert.Equal(t, iam.StaffSuspended, m.State)
	assert.Empty(t, m.Bindings)
	assert.Empty(t, m.Teams)
	// Idempotent : rien de plus au passage suivant.
	res, err = iam.ReconcilePlatformRoles(ctx, env.db, desired(), iam.ConfigActor)
	require.NoError(t, err)
	assert.Empty(t, res.Suspended)
}

func TestE2E_Audit_StaffRules(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	ownerP := iam.UserPrincipal(env.owner)
	n1 := env.join(t, env.owner, "n1-rules@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))
	ana := env.join(t, env.owner, "ana-rules@betorun.app", sb(iam.RolePlatformSRE, iam.Platform))

	// Annuaire groupé : même vue que la fiche.
	members, _, err := env.svc.List(ctx)
	require.NoError(t, err)
	one, err := env.svc.Get(ctx, ana)
	require.NoError(t, err)
	for _, m := range members {
		if m.UserID == ana {
			assert.Equal(t, one.Email, m.Email)
			assert.Equal(t, len(one.Bindings), len(m.Bindings))
			assert.Equal(t, one.Bindings[0].Title, m.Bindings[0].Title)
			assert.Equal(t, one.Owner, m.Owner)
		}
		if m.UserID == env.owner {
			assert.True(t, m.Owner)
		}
	}

	// Retirer une invitation exige les droits sur ses rôles.
	inv, err := env.svc.Invite(ctx, ownerP, "invitee-rules@betorun.app", []iam.StaffBinding{sb(iam.RolePlatformSRE, iam.Platform)}, "")
	require.NoError(t, err)
	assert.ErrorIs(t, env.svc.RevokeInvitation(ctx, iam.UserPrincipal(n1), inv.ID), iam.ErrStaffEscalation)
	require.NoError(t, env.svc.RevokeInvitation(ctx, ownerP, inv.ID))

	// Réactivation : pays et habilitations à attester de nouveau.
	_, err = env.svc.SetAttributes(ctx, ownerP, ana, "CI", []string{"gov.ci"})
	require.NoError(t, err)
	_, err = env.svc.Suspend(ctx, ownerP, ana, "départ temporaire de l'équipe")
	require.NoError(t, err)
	email := userEmail(t, env.db, ana)
	_, err = env.svc.Invite(ctx, ownerP, email, []iam.StaffBinding{sb(iam.RolePlatformOncall, iam.Platform)}, "")
	require.NoError(t, err)
	back, err := env.svc.Accept(ctx, ana, env.hooks.tokens[email])
	require.NoError(t, err)
	assert.Empty(t, back.Location)
	assert.Empty(t, back.Clearances)
}

func TestE2E_Audit_CustomRoleBoundOutsidePlatform(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	ownerP := iam.UserPrincipal(env.owner)
	roles := &iam.CustomOperatorRoleService{DB: env.db, Engine: env.engine, Hooks: env.hooks}
	id := "pc-" + uuid.NewString()[:6]
	r, err := roles.Create(ctx, ownerP, id, iam.CustomRoleInput{Title: "Lecture", Permissions: []string{string(iam.ClustersList)}})
	require.NoError(t, err)
	// Rôle donné dans un cloud privé, où platform n'hérite pas.
	pc := iam.ResourceName("platform/privateClouds/pc" + uuid.NewString()[:4])
	ana := env.join(t, env.owner, "ana-pc@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))
	require.NoError(t, iam.AddBinding(ctx, env.db, iam.Binding{Resource: pc, Role: r.Name, Principal: iam.UserPrincipal(ana)}, string(ownerP)))
	// Le propriétaire détient tout sur platform, rien dans le cloud privé.
	_, err = roles.Update(ctx, ownerP, id, r.Etag, iam.CustomRoleInput{Title: "Lecture",
		Permissions: []string{string(iam.ClustersList), string(iam.ClustersSetCredentials)}})
	assert.ErrorIs(t, err, iam.ErrCustomRoleEscalation, "il faut détenir la permission là où le rôle est donné")
}

func TestE2E_Audit_ApprovalExecutingExpires(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	now := time.Now()
	svc := &iam.ApprovalService{DB: env.db, Engine: env.engine, Hooks: &fakeApprovalHooks{}, Now: func() time.Time { return now }}
	sre1 := env.join(t, env.owner, "sre1-exec@betorun.app", sb(iam.RolePlatformSRE, iam.Platform))
	g := iam.Gesture{Requester: sre1, Permission: iam.ClustersSetCredentials, Resource: iam.Platform,
		Method: "PUT", Path: "/admin/clusters/c-exec/kubeconfig", Body: []byte(`{"x":1}`)}
	_, a, err := svc.Gate(ctx, g, "rotation du kubeconfig du cluster")
	require.NoError(t, err)
	_, err = svc.Decide(ctx, env.owner, a.ID, true, "")
	require.NoError(t, err)
	out, _, err := svc.Gate(ctx, g, "")
	require.NoError(t, err)
	require.Equal(t, iam.GateExecute, out)
	// Le processus tombe : pas de Finish. Le geste reste bloqué un temps…
	_, _, err = svc.Gate(ctx, g, "")
	assert.ErrorIs(t, err, iam.ErrApprovalInProgress)
	// … puis l'exécution est close en échec et le geste peut être redemandé.
	now = now.Add(iam.ApprovalExecutingTimeout + time.Minute)
	out, _, err = svc.Gate(ctx, g, "")
	require.NoError(t, err)
	assert.Equal(t, iam.GateNeedReason, out)
}
