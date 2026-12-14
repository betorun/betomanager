package iam

// Permissions du plan exploitant (ADR 0021) : l'équipe Bisorun, ses automates
// et les comptes système des clusters. Attribuables seulement sur "platform".
//
// Règles (vérifiées par operator_permissions_test.go) :
//   - le format est celui des clients, "<service>.<ressource>.<verbe>" ; le
//     service est celui qui possède le geste (compute, billing, support…),
//     jamais "platform" ;
//   - une famille "<service>.<ressource>" appartient à un seul plan : un nom
//     de ressource du plan exploitant n'est jamais celui d'une ressource client ;
//   - chaque permission déclare son garde-fou et son accès aux données ;
//   - une fois publiés, ces noms sont figés comme ceux des clients.
//
// Les anciens noms "platform.*" ont été retirés (ADR 0021 §11) ; la
// migration 000087 a réécrit les clés restreintes qui les portaient.

const (
	// clusters : registre des clusters et comptes système de leurs watchers.
	ClustersList           Permission = "clusters.clusters.list"
	ClustersGet            Permission = "clusters.clusters.get"
	ClustersCreate         Permission = "clusters.clusters.create"
	ClustersUpdate         Permission = "clusters.clusters.update"
	ClustersDelete         Permission = "clusters.clusters.delete"
	ClustersSetCredentials Permission = "clusters.clusters.setCredentials"
	ClustersCheck          Permission = "clusters.clusters.check"
	// ClustersReport : le watcher d'un cluster rend compte de son cluster
	// (enrôlement, configuration, événements des pods).
	ClustersReport         Permission = "clusters.clusters.report"
	ClusterAgentKeysList   Permission = "clusters.agentKeys.list"
	ClusterAgentKeysCreate Permission = "clusters.agentKeys.create"
	ClusterAgentKeysRotate Permission = "clusters.agentKeys.rotate"
	ClusterAgentKeysRevoke Permission = "clusters.agentKeys.revoke"

	// locations : catalogue des régions et région suggérée par pays.
	LocationsRegionsUpdate Permission = "locations.regions.update"
	// network : adresses de sortie déclarées sur le nœud passerelle d'un cluster.
	NetworkClusterEgressUpdate Permission = "network.clusterEgress.update"
	// Ports publics TCP et UDP des conteneurs (ADR 0027) : voir l'occupation
	// de la plage de chaque cluster, couper le port d'un client.
	NetworkPublicPortsList Permission = "network.publicPorts.list"
	NetworkPublicPortsCut  Permission = "network.publicPorts.cut"

	// bisonet : réseau maillé des clients (ADR 0021 de Bisonet). Voir les
	// adresses publiques de toutes les organisations, en suspendre une
	// (abus) ; voir et changer l'offre Bisonet d'une organisation.
	BisonetPublicExposuresList    Permission = "bisonet.publicExposures.list"
	BisonetPublicExposuresSuspend Permission = "bisonet.publicExposures.suspend"
	BisonetTenantPlansGet         Permission = "bisonet.tenantPlans.get"
	BisonetTenantPlansUpdate      Permission = "bisonet.tenantPlans.update"

	// compute : flotte des VPS de tous les clients.
	ComputeFleetGet               Permission = "compute.fleet.get"
	ComputeFleetReconcile         Permission = "compute.fleet.reconcile"
	ComputeProviderMailsUpdate    Permission = "compute.providerMails.update"
	ComputeCustomerVPSSuspend     Permission = "compute.customerVps.suspend"
	ComputeCustomerVPSResume      Permission = "compute.customerVps.resume"
	ComputeCustomerVPSSetSMTP     Permission = "compute.customerVps.setSmtp"
	ComputeCustomerVPSUnblockSpam Permission = "compute.customerVps.unblockSpam"
	ComputeCustomerVPSAttach      Permission = "compute.customerVps.attach"
	ComputeCustomerVPSTerminate   Permission = "compute.customerVps.terminate"
	ComputeQuotasUpdate           Permission = "compute.quotas.update"

	// resourcemanager : quotas que seul l'exploitant fixe.
	ProjectQuotasUpdate      Permission = "resourcemanager.projectQuotas.update"
	ProjectAddonsUpdate      Permission = "resourcemanager.projectAddons.update"
	OrganizationQuotasUpdate Permission = "resourcemanager.organizationQuotas.update"

	// billing : comptes des clients et tarifs. Qui fixe les prix ne crédite pas.
	BillingCustomerAccountsGet    Permission = "billing.customerAccounts.get"
	BillingCustomerPaymentsRecord Permission = "billing.customerPayments.record"
	BillingCreditsGrant           Permission = "billing.credits.grant"
	BillingAdjustmentsCreate      Permission = "billing.adjustments.create"
	BillingPaymentTermsUpdate     Permission = "billing.paymentTerms.update"
	BillingCustomerPlansUpdate    Permission = "billing.customerPlans.update"
	BillingPriceCatalogsGet       Permission = "billing.priceCatalogs.get"
	BillingPriceCatalogsUpdate    Permission = "billing.priceCatalogs.update"
	// Codes d'invitation (ADR 0022) : crédit de bienvenue.
	BillingPromoCodesList   Permission = "billing.promoCodes.list"
	BillingPromoCodesManage Permission = "billing.promoCodes.manage"
	// Avoirs (ADR 0022, lot B) : corriger une facture émise.
	BillingCreditNotesCreate Permission = "billing.creditNotes.create"

	// support : file des tickets de tous les clients et accès d'assistance.
	SupportQueueGet             Permission = "support.queue.get"
	SupportQueueManage          Permission = "support.queue.manage"
	SupportMacrosUpdate         Permission = "support.macros.update"
	SupportAssistanceRequest    Permission = "support.assistance.request"
	SupportAssistanceBreakglass Permission = "support.assistance.breakglass"

	// status, legal, mail, operator.
	StatusIncidentsGet     Permission = "status.incidents.get"
	StatusIncidentsManage  Permission = "status.incidents.manage"
	LegalDocumentsUpdate   Permission = "legal.documents.update"
	MailSuppressionsUpdate Permission = "mail.suppressions.update"
	// OperatorAgentUse : utiliser l'Opérateur, l'agent d'exploitation de
	// l'équipe (ADR 0016). Il agit avec les droits de la personne, jamais plus.
	OperatorAgentUse Permission = "operator.agent.use"

	// iam (plan exploitant) : personnel de l'équipe et ses accès (lot 3).
	IAMStaffList         Permission = "iam.staff.list"
	IAMStaffGet          Permission = "iam.staff.get"
	IAMStaffInvite       Permission = "iam.staff.invite"
	IAMStaffSuspend      Permission = "iam.staff.suspend"
	IAMStaffSetIamPolicy Permission = "iam.staff.setIamPolicy"
	IAMOperatorRolesList Permission = "iam.operatorRoles.list"
	// Rôles sur mesure de l'exploitant (lot 8) : validation à deux.
	IAMOperatorRolesCreate Permission = "iam.operatorRoles.create"
	IAMOperatorRolesUpdate Permission = "iam.operatorRoles.update"
	IAMOperatorRolesDelete Permission = "iam.operatorRoles.delete"
	// Validation à deux (lot 6) : voir les demandes, approuver celle d'une
	// autre personne.
	IAMApprovalsList    Permission = "iam.approvals.list"
	IAMApprovalsApprove Permission = "iam.approvals.approve"
	// Revue périodique des accès (lot 7) : voir les échéances, confirmer ou
	// retirer un accès d'une autre personne.
	IAMAccessReviewsList   Permission = "iam.accessReviews.list"
	IAMAccessReviewsManage Permission = "iam.accessReviews.manage"
	// logging : journal d'audit de toute la plateforme.
	LoggingPlatformAuditLogsRead Permission = "logging.platformAuditLogs.read"
)

