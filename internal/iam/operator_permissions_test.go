package iam

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Règles du plan exploitant (ADR 0021) : elles tiennent pour tout service
// ajouté plus tard (Mail, LLM, clouds privés…), sans exception implicite.

func operatorPerms(withDeprecated bool) []Permission {
	var out []Permission
	for _, p := range AllPermissions() {
		info, _ := Info(p)
		if info.PlatformOnly && (withDeprecated || !info.Deprecated) {
			out = append(out, p)
		}
	}
	return out
}

// Chaque permission de l'exploitant déclare son garde-fou et son accès aux
// données ; aucune n'entre dans un rôle personnalisé de client.
func TestOperatorPermissions_FullyClassified(t *testing.T) {
	ops := operatorPerms(false)
	require.NotEmpty(t, ops)
	for _, p := range ops {
		info, _ := Info(p)
		assert.NotEqual(t, GuardUnset, info.Guard, "%s : garde-fou non déclaré", p)
		assert.NotEqual(t, DataAccessUnset, info.DataAccess, "%s : accès aux données non déclaré", p)
		assert.False(t, info.CustomRoles, "%s : une permission de l'exploitant n'entre pas dans un rôle client", p)
		assert.NotEqual(t, "platform", p.Service(), "%s : le service est celui qui possède le geste, jamais platform", p)
		if info.Irreversible {
			assert.True(t, info.Sensitive, "%s : un geste irréversible est sensible", p)
		}
		if info.Guard == GuardApproval || info.Guard == GuardElevation {
			assert.True(t, info.Sensitive, "%s : un geste sous élévation est sensible", p)
		}
	}
}

// Accès au contenu d'un client : élévation exigée, sauf exception déclarée
// (le client a envoyé ce contenu pour être lu). La liste des exceptions est
// figée ici : en ajouter une est une décision visible à la revue.
func TestOperatorPermissions_ContentAccess(t *testing.T) {
	var byRequest []string
	for _, p := range operatorPerms(false) {
		info, _ := Info(p)
		if info.DataAccess != DataAccessContent {
			assert.False(t, info.ContentByRequest, "%s : exception sans accès au contenu", p)
			continue
		}
		if info.ContentByRequest {
			byRequest = append(byRequest, string(p))
			continue
		}
		assert.Contains(t, []Guard{GuardElevation, GuardApproval}, info.Guard,
			"%s : le contenu d'un client exige une élévation", p)
	}
	sort.Strings(byRequest)
	assert.Equal(t, []string{"support.queue.get", "support.queue.manage"}, byRequest)
}

// Une famille "<service>.<ressource>" appartient à un seul plan.
func TestPermissionFamilies_OnePlane(t *testing.T) {
	plane := map[string]string{}
	owner := map[string]Permission{}
	for _, p := range AllPermissions() {
		info, _ := Info(p)
		if info.Deprecated {
			continue
		}
		f := p.Family()
		if prev, ok := plane[f]; ok {
			assert.Equal(t, prev, info.Plane(), "%s et %s : même famille %s dans deux plans", owner[f], p, f)
			continue
		}
		plane[f], owner[f] = info.Plane(), p
	}
}

// Étanchéité des rôles : un rôle est d'un seul plan ; aucun rôle ne
// contient un ancien nom.
func TestRoles_OnePlaneNoDeprecated(t *testing.T) {
	for _, r := range predefinedRoles {
		for _, p := range r.Permissions {
			info, ok := Info(p)
			require.True(t, ok, "%s : %s inconnue", r.Name, p)
			assert.False(t, info.Deprecated, "%s contient l'ancien nom %s", r.Name, p)
			assert.Equal(t, r.PlatformOnly, info.PlatformOnly, "%s (%v) contient %s d'un autre plan", r.Name, r.PlatformOnly, p)
		}
	}
}

// Chaque permission de l'exploitant est tenue par au moins un rôle : un geste
// sans rôle serait réservé à personne, ou ajouté plus tard sans décision.
func TestOperatorPermissions_Covered(t *testing.T) {
	for _, p := range operatorPerms(false) {
		found := false
		for _, r := range predefinedRoles {
			if r.PlatformOnly && containsExact(r.Permissions, p) {
				found = true
				break
			}
		}
		assert.True(t, found, "%s : aucun rôle de l'exploitant ne la contient", p)
	}
}

// Alias : chaque ancien nom a des remplaçantes connues, actuelles, du même plan.
func TestOperatorAliases(t *testing.T) {
	for _, p := range operatorPerms(true) {
		info, _ := Info(p)
		if !info.Deprecated {
			assert.Empty(t, Replacements(p), "%s : remplacée alors qu'elle n'est pas dépréciée", p)
			continue
		}
		repl := Replacements(p)
		require.NotEmpty(t, repl, "%s : dépréciée sans remplaçante", p)
		for _, r := range repl {
			ri, ok := Info(r)
			require.True(t, ok, "%s → %s inconnue", p, r)
			assert.False(t, ri.Deprecated, "%s → %s dépréciée", p, r)
			assert.True(t, ri.PlatformOnly, "%s → %s hors du plan exploitant", p, r)
		}
	}
}

// Le découpage ne change aucun droit (ADR 0021 §11, étape 1) : vu avec les
// anciens noms, chaque rôle garde exactement ce qu'il avait.
func TestOperatorRoles_Parity(t *testing.T) {
	admin, ok := LookupRole(RolePlatformAdmin)
	require.True(t, ok)
	for _, p := range operatorPerms(true) {
		info, _ := Info(p)
		if info.Deprecated && p != PlatformClustersReport {
			assert.True(t, admin.has(p), "roles/platform.admin a perdu %s", p)
		}
	}
	assert.False(t, admin.has(PlatformClustersReport), "le compte rendu d'un watcher reste aux comptes système")

	support, ok := LookupRole(RolePlatformSupport)
	require.True(t, ok)
	had := []Permission{PlatformClustersList, PlatformClusterKeysList, PlatformSupportManage, PlatformSupportGet,
		PlatformStatusGet, PlatformOperatorUse, PlatformAssistanceRequest}
	for _, p := range operatorPerms(true) {
		info, _ := Info(p)
		if !info.Deprecated {
			continue
		}
		assert.Equal(t, containsExact(had, p), support.has(p), "roles/platform.support et %s", p)
	}

	agent, ok := LookupRole(RoleClusterAgent)
	require.True(t, ok)
	assert.True(t, agent.has(PlatformClustersReport))
}

// Une clé restreinte à un ancien nom (watchers enrôlés avant le découpage)
// garde exactement ses droits, et rien de plus.
func TestKeyRestrictions_DeprecatedName(t *testing.T) {
	k := KeyRestrictions{Permissions: []Permission{PlatformClustersReport}}
	assert.True(t, k.Allows(ClustersReport, Platform))
	assert.True(t, k.Allows(PlatformClustersReport, Platform))
	assert.False(t, k.Allows(ClustersList, Platform))

	nk := KeyRestrictions{Permissions: []Permission{ClustersReport}}
	assert.True(t, nk.Allows(ClustersReport, Platform))
	assert.True(t, nk.Allows(PlatformClustersReport, Platform))
	assert.False(t, nk.Allows(PlatformClustersList, Platform))
}

func containsExact(list []Permission, p Permission) bool {
	for _, x := range list {
		if x == p {
			return true
		}
	}
	return false
}
