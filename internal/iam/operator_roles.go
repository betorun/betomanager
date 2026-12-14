package iam

import (
	"sort"
	"strings"
)

// Rôles de l'exploitant (ADR 0021 §6).
//
//   - Par service : roles/<svc>.operatorViewer, .operator, .operatorAdmin,
//     composés automatiquement depuis le catalogue (aucune liste à tenir à
//     jour quand un service ajoute une permission).
//   - Par métier : composés à la main, un par poste de l'équipe. Un service
//     qui arrive n'entre dans aucun rôle métier tout seul : quelqu'un décide.
//   - Système : propriétaire (configuration seulement), agent de cluster,
//     ancien administrateur (déprécié, lu le temps de la migration).

const (
	RolePlatformOwner         = "roles/platform.owner"
	RolePlatformSecurityAdmin = "roles/platform.securityAdmin"
	RolePlatformSRE           = "roles/platform.sre"
	RolePlatformOncall        = "roles/platform.oncall"
	RolePlatformSupportLead   = "roles/platform.supportLead"
	RolePlatformBilling       = "roles/platform.billing"
	RolePlatformPricing       = "roles/platform.pricing"
	RolePlatformLegal         = "roles/platform.legal"
	RolePlatformAuditor       = "roles/platform.auditor"
)

// OperatorRoleKind : famille d'un rôle de l'exploitant (affichage, règles
// d'attribution).
type OperatorRoleKind string

const (
	OperatorRoleBusiness OperatorRoleKind = "business"
	OperatorRoleService  OperatorRoleKind = "service"
	OperatorRoleSystem   OperatorRoleKind = "system"
)

// operatorServiceTitles : nom affiché de chaque service du plan exploitant.
// Un service sans nom ici fait échouer les tests : on le nomme en l'ajoutant.
var operatorServiceTitles = map[string]string{
	"clusters":        "Clusters",
	"locations":       "Régions",
	"network":         "Réseau des clusters",
	"bisonet":         "Réseau Bisonet des clients",
	"compute":         "VPS des clients",
	"resourcemanager": "Quotas des clients",
	"billing":         "Facturation et tarifs",
	"support":         "Support",
	"status":          "Page de statut",
	"legal":           "Documents légaux",
	"mail":            "E-mails mis de côté",
	"operator":        "Opérateur (agent IA)",
	"iam":             "Personnel et accès",
	"logging":         "Journal d'audit",
}

// OperatorServiceTitle : nom affiché d'un service ("" s'il n'en a pas).
func OperatorServiceTitle(svc string) string { return operatorServiceTitles[svc] }

// operatorRoleKinds : famille de chaque rôle de l'exploitant.
var operatorRoleKinds = map[string]OperatorRoleKind{}

// OperatorRoleKindOf : famille d'un rôle de l'exploitant ("" sinon).
func OperatorRoleKindOf(role string) OperatorRoleKind { return operatorRoleKinds[role] }

// StaffAssignable : rôle que le back-office peut donner à une personne.
// Jamais le propriétaire (configuration), l'agent de cluster (comptes
// système) ni l'ancien administrateur (déprécié).
func StaffAssignable(role string) bool {
	r, ok := LookupRole(role)
	if !ok || !r.PlatformOnly {
		return false
	}
	return operatorRoleKinds[role] != OperatorRoleSystem
}

// isReadVerb : lecture pure (get, list, read).
func isReadVerb(p Permission) bool {
	s := string(p)
	verb := s[strings.LastIndex(s, ".")+1:]
	return verb == "get" || verb == "list" || verb == "read"
}