// Guard : garde-fou d'une permission de l'exploitant (ADR 0021 §7). Les
// garde-fous sont déclarés dès maintenant ; ils sont appliqués par lots
// (élévation : lot 5, validation à deux : lot 6).
type Guard uint8

const (
	// GuardUnset : non classée ; refusé par les tests pour le plan exploitant.
	GuardUnset Guard = iota
	// GuardNone : détenue en permanence par les rôles qui la contiennent.
	GuardNone
	// GuardElevation : jamais détenue en continu ; activée pour une durée
	// limitée, avec un motif.
	GuardElevation
	// GuardApproval : élévation, et chaque geste approuvé par une autre personne.
	GuardApproval
	// GuardApprovalAbove : validation à deux au-delà d'un seuil (montant).
	GuardApprovalAbove
	// GuardApprovalIf : validation à deux quand le geste donne un accès
	// soumis à validation (un rôle qui porte un geste « 2 ») ; jugé sur la
	// requête (ADR 0021 §5, lot 8).
	GuardApprovalIf
)

// DataAccess : accès d'une permission de l'exploitant aux données d'un client.
type DataAccess uint8

const (
	// DataAccessUnset : non classée ; refusé par les tests pour le plan exploitant.
	DataAccessUnset DataAccess = iota
	// DataAccessNone : aucune donnée de client (flotte, tarifs, statut…).
	DataAccessNone
	// DataAccessMetadata : métadonnées d'un client (compte, solde, VPS, limites).
	DataAccessMetadata
	// DataAccessContent : contenu d'un client (message, fichier, base, invite…).
	// Exige un motif, une trace dans le journal du client et une élévation,
	// sauf exception déclarée (ContentByRequest).
	DataAccessContent
)

