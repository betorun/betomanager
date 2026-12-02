package router

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/modules/copilot/tools"
)

// TestOperatorCoverage : chaque route /admin a une décision pour l'Opérateur,
// et chaque outil est une lecture qu'un jeton délégué en lecture peut faire.
func TestOperatorCoverage(t *testing.T) {
	documentedAPI(t)
	problems := operatorCoverageProblems(AllGroups)
	require.Empty(t, problems, "\n"+strings.Join(problems, "\n"))

	routes, perms, _ := OperatorRoutes(AllGroups)
	cards, out := 0, 0
	for _, d := range operatorDecisions {
		switch {
		case d.tool != nil && d.tool.Write:
			cards++
		case d.out != "":
			out++
		}
	}
	t.Logf("routes /admin : %d outils et cartes, dont %d cartes, %d hors Opérateur", len(routes), cards, out)
	for _, r := range routes {
		require.True(t, iam.Known(perms[r.Name]), r.Name)
		// Une lecture : permission de lecture (jeton délégué en lecture) ;
		// une carte : jamais jouée avec ce jeton.
		require.Equal(t, !r.Write, perms[r.Name].ReadOnly(), r.Name)
	}
}

// Le catalogue se construit depuis la spécification complète (routes
// internes comprises) : schémas d'arguments, paramètres de chemin.
func TestOperatorCatalogBuilds(t *testing.T) {
	f := documentedAPI(t)
	spec, err := json.Marshal(f.Generator().API())
	require.NoError(t, err)
	routes, _, _ := OperatorRoutes(AllGroups)
	cat, err := tools.Build(routes, spec)
	require.NoError(t, err)
	defs := cat.Definitions()
	require.Len(t, defs, len(routes))
	var ticket json.RawMessage
	for _, d := range defs {
		require.NotEmpty(t, d.Description, d.Name)
		if d.Name == "get_ticket" {
			ticket = d.Parameters
		}
	}
	require.Contains(t, string(ticket), "ticketID")

	// Une carte sensible pour l'argent, l'accès, un message au client.
	for _, name := range []string{"grant_credit", "reply_to_customer", "terminate_vps", "suspend_vps"} {
		tl, ok := cat.Lookup(name)
		require.True(t, ok, name)
		require.True(t, tl.Write && tl.Strong, name)
	}
	_, err = cat.Prepare("add_ticket_note", json.RawMessage(`{"ticketID":"t-1","body":"x"}`))
	require.NoError(t, err)

	// Personnel (ADR 0021 §12) : l'agent lit l'annuaire, les rôles et le
	// journal ; il n'invite pas, ne change aucun rôle, ne suspend personne.
	for _, name := range []string{"list_staff", "get_staff", "list_operator_roles", "list_platform_audit_logs",
		"list_teams", "get_team", "list_access_reviews"} {
		tl, ok := cat.Lookup(name)
		require.True(t, ok, name)
		require.False(t, tl.Write, name)
	}
	// Élévation (ADR 0021 §7.1) : l'agent ne demande ni ne rend jamais
	// d'élévation, et ne lit pas la page Mon accès à la place de la personne.
	for key, d := range operatorDecisions {
		if strings.Contains(key, " /admin/elevations") {
			require.Nil(t, d.tool, "élévation hors Opérateur : %s", key)
		}
		// Validation à deux (ADR 0021 §7.2) : l'agent lit les demandes,
		// n'approuve, ne refuse ni ne retire jamais.
		if strings.HasPrefix(key, "POST /admin/approvals") {
			require.Nil(t, d.tool, "décision hors Opérateur : %s", key)
		}
	}
	listApprovals := operatorDecisions["GET /admin/approvals"]
	require.NotNil(t, listApprovals.tool)
	require.False(t, listApprovals.tool.Write)
	for _, r := range routes {
		// Équipes et revue des accès (ADR 0021 §7.4, §8) : lecture seule.
		if strings.HasPrefix(r.Path, "/admin/staff") || strings.HasPrefix(r.Path, "/admin/teams") ||
			strings.HasPrefix(r.Path, "/admin/access-reviews") {
			require.Equal(t, http.MethodGet, r.Method, "aucune écriture du personnel par l'Opérateur : %s %s", r.Method, r.Path)
		}
	}
}
