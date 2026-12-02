package iam_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Élévation temporaire (ADR 0021 §7.1, lot 5), sur une vraie base.

type fakeElevationHooks struct {
	mu        sync.Mutex
	events    []string
	activated []iam.Elevation
}

func (h *fakeElevationHooks) Record(_ context.Context, e iam.StaffEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e.Action)
}

func (h *fakeElevationHooks) ElevationActivated(_ context.Context, e iam.Elevation) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.activated = append(h.activated, e)
}

func TestE2E_Elevation(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	now := time.Now()
	hooks := &fakeElevationHooks{}
	svc := &iam.ElevationService{DB: env.db, Engine: env.engine, Hooks: hooks, Now: func() time.Time { return now }}
	dkr := iam.RegionName("dkr")

	// SRE cantonnée à Dakar : éligible sur la région seulement.
	sre := env.join(t, env.owner, "sre@betorun.app", sb(iam.RolePlatformSRE, dkr))
	sreP := iam.UserPrincipal(sre)
	access, err := svc.Mine(ctx, sre)
	require.NoError(t, err)
	require.Len(t, access.Eligible, 1)
	assert.Equal(t, dkr, access.Eligible[0].Resource)
	assert.Equal(t, []int{15, 60, 240}, access.DurationsMinutes)
	for _, p := range access.Eligible[0].Permissions {
		assert.True(t, iam.NeedsElevation(p.Name), p.Name)
	}

	covers := func(p iam.Principal, perm iam.Permission, r iam.ResourceName) bool {
		ok, err := svc.Covers(ctx, p, perm, r)
		require.NoError(t, err)
		return ok
	}
	assert.False(t, covers(sreP, iam.ClustersUpdate, dkr), "rien avant l'activation")

	// Règles de la demande.
	_, err = svc.Activate(ctx, sre, iam.ActivateInput{Resource: dkr, Reason: "court"})
	assert.ErrorIs(t, err, iam.ErrElevationReason)
	_, err = svc.Activate(ctx, sre, iam.ActivateInput{Resource: dkr, Reason: "incident réseau à Dakar", Duration: 2 * time.Hour})
	assert.ErrorIs(t, err, iam.ErrElevationDuration)
	_, err = svc.Activate(ctx, sre, iam.ActivateInput{Resource: dkr, Reason: "incident réseau à Dakar", Ticket: "javascript:alert(1)"})
	assert.ErrorIs(t, err, iam.ErrElevationTicket)
	_, err = svc.Activate(ctx, sre, iam.ActivateInput{Resource: iam.Platform, Reason: "incident réseau à Dakar"})
	assert.ErrorIs(t, err, iam.ErrElevationNotEligible, "pas de rôle sur platform")

	e, err := svc.Activate(ctx, sre, iam.ActivateInput{Resource: dkr, Reason: "incident réseau à Dakar",
		Ticket: "https://support.example/t/42", Duration: 15 * time.Minute})
	require.NoError(t, err)
	assert.Equal(t, now.Add(15*time.Minute).Unix(), e.ExpiresAt.Unix())
	assert.Contains(t, hooks.events, "iam.elevations.activate")
	require.Len(t, hooks.activated, 1)

	assert.True(t, covers(sreP, iam.ClustersUpdate, dkr))
	assert.False(t, covers(sreP, iam.ClustersUpdate, iam.Platform), "ne remonte pas au parent")
	assert.False(t, covers(sreP, iam.ClustersUpdate, iam.RegionName("abj")), "autre région")
	assert.False(t, covers(sreP, iam.ClustersList, dkr), "seulement les permissions figées")
	assert.False(t, covers(iam.UserPrincipal(env.owner), iam.ClustersUpdate, dkr), "seulement la personne")

	// Prolonger : remplace l'élévation en cours.
	e2, err := svc.Activate(ctx, sre, iam.ActivateInput{Resource: dkr, Reason: "incident réseau, suite", Duration: time.Hour})
	require.NoError(t, err)
	access, err = svc.Mine(ctx, sre)
	require.NoError(t, err)
	require.Len(t, access.Active, 1)
	assert.Equal(t, e2.ID, access.Active[0].ID)
	require.NotEmpty(t, access.Recent)
	assert.Equal(t, iam.ElevationEndReplaced, access.Recent[0].EndReason)

	// Terme : plus rien après l'heure.
	later := now.Add(61 * time.Minute)
	svc.Now = func() time.Time { return later }
	assert.False(t, covers(sreP, iam.ClustersUpdate, dkr), "expirée")
	svc.Now = func() time.Time { return now }

	// Rendre avant le terme ; seulement la sienne.
	_, err = svc.Release(ctx, env.owner, e2.ID)
	assert.ErrorIs(t, err, iam.ErrElevationNotFound)
	r, err := svc.Release(ctx, sre, e2.ID)
	require.NoError(t, err)
	assert.Equal(t, iam.ElevationEndReleased, r.EndReason)
	assert.False(t, covers(sreP, iam.ClustersUpdate, dkr))

	// Propriétaire : élévation sur platform, qui couvre les descendantes.
	_, err = svc.Activate(ctx, env.owner, iam.ActivateInput{Resource: iam.Platform, Reason: "rotation des clés de watcher"})
	require.NoError(t, err)
	assert.True(t, covers(iam.UserPrincipal(env.owner), iam.ClusterAgentKeysRotate, dkr))

	// Suspension : l'élévation en cours est close avec l'accès.
	_, err = svc.Activate(ctx, sre, iam.ActivateInput{Resource: dkr, Reason: "incident réseau, reprise"})
	require.NoError(t, err)
	_, err = env.svc.Suspend(ctx, iam.UserPrincipal(env.owner), sre, "départ de l'équipe ce jour")
	require.NoError(t, err)
	assert.False(t, covers(sreP, iam.ClustersUpdate, dkr))
	_, err = svc.Activate(ctx, sre, iam.ActivateInput{Resource: dkr, Reason: "incident réseau, reprise"})
	assert.ErrorIs(t, err, iam.ErrElevationNotStaff)

	// Les automates n'ont jamais d'élévation.
	assert.False(t, covers(iam.ServiceAccountPrincipal(sre), iam.ClustersUpdate, dkr))
}
