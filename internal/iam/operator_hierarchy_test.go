package iam

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Hiérarchie de l'exploitant (ADR 0021 §2, lot 2).

type opStore struct {
	*memStore
	parents map[string]ResourceName
	err     error
}

func (s *opStore) ClusterParent(_ context.Context, id string) (ResourceName, error) {
	if s.err != nil {
		return "", s.err
	}
	if p, ok := s.parents[id]; ok {
		return p, nil
	}
	return Platform, nil
}

type opFixture struct {
	store  *opStore
	engine *Engine
}

func newOpFixture() *opFixture {
	s := &opStore{memStore: &memStore{orgs: map[uuid.UUID]uuid.UUID{}}, parents: map[string]ResourceName{
		"dkr-1":  RegionName("af-west-dkr"),
		"gra-1":  RegionName("eu-west-gra"),
		"bare-1": Platform,
		"sov-1":  PrivateCloudRegionName("gouv-sn", "af-west-dkr"),
	}}
	return &opFixture{store: s, engine: NewEngine(s, time.Minute)}
}

func (f *opFixture) grant(r ResourceName, role string, p Principal) {
	f.store.bindings = append(f.store.bindings, Binding{Resource: r, Role: role, Principal: p})
}

func (f *opFixture) allowed(t *testing.T, p Principal, perm Permission, r ResourceName) bool {
	t.Helper()
	d, err := f.engine.Check(context.Background(), p, perm, r)
	require.NoError(t, err)
	return d.Allowed
}

func TestOperatorNames_Grammar(t *testing.T) {
	valid := []ResourceName{
		Platform,
		RegionName("af-west-dkr"),
		ClusterName("prod-fr-north-1"),
		PrivateCloudName("gouv-sn"),
		PrivateCloudRegionName("gouv-sn", "af-west-dkr"),
	}
	for _, n := range valid {
		assert.NoError(t, n.Validate(), n)
		assert.True(t, n.IsOperator(), n)
	}
	invalid := []ResourceName{
		"platform/",
		"platform/regions",
		"platform/regions/",
		"platform/regions/AF-WEST",
		"platform/regions/-dkr",
		"platform/regions/dkr/clusters/c1", // un cluster n'est pas nommé sous sa région
		"platform/clusters/c1/nodes/n1",
		"platform/privateClouds/x/clusters/c1",
		"platform/privateClouds/x/regions/r/clusters/c1",
		"platform/organizations/" + ResourceName(uuid.NewString()),
		"platform/unknown/x",
		"platforms/regions/x",
	}
	for _, n := range invalid {
		assert.ErrorIs(t, n.Validate(), ErrInvalidResourceName, n)
	}
	assert.False(t, OrganizationName(uuid.New()).IsOperator())
	assert.False(t, ResourceName("platforms").IsOperator())

	id, ok := ClusterName("prod-1").Cluster()
	assert.True(t, ok)
	assert.Equal(t, "prod-1", id)
	_, ok = RegionName("dkr").Cluster()
	assert.False(t, ok)
}

func TestOperatorAncestry(t *testing.T) {
	f := newOpFixture()
	ctx := context.Background()
	cases := map[ResourceName][]ResourceName{
		Platform:                  {Platform},
		RegionName("af-west-dkr"): {RegionName("af-west-dkr"), Platform},
		ClusterName("dkr-1"):      {ClusterName("dkr-1"), RegionName("af-west-dkr"), Platform},
		ClusterName("bare-1"):     {ClusterName("bare-1"), Platform},
		ClusterName("unknown"):    {ClusterName("unknown"), Platform},
		// Frontière : platform n'est jamais dans l'ascendance d'un cloud privé.
		PrivateCloudName("gouv-sn"): {PrivateCloudName("gouv-sn")},
		PrivateCloudRegionName("gouv-sn", "af-west-dkr"): {
			PrivateCloudRegionName("gouv-sn", "af-west-dkr"), PrivateCloudName("gouv-sn")},
		ClusterName("sov-1"): {ClusterName("sov-1"),
			PrivateCloudRegionName("gouv-sn", "af-west-dkr"), PrivateCloudName("gouv-sn")},
	}
	for r, want := range cases {
		got, err := f.engine.Ancestry(ctx, r)
		require.NoError(t, err, r)
		assert.Equal(t, want, got, r)
	}
}

