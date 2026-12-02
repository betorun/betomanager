package security

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/iam"
)

type fakeElevation struct {
	covers bool
	err    error
	calls  int
}

func (f *fakeElevation) Covers(context.Context, iam.Principal, iam.Permission, iam.ResourceName) (bool, error) {
	f.calls++
	return f.covers, f.err
}

func TestCheckElevation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name      string
		mode      string
		perm      iam.Permission
		covers    bool
		err       error
		want      int
		wantCalls int
	}{
		{"appliqué, sans élévation : refus", OperatorMFAEnforce, iam.ClustersUpdate, false, nil, 403, 1},
		{"appliqué, élévation en cours", OperatorMFAEnforce, iam.ClustersUpdate, true, nil, 200, 1},
		{"avertir, sans élévation : passe", OperatorMFAWarn, iam.ClustersUpdate, false, nil, 200, 1},
		{"permission sans élévation : non consulté", OperatorMFAEnforce, iam.ClustersList, false, nil, 200, 0},
		{"erreur de lecture : indisponible", OperatorMFAEnforce, iam.ClustersUpdate, false, errors.New("db"), 503, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMiddlewareManager(&configs.GlobalConfig{}, nil, zap.NewNop().Sugar(), nil, nil, nil, nil, nil, nil)
			m.SetAuthorizer(allowAll{})
			// Session MFA récente : seul le contrôle d'élévation tranche.
			m.SetMFA(MFAConfig{ACRValues: []string{"gold"}, MaxAge: 10 * time.Minute, Policy: orgRequires(false), OperatorMode: OperatorMFAEnforce})
			f := &fakeElevation{covers: tc.covers, err: tc.err}
			m.SetElevation(ElevationConfig{Checker: f, Mode: tc.mode})
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set(ctxPrincipal, "user:11111111-1111-1111-1111-111111111111")
				c.Set("authMethod", "bearer")
				c.Set(ctxAuthAcr, "gold")
				c.Set(ctxAuthTime, time.Now().Unix())
			})
			r.POST("/x", m.Require(tc.perm, PlatformResource), func(c *gin.Context) { c.Status(200) })
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest("POST", "/x", nil))
			if rec.Code != tc.want || f.calls != tc.wantCalls {
				t.Fatalf("status %d (attendu %d), appels %d (attendu %d) : %s", rec.Code, tc.want, f.calls, tc.wantCalls, rec.Body.String())
			}
			if tc.want == 403 && !strings.Contains(rec.Body.String(), `"code":"ELEVATION_REQUIRED"`) {
				t.Fatalf("corps : %s", rec.Body.String())
			}
		})
	}
}
