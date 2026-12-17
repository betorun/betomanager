package router

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"

	"github.com/google/uuid"
	"github.com/loopfz/gadgeto/tonic"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/auth"
	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
	"github.com/thekrauss/kubemanager/internal/modules/alerts"
	alertsSvc "github.com/thekrauss/kubemanager/internal/modules/alerts/service"
	bisonetmod "github.com/thekrauss/kubemanager/internal/modules/bisonet"
	bisonetRepo "github.com/thekrauss/kubemanager/internal/modules/bisonet/repository"
	bisonetSvc "github.com/thekrauss/kubemanager/internal/modules/bisonet/service"
	"github.com/thekrauss/kubemanager/internal/modules/bisonetlogs"
	orgRepo "github.com/thekrauss/kubemanager/internal/modules/organizations/repository"
)

// startBisonetEvents : lecture du flux d'événements de Bisonet (worker) ;
// rien si bisonet.endpoint est vide. Une seule instance lit (verrou Postgres).
// Les e-mails du module alerts sont branchés dans Handlers (sans console
// Bisonet configurée, tout est noté « ignored »).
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
	// E-mails signés Bisonet (appareil en attente, nouvel appareil, règles).
	if n := a.alertNotifier(); n != nil && n.MeshURL != "" {
		w.Handlers = bisonetSvc.AlertHandlers(n)
	}
	a.goWith(ctx, "bisonet-events", func(ctx context.Context) {
		defer func() { _ = client.Close() }()
		w.Run(ctx)
	})
}

// startBisonetCertRenewal : renouvellement du certificat de service de ce
// processus (ADR 0014 de Bisonet), si bisonet.renew_dir est donné. Le
// back-office renouvelle aussi son propre certificat (platform_cert_file).
// Un verrou PostgreSQL par identité : un seul processus renouvelle, les
// autres relisent le dossier.
func (a *App) startBisonetCertRenewal(ctx context.Context, platform bool) {
	cfg := a.Config.Bisonet
	if !cfg.Enabled() || cfg.Insecure || strings.TrimSpace(cfg.RenewDir) == "" || a.DB == nil {
		return
	}
	dials := []func(configs.BisonetConfig) (*bisonet.Client, error){bisonet.Dial}
	if platform {
		dials = append(dials, bisonet.DialPlatform)
	}
	seen := map[*bisonet.CertSource]bool{}
	store := &bisonetRepo.Store{DB: a.DB}
	log := a.Logger.With("component", "bisonet-cert-renewal")
	for _, dial := range dials {
		client, err := dial(cfg)
		if err != nil {
			log.Errorw("bisonet certificate renewal disabled: invalid configuration", zap.Error(err))
			continue
		}
		if client.Certs == nil || seen[client.Certs] {
			_ = client.Close()
			continue
		}
		seen[client.Certs] = true
		r := &bisonet.Renewer{Source: client.Certs, Crypto: client.Crypto, Lock: store.Lock,
			Alert: log.Errorw, Info: log.Infow}
		a.goWith(ctx, "bisonet-cert-renewal", func(ctx context.Context) {
			defer func() { _ = client.Close() }()
			r.Run(ctx, bisonet.RenewEvery)
		})
	}
}

// newBisonetController : jeton d'inscription Bisonet ; nil si Bisonet n'est
// pas configuré (bisonet.endpoint) ou sans STS.
func (a *App) newBisonetController() *bisonetmod.Controller {
	if a.STS == nil || a.Config == nil || !a.Config.Bisonet.Enabled() {
		return nil
	}
	return &bisonetmod.Controller{STS: a.STS, Names: orgNames{db: a.DB}}
}

// orgNames : nom affiché des organisations, pour le jeton d'inscription.
type orgNames struct{ db *gorm.DB }

func (n orgNames) OrganizationName(ctx context.Context, org uuid.UUID) (string, error) {
	if n.db == nil {
		return "", errors.New("no database")
	}
	o, err := orgRepo.Get(ctx, n.db, org)
	if err != nil {
		return "", err
	}
	return o.DisplayName, nil
}

