package iam

import (
	"regexp"
	"strings"
)

// Hiérarchie de l'exploitant (ADR 0021 §2) :
//
//	platform
//	platform/regions/{code}                       région publique (code du catalogue, ADR 0018)
//	platform/clusters/{clusterID}                 cluster ; parent résolu (sa région)
//	platform/privateClouds/{id}                   cloud privé : l'héritage depuis platform s'arrête ici
//	platform/privateClouds/{id}/regions/{code}
//
// Un cluster garde un nom stable quand il change de région : son parent est
// lu au moment de la décision, comme l'organisation d'un projet. Une
// ressource sans région se rattache à platform.
const (
	CollectionRegions       = "regions"
	CollectionClusters      = "clusters"
	CollectionPrivateClouds = "privateClouds"

	platformPrefix = string(Platform) + "/"
)

// operatorSegmentRe : code de région, identifiant logique de cluster ou de
// cloud privé (minuscules, chiffres, tirets).
var operatorSegmentRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidOperatorSegment : s peut figurer dans un nom de l'exploitant.
func ValidOperatorSegment(s string) bool { return operatorSegmentRe.MatchString(s) }

func RegionName(code string) ResourceName {
	return ResourceName(platformPrefix + CollectionRegions + "/" + code)
}

func ClusterName(clusterID string) ResourceName {
	return ResourceName(platformPrefix + CollectionClusters + "/" + clusterID)
}

func PrivateCloudName(id string) ResourceName {
	return ResourceName(platformPrefix + CollectionPrivateClouds + "/" + id)
}

// PrivateCloudRegionName : région d'un cloud privé.
func PrivateCloudRegionName(cloud, code string) ResourceName {
	return ResourceName(string(PrivateCloudName(cloud)) + "/" + CollectionRegions + "/" + code)
}

// IsOperator : la ressource appartient au plan exploitant (platform ou dessous).
func (n ResourceName) IsOperator() bool {
	return n == Platform || strings.HasPrefix(string(n), platformPrefix)
}

// operatorKind : forme d'un nom de l'exploitant (grammaire fermée).
type operatorKind int

const (
	opInvalid operatorKind = iota
	opPlatform
	opRegion
	opCluster
	opPrivateCloud
	opPrivateCloudRegion
)

func (n ResourceName) operatorKind() operatorKind {
	if n == Platform {
		return opPlatform
	}
	if !strings.HasPrefix(string(n), platformPrefix) {
		return opInvalid
	}
	parts := strings.Split(strings.TrimPrefix(string(n), platformPrefix), "/")
	for i := 1; i < len(parts); i += 2 {
		if !ValidOperatorSegment(parts[i]) {
			return opInvalid
		}
	}
	switch {
	case len(parts) == 2 && parts[0] == CollectionRegions:
		return opRegion
	case len(parts) == 2 && parts[0] == CollectionClusters:
		return opCluster
	case len(parts) == 2 && parts[0] == CollectionPrivateClouds:
		return opPrivateCloud
	case len(parts) == 4 && parts[0] == CollectionPrivateClouds && parts[2] == CollectionRegions:
		return opPrivateCloudRegion
	}
	return opInvalid
}

// segment : i-ème identifiant du nom (après "platform/").
func (n ResourceName) segment(i int) string {
	parts := strings.Split(strings.TrimPrefix(string(n), platformPrefix), "/")
	return parts[2*i+1]
}

// Cluster : identifiant logique si le nom est "platform/clusters/{id}".
func (n ResourceName) Cluster() (string, bool) {
	if n.operatorKind() != opCluster {
		return "", false
	}
	return n.segment(0), true
}

// clusterParentValid : un cluster se rattache à platform, une région
// publique ou une région de cloud privé, jamais à un autre cluster.
func clusterParentValid(p ResourceName) bool {
	switch p.operatorKind() {
	case opPlatform, opRegion, opPrivateCloudRegion:
		return true
	}
	return false
}
