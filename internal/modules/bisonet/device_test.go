package bisonet

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam/sts"
)

type memStore struct{ m map[string]string }

func (s *memStore) SetValue(_ context.Context, k, v string, _ time.Duration) error {
	s.m[k] = v
	return nil
}
func (s *memStore) GetValue(_ context.Context, k string) (string, error) { return s.m[k], nil }
func (s *memStore) DeleteValue(_ context.Context, k string) error {
	delete(s.m, k)
	return nil
}

type memLimiter struct{ n map[string]int64 }

func (l *memLimiter) Increment(_ context.Context, k string, _ time.Duration) (int64, error) {
	l.n[k]++
	return l.n[k], nil
}

type deviceRig struct {
	h     *DeviceController
	store *memStore
	mint  *minter
	now   time.Time
}

func newDeviceRig() *deviceRig {
	r := &deviceRig{store: &memStore{m: map[string]string{}}, mint: &minter{}, now: time.Unix(0, 0)}
	r.h = &DeviceController{Store: r.store, Limiter: &memLimiter{n: map[string]int64{}}, STS: r.mint,
		ConnectURL: "https://bisonet.com/app/connect", Now: func() time.Time { return r.now }}
	return r
}

// agent : appel d'une route publique de l'agent (corps JSON).
func agentCall(handler gin.HandlerFunc, body string) (int, map[string]any) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.RemoteAddr = "196.200.1.2:5555"
	handler(c)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func signedIn(user uuid.UUID) *gin.Context {
	return ctx(map[string]string{"authMethod": "bearer", "internalUserID": user.String(), "sessionID": uuid.NewString()})
}

func TestDeviceSignInEndToEnd(t *testing.T) {
	r := newDeviceRig()
	user, org := uuid.New(), uuid.New()

	code, start := agentCall(r.h.Start, `{"hostname":"laptop-awa","os":"Linux"}`)
	require.Equal(t, http.StatusOK, code)
	userCode := start["user_code"].(string)
	device := start["device_code"].(string)
	assert.Regexp(t, `^[BCDFGHJKLMNPQRSTVWXZ]{4}-[BCDFGHJKLMNPQRSTVWXZ]{4}$`, userCode)
	assert.Equal(t, "https://bisonet.com/app/connect?code="+userCode, start["verification_uri_complete"])
	assert.EqualValues(t, 5, start["interval"])
	for k := range r.store.m {
		assert.NotContains(t, k, device, "le code secret de l'agent n'est jamais une clé en clair")
	}

	// Pas encore d'accord : attente, puis « trop vite » si l'agent insiste.
	poll := `{"device_code":"` + device + `"}`
	_, out := agentCall(r.h.Poll, poll)
	assert.Equal(t, "authorization_pending", out["error"])
	_, out = agentCall(r.h.Poll, poll)
	assert.Equal(t, "slow_down", out["error"])

	// La personne voit la demande (code saisi en minuscules, sans tiret).
	info, err := r.h.Info(signedIn(user), &DeviceQuery{OrganizationID: org.String(), Code: strings.ToLower(strings.ReplaceAll(userCode, "-", ""))})
	require.NoError(t, err)
	assert.Equal(t, "laptop-awa", info.Hostname)
	assert.Equal(t, "linux", info.OS)
	assert.Equal(t, "196.200.1.2", info.IP)

	require.NoError(t, r.h.Approve(signedIn(user), &DeviceApproveRequest{OrganizationID: org.String(), UserCode: userCode, Approve: true}))
	assert.Equal(t, user, r.mint.got.UserID)
	assert.Equal(t, org, r.mint.got.Organization, "l'organisation vient du chemin vérifié par l'IAM")

	// Le code ne sert plus : ni relu, ni validé deux fois.
	_, err = r.h.Info(signedIn(user), &DeviceQuery{OrganizationID: org.String(), Code: userCode})
	assert.Error(t, err)

	r.mint.calls = 0
	code, out = agentCall(r.h.Poll, poll)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "tok", out["token"])
	assert.Equal(t, sts.BisonetAudience, out["audience"])
	assert.Equal(t, org.String(), out["organization_id"])

	// Remis une seule fois.
	_, out = agentCall(r.h.Poll, poll)
	assert.Equal(t, "expired_token", out["error"])
}

func TestDeviceSignInRefused(t *testing.T) {
	r := newDeviceRig()
	user, org := uuid.New(), uuid.New()
	_, start := agentCall(r.h.Start, `{"hostname":"inconnu","os":"linux"}`)
	require.NoError(t, r.h.Approve(signedIn(user), &DeviceApproveRequest{OrganizationID: org.String(), UserCode: start["user_code"].(string)}))
	assert.Zero(t, r.mint.calls, "aucun jeton émis pour un refus")
	_, out := agentCall(r.h.Poll, `{"device_code":"`+start["device_code"].(string)+`"}`)
	assert.Equal(t, "access_denied", out["error"])
}

func TestDeviceSignInRefusals(t *testing.T) {
	r := newDeviceRig()
	org := uuid.New()
	for _, body := range []string{`{"hostname":"","os":"linux"}`, `{"hostname":"a b","os":"linux"}`, `{"hostname":"x","os":"../etc"}`, `nope`} {
		code, _ := agentCall(r.h.Start, body)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}
	_, out := agentCall(r.h.Poll, `{"device_code":"inconnu"}`)
	assert.Equal(t, "expired_token", out["error"])

	_, start := agentCall(r.h.Start, `{"hostname":"srv","os":"linux"}`)
	userCode := start["user_code"].(string)
	// Jeton délégué (Copilot), clé API, compte de service : jamais.
	for _, method := range []string{"delegated", "apikey", "sts"} {
		err := r.h.Approve(ctx(map[string]string{"authMethod": method, "internalUserID": uuid.NewString(), "sessionID": uuid.NewString()}),
			&DeviceApproveRequest{OrganizationID: org.String(), UserCode: userCode, Approve: true})
		assert.Error(t, err, method)
	}
	_, err := r.h.Info(signedIn(uuid.New()), &DeviceQuery{OrganizationID: org.String(), Code: "AAAA-AAAA"})
	assert.Error(t, err, "voyelles : jamais un code émis")

	// Demande expirée (10 minutes).
	r.now = r.now.Add(11 * time.Minute)
	err = r.h.Approve(signedIn(uuid.New()), &DeviceApproveRequest{OrganizationID: org.String(), UserCode: userCode, Approve: true})
	assert.Error(t, err)
	assert.Zero(t, r.mint.calls)
}

func TestDeviceStartsLimitedPerAddress(t *testing.T) {
	r := newDeviceRig()
	for range deviceStartsPerIP {
		code, _ := agentCall(r.h.Start, `{"hostname":"srv","os":"linux"}`)
		require.Equal(t, http.StatusOK, code)
	}
	code, out := agentCall(r.h.Start, `{"hostname":"srv","os":"linux"}`)
	assert.Equal(t, http.StatusTooManyRequests, code)
	assert.Equal(t, "slow_down", out["error"])
}

func TestNormalizeUserCode(t *testing.T) {
	assert.Equal(t, "BCDF-GHJK", normalizeUserCode(" bcdf ghjk "))
	assert.Equal(t, "BCDF-GHJK", normalizeUserCode("BCDFGHJK"))
	assert.Empty(t, normalizeUserCode("BCDF-GHJ"))
	assert.Empty(t, normalizeUserCode("BCDF-GHJ1"))
}