// newBisonetAdminController : administration du réseau, relayée vers le
// control (AdminService, NetworkService, PolicyEngineService) ; nil si
// Bisonet n'est pas configuré. La connexion est paresseuse : un control
// absent au démarrage ne bloque pas l'API.
func (a *App) newBisonetAdminController() *bisonetmod.AdminController {
	if a.Config == nil || !a.Config.Bisonet.Enabled() || a.IAM == nil {
		return nil
	}
	client, err := bisonet.Dial(a.Config.Bisonet)
	if err != nil {
		a.Logger.Errorw("bisonet administration disabled: invalid configuration", zap.Error(err))
		return nil
	}
	return &bisonetmod.AdminController{Admin: client.Admin, Network: client.Network, Policy: client.Policy, IAM: a.IAM}
}

// newBisonetPlatformController : gestes de l'équipe (back-office), avec le
// certificat du back-office (bisonet.platform_cert_file) ; nil si Bisonet
// n'est pas configuré.
func (a *App) newBisonetPlatformController() *bisonetmod.PlatformController {
	if a.Config == nil || !a.Config.Bisonet.Enabled() {
		return nil
	}
	client, err := bisonet.DialPlatform(a.Config.Bisonet)
	if err != nil {
		a.Logger.Errorw("bisonet back-office disabled: invalid configuration", zap.Error(err))
		return nil
	}
	h := &bisonetmod.PlatformController{Admin: client.Admin,
		Plans: &bisonetSvc.Plans{Admin: client.Admin, Tiers: a.Config.Bisonet.Plans}}
	if db := a.DB; db != nil {
		h.OrgNames = func(ctx context.Context, ids []string) (map[string]string, error) {
			var rows []struct{ ID, Name string }
			if err := db.WithContext(ctx).Raw(`SELECT id::text AS id, display_name AS name FROM organizations WHERE id::text IN ?`, ids).
				Scan(&rows).Error; err != nil {
				return nil, err
			}
			out := make(map[string]string, len(rows))
			for _, r := range rows {
				out[r.ID] = r.Name
			}
			return out, nil
		}
	}
	return h
}

// newBisonetDeviceController : `bisonet up` sans clé (code d'appareil, accord
// dans la console Bisonet) ; nil sans Bisonet, STS, Redis ou application
// web « mesh » (frontend.apps) pour la page de validation.
func (a *App) newBisonetDeviceController() *bisonetmod.DeviceController {
	if a.STS == nil || a.Config == nil || !a.Config.Bisonet.Enabled() || a.Cache == nil {
		return nil
	}
	mesh, ok := a.Config.Frontend.FrontendApps()["mesh"]
	if !ok || strings.TrimSpace(mesh.BaseURL) == "" {
		a.Logger.Warnw("bisonet device sign-in disabled: no \"mesh\" web application in frontend.apps")
		return nil
	}
	return &bisonetmod.DeviceController{Store: a.Cache, Limiter: a.Cache, STS: a.STS, Names: orgNames{db: a.DB},
		ConnectURL: strings.TrimRight(mesh.BaseURL, "/") + "/app/connect"}
}

// addBisonetRoutes : /organizations/:id/bisonet (ADR 0002 et 0004 de Bisonet).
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

	addBisonetAdminRoutes(grp, g, app.Controllers.BisonetAdmin)
	addBisonetWebhookRoutes(grp, g, app.Controllers.Alerts)
	addBisonetDeviceRoutes(grp, g, app.Controllers.BisonetDevice)
	addBisonetPlatformRoutes(g, app.Controllers.BisonetPlatform)
	addBisonetLogStreamRoutes(grp, g, app.Controllers.BisonetLogs)
}

