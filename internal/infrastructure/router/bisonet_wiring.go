package router

import (
	"context"
	"net/http"

	"github.com/loopfz/gadgeto/tonic"
	"go.uber.org/zap"

	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
	bisonetmod "github.com/thekrauss/kubemanager/internal/modules/bisonet"
	bisonetRepo "github.com/thekrauss/kubemanager/internal/modules/bisonet/repository"
	bisonetSvc "github.com/thekrauss/kubemanager/internal/modules/bisonet/service"
)

// startBisonetEvents : lecture du flux d'événements de Bisonet (worker) ;
// rien si bisonet.endpoint est vide. Une seule instance lit (verrou Postgres).
// Les traitements par type d'événement (e-mails du module alerts…) se
// branchent dans Handlers.
func (a *App) startBisonetEvents(ctx context.Context) {
	cfg := a.Config.Bisonet
	if !cfg.Enabled() || a.DB == nil {
		return
	}
	client, err := bisonet.Dial(cfg)
	if err != nil {
		a.Logger.Errorw("bisonet events disabled: invalid configuration", zap.Error(err))
		return
	}
	w := &bisonetSvc.Watcher{
		Source:   &bisonetRepo.GRPCSource{Client: client.CloudSync},
		Store:    &bisonetRepo.Store{DB: a.DB},
		Handlers: map[string]bisonetSvc.Handler{},
		Types:    cfg.Types(),
		Logger:   a.Logger.With("component", "bisonet-events"),
	}
	a.goWith(ctx, "bisonet-events", func(ctx context.Context) {
		defer func() { _ = client.Close() }()
		w.Run(ctx)
	})
}

// newBisonetController : jeton d'inscription Bisonet ; nil si Bisonet n'est
// pas configuré (bisonet.endpoint) ou sans STS.
func (a *App) newBisonetController() *bisonetmod.Controller {
	if a.STS == nil || a.Config == nil || !a.Config.Bisonet.Enabled() {
		return nil
	}
	return &bisonetmod.Controller{STS: a.STS}
}

// addBisonetRoutes : /organizations/:id/bisonet (ADR 0002 de Bisonet).
func addBisonetRoutes(app *App) {
	ctrl := app.Controllers.Bisonet
	if ctrl == nil {
		return
	}
	g := newGuards(app)
	grp := RootGroup.NewGroup("/organizations/:id/bisonet", "Réseau maillé Bisonet").
		Named("Réseau maillé Bisonet", "Réseau maillé privé de l'organisation : relier ses machines sans les exposer sur Internet.")
	grp.AddRoute("/enroll-token", http.MethodPost,
		"Jeton d'inscription (5 minutes) pour relier sa machine au réseau Bisonet de l'organisation, utilisé par la CLI Bisonet",
		g.PersonPerm(iam.BisonetNodesEnroll, security.OrganizationParam("id")),
		tonic.Handler(ctrl.EnrollToken, http.StatusOK))
}
