package router

import (
	"context"
	"strings"
	"time"

	"github.com/thekrauss/kubemanager/internal/audit"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/thekrauss/kubemanager/internal/auth"
	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/modules/assistance"
)

// iamInvalidateChannel : changements de bindings diffusés entre process
// (réplicas de l'API, worker Temporal qui crée les projets…).
const iamInvalidateChannel = "iam:invalidate"

// startIAMSync : un changement de bindings invalide le cache IAM local et
// celui des autres process. Un retrait de droit prend ainsi effet partout
// sans attendre l'expiration du cache (iam.DefaultCacheTTL reste le filet).
func (a *App) startIAMSync(ctx context.Context) {
	origin := uuid.NewString()

	iam.OnBindingsChanged(func(p iam.Principal) {
		a.IAM.Invalidate(p)
		if err := a.Redis.Publish(ctx, iamInvalidateChannel, origin+"|"+string(p)).Err(); err != nil {
			a.Logger.Warnw("iam invalidation publish failed", "principal", p, "error", err)
		}
	})

	sub := a.Redis.Subscribe(ctx, iamInvalidateChannel)
	a.goWith(ctx, "iam-sync", func(ctx context.Context) {
		defer func() {
			if err := sub.Close(); err != nil {
				a.Logger.Warnw("iam invalidation unsubscribe failed", "error", err)
			}
		}()
		consumeInvalidations(ctx, sub.Channel(), origin, a.IAM.Invalidate)
	})
}

// consumeInvalidations : applique les invalidations reçues des autres
// process jusqu'à l'annulation de ctx ou la fermeture du canal. Avant, la
// boucle ne regardait que le canal, qui ne se ferme qu'avec l'abonnement :
// elle ne s'arrêtait jamais.
func consumeInvalidations(ctx context.Context, ch <-chan *redis.Message, origin string, invalidate func(iam.Principal)) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			from, principal, found := strings.Cut(msg.Payload, "|")
			if !found || from == origin {
				continue
			}
			invalidate(iam.Principal(principal))
		}
	}
}

// platformReconcileEvery : délai maximal pour qu'un changement de la liste du
// staff (configuration) prenne effet.
const platformReconcileEvery = 10 * time.Minute

// startPlatformRolesReconciler : aligne les rôles staff sur la configuration,
// au démarrage puis périodiquement (un membre du staff qui ouvre sa première
// session reçoit son rôle au passage suivant).
func (a *App) startPlatformRolesReconciler(ctx context.Context) {
	// Propriétaires d'abord : l'ancien rôle d'administrateur, retiré ensuite,
	// n'est jamais retiré avant que le propriétaire n'ait le sien (ADR 0021 §11).
	desired := []iam.PlatformRoleAssignment{
		{Role: iam.RolePlatformOwner, Emails: a.Config.IAM.Owners()},
		{Role: iam.RolePlatformSupport, Emails: a.Config.IAM.PlatformSupport},
		{Role: iam.RolePlatformAdmin},
	}
	run := func() {
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		res, err := iam.ReconcilePlatformRoles(rctx, a.DB, desired, "system:config")
		if err != nil {
			a.Logger.Errorw("platform roles reconciliation failed", "error", err)
			return
		}
		// Chaque changement de rôle staff laisse une trace dans le journal d'audit.
		w := &audit.GormWriter{DB: a.DB}
		for kind, list := range map[string][]string{"binding_added": res.Added, "binding_removed": res.Removed} {
			for _, b := range list {
				a.Logger.Infow("platform role reconciled", kind, b)
				if err := w.Write(rctx, &audit.Entry{Principal: "system:config", Action: "iam.platformRoles.reconcile",
					Resource: string(iam.Platform), Decision: audit.DecisionAllow,
					Metadata: map[string]any{kind: b}}); err != nil {
					a.Logger.Errorw("audit write failed", "error", err)
				}
			}
		}
		// Retirés de la configuration : suspendus avec leurs accès ; restent
		// leurs sessions (jetons délégués compris) et leurs accès d'assistance.
		for _, sus := range res.Suspended {
			a.afterConfigSuspension(rctx, w, sus)
		}
		if len(res.UnknownEmails) > 0 {
			a.Logger.Warnw("platform staff without account yet (first login pending)", "emails", res.UnknownEmails)
		}
	}
	run()
	a.goWith(ctx, "platform-roles", func(ctx context.Context) {
		t := time.NewTicker(platformReconcileEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				run()
			}
		}
	})
}

// afterConfigSuspension : suite d'une suspension par la réconciliation, comme
// celle du back-office (StaffHooks.StaffSuspended), et trace au journal.
func (a *App) afterConfigSuspension(ctx context.Context, w audit.Writer, sus iam.SuspendedFromConfig) {
	const actor = "system:config"
	var as *assistance.Service
	if a.Controllers.Assistance != nil {
		as = a.Controllers.Assistance.Service
	} else {
		as = &assistance.Service{DB: a.DB, Audit: &audit.GormWriter{DB: a.DB}}
	}
	if _, err := as.CloseAllForStaff(ctx, sus.UserID, actor, "retrait de la configuration"); err != nil {
		a.Logger.Errorw("close assistance after config suspension failed", "user", sus.UserID, "error", err)
	}
	if err := (&auth.Sessions{DB: a.DB}).RevokeAll(ctx, sus.UserID, uuid.Nil, "staff_suspended"); err != nil {
		a.Logger.Errorw("revoke sessions after config suspension failed", "user", sus.UserID, "error", err)
	}
	if err := w.Write(ctx, &audit.Entry{Principal: actor, Action: "iam.staff.suspend", Resource: string(iam.Platform),
		Decision: audit.DecisionAllow, Metadata: map[string]any{"target": sus.UserID.String(),
			"reason": iam.StaffReasonRemovedFromConfig, "removed": sus.Removed, "teams": sus.Teams}}); err != nil {
		a.Logger.Errorw("audit write failed", "error", err)
	}
}
