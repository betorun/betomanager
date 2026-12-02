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

// Validation à deux (ADR 0021 §7.2, lot 6), sur une vraie base.

type fakeApprovalHooks struct {
	mu        sync.Mutex
	events    []string
	requested [][]uuid.UUID
	decided   []string
}

func (h *fakeApprovalHooks) Record(_ context.Context, e iam.StaffEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, e.Action)
}

func (h *fakeApprovalHooks) ApprovalRequested(_ context.Context, _ iam.Approval, approvers []uuid.UUID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requested = append(h.requested, approvers)
}

func (h *fakeApprovalHooks) ApprovalDecided(_ context.Context, a iam.Approval) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.decided = append(h.decided, a.State)
}

func TestE2E_Approval(t *testing.T) {
	env := newStaffEnv(t)
	ctx := context.Background()
	now := time.Now()
	hooks := &fakeApprovalHooks{}
	svc := &iam.ApprovalService{DB: env.db, Engine: env.engine, Hooks: hooks, Now: func() time.Time { return now }}

	// Deux SRE (geste + approbation) et une facturation (approbation, sans le geste).
	sre1 := env.join(t, env.owner, "sre1@betorun.app", sb(iam.RolePlatformSRE, iam.Platform))
	sre2 := env.join(t, env.owner, "sre2@betorun.app", sb(iam.RolePlatformSRE, iam.Platform))
	billing := env.join(t, env.owner, "billing@betorun.app", sb(iam.RolePlatformBilling, iam.Platform))

	g := iam.Gesture{Requester: sre1, Permission: iam.ClustersSetCredentials, Resource: iam.Platform,
		Method: "PUT", Path: "/admin/clusters/k3s-dkr-1/kubeconfig", Body: []byte(`{"kubeconfig":"apiVersion: v1"}`)}

	out, _, err := svc.Gate(ctx, g, "")
	require.NoError(t, err)
	assert.Equal(t, iam.GateNeedReason, out, "première fois : motif demandé")
	_, _, err = svc.Gate(ctx, g, "court")
	assert.ErrorIs(t, err, iam.ErrApprovalReason)

	out, a, err := svc.Gate(ctx, g, "rotation du kubeconfig du cluster de Dakar")
	require.NoError(t, err)
	require.Equal(t, iam.GateCreated, out)
	assert.Equal(t, iam.ApprovalPending, a.State)
	assert.False(t, a.Replayable, "kubeconfig masqué : la console ne le rejoue pas")
	assert.Equal(t, "[masqué]", a.Summary["kubeconfig"])
	require.Len(t, hooks.requested, 1)
	assert.ElementsMatch(t, []uuid.UUID{sre2, env.owner}, hooks.requested[0], "seulement qui détient le geste et l'approbation")

	// Le même geste refait avant décision : la même demande, pas une nouvelle.
	out, again, err := svc.Gate(ctx, g, "")
	require.NoError(t, err)
	assert.Equal(t, iam.GatePending, out)
	assert.Equal(t, a.ID, again.ID)

	// Qui peut décider.
	_, err = svc.Decide(ctx, sre1, a.ID, true, "")
	assert.ErrorIs(t, err, iam.ErrApprovalSelf)
	_, err = svc.Decide(ctx, billing, a.ID, true, "")
	assert.ErrorIs(t, err, iam.ErrApprovalNotAllowed, "sans le geste lui-même")
	list, err := svc.List(ctx, sre2, iam.ApprovalFilter{Open: true})
	require.NoError(t, err)
	require.NotEmpty(t, list)
	assert.True(t, list[0].CanDecide)
	list, err = svc.List(ctx, billing, iam.ApprovalFilter{Open: true})
	require.NoError(t, err)
	assert.False(t, list[0].CanDecide)

	d, err := svc.Decide(ctx, sre2, a.ID, true, "vu avec l'astreinte")
	require.NoError(t, err)
	assert.Equal(t, iam.ApprovalApproved, d.State)
	_, err = svc.Decide(ctx, env.owner, a.ID, false, "")
	assert.ErrorIs(t, err, iam.ErrApprovalClosed, "une seule décision")

	// Un autre geste (autre corps) ne profite pas de l'approbation.
	other := g
	other.Body = []byte(`{"kubeconfig":"autre"}`)
	out, _, err = svc.Gate(ctx, other, "")
	require.NoError(t, err)
	assert.Equal(t, iam.GateNeedReason, out)

	// Le geste identique passe, une seule fois.
	out, ex, err := svc.Gate(ctx, g, "")
	require.NoError(t, err)
	require.Equal(t, iam.GateExecute, out)
	assert.Equal(t, a.ID, ex.ID)
	_, _, err = svc.Gate(ctx, g, "")
	assert.ErrorIs(t, err, iam.ErrApprovalInProgress, "pendant l'exécution")
	require.NoError(t, svc.Finish(ctx, a.ID, 200))
	out, _, err = svc.Gate(ctx, g, "")
	require.NoError(t, err)
	assert.Equal(t, iam.GateNeedReason, out, "consommée : une nouvelle demande est nécessaire")
	mine, err := svc.List(ctx, sre1, iam.ApprovalFilter{Requester: sre1})
	require.NoError(t, err)
	assert.Equal(t, iam.ApprovalExecuted, mine[0].State)

	// Refus, retrait, échéance.
	_, r, err := svc.Gate(ctx, g, "deuxième rotation, même cluster")
	require.NoError(t, err)
	rej, err := svc.Decide(ctx, env.owner, r.ID, false, "pas maintenant")
	require.NoError(t, err)
	assert.Equal(t, iam.ApprovalRejected, rej.State)
	_, c, err := svc.Gate(ctx, g, "troisième essai, après le refus")
	require.NoError(t, err)
	_, err = svc.Cancel(ctx, sre2, c.ID)
	assert.ErrorIs(t, err, iam.ErrApprovalNotFound, "seulement la sienne")
	cancelled, err := svc.Cancel(ctx, sre1, c.ID)
	require.NoError(t, err)
	assert.Equal(t, iam.ApprovalCancelled, cancelled.State)

	_, e, err := svc.Gate(ctx, g, "quatrième essai, laissé sans réponse")
	require.NoError(t, err)
	svc.Now = func() time.Time { return now.Add(iam.ApprovalTTL + time.Minute) }
	_, err = svc.Decide(ctx, sre2, e.ID, true, "")
	assert.ErrorIs(t, err, iam.ErrApprovalClosed, "échue")
	out, _, err = svc.Gate(ctx, g, "")
	require.NoError(t, err)
	assert.Equal(t, iam.GateNeedReason, out, "échue : place à une nouvelle demande")
	svc.Now = func() time.Time { return now }

	// Personne d'autre ne peut approuver : refus (ou mode solo pour l'accès de secours).
	// Tarifs : approuve, mais ne détient pas l'accès de secours.
	env.join(t, env.owner, "pricing@betorun.app", sb(iam.RolePlatformPricing, iam.Platform))
	lone := iam.Gesture{Requester: env.owner, Permission: iam.SupportAssistanceBreakglass, Resource: iam.Platform,
		Method: "POST", Path: "/admin/assistance/breakglass", Body: []byte(`{"organization_id":"o"}`)}
	_, _, err = svc.Gate(ctx, lone, "incident majeur chez un client")
	assert.ErrorIs(t, err, iam.ErrApprovalNoApprover, "le propriétaire est seul à détenir l'accès de secours")
	svc.AllowSoloBreakglass = true
	out, _, err = svc.Gate(ctx, lone, "incident majeur chez un client")
	require.NoError(t, err)
	assert.Equal(t, iam.GateSolo, out)
}