// bisonetLogsService : destinations de l'export du journal ; nil sans
// Bisonet ou sans clé de chiffrement des secrets.
func (a *App) bisonetLogsService() *bisonetlogs.Service {
	if a.Config == nil || !a.Config.Bisonet.Enabled() || a.DB == nil {
		return nil
	}
	sealer, err := auth.NewSealer(a.Config.IAM.STSKeyEncryptionKey)
	if err != nil {
		return nil
	}
	svc := &bisonetlogs.Service{DB: a.DB, Sealer: sealer, HTTP: alertsSvc.PublicHTTPClient()}
	if client, err := bisonet.Dial(a.Config.Bisonet); err == nil {
		// Destination network : seulement si l'organisation a activé le
		// journal des flux (lu pour la personne qui la crée).
		svc.FlowLogs = func(ctx context.Context, org uuid.UUID, by string) (bool, error) {
			user, err := uuid.Parse(strings.TrimPrefix(by, "user:"))
			if err != nil {
				return false, nil
			}
			ctx, cancel := context.WithTimeout(bisonet.WithActingUser(ctx, user, bisonet.RoleMember), 10*time.Second)
			defer cancel()
			r, err := client.Admin.GetFlowLogs(ctx, &bisonetv2.TenantRequest{TenantId: org.String()})
			if err != nil {
				return false, betoerrors.Wrap(err, betoerrors.CodeServiceUnavailable, "the Bisonet network could not be reached")
			}
			return r.GetEnabled(), nil
		}
	}
	return svc
}

// newBisonetLogsController : routes de l'export du journal (nil : désactivé).
func (a *App) newBisonetLogsController() *bisonetlogs.Controller {
	svc := a.bisonetLogsService()
	if svc == nil {
		return nil
	}
	return &bisonetlogs.Controller{Service: svc}
}

// startBisonetLogStreams : envoi du journal aux destinations (worker) ; une
// seule instance envoie (verrou Postgres).
func (a *App) startBisonetLogStreams(ctx context.Context) {
	svc := a.bisonetLogsService()
	if svc == nil {
		return
	}
	client, err := bisonet.Dial(a.Config.Bisonet)
	if err != nil {
		a.Logger.Errorw("bisonet log streams disabled: invalid configuration", zap.Error(err))
		return
	}
	s := &bisonetlogs.Sender{Service: svc, Source: client.CloudSync, Locker: &bisonetRepo.Store{DB: a.DB},
		Logger: a.Logger.With("component", "bisonet-log-streams")}
	a.goWith(ctx, "bisonet-log-streams", func(ctx context.Context) {
		defer func() { _ = client.Close() }()
		s.Run(ctx)
	})
}