func registerOperatorRoles() {
	var all, reads []Permission
	byService := map[string][]Permission{}
	for _, p := range AllPermissions() {
		info, _ := Info(p)
		if !info.PlatformOnly || p == ClustersReport {
			continue
		}
		all = append(all, p)
		byService[p.Service()] = append(byService[p.Service()], p)
		if isReadVerb(p) && info.DataAccess != DataAccessContent {
			reads = append(reads, p)
		}
	}

	add := func(kind OperatorRoleKind, r Role) {
		r.PlatformOnly = true
		sort.Slice(r.Permissions, func(i, j int) bool { return r.Permissions[i] < r.Permissions[j] })
		if _, dup := rolesByName[r.Name]; dup {
			panic("iam: rôle déclaré deux fois : " + r.Name)
		}
		predefinedRoles = append(predefinedRoles, r)
		rolesByName[r.Name] = r
		operatorRoleKinds[r.Name] = kind
	}

	// Système.
	add(OperatorRoleSystem, Role{Name: RolePlatformOwner, Title: "Propriétaire de la plateforme",
		Description: "Tout le plan exploitant, y compris le personnel et ses accès. Déclaré dans la configuration, jamais depuis le back-office.",
		Permissions: all})
	add(OperatorRoleSystem, Role{Name: RolePlatformAdmin, Title: "Administrateur plateforme (ancien)",
		Description: "Ancien rôle unique de l'équipe : toute l'exploitation, sans le personnel. Remplacé par les rôles métier ; disparaît à la fin de la migration.",
		Permissions: legacyAdminPerms()})
	add(OperatorRoleSystem, Role{Name: RoleClusterAgent, Title: "Agent de cluster",
		Description: "Compte système du watcher d'un cluster : rend compte de ce seul cluster.",
		Permissions: []Permission{ClustersReport}})

	// Métier.
	business := []Role{
		{Name: RolePlatformSecurityAdmin, Title: "Responsable des accès",
			Description: "Invite et suspend le personnel, compose les équipes, donne et retire les rôles, compose les rôles sur mesure, mène la revue des accès et approuve les changements d'accès des autres, lit le journal d'audit. Aucune opération sur la plateforme.",
			Permissions: concat([]Permission{IAMStaffList, IAMStaffGet, IAMStaffInvite, IAMStaffSuspend, IAMStaffSetIamPolicy,
				IAMOperatorRolesList, IAMOperatorRolesCreate, IAMOperatorRolesUpdate, IAMOperatorRolesDelete,
				IAMAccessReviewsList, IAMAccessReviewsManage, LoggingPlatformAuditLogsRead}, approverPerms())},
		{Name: RolePlatformSRE, Title: "Exploitation (N2)",
			Description: "Exploite les clusters, les régions, le réseau, les VPS et la page de statut ; voit et suspend les adresses publiques Bisonet.",
			Permissions: concat(concat(servicePerms(byService, "clusters", "locations", "network", "compute", "status"),
				readPerms(byService, "bisonet")),
				append([]Permission{BisonetPublicExposuresSuspend, OperatorAgentUse}, approverPerms()...))},
		{Name: RolePlatformOncall, Title: "Astreinte (N1)",
			Description: "Lit toute l'infrastructure ; relance un relevé de santé ou un rapprochement, suspend ou reprend un VPS pour abus, coupe un port public, suspend une adresse publique Bisonet, annonce un incident.",
			Permissions: concat(readPerms(byService, "clusters", "locations", "network", "compute", "status", "bisonet"),
				[]Permission{ClustersCheck, ComputeFleetReconcile, ComputeCustomerVPSSuspend, ComputeCustomerVPSResume,
					NetworkPublicPortsCut, BisonetPublicExposuresSuspend, StatusIncidentsManage, OperatorAgentUse})},
		{Name: RolePlatformSupport, Title: "Support (N1)",
			Description: "Traite les tickets, demande un accès d'assistance, consulte les clusters, les comptes de facturation et la page de statut.",
			Permissions: supportN1Perms()},
		{Name: RolePlatformSupportLead, Title: "Support (N2)",
			Description: "Le support N1, plus les réponses types, les quotas des clients, leurs ports publics et leurs adresses publiques Bisonet (lecture).",
			Permissions: concat(supportN1Perms(), []Permission{SupportMacrosUpdate,
				ProjectQuotasUpdate, ProjectAddonsUpdate, OrganizationQuotasUpdate, NetworkPublicPortsList,
				BisonetPublicExposuresList, BisonetTenantPlansGet})},
		{Name: RolePlatformBilling, Title: "Facturation",
			Description: "Paiements, crédits, codes d'invitation, avoirs, ajustements, conditions et plans des clients, offre Bisonet ; tarifs en lecture.",
			Permissions: []Permission{BillingCustomerAccountsGet, BillingCustomerPaymentsRecord, BillingCreditsGrant,
				BisonetTenantPlansGet, BisonetTenantPlansUpdate,
				BillingAdjustmentsCreate, BillingPaymentTermsUpdate, BillingCustomerPlansUpdate, BillingPriceCatalogsGet,
				BillingPromoCodesList, BillingPromoCodesManage, BillingCreditNotesCreate,
				OperatorAgentUse, IAMApprovalsList, IAMApprovalsApprove}},
		{Name: RolePlatformPricing, Title: "Tarifs",
			Description: "Grilles de prix, plans et offres VPS. Ne crédite aucun client.",
			Permissions: []Permission{BillingPriceCatalogsGet, BillingPriceCatalogsUpdate, OperatorAgentUse,
				IAMApprovalsList, IAMApprovalsApprove}},
		{Name: RolePlatformLegal, Title: "Juridique",
			Description: "Documents légaux et adresses e-mail mises de côté.",
			Permissions: []Permission{LegalDocumentsUpdate, MailSuppressionsUpdate}},
		{Name: RolePlatformAuditor, Title: "Contrôle",
			Description: "Lecture seule de tout le plan exploitant, dont le personnel et le journal d'audit ; jamais le contenu d'un client.",
			Permissions: reads},
	}
	for _, r := range business {
		add(OperatorRoleBusiness, r)
	}

	// Par service.
	services := make([]string, 0, len(byService))
	for svc := range byService {
		services = append(services, svc)
	}
	sort.Strings(services)
	for _, svc := range services {
		perms := byService[svc]
		var viewer, operator []Permission
		for _, p := range perms {
			info, _ := Info(p)
			if isReadVerb(p) && info.DataAccess != DataAccessContent {
				viewer = append(viewer, p)
			}
			if info.Guard == GuardNone {
				operator = append(operator, p)
			}
		}
		title := operatorServiceTitles[svc]
		if title == "" {
			title = svc
		}
		if len(viewer) > 0 {
			add(OperatorRoleService, Role{Name: RolePrefix + svc + ".operatorViewer", Title: title + " — lecture",
				Description: "Lecture seule du service « " + title + " ».", Permissions: viewer})
		}
		// Trois niveaux au plus : un niveau identique à un autre n'est pas créé.
		if len(operator) > 0 && len(operator) != len(viewer) && len(operator) != len(perms) {
			add(OperatorRoleService, Role{Name: RolePrefix + svc + ".operator", Title: title + " — exploitation",
				Description: "Gestes courants du service « " + title + " », sans ceux qui demandent une élévation ou une validation.",
				Permissions: operator})
		}
		add(OperatorRoleService, Role{Name: RolePrefix + svc + ".operatorAdmin", Title: title + " — administration",
			Description: "Tout le service « " + title + " »." +
				" Les gestes sensibles demanderont une élévation (ADR 0021).",
			Permissions: perms})
	}
}

