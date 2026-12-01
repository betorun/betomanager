package services

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/core/country"
	authdomain "github.com/thekrauss/kubemanager/internal/modules/auth/domain"
	authrepos "github.com/thekrauss/kubemanager/internal/modules/auth/repository"
	keycloakadmin "github.com/thekrauss/kubemanager/internal/modules/identity/keycloak"
	identitytypes "github.com/thekrauss/kubemanager/internal/modules/identity/types"
)

type kcProfile struct{ keycloakadmin.KeycloakClient }

func (kcProfile) GetUserByID(context.Context, string) (*keycloakadmin.UserProfile, error) {
	return &keycloakadmin.UserProfile{Email: "awa@betorun.test", FullName: "Awa"}, nil
}

// noLocalUser : comme le vrai dépôt, (nil, nil) quand l'utilisateur n'existe pas.
type noLocalUser struct{ authrepos.AuthRepository }

func (noLocalUser) FindByKeycloakUserID(context.Context, string) (*authdomain.User, error) {
	return nil, nil
}

// Première visite (aucun profil local) : statut « à provisionner », pas de 500.
func TestBootstrapStatus_FirstVisit(t *testing.T) {
	s := NewService(Deps{Keycloak: kcProfile{}, Users: noLocalUser{}})
	status, err := s.BootstrapStatus(context.Background(), BootstrapPrincipal{KeycloakUserID: "kc-1"})
	require.NoError(t, err)
	assert.True(t, status.RequiresBootstrap)
	assert.False(t, status.Bootstrapped)
	assert.Equal(t, "awa@betorun.test", status.Email)
	assert.Nil(t, status.InternalUserID)
	assert.True(t, status.NeverBootstrapped)
}

// Pays saisi en clair (« Cameroun ») : refusé avant toute écriture (400), au
// lieu d'atteindre la colonne CHAR(2) et de finir en 500.
func TestBootstrap_RejectsCountryName(t *testing.T) {
	s := NewService(Deps{Keycloak: kcProfile{}, Users: noLocalUser{}})
	_, err := s.Bootstrap(context.Background(), BootstrapPrincipal{KeycloakUserID: "kc-1"},
		identitytypes.BootstrapRequest{Country: "Cameroun"})
	require.ErrorIs(t, err, country.ErrInvalid)
}

// knownUser : profil local créé à la connexion (pays CHAR(2) vide → espaces),
// sans aucun projet actif.
type knownUser struct{ authrepos.AuthRepository }

func (knownUser) FindByKeycloakUserID(context.Context, string) (*authdomain.User, error) {
	return &authdomain.User{ID: uuid.New(), Email: "awa@betorun.test", Country: "  "}, nil
}

func (knownUser) FindFirstActiveByUser(context.Context, uuid.UUID) (*authdomain.ProjectMember, error) {
	return nil, gorm.ErrRecordNotFound
}

// Connexion Google/GitHub : le profil local existe déjà (créé à la connexion),
// mais aucun projet n'a jamais été préparé → préparation sans formulaire.
// Après la suppression d'un projet (organisation déjà là) : formulaire.
func TestBootstrapStatus_NeverBootstrapped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		hasOrg bool
		want   bool
	}{{"jamais de projet", false, true}, {"projet supprimé", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewService(Deps{Keycloak: kcProfile{}, Users: knownUser{}, ProjectMembers: knownUser{},
				HasOrganization: func(context.Context, uuid.UUID) (bool, error) { return tc.hasOrg, nil }})
			status, err := s.BootstrapStatus(context.Background(), BootstrapPrincipal{KeycloakUserID: "kc-1"})
			require.NoError(t, err)
			assert.True(t, status.RequiresBootstrap)
			assert.NotNil(t, status.InternalUserID)
			assert.Equal(t, tc.want, status.NeverBootstrapped)
			assert.Equal(t, "", status.Country) // espaces du CHAR(2) retirés
		})
	}
}
