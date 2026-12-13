package security

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/iam"
)

type allowAll struct{}

func (allowAll) Check(context.Context, iam.Principal, iam.Permission, iam.ResourceName) (iam.Decision, error) {
	return iam.Decision{Allowed: true}, nil
}

type orgRequires bool

func (o orgRequires) RequiresMFA(context.Context, iam.ResourceName) (bool, error) {
	return bool(o), nil
}

func TestCheckMFA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const project = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	type session struct {
		method   string
		acr      string
		authTime time.Time
	}
	human := func(acr string, age time.Duration) session { return session{"bearer", acr, time.Now().Add(-age)} }

	cases := []struct {
		name      string
		acrValues []string
		orgMFA    bool
		perm      iam.Permission
		s         session
		want      int
		maxAge    bool
	}{
		{"sensible sans MFA", []string{"gold"}, false, iam.ProjectsSetIamPolicy, human("silver", 0), 401, true},
		{"sensible, MFA récent", []string{"gold"}, false, iam.ProjectsSetIamPolicy, human("gold", time.Minute), 200, false},
		{"sensible, MFA trop ancien", []string{"gold"}, false, iam.ProjectsSetIamPolicy, human("gold", time.Hour), 401, true},
		{"ordinaire sans MFA", []string{"gold"}, false, iam.ProjectsGet, human("silver", 0), 200, false},
		{"organisation exige le MFA", []string{"gold"}, true, iam.ProjectsGet, human("silver", 0), 401, false},
		{"organisation exige, MFA ancien suffit", []string{"gold"}, true, iam.ProjectsGet, human("gold", 5*time.Hour), 200, false},
		{"compte de service exempté", []string{"gold"}, true, iam.ProjectsSetIamPolicy, session{method: "apikey_v2"}, 200, false},
		{"MFA non configuré", nil, true, iam.ProjectsSetIamPolicy, human("", 0), 200, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMiddlewareManager(&configs.GlobalConfig{}, nil, zap.NewNop().Sugar(), nil, nil, nil, nil, nil, nil)
			m.SetAuthorizer(allowAll{})
			m.SetMFA(MFAConfig{ACRValues: tc.acrValues, MaxAge: 10 * time.Minute, Policy: orgRequires(tc.orgMFA)})
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set(ctxPrincipal, "user:11111111-1111-1111-1111-111111111111")
				c.Set("authMethod", tc.s.method)
				c.Set(ctxAuthAcr, tc.s.acr)
				c.Set(ctxAuthTime, tc.s.authTime.Unix())
			})
			r.GET("/p/:id", m.Require(tc.perm, ProjectParam("id")), func(c *gin.Context) { c.Status(200) })
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest("GET", "/p/"+project, nil))
			if rec.Code != tc.want {
				t.Fatalf("status %d, attendu %d (%s)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == 401 {
				h := rec.Header().Get("WWW-Authenticate")
				if !strings.Contains(h, `error="insufficient_user_authentication"`) || !strings.Contains(h, `acr_values="gold"`) {
					t.Fatalf("WWW-Authenticate : %q", h)
				}
				if strings.Contains(h, "max_age=600") != tc.maxAge {
					t.Fatalf("max_age attendu=%v : %q", tc.maxAge, h)
				}
				if !strings.Contains(rec.Body.String(), "STEP_UP_REQUIRED") {
					t.Fatalf("corps : %s", rec.Body.String())
				}
			}
		})
	}
}

// Plan exploitant (ADR 0021 §7.3) : toute action de l'équipe exige une
// session MFA ; en mode warn, la requête passe et le journal le note.
func TestCheckMFA_Operator(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name   string
		mode   string
		method string
		acr    string
		perm   iam.Permission
		want   int
	}{
		{"appliqué, sans MFA : refus", OperatorMFAEnforce, "bearer", "silver", iam.ClustersList, 401},
		{"appliqué, MFA ancien suffit", OperatorMFAEnforce, "bearer", "gold", iam.ClustersList, 200},
		{"avertir, sans MFA : passe", OperatorMFAWarn, "bearer", "silver", iam.ClustersList, 200},
		{"mode vide = avertir", "", "bearer", "silver", iam.ClustersList, 200},
		{"appliqué, permission client non concernée", OperatorMFAEnforce, "bearer", "silver", iam.ProjectsGet, 200},
		{"appliqué, clé de watcher exemptée", OperatorMFAEnforce, "apikey_v2", "", iam.ClustersReport, 200},
		{"appliqué, ancienne clé personnelle : refus", OperatorMFAEnforce, "apikey", "", iam.ClustersList, 403},
		{"avertir, ancienne clé personnelle : passe", OperatorMFAWarn, "apikey", "", iam.ClustersList, 200},
		{"ancienne clé personnelle, permission client", OperatorMFAEnforce, "apikey", "", iam.ProjectsGet, 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMiddlewareManager(&configs.GlobalConfig{}, nil, zap.NewNop().Sugar(), nil, nil, nil, nil, nil, nil)
			m.SetAuthorizer(allowAll{})
			m.SetMFA(MFAConfig{ACRValues: []string{"gold"}, MaxAge: 10 * time.Minute, Policy: orgRequires(false), OperatorMode: tc.mode})
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set(ctxPrincipal, "user:11111111-1111-1111-1111-111111111111")
				c.Set("authMethod", tc.method)
				c.Set(ctxAuthAcr, tc.acr)
				c.Set(ctxAuthTime, time.Now().Add(-5*time.Hour).Unix())
			})
			r.GET("/x", m.Require(tc.perm, PlatformResource), func(c *gin.Context) { c.Status(200) })
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
			if rec.Code != tc.want {
				t.Fatalf("status %d, attendu %d (%s)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == 401 {
				body := rec.Body.String()
				if !strings.Contains(body, `"requirement":"operator"`) || strings.Contains(body, "max_age") {
					t.Fatalf("corps : %s", body)
				}
			}
		})
	}
}

func TestRequireRecentAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name   string
		method string
		age    time.Duration // < 0 : pas d'instant
		mfa    bool
		want   int
	}{
		{"connexion récente, sans second facteur", "bearer", 3 * time.Minute, false, 200},
		{"connexion récente, MFA configuré", "bearer", 3 * time.Minute, true, 200},
		{"connexion trop ancienne", "bearer", 11 * time.Minute, false, 401},
		{"instant inconnu", "bearer", -1, false, 401},
		{"jeton délégué", AuthMethodDelegated, 0, false, 403},
		{"clé API", "apikey_v2", 0, false, 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMiddlewareManager(&configs.GlobalConfig{}, nil, zap.NewNop().Sugar(), nil, nil, nil, nil, nil, nil)
			if tc.mfa {
				m.SetMFA(MFAConfig{ACRValues: []string{"gold"}})
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/", nil)
			c.Set("authMethod", tc.method)
			if tc.age >= 0 {
				c.Set(ctxAuthTime, time.Now().Add(-tc.age).Unix())
			}
			m.RequireRecentAuthentication(10 * time.Minute)(c)
			got := 200
			if c.IsAborted() {
				got = w.Code
			}
			if got != tc.want {
				t.Fatalf("code %d, attendu %d", got, tc.want)
			}
			if got == 401 {
				body, h := w.Body.String(), w.Header().Get("WWW-Authenticate")
				if !strings.Contains(body, `"STEP_UP_REQUIRED"`) || !strings.Contains(body, `"requirement":"recent"`) || !strings.Contains(h, "max_age=600") {
					t.Fatalf("refus inattendu : %s / %s", body, h)
				}
			}
		})
	}
}
