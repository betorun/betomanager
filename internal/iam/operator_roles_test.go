package iam

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Rôles de l'exploitant (ADR 0021 §6, lot 3). Chaque rôle métier est figé
// permission par permission : ce qu'il permet ET ce qu'il refuse.

func roleSet(t *testing.T, name string) []string {
	t.Helper()
	r, ok := LookupRole(name)
	require.True(t, ok, name)
	out := make([]string, 0, len(r.Permissions))
	for _, p := range r.Permissions {
		out = append(out, string(p))
	}
	sort.Strings(out)
	return out
}

func TestBusinessRoles_Exact(t *testing.T) {
	want := map[string][]string{
		RolePlatformSecurityAdmin: {"iam.accessReviews.list", "iam.accessReviews.manage", "iam.approvals.approve", "iam.approvals.list",
			"iam.operatorRoles.create", "iam.operatorRoles.delete", "iam.operatorRoles.list", "iam.operatorRoles.update", "iam.staff.get", "iam.staff.invite", "iam.staff.list",
			"iam.staff.setIamPolicy", "iam.staff.suspend", "logging.platformAuditLogs.read"},
		RolePlatformSupport: {"billing.customerAccounts.get", "clusters.clusters.get", "clusters.clusters.list",
			"operator.agent.use", "status.incidents.get", "support.assistance.request", "support.queue.get", "support.queue.manage"},
		RolePlatformSupportLead: {"billing.customerAccounts.get", "bisonet.publicExposures.list", "bisonet.tenantPlans.get", "clusters.clusters.get", "clusters.clusters.list", "network.publicPorts.list",
			"operator.agent.use", "resourcemanager.organizationQuotas.update", "resourcemanager.projectAddons.update",
			"resourcemanager.projectQuotas.update", "status.incidents.get", "support.assistance.request",
			"support.macros.update", "support.queue.get", "support.queue.manage"},
		RolePlatformBilling: {"billing.adjustments.create", "billing.creditNotes.create", "billing.credits.grant", "billing.customerAccounts.get",
			"billing.customerPayments.record", "billing.customerPlans.update", "billing.paymentTerms.update",
			"billing.priceCatalogs.get", "billing.promoCodes.list", "billing.promoCodes.manage", "bisonet.tenantPlans.get", "bisonet.tenantPlans.update",
			"iam.approvals.approve", "iam.approvals.list", "operator.agent.use"},
		RolePlatformPricing: {"billing.priceCatalogs.get", "billing.priceCatalogs.update", "iam.approvals.approve",
			"iam.approvals.list", "operator.agent.use"},
		RolePlatformLegal: {"legal.documents.update", "mail.suppressions.update"},
		RolePlatformOncall: {"bisonet.publicExposures.list", "bisonet.publicExposures.suspend", "bisonet.tenantPlans.get", "clusters.agentKeys.list", "clusters.clusters.check", "clusters.clusters.get",
			"clusters.clusters.list", "compute.customerVps.resume", "compute.customerVps.suspend", "compute.fleet.get",
			"compute.fleet.reconcile", "network.publicPorts.cut", "network.publicPorts.list", "operator.agent.use",
			"status.incidents.get", "status.incidents.manage"},
		RolePlatformSRE: {"bisonet.publicExposures.list", "bisonet.publicExposures.suspend", "bisonet.tenantPlans.get", "clusters.agentKeys.create", "clusters.agentKeys.list", "clusters.agentKeys.revoke",
			"clusters.agentKeys.rotate", "clusters.clusters.check", "clusters.clusters.create", "clusters.clusters.delete",
			"clusters.clusters.get", "clusters.clusters.list", "clusters.clusters.setCredentials", "clusters.clusters.update",
			"compute.customerVps.attach", "compute.customerVps.resume", "compute.customerVps.setSmtp",
			"compute.customerVps.suspend", "compute.customerVps.terminate", "compute.customerVps.unblockSpam",
			"compute.fleet.get", "compute.fleet.reconcile", "compute.providerMails.update", "compute.quotas.update",
			"iam.approvals.approve", "iam.approvals.list", "locations.regions.update", "network.clusterEgress.update",
			"network.publicPorts.cut", "network.publicPorts.list", "operator.agent.use", "status.incidents.get", "status.incidents.manage"},
	}
	for role, perms := range want {
		assert.Equal(t, perms, roleSet(t, role), role)
	}
}

