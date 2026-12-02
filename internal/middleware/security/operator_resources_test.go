package security

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam"
)

func opCtx(body string, params ...gin.Param) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(body))
	c.Params = params
	return c
}

func TestClusterResource(t *testing.T) {
	r, err := ClusterResource("clusterID")(opCtx("", gin.Param{Key: "clusterID", Value: "prod-fr-1"}))
	require.NoError(t, err)
	assert.Equal(t, iam.ClusterName("prod-fr-1"), r)
	for _, bad := range []string{"", "Prod", "a/b", "-x", "x-"} {
		_, err := ClusterResource("clusterID")(opCtx("", gin.Param{Key: "clusterID", Value: bad}))
		assert.ErrorIs(t, err, ErrResourceRefInvalid, bad)
	}
}

func TestRegionResource(t *testing.T) {
	r, err := RegionResource("code")(opCtx("", gin.Param{Key: "code", Value: "af-west-dkr"}))
	require.NoError(t, err)
	assert.Equal(t, iam.RegionName("af-west-dkr"), r)
	_, err = RegionResource("code")(opCtx("", gin.Param{Key: "code", Value: "../x"}))
	assert.ErrorIs(t, err, ErrResourceRefInvalid)
}

// Déplacer un cluster vers une autre région se décide sur platform ; le
// corps reste lisible par le handler.
func TestClusterUnlessMoved(t *testing.T) {
	id := gin.Param{Key: "clusterID", Value: "dkr-1"}
	resolve := ClusterUnlessMoved("clusterID", "region")
	cases := map[string]iam.ResourceName{
		`{"name":"Dakar 1"}`:                iam.ClusterName("dkr-1"),
		`{"region":null,"notes":"x"}`:       iam.ClusterName("dkr-1"),
		`{"region":"eu-west-gra"}`:          iam.Platform,
		`{"region":""}`:                     iam.Platform,
		`{"state":"closed","region":"dkr"}`: iam.Platform,
	}
	for body, want := range cases {
		c := opCtx(body, id)
		got, err := resolve(c)
		require.NoError(t, err, body)
		assert.Equal(t, want, got, body)
		rest, _ := io.ReadAll(c.Request.Body)
		assert.Equal(t, body, string(rest))
	}
	_, err := resolve(opCtx(`not json`, id))
	assert.ErrorIs(t, err, ErrResourceRefInvalid)
}

// Déclarer un cluster : dans sa région ; sans région lisible, platform
// (demande plus, jamais moins).
func TestRegionInBody(t *testing.T) {
	resolve := RegionInBody("region")
	cases := map[string]iam.ResourceName{
		`{"cluster_id":"c1","region":"af-west-dkr"}`: iam.RegionName("af-west-dkr"),
		`{"cluster_id":"c1"}`:                        iam.Platform,
		`{"cluster_id":"c1","region":""}`:            iam.Platform,
		`{"cluster_id":"c1","region":"BAD/../x"}`:    iam.Platform,
		`{"cluster_id":"c1","region":42}`:            iam.Platform,
	}
	for body, want := range cases {
		got, err := resolve(opCtx(body))
		require.NoError(t, err, body)
		assert.Equal(t, want, got, body)
	}
}