var operatorCatalog = map[Permission]PermissionInfo{
	ClustersList:           {Title: "Lister les clusters de la plateforme", Guard: GuardNone, DataAccess: DataAccessNone},
	ClustersGet:            {Title: "Voir un cluster, ses nœuds et son dernier relevé de santé", Guard: GuardNone, DataAccess: DataAccessNone},
	ClustersCreate:         {Title: "Déclarer un cluster", Sensitive: true, Guard: GuardElevation, DataAccess: DataAccessNone},
	ClustersUpdate:         {Title: "Modifier un cluster, choisir le cluster par défaut", Sensitive: true, Guard: GuardElevation, DataAccess: DataAccessNone},
	ClustersDelete:         {Title: "Fermer ou retirer un cluster", Sensitive: true, Irreversible: true, Guard: GuardElevation, DataAccess: DataAccessNone},
	ClustersSetCredentials: {Title: "Déposer l'accès d'administration d'un cluster (kubeconfig)", Sensitive: true, Guard: GuardApproval, DataAccess: DataAccessNone},
	ClustersCheck:          {Title: "Lancer un relevé de santé d'un cluster", Guard: GuardNone, DataAccess: DataAccessNone},
	ClustersReport:         {Title: "Rendre compte de son cluster (watcher)", Guard: GuardNone, DataAccess: DataAccessMetadata},
	ClusterAgentKeysList:   {Title: "Lister les clés des watchers de cluster", Guard: GuardNone, DataAccess: DataAccessNone},
	ClusterAgentKeysCreate: {Title: "Créer une clé de watcher de cluster", Sensitive: true, Guard: GuardElevation, DataAccess: DataAccessNone},
	ClusterAgentKeysRotate: {Title: "Faire tourner une clé de watcher de cluster", Sensitive: true, Guard: GuardElevation, DataAccess: DataAccessNone},
	ClusterAgentKeysRevoke: {Title: "Révoquer une clé de watcher de cluster", Sensitive: true, Guard: GuardElevation, DataAccess: DataAccessNone},

	LocationsRegionsUpdate:     {Title: "Modifier le catalogue des régions et la région suggérée par pays", Guard: GuardNone, DataAccess: DataAccessNone},
	NetworkClusterEgressUpdate: {Title: "Déclarer ou retirer une adresse de sortie d'un cluster", Sensitive: true, Guard: GuardElevation, DataAccess: DataAccessNone},
	NetworkPublicPortsList:     {Title: "Voir les ports publics de tous les clients et l'occupation de la plage", Guard: GuardNone, DataAccess: DataAccessMetadata},
	NetworkPublicPortsCut:      {Title: "Couper le port public d'un client (abus, incident)", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},

	BisonetPublicExposuresList:    {Title: "Chercher les adresses publiques Bisonet de toutes les organisations", Guard: GuardNone, DataAccess: DataAccessMetadata},
	BisonetPublicExposuresSuspend: {Title: "Suspendre ou rétablir l'adresse publique Bisonet d'un client (abus)", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	BisonetTenantPlansGet:         {Title: "Voir l'offre Bisonet d'une organisation", Guard: GuardNone, DataAccess: DataAccessMetadata},
	BisonetTenantPlansUpdate:      {Title: "Changer l'offre Bisonet d'une organisation (débit relayé, adresses publiques)", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},

	ComputeFleetGet:               {Title: "Voir les VPS de tous les clients, le relevé du fournisseur et les limites", Guard: GuardNone, DataAccess: DataAccessMetadata},
	ComputeFleetReconcile:         {Title: "Lancer un rapprochement avec le fournisseur, relever sa boîte, le tester", Guard: GuardNone, DataAccess: DataAccessNone},
	ComputeProviderMailsUpdate:    {Title: "Marquer un courriel du fournisseur comme traité", Guard: GuardNone, DataAccess: DataAccessNone},
	ComputeCustomerVPSSuspend:     {Title: "Suspendre le VPS d'un client pour abus", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	ComputeCustomerVPSResume:      {Title: "Reprendre le VPS d'un client suspendu pour abus", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	ComputeCustomerVPSSetSMTP:     {Title: "Ouvrir ou fermer le port 25 du VPS d'un client", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	ComputeCustomerVPSUnblockSpam: {Title: "Lever le blocage anti-spam du VPS d'un client", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	ComputeCustomerVPSAttach:      {Title: "Rattacher une machine du fournisseur au compte d'un client", Sensitive: true, Guard: GuardElevation, DataAccess: DataAccessMetadata},
	ComputeCustomerVPSTerminate:   {Title: "Résilier le VPS d'un client (son disque est perdu)", Sensitive: true, Irreversible: true, Guard: GuardApproval, DataAccess: DataAccessMetadata},
	ComputeQuotasUpdate:           {Title: "Changer les limites de VPS, globales ou d'une organisation", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},

	ProjectQuotasUpdate:      {Title: "Changer les limites de ressources d'un projet", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	ProjectAddonsUpdate:      {Title: "Changer le nombre de services d'un projet, lever une dérogation", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	OrganizationQuotasUpdate: {Title: "Changer les plafonds d'une organisation", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},

	BillingCustomerAccountsGet:    {Title: "Voir les comptes de facturation des clients", Guard: GuardNone, DataAccess: DataAccessMetadata},
	BillingCustomerPaymentsRecord: {Title: "Enregistrer un paiement reçu d'un client", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	BillingCreditsGrant:           {Title: "Offrir un crédit à un client", Sensitive: true, Guard: GuardApprovalAbove, DataAccess: DataAccessMetadata},
	BillingAdjustmentsCreate:      {Title: "Corriger le solde d'un client", Sensitive: true, Guard: GuardApprovalAbove, DataAccess: DataAccessMetadata},
	BillingPaymentTermsUpdate:     {Title: "Passer un client en postpayé, activer ou suspendre sa facturation", Sensitive: true, Guard: GuardApproval, DataAccess: DataAccessMetadata},
	BillingCustomerPlansUpdate:    {Title: "Changer le plan d'un client", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	BillingPriceCatalogsGet:       {Title: "Voir les grilles de prix, les plans et les offres VPS", Guard: GuardNone, DataAccess: DataAccessNone},
	BillingPriceCatalogsUpdate:    {Title: "Modifier les grilles de prix, les plans et les offres VPS", Sensitive: true, Guard: GuardApproval, DataAccess: DataAccessNone},
	BillingPromoCodesList:         {Title: "Voir les codes d'invitation et leurs utilisations", Guard: GuardNone, DataAccess: DataAccessNone},
	BillingPromoCodesManage:       {Title: "Créer ou désactiver un code d'invitation (crédit de bienvenue)", Sensitive: true, Guard: GuardElevation, DataAccess: DataAccessNone},
	BillingCreditNotesCreate:      {Title: "Émettre un avoir sur la facture d'un client", Sensitive: true, Guard: GuardApprovalAbove, DataAccess: DataAccessMetadata},

	SupportQueueGet:             {Title: "Lire les tickets de support de tous les clients", Guard: GuardNone, DataAccess: DataAccessContent, ContentByRequest: true},
	SupportQueueManage:          {Title: "Traiter les tickets : répondre, noter, assigner, classer", Guard: GuardNone, DataAccess: DataAccessContent, ContentByRequest: true},
	SupportMacrosUpdate:         {Title: "Rédiger les réponses types du support", Guard: GuardNone, DataAccess: DataAccessNone},
	SupportAssistanceRequest:    {Title: "Demander un accès d'assistance à un client, voir et clore les siens", Guard: GuardNone, DataAccess: DataAccessMetadata},
	SupportAssistanceBreakglass: {Title: "Ouvrir un accès d'assistance sans l'accord du client (incident)", Sensitive: true, Guard: GuardApproval, DataAccess: DataAccessContent},

	StatusIncidentsGet:     {Title: "Voir l'état des composants et les incidents", Guard: GuardNone, DataAccess: DataAccessNone},
	StatusIncidentsManage:  {Title: "Annoncer les incidents et les maintenances sur la page de statut", Guard: GuardNone, DataAccess: DataAccessNone},
	LegalDocumentsUpdate:   {Title: "Rédiger et publier les conditions de vente et la politique d'usage", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessNone},
	MailSuppressionsUpdate: {Title: "Voir et relâcher les adresses e-mail mises de côté", Guard: GuardNone, DataAccess: DataAccessMetadata},
	OperatorAgentUse:       {Title: "Utiliser l'Opérateur, l'agent d'exploitation de l'équipe", Guard: GuardNone, DataAccess: DataAccessNone},

	// La validation à deux d'une invitation ou d'un changement d'accès qui
	// porte un rôle soumis à validation viendra au lot 6 (ADR 0021 §7.2).
	IAMStaffList:                 {Title: "Voir l'annuaire du personnel et les invitations en attente", Guard: GuardNone, DataAccess: DataAccessNone},
	IAMStaffGet:                  {Title: "Voir une personne de l'équipe et ses accès", Guard: GuardNone, DataAccess: DataAccessNone},
	IAMStaffInvite:               {Title: "Inviter une personne dans l'équipe, retirer une invitation", Sensitive: true, Guard: GuardApprovalIf, DataAccess: DataAccessNone},
	IAMStaffSuspend:              {Title: "Suspendre une personne de l'équipe (tous ses accès retirés)", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessNone},
	IAMStaffSetIamPolicy:         {Title: "Donner ou retirer des rôles à une personne ou une équipe, changer les membres d'une équipe", Sensitive: true, Guard: GuardApprovalIf, DataAccess: DataAccessNone},
	IAMOperatorRolesList:         {Title: "Voir les rôles de l'équipe et ce que chacun permet", Guard: GuardNone, DataAccess: DataAccessNone},
	IAMOperatorRolesCreate:       {Title: "Créer un rôle sur mesure de l'équipe", Sensitive: true, Guard: GuardApproval, DataAccess: DataAccessNone},
	IAMOperatorRolesUpdate:       {Title: "Modifier un rôle sur mesure de l'équipe (vaut pour tous ses titulaires)", Sensitive: true, Guard: GuardApproval, DataAccess: DataAccessNone},
	IAMOperatorRolesDelete:       {Title: "Supprimer un rôle sur mesure de l'équipe (ses titulaires le perdent)", Sensitive: true, Guard: GuardApproval, DataAccess: DataAccessNone},
	IAMApprovalsList:             {Title: "Voir les demandes de validation à deux de l'équipe", Guard: GuardNone, DataAccess: DataAccessMetadata},
	IAMApprovalsApprove:          {Title: "Approuver ou refuser la demande d'une autre personne (elle doit aussi détenir le geste)", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessMetadata},
	IAMAccessReviewsList:         {Title: "Voir la revue des accès de l'équipe : échéances, dernière utilisation, élévations", Guard: GuardNone, DataAccess: DataAccessNone},
	IAMAccessReviewsManage:       {Title: "Confirmer ou retirer l'accès d'une autre personne ou d'une équipe lors de la revue", Sensitive: true, Guard: GuardNone, DataAccess: DataAccessNone},
	LoggingPlatformAuditLogsRead: {Title: "Lire le journal d'audit de toute la plateforme", Guard: GuardNone, DataAccess: DataAccessMetadata},
}

func init() {
	for p, info := range operatorCatalog {
		if _, dup := catalog[p]; dup {
			panic("iam: permission déclarée deux fois : " + string(p))
		}
		info.PlatformOnly = true
		catalog[p] = info
	}
	// Les rôles de l'exploitant se composent à partir du catalogue complet.
	registerOperatorRoles()
}
