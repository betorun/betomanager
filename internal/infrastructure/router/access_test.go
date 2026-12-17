package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/loopfz/gadgeto/tonic"
	"github.com/stretchr/testify/assert"
	"github.com/wI2L/fizz"
	"go.uber.org/zap"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
)

type accessIn struct {
	Provider string `path:"provider"`
}

// Une route Public() est exemptée d'authentification par son chemin gin
// (paramètres compris) ; ses voisines Authenticated() restent protégées.
func TestAccess_PublicRoutesReachAuthMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := security.NewMiddlewareManager(&configs.GlobalConfig{}, nil, zap.NewNop().Sugar(), nil, nil, nil, nil, nil, nil)
	engine := gin.New()
	engine.Use(mw.AuthMiddleware())
	f := fizz.NewFromEngine(engine)

	h := tonic.Handler(func(c *gin.Context, in *accessIn) (string, error) { return "ok", nil }, http.StatusOK)
	root := &RouteGroup{Path: PathAPIRoot}
	group := root.NewGroup("/zz-access-test", "test")
	group.AddRoute("/social/:provider", http.MethodGet, "public", Public(), h)
	group.AddRoute("/me", http.MethodGet, "auth", Authenticated(), h)
	registerGroup(f.Group(root.Path, "", ""), root, root.Path, false)
	mw.SetPublicRoutes(PublicRoutes())

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, PathAPIRoot+"/zz-access-test/social/google", nil))
	assert.Equal(t, http.StatusOK, rec.Code, "route publique accessible sans jeton")

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, PathAPIRoot+"/zz-access-test/me", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "route authentifiée refusée sans jeton")
}

func TestAccess_MissingAccessPanicsAtStartup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	f := fizz.NewFromEngine(gin.New())
	g := &RouteGroup{Path: "/zz-missing"}
	g.AddRoute("/x", http.MethodGet, "x", Access{}, func(c *gin.Context) {})
	assert.Panics(t, func() { registerGroup(f.Group(g.Path, "", ""), g, g.Path, false) })
}

type denyAll struct{}

func (denyAll) Check(context.Context, iam.Principal, iam.Permission, iam.ResourceName) (iam.Decision, error) {
	return iam.Decision{}, nil
}

// Garde composée (RefuseDelegated puis un autre contrôle) : un refus du
// second contrôle empêche le handler de s'exécuter. RefuseDelegated
// appelait c.Next() : le handler passait avant la permission (PersonPerm)
// ou le second facteur (PersonWithRecentMFA).
func TestAccess_ComposedGuardStopsHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := security.NewMiddlewareManager(&configs.GlobalConfig{}, nil, zap.NewNop().Sugar(), nil, nil, nil, nil, nil, nil)
	mw.SetMFA(security.MFAConfig{ACRValues: []string{"gold"}})
	mw.SetAuthorizer(denyAll{})
	g := guards{mw: mw}
	org := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"

	for name, tc := range map[string]struct {
		access Access
		want   int
	}{
		"permission refusée":              {g.PersonPerm(iam.BisonetNodesManage, security.OrganizationParam("id")), http.StatusForbidden},
		"second facteur exigé":            {g.PersonWithRecentMFA(), http.StatusUnauthorized},
		"authentification récente exigée": {g.RecentAuthentication(Authenticated(), time.Minute), http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			ran := false
			engine := gin.New()
			engine.POST("/:id", func(c *gin.Context) {
				// Session d'une personne, connectée il y a une heure, sans second facteur.
				c.Set("authMethod", "bearer")
				c.Set("iamPrincipal", "user:bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
				c.Set("authTime", time.Now().Add(-time.Hour).Unix())
			}, tc.access.guard, func(c *gin.Context) { ran = true; c.Status(http.StatusOK) })
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+org, nil))
			assert.Equal(t, tc.want, rec.Code)
			assert.False(t, ran, "le handler ne doit pas s'exécuter après un refus")
		})
	}
}

// grantOnly : accorde à un principal une seule permission.
type grantOnly struct {
	principal iam.Principal
	perm      iam.Permission
}

func (a grantOnly) Check(_ context.Context, p iam.Principal, perm iam.Permission, _ iam.ResourceName) (iam.Decision, error) {
	return iam.Decision{Allowed: p == a.principal && perm == a.perm}, nil
}

// PersonOrServiceAccount (ADR 0028) : le compte de service passe avec sa
// permission seulement, la personne avec la sienne seulement ; après un
// refus, le handler ne tourne pas.
func TestAccess_PersonOrServiceAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	org := "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const (
		person = iam.Principal("user:bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
		sa     = iam.Principal("serviceAccount:cccccccc-cccc-cccc-cccc-cccccccccccc")
	)
	for name, tc := range map[string]struct {
		caller iam.Principal
		grant  grantOnly
		want   int
	}{
		"compte de service avec k8s.operate":  {sa, grantOnly{sa, iam.BisonetK8sOperate}, http.StatusOK},
		"compte de service avec keys.manage":  {sa, grantOnly{sa, iam.BisonetKeysManage}, http.StatusForbidden},
		"compte de service sans rien":         {sa, grantOnly{}, http.StatusForbidden},
		"personne avec keys.manage":           {person, grantOnly{person, iam.BisonetKeysManage}, http.StatusOK},
		"personne avec k8s.operate seulement": {person, grantOnly{person, iam.BisonetK8sOperate}, http.StatusForbidden},
		"personne sans rien":                  {person, grantOnly{}, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			mw := security.NewMiddlewareManager(&configs.GlobalConfig{}, nil, zap.NewNop().Sugar(), nil, nil, nil, nil, nil, nil)
			mw.SetAuthorizer(tc.grant)
			access := guards{mw: mw}.PersonOrServiceAccount(iam.BisonetKeysManage, iam.BisonetK8sOperate, security.OrganizationParam("id"))
			ran := false
			engine := gin.New()
			engine.POST("/:id", func(c *gin.Context) {
				c.Set("authMethod", "api_key")
				c.Set("iamPrincipal", string(tc.caller))
			}, access.guard, func(c *gin.Context) { ran = true; c.Status(http.StatusOK) })
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/"+org, nil))
			assert.Equal(t, tc.want, rec.Code)
			assert.Equal(t, tc.want == http.StatusOK, ran, "le handler ne tourne qu'après un accord")
		})
	}
}
