package bisonet

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam/sts"
)

type minter struct {
	got   sts.BisonetEnrollment
	calls int
}

func (m *minter) MintBisonetEnrollment(e sts.BisonetEnrollment) (string, time.Time, error) {
	m.got = e
	m.calls++
	return "tok", time.Unix(1, 0), nil
}

func ctx(set map[string]string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	for k, v := range set {
		c.Set(k, v)
	}
	return c
}

func TestEnrollToken(t *testing.T) {
	m := &minter{}
	h := &Controller{STS: m}
	user, session, org := uuid.New(), uuid.New(), uuid.New()

	out, err := h.EnrollToken(ctx(map[string]string{"authMethod": "bearer", "internalUserID": user.String(), "sessionID": session.String()}),
		&OrganizationPath{OrganizationID: org.String()})
	require.NoError(t, err)
	assert.Equal(t, "tok", out.Token)
	assert.Equal(t, sts.BisonetAudience, out.Audience)
	assert.Equal(t, org, out.OrganizationID)
	assert.Equal(t, sts.BisonetEnrollment{UserID: user, SessionID: session, Organization: org}, m.got,
		"l'organisation vient du chemin vérifié par l'IAM, la personne de sa session")
}

func TestEnrollTokenRefusesNonPersons(t *testing.T) {
	m := &minter{}
	h := &Controller{STS: m}
	user, session, org := uuid.New(), uuid.New(), uuid.New()
	path := &OrganizationPath{OrganizationID: org.String()}
	// Jeton délégué (Copilot), clé API, compte de service : jamais.
	for _, method := range []string{"delegated", "apikey", "apikey_v2", "sts"} {
		_, err := h.EnrollToken(ctx(map[string]string{"authMethod": method, "internalUserID": user.String(), "sessionID": session.String()}), path)
		assert.Error(t, err, method)
	}
	// Compte de service (jeton du STS) : « bearer » mais sans session.
	_, err := h.EnrollToken(ctx(map[string]string{"authMethod": "bearer", "internalUserID": user.String()}), path)
	assert.Error(t, err, "compte de service")
	// Session sans personne connue.
	_, err = h.EnrollToken(ctx(map[string]string{"authMethod": "bearer", "sessionID": session.String()}), path)
	assert.Error(t, err)
	// Organisation illisible.
	_, err = h.EnrollToken(ctx(map[string]string{"authMethod": "bearer", "internalUserID": user.String(), "sessionID": session.String()}),
		&OrganizationPath{OrganizationID: "sunupay"})
	assert.Error(t, err)
	assert.Zero(t, m.calls, "aucun jeton émis")
}