func servicePerms(byService map[string][]Permission, services ...string) []Permission {
	var out []Permission
	for _, s := range services {
		out = append(out, byService[s]...)
	}
	return out
}

func readPerms(byService map[string][]Permission, services ...string) []Permission {
	var out []Permission
	for _, p := range servicePerms(byService, services...) {
		if info, _ := Info(p); isReadVerb(p) && info.DataAccess != DataAccessContent {
			out = append(out, p)
		}
	}
	return out
}

// approverPerms : un rôle qui porte des gestes à validation à deux peut
// approuver ceux des autres (il doit aussi détenir le geste approuvé).
func approverPerms() []Permission {
	return []Permission{IAMApprovalsList, IAMApprovalsApprove}
}

func supportN1Perms() []Permission {
	return []Permission{SupportQueueGet, SupportQueueManage, SupportAssistanceRequest,
		BillingCustomerAccountsGet, StatusIncidentsGet, ClustersList, ClustersGet, OperatorAgentUse}
}

// legacyAdminPerms : droits de l'ancien roles/platform.admin, inchangés.
func legacyAdminPerms() []Permission {
	return []Permission{
		ClustersList, ClustersGet, ClustersCreate, ClustersUpdate, ClustersDelete, ClustersSetCredentials, ClustersCheck,
		ClusterAgentKeysList, ClusterAgentKeysCreate, ClusterAgentKeysRotate, ClusterAgentKeysRevoke,
		LocationsRegionsUpdate, NetworkClusterEgressUpdate, NetworkPublicPortsList, NetworkPublicPortsCut,
		ComputeFleetGet, ComputeFleetReconcile, ComputeProviderMailsUpdate,
		ComputeCustomerVPSSuspend, ComputeCustomerVPSResume, ComputeCustomerVPSSetSMTP, ComputeCustomerVPSUnblockSpam,
		ComputeCustomerVPSAttach, ComputeCustomerVPSTerminate, ComputeQuotasUpdate,
		ProjectQuotasUpdate, ProjectAddonsUpdate, OrganizationQuotasUpdate,
		BillingCustomerAccountsGet, BillingCustomerPaymentsRecord, BillingCreditsGrant, BillingAdjustmentsCreate,
		BillingPaymentTermsUpdate, BillingCustomerPlansUpdate, BillingPriceCatalogsGet, BillingPriceCatalogsUpdate,
		SupportQueueGet, SupportQueueManage, SupportMacrosUpdate, SupportAssistanceRequest, SupportAssistanceBreakglass,
		StatusIncidentsGet, StatusIncidentsManage, LegalDocumentsUpdate, MailSuppressionsUpdate, OperatorAgentUse,
	}
}

// OperatorRoles : rôles de l'exploitant, métier d'abord, puis par service.
func OperatorRoles() []Role {
	order := map[OperatorRoleKind]int{OperatorRoleBusiness: 0, OperatorRoleService: 1, OperatorRoleSystem: 2}
	var out []Role
	for _, r := range predefinedRoles {
		if r.PlatformOnly {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ki, kj := order[operatorRoleKinds[out[i].Name]], order[operatorRoleKinds[out[j].Name]]
		if ki != kj {
			return ki < kj
		}
		return out[i].Name < out[j].Name
	})
	return out
}