// addBisonetLogStreamRoutes : export du journal du réseau vers un outil du
// client (ADR 0031 de Bisonet). Lecture : outils du Copilot ; le reste dans
// l'application Bisonet, par la personne (adresses et clés secrètes).
func addBisonetLogStreamRoutes(grp *RouteGroup, g guards, h *bisonetlogs.Controller) {
	if h == nil {
		return
	}
	org := security.OrganizationParam("id")
	grp.AddRoute("/log-streams", http.MethodGet, "Destinations de l'export du journal du réseau Bisonet (webhook, S3, Splunk, Datadog, Axiom, Elasticsearch ; sans secret), avec l'état de l'envoi",
		g.Perm(iam.BisonetAuditRead, org), tonic.Handler(h.List, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_bisonet_log_streams"})
	grp.AddRoute("/log-streams", http.MethodPost, "Envoyer le journal du réseau Bisonet vers un webhook JSON signé, un stockage S3, Splunk HEC, Datadog, Axiom ou Elasticsearch (secret de signature du webhook montré une fois)",
		g.PersonPerm(iam.BisonetLogStreamsManage, org), tonic.Handler(h.Create, http.StatusCreated))
	grp.AddRoute("/log-streams/:streamID", http.MethodPatch, "Renommer, suspendre, reprendre ou changer la destination d'un export du journal Bisonet",
		g.PersonPerm(iam.BisonetLogStreamsManage, org), tonic.Handler(h.Update, http.StatusOK))
	grp.AddRoute("/log-streams/:streamID", http.MethodDelete, "Supprimer une destination de l'export du journal Bisonet",
		g.PersonPerm(iam.BisonetLogStreamsManage, org), tonic.Handler(h.Delete, http.StatusNoContent))
	grp.AddRoute("/log-streams/:streamID/test", http.MethodPost, "Envoyer un événement d'essai à une destination de l'export du journal Bisonet",
		g.PersonPerm(iam.BisonetLogStreamsManage, org), tonic.Handler(h.Test, http.StatusOK))
	grp.AddRoute("/log-streams/:streamID/deliveries", http.MethodGet, "Derniers lots envoyés à une destination de l'export du journal Bisonet (date, nombre, statut)",
		g.Perm(iam.BisonetAuditRead, org), tonic.Handler(h.Deliveries, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_bisonet_log_stream_deliveries"})
}

// addBisonetPlatformRoutes : back-office (équipe). La recherche couvre
// toutes les organisations ; les routes d'une organisation sont inscrites
// à son journal (Staff), comme tout accès de l'équipe.
func addBisonetPlatformRoutes(g guards, h *bisonetmod.PlatformController) {
	if h == nil {
		return
	}
	adm := RootGroup.NewGroup("/admin/bisonet", "Admin — réseau Bisonet des clients (ADR 0021 de Bisonet)").Internal()
	adm.AddRoute("/public-exposures", http.MethodGet,
		"Chercher une adresse publique Bisonet dans toutes les organisations (nom complet, adresse https ou début du nom)",
		g.Perm(iam.BisonetPublicExposuresList, security.PlatformResource), tonic.Handler(h.SearchPublicExposures, http.StatusOK))

	org := RootGroup.NewGroup("/admin/organizations/:id/bisonet", "Admin — réseau Bisonet d'une organisation").Internal()
	org.AddRoute("/public-exposures/:node/suspension", http.MethodPut,
		"Suspendre l'adresse publique d'un appareil (abus), avec un motif montré à l'organisation, ou la rétablir",
		g.Perm(iam.BisonetPublicExposuresSuspend, security.PlatformResource).Staff(security.StaffOrganization("id")),
		tonic.Handler(h.SuspendPublicExposure, http.StatusOK))
	org.AddRoute("/plan", http.MethodGet,
		"Offre Bisonet d'une organisation : débit relayé, adresses publiques",
		g.Perm(iam.BisonetTenantPlansGet, security.PlatformResource).Staff(security.StaffOrganization("id")),
		tonic.Handler(h.GetTenantPlan, http.StatusOK))
	org.AddRoute("/plan", http.MethodPut,
		"Changer l'offre Bisonet d'une organisation (free, standard, premium), avec ses valeurs de la configuration",
		g.Perm(iam.BisonetTenantPlansUpdate, security.PlatformResource).Staff(security.StaffOrganization("id")),
		tonic.Handler(h.SetTenantPlan, http.StatusOK))
}

// addBisonetWebhookRoutes : alertes du réseau envoyées aussi vers Slack,
// Telegram, Discord, Mattermost ou un JSON signé (ADR 0029 de Bisonet,
// lot 4). La liste est un outil du Copilot ; le reste se fait dans
// l'application Bisonet, par la personne (adresses et jetons secrets).
func addBisonetWebhookRoutes(grp *RouteGroup, g guards, h *alerts.Controller) {
	if h == nil {
		return
	}
	org := security.OrganizationParam("id")
	grp.AddRoute("/alert-webhooks", http.MethodGet, "Webhooks d'alertes du réseau Bisonet (adresse masquée, alertes choisies, dernier envoi)",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.ListOrgWebhooks, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_bisonet_alert_webhooks"})
	grp.AddRoute("/alert-webhooks", http.MethodPost, "Ajouter un webhook d'alertes du réseau Bisonet (Slack, Telegram, Discord, Mattermost ou JSON signé ; secret de signature montré une fois)",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.CreateOrgWebhook, http.StatusCreated))
	grp.AddRoute("/alert-webhooks/telegram/chats", http.MethodPost, "Discussions Telegram où le bot a été ajouté (jeton du bot ; rien n'est enregistré)",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.OrgTelegramChats, http.StatusOK))
	grp.AddRoute("/alert-webhooks/:webhookID/events", http.MethodPut, "Choisir les alertes du réseau Bisonet envoyées par un webhook",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.SetOrgWebhookEvents, http.StatusOK))
	grp.AddRoute("/alert-webhooks/:webhookID/test", http.MethodPost, "Envoyer un message d'essai à un webhook d'alertes du réseau Bisonet",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.TestOrgWebhook, http.StatusOK))
	grp.AddRoute("/alert-webhooks/:webhookID", http.MethodDelete, "Supprimer un webhook d'alertes du réseau Bisonet",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.DeleteOrgWebhook, http.StatusNoContent))
}

