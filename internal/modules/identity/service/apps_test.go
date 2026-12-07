package services

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/google/uuid"
	"github.com/thekrauss/kubemanager/internal/auth"
	"github.com/thekrauss/kubemanager/internal/auth/social"
	"github.com/thekrauss/kubemanager/internal/infrastructure/mail"
	authdomain "github.com/thekrauss/kubemanager/internal/modules/auth/domain"
	keycloakadmin "github.com/thekrauss/kubemanager/internal/modules/identity/keycloak"
	identitytypes "github.com/thekrauss/kubemanager/internal/modules/identity/types"
)

// Applications web (ADR 0004 de Bisonet).

var testApps = map[string]FrontendApp{
	"mesh": {BaseURL: "https://mesh.test/", Name: "Bisorun Réseau privé"},
}

func TestNewApps(t *testing.T) {
	apps := newApps(map[string]FrontendApp{" Mesh ": {BaseURL: " https://mesh.test/ "}, "vide": {}}, "https://console.test/")
	assert.Equal(t, map[string]FrontendApp{
		"mesh":    {BaseURL: "https://mesh.test"},
		"console": {BaseURL: "https://console.test"},
	}, apps, "noms en minuscules, « / » final retiré, application sans adresse ignorée, console = frontend.url")

	apps = newApps(map[string]FrontendApp{"console": {BaseURL: "https://autre.test"}}, "https://console.test")
	assert.Equal(t, "https://autre.test", apps["console"].BaseURL, "console nommée : prioritaire")
}