// Un parent illisible ou la panne du store fait refuser : jamais retomber sur
// platform, ce qui ouvrirait la frontière d'un cloud privé.
func TestOperatorAncestry_FailsClosed(t *testing.T) {
	f := newOpFixture()
	owner := UserPrincipal(uuid.New())
	f.grant(Platform, RolePlatformAdmin, owner)
	for _, bad := range []ResourceName{ClusterName("other"), "projects/x", "platform/regions/A"} {
		f.store.parents["loop"] = bad
		f.engine.InvalidateCluster("loop")
		_, err := f.engine.Check(context.Background(), owner, ClustersGet, ClusterName("loop"))
		assert.Error(t, err, bad)
	}
	f.store.err = errors.New("db down")
	f.engine.InvalidateCluster("dkr-1")
	_, err := f.engine.Check(context.Background(), owner, ClustersGet, ClusterName("dkr-1"))
	assert.Error(t, err)
}

func TestOperatorInheritance(t *testing.T) {
	f := newOpFixture()
	owner, dakar, gra := UserPrincipal(uuid.New()), UserPrincipal(uuid.New()), UserPrincipal(uuid.New())
	f.grant(Platform, RolePlatformAdmin, owner)
	f.grant(RegionName("af-west-dkr"), RolePlatformAdmin, dakar)
	f.grant(ClusterName("gra-1"), RolePlatformSupport, gra)

	// platform vaut partout dans le plan public.
	for _, r := range []ResourceName{Platform, RegionName("af-west-dkr"), ClusterName("dkr-1"), ClusterName("gra-1"), ClusterName("bare-1")} {
		assert.True(t, f.allowed(t, owner, ClustersUpdate, r), r)
	}
	// Une région : ses clusters, rien d'autre ; jamais vers le haut.
	assert.True(t, f.allowed(t, dakar, ClustersUpdate, RegionName("af-west-dkr")))
	assert.True(t, f.allowed(t, dakar, ClustersUpdate, ClusterName("dkr-1")))
	assert.False(t, f.allowed(t, dakar, ClustersUpdate, ClusterName("gra-1")))
	assert.False(t, f.allowed(t, dakar, ClustersUpdate, ClusterName("bare-1")))
	assert.False(t, f.allowed(t, dakar, ClustersUpdate, RegionName("eu-west-gra")))
	assert.False(t, f.allowed(t, dakar, ClustersList, Platform))
	// Un cluster : lui seul, et seulement ce que le rôle contient.
	assert.True(t, f.allowed(t, gra, ClustersGet, ClusterName("gra-1")))
	assert.False(t, f.allowed(t, gra, ClustersUpdate, ClusterName("gra-1")))
	assert.False(t, f.allowed(t, gra, ClustersGet, ClusterName("dkr-1")))
	assert.False(t, f.allowed(t, gra, ClustersGet, RegionName("eu-west-gra")))
	// Les alias suivent aussi la hiérarchie.
	assert.True(t, f.allowed(t, dakar, PlatformClustersManage, ClusterName("dkr-1")))
	assert.False(t, f.allowed(t, dakar, PlatformClustersManage, ClusterName("gra-1")))
}

func TestOperatorInheritance_ClusterMoves(t *testing.T) {
	f := newOpFixture()
	dakar := UserPrincipal(uuid.New())
	f.grant(RegionName("af-west-dkr"), RolePlatformAdmin, dakar)
	require.True(t, f.allowed(t, dakar, ClustersUpdate, ClusterName("dkr-1")))

	f.store.parents["dkr-1"] = RegionName("eu-west-gra")
	f.engine.InvalidateCluster("dkr-1")
	assert.False(t, f.allowed(t, dakar, ClustersUpdate, ClusterName("dkr-1")))
}