// addBisonetDeviceRoutes : connexion d'un appareil par le navigateur. Les
// deux routes de l'agent sont publiques (RFC 8628) ; l'accord est donné par
// la personne elle-même, avec le droit d'inscrire une machine.
func addBisonetDeviceRoutes(grp *RouteGroup, g guards, h *bisonetmod.DeviceController) {
	if h == nil {
		return
	}
	agent := RootGroup.NewGroup("/bisonet", "Agent Bisonet").
		Named("Agent Bisonet", "Connexion d'un appareil au réseau Bisonet depuis l'agent, validée dans le navigateur.")
	agent.AddRoute("/device/code", http.MethodPost,
		"Agent Bisonet : demander un code pour connecter cet appareil (RFC 8628), à valider dans la console Bisonet",
		Public(), h.Start)
	agent.AddRoute("/device/token", http.MethodPost,
		"Agent Bisonet : relever le jeton d'inscription une fois la demande validée (authorization_pending tant qu'elle ne l'est pas)",
		Public(), h.Poll)

	org := security.OrganizationParam("id")
	grp.AddRoute("/device", http.MethodGet,
		"Demande de connexion d'un appareil : nom, système et adresse d'origine, montrés avant l'accord",
		g.PersonPerm(iam.BisonetNodesEnroll, org), tonic.Handler(h.Info, http.StatusOK))
	grp.AddRoute("/device/approve", http.MethodPost,
		"Accepter ou refuser la connexion d'un appareil au réseau Bisonet de l'organisation",
		g.PersonPerm(iam.BisonetNodesEnroll, org), tonic.Handler(h.Approve, http.StatusNoContent))
}