// Séparations voulues par l'ADR.
func TestBusinessRoles_Separation(t *testing.T) {
	has := func(role string, p Permission) bool { r, _ := LookupRole(role); return r.has(p) }
	assert.False(t, has(RolePlatformPricing, BillingCreditsGrant), "qui fixe les prix ne crédite pas")
	assert.False(t, has(RolePlatformBilling, BillingPriceCatalogsUpdate), "qui crédite ne fixe pas les prix")
	for _, p := range operatorPerms() {
		if p.Service() != "iam" && p.Service() != "logging" {
			assert.False(t, has(RolePlatformSecurityAdmin, p), "le responsable des accès n'opère rien : %s", p)
		}
	}
	for _, r := range OperatorRoles() {
		if r.Name == RolePlatformOwner {
			continue
		}
		for _, p := range []Permission{IAMStaffSetIamPolicy, IAMStaffInvite, IAMStaffSuspend} {
			if r.has(p) {
				// roles/iam.operator : gestes de l'IAM sans validation à deux (suspendre).
				assert.Contains(t, []string{RolePlatformSecurityAdmin, "roles/iam.operatorAdmin", "roles/iam.operator"}, r.Name,
					"%s ne doit pas gérer le personnel", r.Name)
			}
		}
	}
	auditor, _ := LookupRole(RolePlatformAuditor)
	for _, p := range auditor.Permissions {
		info, _ := Info(p)
		assert.True(t, isReadVerb(p), "contrôle en lecture seule : %s", p)
		assert.NotEqual(t, DataAccessContent, info.DataAccess, "contrôle sans contenu client : %s", p)
	}
	assert.True(t, auditor.has(LoggingPlatformAuditLogsRead))
	assert.True(t, auditor.has(IAMStaffList))
}

func TestOwnerRole_Everything(t *testing.T) {
	owner, ok := LookupRole(RolePlatformOwner)
	require.True(t, ok)
	for _, p := range operatorPerms() {
		assert.Equal(t, p != ClustersReport, owner.has(p), p)
	}
	assert.False(t, StaffAssignable(RolePlatformOwner))
	assert.False(t, StaffAssignable(RolePlatformAdmin))
	assert.False(t, StaffAssignable(RoleClusterAgent))
	assert.False(t, StaffAssignable(RoleOwner))
	assert.False(t, StaffAssignable("roles/inconnu"))
	assert.True(t, StaffAssignable(RolePlatformSRE))
	assert.True(t, StaffAssignable("roles/clusters.operatorViewer"))
}

// Rôles par service : un service n'y voit que ses permissions ; le lecteur
// ne lit que, l'exploitant n'a aucun geste à élévation.
func TestServiceRoles(t *testing.T) {
	seen := 0
	for _, r := range OperatorRoles() {
		if OperatorRoleKindOf(r.Name) != OperatorRoleService {
			continue
		}
		seen++
		name := strings.TrimPrefix(r.Name, RolePrefix)
		svc := name[:strings.Index(name, ".")]
		require.NotEmpty(t, r.Permissions, r.Name)
		for _, p := range r.Permissions {
			info, _ := Info(p)
			assert.Equal(t, svc, p.Service(), "%s contient %s", r.Name, p)
			switch {
			case strings.HasSuffix(r.Name, ".operatorViewer"):
				assert.True(t, isReadVerb(p), "%s : %s", r.Name, p)
			case strings.HasSuffix(r.Name, ".operator"):
				assert.Equal(t, GuardNone, info.Guard, "%s : %s", r.Name, p)
			}
		}
	}
	assert.Greater(t, seen, 10)
	for _, svc := range []string{"clusters", "compute", "billing", "support", "iam"} {
		_, ok := LookupRole(RolePrefix + svc + ".operatorAdmin")
		assert.True(t, ok, svc)
	}
	_, ok := LookupRole("roles/clusters.operatorViewer")
	assert.True(t, ok)
}

// Chaque service de l'exploitant a un nom affiché.
func TestOperatorServices_Titled(t *testing.T) {
	for _, p := range operatorPerms() {
		assert.NotEmpty(t, OperatorServiceTitle(p.Service()), "service %s sans nom (operatorServiceTitles)", p.Service())
	}
}
