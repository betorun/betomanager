package router

import (
	"context"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/auth"
	"github.com/thekrauss/kubemanager/internal/auth/social"
	"github.com/thekrauss/kubemanager/internal/auth/sso"
	"github.com/thekrauss/kubemanager/internal/core/configs"
	identitySvc "github.com/thekrauss/kubemanager/internal/modules/identity/service"
	orgRepo "github.com/thekrauss/kubemanager/internal/modules/organizations/repository"
)

// authDeps : authentification gérée par betorun (docs/architecture/auth.md).
// Sessions et second facteur exigent le STS (jetons) et sa clé de
// chiffrement ; l'envoi d'emails n'est actif que s'il est configuré.
func (a *App) authDeps(deps *identitySvc.Deps) error {
	if a.STS == nil {
		return fmt.Errorf("auth: STS required for sessions")
	}
	sealer, err := auth.NewSealer(a.Config.IAM.STSKeyEncryptionKey)
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	deps.Sessions = &auth.Sessions{DB: a.DB, Minter: a.STS}
	deps.Factors = &auth.Factors{DB: a.DB, Sealer: sealer, Pepper: []byte(a.Config.IAM.APIKeyPepper)}
	deps.Factors.Passkeys = &auth.Passkeys{DB: a.DB}
	// Passkeys : identifiant de partie de confiance = hôte de la console ;
	// les autres applications web sont des origines liées (ADR 0004 de
	// Bisonet, /.well-known/webauthn de la console).
	origins := append(identitySvc.AppOrigins(deps.Apps, deps.FrontendBaseURL), a.Config.Frontend.MobilePasskeyOrigins...)
	if wa, err := auth.NewWebAuthn(deps.FrontendBaseURL, origins...); err == nil {
		deps.Factors.Passkeys.WebAuthn = wa
	} else {
		a.Logger.Warnw("auth: passkeys disabled (console address missing or invalid)", "error", err)
	}
	deps.EmailTokens = &auth.EmailTokens{DB: a.DB}
	deps.Limiter = a.Cache
	deps.Logger = a.Logger
	deps.Identities = &auth.Identities{DB: a.DB}
	deps.Devices = &auth.Devices{DB: a.DB}
	deps.Spawner = a.spawner()
	deps.SocialProviders = socialProviders(a.Config.Social)
	if a.Config.SSO.AllowInsecureIssuers {
		a.Logger.Warnw("sso: insecure identity providers allowed (http, private addresses) — local development only")
	}
	a.SSO = &sso.Store{DB: a.DB, Sealer: sealer, OIDC: sso.NewOIDC(a.Config.SSO.AllowInsecureIssuers),
		Resolver: net.DefaultResolver, RedirectURI: strings.TrimRight(deps.FrontendBaseURL, "/") + "/auth/sso/callback",
		RedirectURIs: ssoRedirectURIs(deps.Apps, deps.FrontendBaseURL)}
	deps.SSO = a.SSO

	sender, err := a.mailSender()
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if sender == nil {
		a.Logger.Warnw("auth: mail disabled — registration, email verification and password reset are unavailable")
		return nil
	}
	deps.Mailer = sender
	return nil
}

// socialProviders : fournisseurs dont l'application OAuth est configurée.
func socialProviders(cfg configs.SocialConfig) map[string]social.Provider {
	out := map[string]social.Provider{}
	conv := func(p configs.SocialProviderConfig) social.Config {
		return social.Config{ClientID: p.ClientID, ClientSecret: p.ClientSecret, AuthURL: p.AuthURL, TokenURL: p.TokenURL,
			APIURL: p.APIURL, JWKSURL: p.JWKSURL, Issuer: p.Issuer}
	}
	if cfg.Google.ClientID != "" && cfg.Google.ClientSecret != "" {
		out[social.Google] = social.NewGoogle(conv(cfg.Google))
	}
	if cfg.GitHub.ClientID != "" && cfg.GitHub.ClientSecret != "" {
		out[social.GitHub] = social.NewGitHub(conv(cfg.GitHub))
	}
	return out
}

// frontendApps : applications web de la configuration, pour le service
// d'identité.
func frontendApps(f configs.FrontendConfig) map[string]identitySvc.FrontendApp {
	out := map[string]identitySvc.FrontendApp{}
	for name, app := range f.FrontendApps() {
		out[name] = identitySvc.FrontendApp{BaseURL: app.BaseURL, Name: app.Name}
	}
	return out
}

// ssoRedirectURIs : page de retour SSO de chaque application, console en
// tête, puis par nom.
func ssoRedirectURIs(apps map[string]identitySvc.FrontendApp, consoleURL string) []string {
	console := strings.TrimRight(strings.TrimSpace(consoleURL), "/")
	var out []string
	if console != "" {
		out = append(out, console+"/auth/sso/callback")
	}
	for _, name := range slices.Sorted(maps.Keys(apps)) {
		if base := strings.TrimRight(apps[name].BaseURL, "/"); base != "" && base != console {
			out = append(out, base+"/auth/sso/callback")
		}
	}
	return out
}

// personalOrganizations : organisation personnelle pour le service
// d'identité (amorçage sans projet, ADR 0004 de Bisonet).
type personalOrganizations struct{ db *gorm.DB }

func (o personalOrganizations) PersonalID(ctx context.Context, userID uuid.UUID) (uuid.UUID, error) {
	return orgRepo.PersonalID(ctx, o.db, userID)
}

func (o personalOrganizations) EnsurePersonal(ctx context.Context, userID uuid.UUID) (uuid.UUID, error) {
	return orgRepo.EnsurePersonal(ctx, o.db, userID, "")
}