func TestResolveApp(t *testing.T) {
	s := NewService(Deps{FrontendBaseURL: "https://console.test", Apps: testApps}).(*service)
	for in, want := range map[string]string{"": "console", "console": "console", "mesh": "mesh", " MESH ": "mesh"} {
		got, err := s.resolveApp(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"evil", "https://evil.test", "console.evil"} {
		_, err := s.resolveApp(in)
		assert.ErrorIs(t, err, ErrUnknownApp, in)
	}

	s = NewService(Deps{FrontendBaseURL: "https://console.test", Apps: testApps, DefaultApp: "Mesh"}).(*service)
	got, err := s.resolveApp("")
	require.NoError(t, err)
	assert.Equal(t, "mesh", got, "application par défaut réglée")
}

func TestAppLinks(t *testing.T) {
	s := NewService(Deps{FrontendBaseURL: "https://console.test/", Apps: testApps}).(*service)
	assert.Equal(t, "https://mesh.test/reset-password?token=a%2Bb", s.appLink("mesh", pageResetPassword, "a+b"))
	assert.Equal(t, "https://console.test/sign-in", s.appLink("console", pageSignIn, ""))
	assert.Equal(t, "https://console.test/sign-in", s.appLink("", pageSignIn, ""), "jeton d'avant les applications")
	assert.Equal(t, "https://console.test/sign-in", s.appLink("retiree", pageSignIn, ""), "application retirée : défaut")
	assert.Equal(t, "https://console.test/sign-in", s.consoleLink(pageSignIn, ""))
	assert.Equal(t, "Bisorun Réseau privé", s.appBrand("mesh"))
	assert.Equal(t, "Bisorun", s.appBrand("console"))
	assert.Equal(t, "https://console.test/auth/sso/callback", s.SSORedirectURI())
	assert.Equal(t, "https://mesh.test/auth/sso/callback", s.ssoRedirect("mesh"))
}

func TestPasskeyRelatedOrigins(t *testing.T) {
	s := NewService(Deps{FrontendBaseURL: "https://console.test", Apps: map[string]FrontendApp{
		"mesh": {BaseURL: "https://mesh.test/app"}, "net": {BaseURL: "https://bisonet.test"}, "aussi": {BaseURL: "https://mesh.test"},
	}})
	assert.Equal(t, []string{"https://bisonet.test", "https://mesh.test"}, s.PasskeyRelatedOrigins(),
		"origines triées, sans doublon ni la console")
	assert.Equal(t, []string{}, NewService(Deps{FrontendBaseURL: "https://console.test"}).PasskeyRelatedOrigins())
}

// Application inconnue : refusée avant tout appel à l'annuaire, tout envoi
// d'e-mail et tout appel au fournisseur.
func TestUnknownAppRefused(t *testing.T) {
	ctx := context.Background()
	kc := &kcSignup{}
	s := NewService(Deps{Keycloak: kc, Users: &signupUsers{byKC: map[string]*authdomain.User{}}, Mailer: noMail{},
		EmailTokens: &auth.EmailTokens{}, FrontendBaseURL: "https://console.test", Apps: testApps})
	_, err := s.RegisterAccount(ctx, identitytypes.RegisterRequest{Email: "awa@betorun.test",
		Password: "un mot de passe solide 42", FullName: "Awa", App: "evil"}, Client{IP: "1.2.3.4"})
	assert.ErrorIs(t, err, ErrUnknownApp)
	assert.ErrorIs(t, s.RequestPasswordReset(ctx, "awa@betorun.test", "evil", Client{}), ErrUnknownApp)
	assert.ErrorIs(t, s.ResendVerification(ctx, "awa@betorun.test", "evil", Client{}), ErrUnknownApp)
	assert.Empty(t, kc.created)

	p := &fakeProvider{}
	ss := socialService(p)
	_, err = ss.SocialAuthorizeURL(ctx, social.Google, "https://evil.test")
	assert.ErrorIs(t, err, ErrUnknownApp)
	assert.Empty(t, p.redirects)
}

// fakeProvider : retient les adresses de retour ; l'échange s'arrête là.
type fakeProvider struct{ redirects []string }

var errStopExchange = errors.New("stop after exchange")

func (p *fakeProvider) Name() string { return social.Google }

func (p *fakeProvider) AuthCodeURL(state, _, _, redirectURI string) string {
	p.redirects = append(p.redirects, redirectURI)
	return "https://accounts.test/auth?state=" + url.QueryEscape(state)
}

func (p *fakeProvider) Exchange(_ context.Context, _, _, _, redirectURI string) (*social.Profile, error) {
	p.redirects = append(p.redirects, redirectURI)
	return nil, errStopExchange
}

func socialService(p social.Provider) *service {
	return NewService(Deps{Keycloak: &kcSignup{}, Sessions: &auth.Sessions{}, Factors: &auth.Factors{},
		Identities: &auth.Identities{}, StateStore: memState{}, FrontendBaseURL: "https://console.test", Apps: testApps,
		SocialProviders: map[string]social.Provider{social.Google: p}}).(*service)
}

// Google/GitHub : la page de retour est celle de l'application d'où part la
// demande, et le retour réutilise la même adresse (gardée côté serveur).
func TestSocialRedirectPerApp(t *testing.T) {
	ctx := context.Background()
	for app, want := range map[string]string{
		"":     "https://console.test/auth/callback/google",
		"mesh": "https://mesh.test/auth/callback/google",
	} {
		p := &fakeProvider{}
		s := socialService(p)
		res, err := s.SocialAuthorizeURL(ctx, social.Google, app)
		require.NoError(t, err, app)
		u, err := url.Parse(res.URL)
		require.NoError(t, err)
		_, err = s.SocialCallback(ctx, social.Google, identitytypes.SocialCallbackRequest{
			Provider: social.Google, Code: "c", State: u.Query().Get("state")}, Client{IP: "1.2.3.4"})
		assert.ErrorIs(t, err, errStopExchange, app)
		assert.Equal(t, []string{want, want}, p.redirects, app)
	}
}

// E-mails : le lien et l'en-tête suivent l'application de la demande ; sans
// champ app, rien ne change (console, « Bisorun »). Base jetable
// (scripts/iam_e2e_db.sh) : les jetons d'e-mail y sont stockés.
func TestE2E_EmailLinksPerApp(t *testing.T) {
	db := e2eDB(t)
	ctx := context.Background()
	newSvc := func(kc *kcMail, box *mailBox) Service {
		return NewService(Deps{Keycloak: kc, Users: &signupUsers{byKC: map[string]*authdomain.User{}}, Mailer: box,
			EmailTokens: &auth.EmailTokens{DB: db}, FrontendBaseURL: "https://console.test", Apps: testApps})
	}
	register := func(s Service, email, app string) {
		_, err := s.RegisterAccount(ctx, identitytypes.RegisterRequest{Email: email, Password: "un mot de passe solide 42",
			FullName: "Awa", App: app}, Client{IP: "1.2.3.4"})
		require.NoError(t, err)
	}

	t.Run("inscription", func(t *testing.T) {
		for app, want := range map[string]struct{ link, brand, signup string }{
			"":     {"https://console.test/verify-email?token=", "Bisorun", "console"},
			"mesh": {"https://mesh.test/verify-email?token=", "Bisorun Réseau privé", "mesh"},
		} {
			kc, box := &kcMail{}, &mailBox{}
			register(newSvc(kc, box), uniqueEmail(), app)
			require.Len(t, box.sent, 1, app)
			assert.Contains(t, box.sent[0].Text, want.link, app)
			assert.Contains(t, box.sent[0].HTML, ">"+want.brand+"</td>", app)
			assert.Contains(t, box.sent[0].Text, "— "+want.brand+"\n", app)
			require.Len(t, kc.created, 1)
			assert.Equal(t, want.signup, kc.created[0].SignupApp, app)
		}
	})

	t.Run("compte existant", func(t *testing.T) {
		kc, box := &kcMail{}, &mailBox{}
		s := newSvc(kc, box)
		email := uniqueEmail()
		kc.existing = map[string]bool{email: true}
		register(s, email, "mesh")
		require.Len(t, box.sent, 1)
		assert.Contains(t, box.sent[0].Text, "https://mesh.test/sign-in\n")
		assert.Empty(t, kc.created)
	})

	t.Run("mot de passe oublié puis changé", func(t *testing.T) {
		kc, box := &kcMail{}, &mailBox{}
		s := newSvc(kc, box)
		email := uniqueEmail()
		kc.existing = map[string]bool{email: true}
		require.NoError(t, s.RequestPasswordReset(ctx, email, "mesh", Client{IP: "1.2.3.4"}))
		require.Len(t, box.sent, 1)
		tok := tokenIn(t, box.sent[0].Text, "https://mesh.test/reset-password?token=")
		require.NoError(t, s.CompletePasswordReset(ctx, tok, "un nouveau mot de passe 43"))
		require.Len(t, box.sent, 2)
		assert.Contains(t, box.sent[1].Text, "https://mesh.test/sign-in\n", "le jeton a gardé l'application")
		assert.Contains(t, box.sent[1].HTML, ">Bisorun Réseau privé</td>")

		require.NoError(t, s.RequestPasswordReset(ctx, email, "", Client{IP: "1.2.3.4"}))
		tokenIn(t, box.sent[2].Text, "https://console.test/reset-password?token=")
	})

	t.Run("renvoi de la confirmation", func(t *testing.T) {
		kc, box := &kcMail{}, &mailBox{}
		s := newSvc(kc, box)
		email := uniqueEmail()
		kc.unverified = map[string]bool{email: true}
		require.NoError(t, s.ResendVerification(ctx, email, "mesh", Client{IP: "1.2.3.4"}))
		require.Len(t, box.sent, 1)
		tokenIn(t, box.sent[0].Text, "https://mesh.test/verify-email?token=")
	})
}

// tokenIn : jeton du lien qui commence par prefix.
func tokenIn(t *testing.T, text, prefix string) string {
	t.Helper()
	i := strings.Index(text, prefix)
	require.GreaterOrEqual(t, i, 0, "lien %s absent :\n%s", prefix, text)
	rest := text[i+len(prefix):]
	if j := strings.IndexAny(rest, " \n"); j >= 0 {
		rest = rest[:j]
	}
	tok, err := url.QueryUnescape(rest)
	require.NoError(t, err)
	return tok
}

// e2eDB : base jetable de scripts/iam_e2e_db.sh (IAM_E2E=1).
func e2eDB(t *testing.T) *gorm.DB {
	t.Helper()
	if os.Getenv("IAM_E2E") == "" {
		t.Skip("IAM_E2E not set")
	}
	db, err := gorm.Open(postgres.Open("postgres://postgres:pw@127.0.0.1:55433/postgres?sslmode=disable"),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() }) // goleak (leak_test.go)
	return db
}

