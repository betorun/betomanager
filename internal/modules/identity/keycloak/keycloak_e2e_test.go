package keycloak

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Annuaire réel (montée de version de Keycloak) : realm posé par le bootstrap
// de production (docker/keycloak/bootstrap.sh), secrets de ses deux clients
// confidentiels. Tout ce que le backend demande à Keycloak y passe.
//
//	KEYCLOAK_E2E_URL=http://keycloak:8080 KEYCLOAK_E2E_ADMIN_SECRET=… \
//	KEYCLOAK_E2E_AUTH_SECRET=… go test ./internal/modules/identity/keycloak/ -run E2E
func TestE2E_KeycloakDirectory(t *testing.T) {
	base := os.Getenv("KEYCLOAK_E2E_URL")
	if base == "" {
		t.Skip("KEYCLOAK_E2E_URL not set")
	}
	c, err := New(AdminConfig{
		ClientID: "kubemanager-admin", ClientSecret: os.Getenv("KEYCLOAK_E2E_ADMIN_SECRET"),
		AuthClientID: "betorun-auth", AuthClientSecret: os.Getenv("KEYCLOAK_E2E_AUTH_SECRET"),
		Timeout: 10 * time.Second,
	}, strings.TrimRight(base, "/")+"/realms/kubemanager")
	require.NoError(t, err)
	ctx := context.Background()
	email := "e2e-" + uuid.NewString()[:8] + "@example.com"
	const pw = "Un-mot-de-passe-solide-42"

	// Inscription : compte, attributs du profil.
	u, err := c.CreateUser(ctx, CreateUserInput{Email: email, Password: pw, FullName: "Awa Diop", PhoneNumber: "+221770000000", Country: "SN", Enabled: true})
	require.NoError(t, err)
	_, err = c.CreateUser(ctx, CreateUserInput{Email: email, Password: pw, Enabled: true})
	assert.ErrorIs(t, err, ErrUserAlreadyExists)

	got, err := c.GetUserByID(ctx, u.ID)
	require.NoError(t, err)
	assert.Equal(t, email, got.Email)
	assert.Equal(t, "Awa Diop", got.FullName)
	assert.Equal(t, "SN", got.Country, "attribut du profil gardé")
	assert.Equal(t, "+221770000000", got.PhoneNumber)
	found, err := c.FindUserByEmail(ctx, email)
	require.NoError(t, err)
	assert.Equal(t, u.ID, found.ID)

	// Connexion par le backend (grant password du client confidentiel).
	require.NoError(t, c.MarkEmailVerified(ctx, u.ID))
	chk, err := c.VerifyPassword(ctx, email, pw)
	require.NoError(t, err)
	assert.Equal(t, u.ID, chk.Subject)
	assert.True(t, chk.EmailVerified)
	_, err = c.VerifyPassword(ctx, email, "mauvais")
	assert.ErrorIs(t, err, ErrInvalidCredentials)

	has, err := c.HasPassword(ctx, u.ID)
	require.NoError(t, err)
	assert.True(t, has)
	require.NoError(t, c.SetPassword(ctx, u.ID, pw+"-neuf"))
	_, err = c.VerifyPassword(ctx, email, pw+"-neuf")
	require.NoError(t, err)

	// Compte sans mot de passe (connexion Google/GitHub).
	social, err := c.CreateUser(ctx, CreateUserInput{Email: "s-" + email, WithoutPassword: true, Enabled: true, EmailVerified: true})
	require.NoError(t, err)
	has, err = c.HasPassword(ctx, social.ID)
	require.NoError(t, err)
	assert.False(t, has)

	// Rôles du client de l'API.
	require.NoError(t, c.AssignClientRole(ctx, u.ID, "kubemanager-api", "PROJECT_ADMIN"))
	require.NoError(t, c.RevokeClientRole(ctx, u.ID, "kubemanager-api", "PROJECT_ADMIN"))

	_, err = c.GetUserByID(ctx, uuid.NewString())
	assert.ErrorIs(t, err, ErrUserNotFound)
}
