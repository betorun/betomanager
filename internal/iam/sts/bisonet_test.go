package sts

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// memService : STS avec une clé en mémoire (sans base).
func memService(t *testing.T, now time.Time) *Service {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	ring := &KeyRing{now: func() time.Time { return now }, keys: map[string]*signingKey{
		"k1": {kid: "k1", private: priv, createdAt: now.Add(-time.Hour), activateAt: now.Add(-time.Hour)},
	}}
	s := NewService("https://api.bisocloud.com/kmanager/v1/iam", ring, nil)
	s.SetNow(func() time.Time { return now })
	return s
}

func parse(t *testing.T, s *Service, raw string) Claims {
	t.Helper()
	var c Claims
	_, err := jwt.ParseWithClaims(raw, &c, func(*jwt.Token) (any, error) { return &s.Keys.keys["k1"].private.PublicKey, nil },
		jwt.WithTimeFunc(s.now))
	require.NoError(t, err)
	return c
}

func TestMintBisonetEnrollment(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	s := memService(t, now)
	user, sid, org := uuid.New(), uuid.New(), uuid.New()

	raw, exp, err := s.MintBisonetEnrollment(BisonetEnrollment{UserID: user, SessionID: sid, ACR: "gold", Organization: org})
	require.NoError(t, err)
	assert.Equal(t, now.Add(5*time.Minute), exp)

	c := parse(t, s, raw)
	assert.Equal(t, jwt.ClaimStrings{BisonetAudience}, c.Audience, "audience dédiée, jamais betorun-api")
	assert.Equal(t, s.Issuer, c.Issuer)
	assert.Equal(t, string(iam.UserPrincipal(user)), c.Subject)
	assert.Equal(t, org.String(), c.Org, "organisation signée")
	assert.Equal(t, MethodBisonetEnroll, c.Method)
	assert.Equal(t, sid.String(), c.SessionID)
	assert.Equal(t, "gold", c.ACR)
	assert.Zero(t, c.AuthTime, "aucune action sensible")
	assert.Empty(t, c.AMR)
	assert.Equal(t, 5*time.Minute, c.ExpiresAt.Sub(c.IssuedAt.Time))
	assert.NotEmpty(t, c.ID)
	assert.Empty(t, c.OrgName, "sans nom : pas de claim")
}

// Le nom affiché de l'organisation voyage dans le jeton, nettoyé.
func TestMintBisonetEnrollmentOrgName(t *testing.T) {
	s := memService(t, time.Now())
	base := BisonetEnrollment{UserID: uuid.New(), SessionID: uuid.New(), Organization: uuid.New()}
	long := strings.Repeat("é", 250)
	for in, want := range map[string]string{
		"  Acme Gabon ": "Acme Gabon",
		long:            strings.Repeat("é", maxBisonetOrgName),
		"   ":           "",
	} {
		e := base
		e.OrganizationName = in
		raw, _, err := s.MintBisonetEnrollment(e)
		require.NoError(t, err)
		assert.Equal(t, want, parse(t, s, raw).OrgName)
	}
}

func TestMintBisonetEnrollmentRejects(t *testing.T) {
	s := memService(t, time.Now())
	u, sid, org := uuid.New(), uuid.New(), uuid.New()
	for name, e := range map[string]BisonetEnrollment{
		"sans personne":     {SessionID: sid, Organization: org},
		"sans session":      {UserID: u, Organization: org},
		"sans organisation": {UserID: u, SessionID: sid},
	} {
		_, _, err := s.MintBisonetEnrollment(e)
		assert.Error(t, err, name)
	}
}

// Un jeton Bisonet ne vaut rien sur l'API Bisocloud.
func TestVerifyRefusesBisonetTokens(t *testing.T) {
	now := time.Now()
	s := memService(t, now)
	user, sid := uuid.New(), uuid.New()
	raw, _, err := s.MintBisonetEnrollment(BisonetEnrollment{UserID: user, SessionID: sid, Organization: uuid.New()})
	require.NoError(t, err)
	_, err = s.Verify(context.Background(), raw)
	assert.ErrorIs(t, err, ErrInvalidToken, "audience bisonet refusée par l'API")

	// Même avec l'audience de l'API, un jeton qui porte une organisation ou la
	// méthode Bisonet est refusé (défense en profondeur).
	principal := iam.UserPrincipal(user)
	s.status[string(principal)+"|"+sessionRefPrefix+sid.String()] = statusEntry{ok: true, checked: now}
	for name, c := range map[string]Claims{
		"btr_org":         {Method: MethodSession, Org: uuid.NewString()},
		"btr_org_name":    {Method: MethodSession, OrgName: "Acme"},
		"méthode bisonet": {Method: MethodBisonetEnroll},
	} {
		c.Subject, c.KeyID, c.SessionID = string(principal), sessionRefPrefix+sid.String(), sid.String()
		forged, _, err := s.mint(c, time.Minute)
		require.NoError(t, err)
		_, err = s.Verify(context.Background(), forged)
		assert.ErrorIs(t, err, ErrInvalidToken, name)
	}
	// Témoin : le même jeton de session, sans ces marques, est accepté.
	ok, _, err := s.mint(Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: string(principal)}, Method: MethodSession,
		KeyID: sessionRefPrefix + sid.String(), SessionID: sid.String()}, time.Minute)
	require.NoError(t, err)
	_, err = s.Verify(context.Background(), ok)
	assert.NoError(t, err)
}