func TestPrivateCloudBoundary(t *testing.T) {
	f := newOpFixture()
	owner, sovOp := UserPrincipal(uuid.New()), UserPrincipal(uuid.New())
	f.grant(Platform, RolePlatformAdmin, owner)
	f.grant(PrivateCloudName("gouv-sn"), RolePlatformAdmin, sovOp)

	inside := []ResourceName{PrivateCloudName("gouv-sn"), PrivateCloudRegionName("gouv-sn", "af-west-dkr"), ClusterName("sov-1")}
	for _, r := range inside {
		assert.False(t, f.allowed(t, owner, ClustersGet, r), "platform ne traverse pas la frontière : %s", r)
		assert.True(t, f.allowed(t, sovOp, ClustersGet, r), r)
	}
	// L'opérateur d'un cloud privé n'a rien dehors.
	for _, r := range []ResourceName{Platform, RegionName("af-west-dkr"), ClusterName("dkr-1"), PrivateCloudName("other")} {
		assert.False(t, f.allowed(t, sovOp, ClustersGet, r), r)
	}
}

// Étanchéité des plans dans la hiérarchie : un rôle client sur une ressource
// de l'exploitant, ou un rôle de l'exploitant sur une ressource client,
// n'accorde rien, même écrit directement en base.
func TestOperatorPlanes_Sealed(t *testing.T) {
	f := newOpFixture()
	p := UserPrincipal(uuid.New())
	project, org := uuid.New(), uuid.New()
	f.store.orgs[project] = org
	f.grant(RegionName("af-west-dkr"), RoleOwner, p)
	f.grant(ProjectName(project), RolePlatformAdmin, p)

	assert.False(t, f.allowed(t, p, ClustersGet, ClusterName("dkr-1")))
	assert.False(t, f.allowed(t, p, ClustersGet, ProjectName(project)))
	assert.False(t, f.allowed(t, p, ProjectsGet, ProjectName(project)))
}

func TestValidateBinding_OperatorResources(t *testing.T) {
	p := UserPrincipal(uuid.New())
	ok := []Binding{
		{Resource: Platform, Role: RolePlatformAdmin, Principal: p},
		{Resource: RegionName("af-west-dkr"), Role: RolePlatformAdmin, Principal: p},
		{Resource: ClusterName("dkr-1"), Role: RolePlatformSupport, Principal: p},
		{Resource: PrivateCloudName("gouv-sn"), Role: RolePlatformAdmin, Principal: p},
	}
	for _, b := range ok {
		assert.NoError(t, ValidateBinding(b), b.Resource)
	}
	bad := []Binding{
		{Resource: RegionName("af-west-dkr"), Role: RoleOwner, Principal: p},
		{Resource: ClusterName("dkr-1"), Role: RoleViewer, Principal: p},
		{Resource: ProjectName(uuid.New()), Role: RolePlatformAdmin, Principal: p},
		{Resource: RegionName("af-west-dkr"), Role: "organizations/" + uuid.NewString() + "/roles/custom", Principal: p},
		{Resource: "platform/regions/BAD", Role: RolePlatformAdmin, Principal: p},
	}
	for _, b := range bad {
		assert.Error(t, ValidateBinding(b), "%s sur %s", b.Role, b.Resource)
	}
}

// Les politiques d'organisation (refus) ne s'appliquent pas au plan
// exploitant, et l'API des policies ne l'expose pas.
func TestOperatorResources_NoCustomerPolicyAPI(t *testing.T) {
	for _, r := range []ResourceName{Platform, RegionName("af-west-dkr"), ClusterName("dkr-1"), PrivateCloudName("x")} {
		_, err := GetPolicyPermission(r)
		assert.ErrorIs(t, err, ErrPolicyNotSupported, r)
		_, err = SetPolicyPermission(r)
		assert.ErrorIs(t, err, ErrPolicyNotSupported, r)
	}
}