func uniqueEmail() string { return uuid.NewString()[:8] + "@betorun.test" }

// mailBox : e-mails envoyés.
type mailBox struct{ sent []mail.Message }

func (b *mailBox) Send(_ context.Context, m mail.Message) error {
	b.sent = append(b.sent, m)
	return nil
}

// kcMail : annuaire en mémoire pour les parcours par e-mail.
type kcMail struct {
	keycloakadmin.KeycloakClient
	created    []keycloakadmin.CreateUserInput
	existing   map[string]bool // comptes confirmés
	unverified map[string]bool // comptes à confirmer
}

func (k *kcMail) FindUserByEmail(_ context.Context, email string) (*keycloakadmin.UserProfile, error) {
	switch {
	case k.existing[email]:
		return &keycloakadmin.UserProfile{ID: "kc-" + email, Email: email, FullName: "Awa", Enabled: true, EmailVerified: true}, nil
	case k.unverified[email]:
		return &keycloakadmin.UserProfile{ID: "kc-" + email, Email: email, FullName: "Awa", Enabled: true}, nil
	}
	return nil, keycloakadmin.ErrUserNotFound
}

func (k *kcMail) CreateUser(_ context.Context, in keycloakadmin.CreateUserInput) (*keycloakadmin.UserProfile, error) {
	k.created = append(k.created, in)
	return &keycloakadmin.UserProfile{ID: "kc-" + in.Email, Email: in.Email, FullName: in.FullName, Enabled: true}, nil
}

func (k *kcMail) SetPassword(context.Context, string, string) error { return nil }
func (k *kcMail) MarkEmailVerified(context.Context, string) error   { return nil }
