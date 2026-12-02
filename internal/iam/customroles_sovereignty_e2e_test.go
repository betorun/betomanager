package iam_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Rôles sur mesure de l'exploitant, attributs du personnel et
// constraints/operatorLocations (ADR 0021 §6 et §9, lot 8), sur une vraie base.

func TestE2E_OperatorCustomRoles(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	ownerP := iam.UserPrincipal(env.owner)
	oncall := env.join(t, env.owner, "n1@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))
	ana := env.join(t, env.owner, "ana-cr@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))
	bob := env.join(t, env.owner, "bob-cr@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))
	roles := &iam.CustomOperatorRoleService{DB: env.db, Engine: env.engine, Hooks: env.hooks}
	id := "flotte-" + uuid.NewString()[:6]
	name := iam.OperatorCustomRolePrefix + id

	// ── Règles de contenu ──
	_, err := roles.Create(ctx, ownerP, "X", iam.CustomRoleInput{Title: "x", Permissions: []string{string(iam.ClustersList)}})
	assert.ErrorIs(t, err, iam.ErrInvalidOperatorRoleID)
	for _, p := range []iam.Permission{iam.IAMStaffList, iam.IAMOperatorRolesCreate, iam.IAMApprovalsApprove,
		iam.IAMAccessReviewsManage, iam.ProjectsGet} {
		_, err = roles.Create(ctx, ownerP, id, iam.CustomRoleInput{Title: "x", Permissions: []string{string(p)}})
		assert.ErrorIs(t, err, iam.ErrOperatorRolePermissions, p)
	}
	_, err = roles.Create(ctx, iam.UserPrincipal(oncall), id, iam.CustomRoleInput{Title: "x",
		Permissions: []string{string(iam.ClustersSetCredentials)}})
	assert.Error(t, err, "on ne met dans un rôle que ce qu'on détient")

	r, err := roles.Create(ctx, ownerP, id, iam.CustomRoleInput{Title: "Lecture flotte",
		Permissions: []string{string(iam.ClustersList), string(iam.LocationsRegionsUpdate)}})
	require.NoError(t, err)
	assert.Equal(t, name, r.Name)
	_, err = roles.Create(ctx, ownerP, id, iam.CustomRoleInput{Title: "bis", Permissions: []string{string(iam.ClustersList)}})
	assert.ErrorIs(t, err, iam.ErrOperatorRoleIDTaken)

	// ── Donné comme un rôle prédéfini ──
	assert.False(t, allowed(t, env.engine, ana, iam.LocationsRegionsUpdate, iam.Platform))
	env.grant(t, ana, sb(name, iam.Platform))
	assert.True(t, allowed(t, env.engine, ana, iam.LocationsRegionsUpdate, iam.Platform))
	m, err := env.svc.Get(ctx, ana)
	require.NoError(t, err)
	titles := []string{}
	for _, b := range m.Bindings {
		titles = append(titles, b.Title)
	}
	assert.Contains(t, titles, "Lecture flotte")

	// ── Validation conditionnelle ──
	need, err := iam.RoleNeedsApproval(ctx, env.db, name)
	require.NoError(t, err)
	assert.False(t, need)
	need, err = iam.RoleNeedsApproval(ctx, env.db, iam.RolePlatformSecurityAdmin)
	require.NoError(t, err)
	assert.True(t, need, "l'administration de la sécurité porte des gestes à validation")

	// Modifier : vaut aussitôt pour les titulaires ; etag exigé.
	_, err = roles.Update(ctx, ownerP, id, "perime", iam.CustomRoleInput{Title: "x", Permissions: []string{string(iam.ClustersList)}})
	assert.ErrorIs(t, err, iam.ErrRoleEtagMismatch)
	r, err = roles.Update(ctx, ownerP, id, r.Etag, iam.CustomRoleInput{Title: "Accès cluster",
		Permissions: []string{string(iam.ClustersList), string(iam.ClustersSetCredentials)}})
	require.NoError(t, err)
	assert.False(t, allowed(t, env.engine, ana, iam.LocationsRegionsUpdate, iam.Platform))
	assert.True(t, allowed(t, env.engine, ana, iam.ClustersSetCredentials, iam.Platform))
	need, err = iam.RoleNeedsApproval(ctx, env.db, name)
	require.NoError(t, err)
	assert.True(t, need, "porte désormais un geste à validation")

	// Le donner exige la validation ; le garder ou le retirer, non.
	need, err = iam.GrantNeedsApproval(ctx, env.db, iam.UserPrincipal(bob), []iam.StaffBinding{sb(name, iam.Platform)})
	require.NoError(t, err)
	assert.True(t, need)
	need, err = iam.GrantNeedsApproval(ctx, env.db, iam.UserPrincipal(ana), []iam.StaffBinding{sb(name, iam.Platform)})
	require.NoError(t, err)
	assert.False(t, need, "déjà détenu")
	need, err = iam.GrantNeedsApproval(ctx, env.db, iam.UserPrincipal(ana), nil)
	require.NoError(t, err)
	assert.False(t, need, "retirer")

	teams := &iam.TeamService{DB: env.db, Engine: env.engine, Hooks: env.hooks}
	team, err := teams.Create(ctx, ownerP, iam.TeamInput{TeamID: "cr-" + uuid.NewString()[:6], DisplayName: "Clusters"})
	require.NoError(t, err)
	_, err = teams.SetBindings(ctx, ownerP, team.ID, []iam.StaffBinding{sb(name, iam.Platform)})
	require.NoError(t, err)
	need, err = iam.TeamMembersNeedApproval(ctx, env.db, team.ID, []uuid.UUID{bob})
	require.NoError(t, err)
	assert.True(t, need, "bob reçoit le rôle de l'équipe")
	_, err = teams.SetMembers(ctx, ownerP, team.ID, []uuid.UUID{bob})
	require.NoError(t, err)
	need, err = iam.TeamMembersNeedApproval(ctx, env.db, team.ID, nil)
	require.NoError(t, err)
	assert.False(t, need, "retirer un membre")

	// ── Liste : titulaires (ana et l'équipe) ──
	list, err := roles.List(ctx)
	require.NoError(t, err)
	var got *iam.OperatorCustomRole
	for i := range list {
		if list[i].Name == name {
			got = &list[i]
		}
	}
	require.NotNil(t, got)
	assert.Equal(t, 2, got.Holders)

	// ── Supprimer : retiré à tous ──
	require.NoError(t, roles.Delete(ctx, ownerP, id))
	assert.False(t, allowed(t, env.engine, ana, iam.ClustersSetCredentials, iam.Platform))
	assert.False(t, allowed(t, env.engine, bob, iam.ClustersSetCredentials, iam.Platform))
	assert.ErrorIs(t, roles.Delete(ctx, ownerP, id), iam.ErrOperatorRoleNotFound)
	for _, e := range []string{"iam.operatorRoles.create", "iam.operatorRoles.update", "iam.operatorRoles.delete"} {
		assert.Contains(t, env.hooks.events, e)
	}
	require.NoError(t, teams.Delete(ctx, ownerP, team.ID))
}

func TestE2E_StaffAttributesAndOperatorLocations(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	ownerP := iam.UserPrincipal(env.owner)
	ana := env.join(t, env.owner, "ana-loc@betorun.app", sb(iam.RolePlatformOncall, iam.Platform))

	// ── Attributs ──
	_, err := env.svc.SetAttributes(ctx, iam.UserPrincipal(ana), ana, "SN", nil)
	assert.ErrorIs(t, err, iam.ErrStaffSelf)
	_, err = env.svc.SetAttributes(ctx, ownerP, ana, "SEN", nil)
	assert.ErrorIs(t, err, iam.ErrStaffLocation)
	_, err = env.svc.SetAttributes(ctx, ownerP, ana, "SN", []string{"Secret Défense"})
	assert.ErrorIs(t, err, iam.ErrStaffClearances)
	m, err := env.svc.SetAttributes(ctx, ownerP, ana, " sn ", []string{"pci-dss", "pci-dss", "gov.sn"})
	require.NoError(t, err)
	assert.Equal(t, "SN", m.Location)
	assert.Equal(t, []string{"gov.sn", "pci-dss"}, m.Clearances)
	assert.Contains(t, env.hooks.events, "iam.staff.setAttributes")

	// ── constraints/operatorLocations ──
	org := uuid.New()
	require.NoError(t, env.db.Exec(`INSERT INTO organizations (id, display_name) VALUES (?, 'souveraine')`, org).Error)
	policies := iam.NewOrgPolicyService(env.db, env.engine, true)
	ok, err := policies.OperatorLocationAllowed(ctx, org, ana)
	require.NoError(t, err)
	assert.True(t, ok, "sans contrainte")

	bad := []string{"SEN"}
	_, err = policies.Update(ctx, ownerP, org, iam.OrgPolicyUpdate{OperatorLocations: &bad})
	assert.ErrorIs(t, err, iam.ErrInvalidLocations)
	locs := []string{"ci", "SN", "ci"}
	p, err := policies.Update(ctx, ownerP, org, iam.OrgPolicyUpdate{OperatorLocations: &locs})
	require.NoError(t, err)
	assert.Equal(t, []string{"CI", "SN"}, p.OperatorLocations)
	ok, err = policies.OperatorLocationAllowed(ctx, org, ana)
	require.NoError(t, err)
	assert.True(t, ok, "réside au Sénégal")

	_, err = env.svc.SetAttributes(ctx, ownerP, ana, "FR", nil)
	require.NoError(t, err)
	ok, err = policies.OperatorLocationAllowed(ctx, org, ana)
	require.NoError(t, err)
	assert.False(t, ok, "hors des pays choisis")
	_, err = env.svc.SetAttributes(ctx, ownerP, ana, "", nil)
	require.NoError(t, err)
	ok, err = policies.OperatorLocationAllowed(ctx, org, ana)
	require.NoError(t, err)
	assert.False(t, ok, "pays inconnu : refusé")

	none := []string{}
	p, err = policies.Update(ctx, ownerP, org, iam.OrgPolicyUpdate{OperatorLocations: &none})
	require.NoError(t, err)
	assert.Empty(t, p.OperatorLocations)
	ok, err = policies.OperatorLocationAllowed(ctx, org, ana)
	require.NoError(t, err)
	assert.True(t, ok, "contrainte levée")
}
