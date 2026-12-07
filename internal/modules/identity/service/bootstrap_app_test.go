package services

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	authdomain "github.com/thekrauss/kubemanager/internal/modules/auth/domain"
	keycloakadmin "github.com/thekrauss/kubemanager/internal/modules/identity/keycloak"
	identitytypes "github.com/thekrauss/kubemanager/internal/modules/identity/types"
)

// Amorçage par le réseau privé (ADR 0004 de Bisonet) : un compte, pas un
// espace cloud.

// memOrgs : organisations personnelles en mémoire.
type memOrgs struct {
	byUser  map[uuid.UUID]uuid.UUID
	ensured int
}

func (o *memOrgs) PersonalID(_ context.Context, user uuid.UUID) (uuid.UUID, error) {
	return o.byUser[user], nil
}

func (o *memOrgs) EnsurePersonal(_ context.Context, user uuid.UUID) (uuid.UUID, error) {
	o.ensured++
	if id, ok := o.byUser[user]; ok {
		return id, nil
	}
	id := uuid.New()
	o.byUser[user] = id
	return id, nil
}

// kcMesh : compte inscrit par le réseau privé.
type kcMesh struct{ keycloakadmin.KeycloakClient }

func (kcMesh) GetUserByID(_ context.Context, id string) (*keycloakadmin.UserProfile, error) {
	return &keycloakadmin.UserProfile{ID: id, Email: "awa@betorun.test", FullName: "Awa", SignupApp: "mesh"}, nil
}

// noProjects : profils locaux en mémoire, aucun projet ; tout appel au
// service des projets échouerait (nil).
type noProjects struct{ *signupUsers }

func (noProjects) FindFirstActiveByUser(context.Context, uuid.UUID) (*authdomain.ProjectMember, error) {
	return nil, gorm.ErrRecordNotFound
}

func TestBootstrap_MeshWithoutProject(t *testing.T) {
	ctx := context.Background()
	users := noProjects{&signupUsers{byKC: map[string]*authdomain.User{}}}
	orgs := &memOrgs{byUser: map[uuid.UUID]uuid.UUID{}}
	s := NewService(Deps{Keycloak: kcMesh{}, Users: users, ProjectMembers: users, FrontendBaseURL: "https://console.test",
		Apps: testApps, Organizations: orgs,
		HasOrganization: func(_ context.Context, u uuid.UUID) (bool, error) { return orgs.byUser[u] != uuid.Nil, nil }})
	principal := BootstrapPrincipal{KeycloakUserID: "kc-mesh"}

	// Avant : jamais préparé, application d'inscription connue.
	status, err := s.BootstrapStatus(ctx, principal)
	require.NoError(t, err)
	assert.True(t, status.NeverBootstrapped)

	res, err := s.Bootstrap(ctx, principal, identitytypes.BootstrapRequest{App: "mesh"})
	require.NoError(t, err, "aucun projet créé (le service des projets est absent)")
	assert.True(t, res.Created)
	assert.Nil(t, res.Project)
	assert.Empty(t, res.Role)
	user := users.byKC["kc-mesh"]
	require.NotNil(t, user)
	assert.Equal(t, "mesh", user.SignupApp)
	assert.Equal(t, orgs.byUser[user.ID].String(), res.OrganizationID)

	// Rejoué : même organisation, rien de plus.
	again, err := s.Bootstrap(ctx, principal, identitytypes.BootstrapRequest{App: "MESH"})
	require.NoError(t, err)
	assert.Equal(t, res.OrganizationID, again.OrganizationID)

	// La console voit un compte venu du réseau privé, avec son organisation
	// et sans projet : formulaire « premier projet », pas de préparation
	// silencieuse.
	status, err = s.BootstrapStatus(ctx, principal)
	require.NoError(t, err)
	assert.True(t, status.RequiresBootstrap)
	assert.False(t, status.NeverBootstrapped)
	assert.Equal(t, "mesh", status.SignupApp)
	assert.Equal(t, res.OrganizationID, status.OrganizationID)
}

func TestBootstrap_AppChecks(t *testing.T) {
	ctx := context.Background()
	users := noProjects{&signupUsers{byKC: map[string]*authdomain.User{}}}
	s := NewService(Deps{Keycloak: kcMesh{}, Users: users, ProjectMembers: users, FrontendBaseURL: "https://console.test",
		Apps: testApps, Organizations: &memOrgs{byUser: map[uuid.UUID]uuid.UUID{}}})
	_, err := s.Bootstrap(ctx, BootstrapPrincipal{KeycloakUserID: "kc-1"}, identitytypes.BootstrapRequest{App: "evil"})
	assert.ErrorIs(t, err, ErrUnknownApp)
	assert.Empty(t, users.byKC, "rien d'écrit")

	s = NewService(Deps{Keycloak: kcMesh{}, Users: users, FrontendBaseURL: "https://console.test", Apps: testApps})
	_, err = s.Bootstrap(ctx, BootstrapPrincipal{KeycloakUserID: "kc-1"}, identitytypes.BootstrapRequest{App: "mesh"})
	assert.ErrorIs(t, err, ErrIdentityServiceUnavailable, "sans organisations : indisponible, pas de projet par défaut")
	assert.Empty(t, users.byKC)
}