// addBisonetAdminRoutes : administration du réseau. Les lectures servent
// aussi au Copilot ; les changements se font dans l'application Bisonet, par
// la personne elle-même (PersonPerm : jamais un agent en son nom). Quelques
// routes s'ouvrent aussi au compte de service de l'opérateur Kubernetes
// (PersonOrServiceAccount, bisonet.k8s.operate, ADR 0028) : clés, services,
// approbation d'une machine d'un service, retrait d'un appareil ; le control
// le borne à ce qu'il a créé.
func addBisonetAdminRoutes(grp *RouteGroup, g guards, h *bisonetmod.AdminController) {
	if h == nil {
		return
	}
	org := security.OrganizationParam("id")
	grp.AddRoute("/nodes", http.MethodGet, "Appareils du réseau Bisonet de l'organisation, avec leur état, leurs adresses et leurs routes",
		g.Perm(iam.BisonetNodesList, org), tonic.Handler(h.ListNodes, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_bisonet_nodes"})
	grp.AddRoute("/nodes/:node", http.MethodGet, "Un appareil du réseau Bisonet",
		g.Perm(iam.BisonetNodesList, org), tonic.Handler(h.GetNode, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_bisonet_node"})
	grp.AddRoute("/nodes/:node/approve", http.MethodPost, "Approuver un appareil en attente : il rejoint le réseau",
		g.PersonPerm(iam.BisonetNodesManage, org), tonic.Handler(h.ApproveNode, http.StatusOK))
	grp.AddRoute("/nodes/:node/tags", http.MethodPut, "Remplacer les étiquettes d'un appareil (règles d'accès par étiquette)",
		g.PersonPerm(iam.BisonetNodesManage, org), tonic.Handler(h.UpdateTags, http.StatusOK))
	grp.AddRoute("/nodes/:node/expiry", http.MethodPut, "Lever ou fixer l'échéance de la clé d'un appareil",
		g.PersonPerm(iam.BisonetNodesManage, org), tonic.Handler(h.SetExpiry, http.StatusOK))
	grp.AddRoute("/nodes/:node/name", http.MethodPut, "Renommer un appareil (nom MagicDNS) ; nom vide : retour au nom de machine",
		g.PersonPerm(iam.BisonetNodesManage, org), tonic.Handler(h.RenameNode, http.StatusOK))
	grp.AddRoute("/nodes/:node/rotate-key", http.MethodPost, "Demander à un appareil de changer sa clé WireGuard, sans coupure, à sa prochaine connexion au réseau",
		g.PersonPerm(iam.BisonetNodesManage, org), tonic.Handler(h.RotateNodeKey, http.StatusOK))
	grp.AddRoute("/nodes/:node/routes", http.MethodPut, "Approuver des sous-réseaux annoncés par un appareil, ou en faire un nœud de sortie",
		g.PersonPerm(iam.BisonetNodesManage, org), tonic.Handler(h.ApproveRoutes, http.StatusOK))
	grp.AddRoute("/nodes/:node/routes", http.MethodDelete, "Retirer l'approbation d'une route ou du nœud de sortie",
		g.PersonPerm(iam.BisonetNodesManage, org), tonic.Handler(h.WithdrawRoute, http.StatusOK))
	grp.AddRoute("/nodes/:node/relay", http.MethodPut, "Accepter un appareil comme relais de l'organisation (il a annoncé son adresse publique)",
		g.PersonPerm(iam.BisonetNodesManage, org), tonic.Handler(h.ApproveRelay, http.StatusOK))
	grp.AddRoute("/nodes/:node/relay", http.MethodDelete, "Ne plus utiliser un appareil comme relais de l'organisation",
		g.PersonPerm(iam.BisonetNodesManage, org), tonic.Handler(h.WithdrawRelay, http.StatusOK))
	grp.AddRoute("/nodes/:node", http.MethodDelete, "Retirer un appareil du réseau (son certificat est révoqué)",
		g.PersonOrServiceAccount(iam.BisonetNodesManage, iam.BisonetK8sOperate, org), tonic.Handler(h.DeleteNode, http.StatusNoContent))

	// Mode check du SSH (ADR 0017 de Bisonet) : la personne qui se connecte
	// confirme elle-même ; le control ne montre la demande qu'à elle.
	grp.AddRoute("/ssh-checks/:check", http.MethodGet, "Connexion SSH à confirmer : appareil client, serveur, compte et durée de l'accord",
		g.PersonPerm(iam.BisonetNodesList, org), tonic.Handler(h.GetSSHCheck, http.StatusOK))
	grp.AddRoute("/ssh-checks/:check/approve", http.MethodPost, "Accepter sa propre connexion SSH (authentification de moins de 10 minutes)",
		g.RecentAuthentication(g.PersonPerm(iam.BisonetNodesList, org), bisonetmod.SSHCheckMaxAuthAge), tonic.Handler(h.ApproveSSHCheck, http.StatusOK))
	grp.AddRoute("/ssh-checks/:check/deny", http.MethodPost, "Refuser une connexion SSH faite à son nom",
		g.PersonPerm(iam.BisonetNodesList, org), tonic.Handler(h.DenySSHCheck, http.StatusOK))

	// Services virtuels (ADR 0019 de Bisonet) : lecture pour tout membre,
	// changements réservés aux administrateurs du réseau (le control revérifie).
	grp.AddRoute("/services", http.MethodGet, "Services virtuels Bisonet : nom, ports, adresse stable et qui les sert (y compris ceux publiés par l'opérateur d'un cluster)",
		g.Perm(iam.BisonetNodesList, org), tonic.Handler(h.ListServices, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_bisonet_services",
			Hint: "Services published by the Bisonet Kubernetes operator have a description starting with \"bisonet-operator: <cluster>/<namespace>/<service>\". The person installs the operator on their cluster with Helm (Kubernetes page of the Bisonet console), with a service account holding roles/bisonet.k8sOperator; you never install it."})
	grp.AddRoute("/services", http.MethodPost, "Créer un service virtuel (nom, description, ports)",
		g.PersonOrServiceAccount(iam.BisonetPolicyUpdate, iam.BisonetK8sOperate, org), tonic.Handler(h.CreateService, http.StatusCreated))
	grp.AddRoute("/services/:service", http.MethodPut, "Changer la description et les ports d'un service virtuel",
		g.PersonOrServiceAccount(iam.BisonetPolicyUpdate, iam.BisonetK8sOperate, org), tonic.Handler(h.UpdateService, http.StatusOK))
	grp.AddRoute("/services/:service", http.MethodDelete, "Supprimer un service virtuel (ses clients perdent l'accès)",
		g.PersonOrServiceAccount(iam.BisonetPolicyUpdate, iam.BisonetK8sOperate, org), tonic.Handler(h.DeleteService, http.StatusNoContent))
	grp.AddRoute("/services/:service/hosts/:node", http.MethodPut, "Approuver une machine pour servir un service virtuel",
		g.PersonOrServiceAccount(iam.BisonetPolicyUpdate, iam.BisonetK8sOperate, org), tonic.Handler(h.ApproveServiceHost, http.StatusOK))
	grp.AddRoute("/services/:service/hosts/:node", http.MethodDelete, "Retirer une machine d'un service virtuel",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.RemoveServiceHost, http.StatusOK))

	// Exposition publique (ADR 0021 de Bisonet) : lecture pour tout membre ;
	// fermer ou réautoriser une adresse, administrateurs du réseau (le
	// control exige le rôle admin, déduit de bisonet.policy.update). La
	// suspension par l'exploitation passe par le back-office.
	grp.AddRoute("/public-exposures", http.MethodGet, "Adresses publiques des appareils : état, trafic des 30 derniers jours et plafond de l'offre",
		g.Perm(iam.BisonetNodesList, org), tonic.Handler(h.ListPublicExposures, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_bisonet_public_exposures"})
	grp.AddRoute("/public-exposures/:node", http.MethodPut, "Fermer l'adresse publique d'un appareil (il ne peut plus la rouvrir) ou la réautoriser",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.SetPublicExposureBlocked, http.StatusOK))

	grp.AddRoute("/keys", http.MethodGet, "Clés d'inscription du réseau Bisonet, sans leur secret",
		g.Perm(iam.BisonetKeysList, org), tonic.Handler(h.ListKeys, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_bisonet_keys"})
	grp.AddRoute("/keys", http.MethodPost, "Créer une clé d'inscription (secret montré une seule fois) pour inscrire des serveurs sans connexion",
		g.PersonOrServiceAccount(iam.BisonetKeysManage, iam.BisonetK8sOperate, org), tonic.Handler(h.CreateKey, http.StatusCreated))
	grp.AddRoute("/keys/:key", http.MethodDelete, "Révoquer une clé d'inscription (les appareils déjà inscrits restent)",
		g.PersonOrServiceAccount(iam.BisonetKeysManage, iam.BisonetK8sOperate, org), tonic.Handler(h.RevokeKey, http.StatusNoContent))

	grp.AddRoute("/acl", http.MethodGet, "Règles d'accès du réseau Bisonet : qui peut joindre quoi",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.GetPolicy, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_bisonet_acl"})
	grp.AddRoute("/acl", http.MethodPut, "Enregistrer de nouvelles règles d'accès (nouvelle version, refus si elles ont changé entre-temps)",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.UpdatePolicy, http.StatusOK))
	grp.AddRoute("/acl/validate", http.MethodPost, "Vérifier des règles d'accès sans les enregistrer",
		g.PersonPerm(iam.BisonetPolicyGet, org), tonic.Handler(h.ValidatePolicy, http.StatusOK))
	// Historique, retour arrière, test et aperçu (ADR 0030 de Bisonet). Un
	// brouillon (« policy ») n'est envoyé que par la personne.
	grp.AddRoute("/acl/versions", http.MethodGet, "Historique des règles d'accès : versions, auteur et date, sans les textes",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.ListPolicyVersions, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_bisonet_acl_versions"})
	grp.AddRoute("/acl/versions/:version", http.MethodGet, "Texte d'une version des règles d'accès",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.GetPolicyVersion, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_bisonet_acl_version"})
	grp.AddRoute("/acl/rollback", http.MethodPost, "Remettre en vigueur une ancienne version des règles d'accès (refus si elles ont changé entre-temps)",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.RollbackPolicy, http.StatusOK))
	grp.AddRoute("/acl/evaluate", http.MethodGet, "Tester si une personne, une étiquette ou un appareil peut joindre une destination (règles en vigueur)",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.EvaluateCurrent, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "check_bisonet_access"})
	grp.AddRoute("/acl/evaluate", http.MethodPost, "Tester si une personne, une étiquette ou un appareil peut joindre une destination, sur les règles en vigueur ou un brouillon",
		g.PersonPerm(iam.BisonetPolicyGet, org), tonic.Handler(h.EvaluateAccess, http.StatusOK))
	grp.AddRoute("/acl/preview", http.MethodGet, "Aperçu : ce qu'une personne, une étiquette ou un projet peut joindre, et qui peut le joindre (règles en vigueur)",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.PreviewCurrent, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "preview_bisonet_access"})
	grp.AddRoute("/acl/preview", http.MethodPost, "Aperçu de ce qu'un sujet peut joindre, sur les règles en vigueur ou un brouillon",
		g.PersonPerm(iam.BisonetPolicyGet, org), tonic.Handler(h.PreviewAccess, http.StatusOK))

	grp.AddRoute("/dns", http.MethodGet, "Réglages DNS du réseau Bisonet : noms des appareils, serveurs, enregistrements",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.GetDNS, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_bisonet_dns"})
	grp.AddRoute("/dns", http.MethodPut, "Modifier les réglages DNS du réseau Bisonet",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.UpdateDNS, http.StatusOK))

	grp.AddRoute("/offline-alerts", http.MethodGet, "Alertes « appareil hors ligne » du réseau Bisonet : étiquettes surveillées et délai",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.GetOfflineAlerts, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_bisonet_offline_alerts"})
	grp.AddRoute("/offline-alerts", http.MethodPut, "Choisir les appareils surveillés (par étiquette) et le délai avant l'alerte « hors ligne »",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.UpdateOfflineAlerts, http.StatusOK))

	grp.AddRoute("/network-flow-logs", http.MethodGet, "Journal des flux réseau Bisonet (qui joint quoi, par minute) : activé ou non",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.GetFlowLogs, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_bisonet_network_flow_logs"})
	grp.AddRoute("/network-flow-logs", http.MethodPut, "Activer ou couper le journal des flux réseau Bisonet (désactivé par défaut ; exportable par log-streams)",
		g.PersonPerm(iam.BisonetLogStreamsManage, org), tonic.Handler(h.UpdateFlowLogs, http.StatusOK))

	// Offre Bisonet de l'organisation en lecture (page Réglages) : ce
	// qu'elle comprend, sans débits relayés ; changer d'offre reste au
	// back-office.
	grp.AddRoute("/plan", http.MethodGet, "Offre Bisonet de l'organisation : appareils, relais et adresses publiques compris, conservation du journal, approbation des appareils",
		g.Perm(iam.BisonetNodesList, org), tonic.Handler(h.GetNetworkPlan, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_bisonet_plan"})

	// Réglages du réseau (ADR 0012 de Bisonet, complément) : lus par tout
	// membre ; changés par un administrateur dans l'application Bisonet.
	grp.AddRoute("/settings", http.MethodGet, "Réglages du réseau Bisonet : approbation des nouveaux appareils, durée des clés des appareils",
		g.Perm(iam.BisonetNodesList, org), tonic.Handler(h.GetNetworkSettings, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_bisonet_settings"})
	grp.AddRoute("/settings", http.MethodPut, "Changer les réglages du réseau Bisonet (remplacés en entier) : approbation des nouveaux appareils, durée des clés de 1 à 180 jours",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.UpdateNetworkSettings, http.StatusOK))

	grp.AddRoute("/file-sharing", http.MethodGet, "Envoi de fichiers entre appareils Bisonet : activé ou non (activé par défaut)",
		g.Perm(iam.BisonetPolicyGet, org), tonic.Handler(h.GetFileSharing, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "get_bisonet_file_sharing"})
	grp.AddRoute("/file-sharing", http.MethodPut, "Activer ou couper l'envoi de fichiers entre les appareils Bisonet de l'organisation",
		g.PersonPerm(iam.BisonetPolicyUpdate, org), tonic.Handler(h.UpdateFileSharing, http.StatusOK))

	grp.AddRoute("/audit", http.MethodGet, "Journal du réseau Bisonet : qui a fait quoi, sur quel appareil (inscriptions, approbations, règles, connexions refusées)",
		g.Perm(iam.BisonetAuditRead, org), tonic.Handler(h.QueryAudit, http.StatusOK)).
		ForCopilot(CopilotTool{Name: "list_bisonet_audit"})
}
