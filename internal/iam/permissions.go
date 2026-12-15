// Package iam : autorisation de la plateforme (docs/architecture/iam.md).
//
// Une seule question, un seul endroit : Engine.Check(principal, permission,
// ressource). Les handlers ne raisonnent jamais sur des rôles.
//
// Ce package ne dépend d'aucun module métier : les modules dépendent de lui.
package iam

import (
	"sort"
	"strings"
)

// Permission : "<service>.<ressource>.<verbe>". Une permission publiée n'est
// jamais renommée ni supprimée (les rôles personnalisés des clients la
// référencent) ; elle peut être dépréciée.
type Permission string

func (p Permission) String() string { return string(p) }

// Catalogue. Toute permission utilisée par une route doit figurer ici.
const (
	// resourcemanager
	OrganizationsGet          Permission = "resourcemanager.organizations.get"
	OrganizationsUpdate       Permission = "resourcemanager.organizations.update"
	OrganizationsGetIamPolicy Permission = "resourcemanager.organizations.getIamPolicy"
	OrganizationsSetIamPolicy Permission = "resourcemanager.organizations.setIamPolicy"
	ProjectsCreate            Permission = "resourcemanager.projects.create"
	ProjectsGet               Permission = "resourcemanager.projects.get"
	ProjectsList              Permission = "resourcemanager.projects.list"
	ProjectsUpdate            Permission = "resourcemanager.projects.update"
	ProjectsDelete            Permission = "resourcemanager.projects.delete"
	ProjectsUndelete          Permission = "resourcemanager.projects.undelete"
	ProjectsGetIamPolicy      Permission = "resourcemanager.projects.getIamPolicy"
	ProjectsSetIamPolicy      Permission = "resourcemanager.projects.setIamPolicy"

	// workloads
	WorkloadsList           Permission = "workloads.workloads.list"
	WorkloadsGet            Permission = "workloads.workloads.get"
	WorkloadsCreate         Permission = "workloads.workloads.create"
	WorkloadsUpdate         Permission = "workloads.workloads.update"
	WorkloadsDelete         Permission = "workloads.workloads.delete"
	WorkloadsStart          Permission = "workloads.workloads.start"
	WorkloadsStop           Permission = "workloads.workloads.stop"
	WorkloadsRestart        Permission = "workloads.workloads.restart"
	WorkloadsRollback       Permission = "workloads.workloads.rollback"
	WorkloadLogsRead        Permission = "workloads.logs.read"
	WorkloadMetrics         Permission = "workloads.metrics.read"
	WorkloadDomainsList     Permission = "workloads.domains.list"
	WorkloadDomainsUpdate   Permission = "workloads.domains.update"
	WorkloadPortsList       Permission = "workloads.ports.list"
	WorkloadPortsUpdate     Permission = "workloads.ports.update"
	WorkloadVariablesList   Permission = "workloads.variables.list"
	WorkloadVariablesUpdate Permission = "workloads.variables.update"
	BuildsList              Permission = "workloads.builds.list"
	BuildsGet               Permission = "workloads.builds.get"
	BuildsCreate            Permission = "workloads.builds.create"
	BuildsCancel            Permission = "workloads.builds.cancel"
	BuildsDelete            Permission = "workloads.builds.delete"
	WorkloadsGitHubManage   Permission = "workloads.github.manage"
	// WorkloadsGitHubRead : voir les comptes GitHub reliés au projet, leurs
	// dépôts et leurs branches (sans rien relier ni déployer). Une lecture :
	// accordée au jeton délégué du Copilot en portée « read ».
	WorkloadsGitHubRead Permission = "workloads.github.read"
	RegistriesList      Permission = "workloads.registries.list"
	RegistriesManage    Permission = "workloads.registries.manage"

	// sites
	SitesList   Permission = "sites.sites.list"
	SitesGet    Permission = "sites.sites.get"
	SitesCreate Permission = "sites.sites.create"
	SitesUpdate Permission = "sites.sites.update"
	SitesDelete Permission = "sites.sites.delete"

	// Bases de données gérées (Postgres).
	DatabasesList   Permission = "databases.databases.list"
	DatabasesGet    Permission = "databases.databases.get"
	DatabasesCreate Permission = "databases.databases.create"
	DatabasesDelete Permission = "databases.databases.delete"
	// DatabasesConnect : brancher une base sur un conteneur (il reçoit l'URI
	// de connexion, mot de passe compris).
	DatabasesConnect Permission = "databases.databases.connect"
	// DatabasesImport : charger un dump dans une base (ses données peuvent
	// être remplacées).
	DatabasesImport Permission = "databases.databases.import"
	// DatabasesReset : vider une base (une copie est gardée 24 h).
	DatabasesReset Permission = "databases.databases.reset"

	// BisonetNodesEnroll : inscrire une machine dans le réseau maillé Bisonet
	// de l'organisation (jeton d'inscription, sts.MintBisonetEnrollment).
	BisonetNodesEnroll Permission = "bisonet.nodes.enroll"
	// Administration du réseau Bisonet de l'organisation (ADR 0004 de
	// Bisonet), relayée vers AdminService et NetworkService. Vérifiées sur
	// l'organisation.
	//
	// BisonetNodesList : voir les machines et leurs routes.
	BisonetNodesList Permission = "bisonet.nodes.list"
	// BisonetNodesManage : approuver, étiqueter, retirer une machine, lever
	// l'échéance de sa clé, approuver ou retirer ses routes.
	BisonetNodesManage Permission = "bisonet.nodes.manage"
	// BisonetKeysList : voir les clés d'inscription (jamais leur secret).
	BisonetKeysList Permission = "bisonet.keys.list"
	// BisonetKeysManage : créer (secret montré une fois) ou révoquer une clé
	// d'inscription.
	BisonetKeysManage Permission = "bisonet.keys.manage"
	// BisonetPolicyGet : lire les règles d'accès et le DNS du réseau.
	BisonetPolicyGet Permission = "bisonet.policy.get"
	// BisonetPolicyUpdate : modifier les règles d'accès et le DNS du réseau.
	BisonetPolicyUpdate Permission = "bisonet.policy.update"
	// BisonetAuditRead : lire le journal du réseau Bisonet.
	BisonetAuditRead Permission = "bisonet.audit.read"
	// BisonetLogStreamsManage : envoyer le journal du réseau vers un outil
	// du client (webhook, S3 ; ADR 0031 de Bisonet).
	BisonetLogStreamsManage Permission = "bisonet.logStreams.manage"
	// BisonetK8sOperate : publier les services d'un cluster Kubernetes dans
	// Bisonet (ADR 0028). Ne vaut que pour un compte de service : clés
	// d'inscription étiquetées d'une heure au plus, services qu'il a créés,
	// appareils inscrits avec ses clés (le control borne à ce qu'il a créé).
	// Hors des rôles de base.
	BisonetK8sOperate Permission = "bisonet.k8s.operate"

	// IP de sortie dédiée du projet (ADR 0014) : la voir ; la demander ou la
	// rendre (facturée au mois).
	EgressAddressesGet    Permission = "network.egressAddresses.get"
	EgressAddressesManage Permission = "network.egressAddresses.manage"
	// DatabasesStop : arrêter et relancer une base (son disque est gardé).
	DatabasesStop Permission = "databases.databases.stop"

	// Stockage objet S3 (ADR 0015).
	StorageBucketsList   Permission = "storage.buckets.list"
	StorageBucketsGet    Permission = "storage.buckets.get"
	StorageBucketsCreate Permission = "storage.buckets.create"
	// StorageBucketsUpdate : changer le quota.
	StorageBucketsUpdate Permission = "storage.buckets.update"
	// StorageBucketsConnect : brancher sur un conteneur, créer et révoquer
	// des clés (elles donnent accès au contenu).
	StorageBucketsConnect Permission = "storage.buckets.connect"
	// StorageBucketsDelete : supprimer un bucket (son contenu est perdu).
	StorageBucketsDelete Permission = "storage.buckets.delete"
	// StorageBucketsSetPublic : ouvrir ou fermer la lecture publique.
	StorageBucketsSetPublic Permission = "storage.buckets.setPublic"
	// Explorateur de fichiers de la console (par l'API, jamais de clé).
	StorageObjectsList   Permission = "storage.objects.list"
	StorageObjectsGet    Permission = "storage.objects.get"
	StorageObjectsCreate Permission = "storage.objects.create"
	StorageObjectsDelete Permission = "storage.objects.delete"
	// StorageObjectsShare : lien de lecture à durée limitée, sans compte.
	StorageObjectsShare Permission = "storage.objects.share"

	// Services additionnels (ADR 0013 : Redis via Valkey…).
	AddonsList   Permission = "addons.instances.list"
	AddonsGet    Permission = "addons.instances.get"
	AddonsCreate Permission = "addons.instances.create"
	// AddonsUpdate : changer de version (le service redémarre ; jamais de
	// retour en arrière).
	AddonsUpdate Permission = "addons.instances.update"
	AddonsDelete Permission = "addons.instances.delete"
	// AddonsRestore : recharger une sauvegarde d'un service (ses données
	// actuelles sont remplacées ; une copie est prise avant).
	AddonsRestore Permission = "addons.instances.restore"
	// AddonsConnect : brancher un service sur un conteneur (il reçoit
	// l'adresse de connexion, mot de passe compris).
	AddonsConnect Permission = "addons.instances.connect"

	// Applications en un clic (ADR 0023 : WordPress…).
	AppsList   Permission = "apps.instances.list"
	AppsGet    Permission = "apps.instances.get"
	AppsCreate Permission = "apps.instances.create"
	// AppsDelete : supprime l'application, sa base et ses disques.
	AppsDelete Permission = "apps.instances.delete"

	SiteDeploymentsList   Permission = "sites.deployments.list"
	SiteDeploymentsCreate Permission = "sites.deployments.create"
	SiteDeploymentsActive Permission = "sites.deployments.activate"
	SiteDomainsList       Permission = "sites.domains.list"
	SiteDomainsCreate     Permission = "sites.domains.create"
	SiteDomainsVerify     Permission = "sites.domains.verify"
	SiteDomainsDelete     Permission = "sites.domains.delete"

	// iam
	ServiceAccountsList      Permission = "iam.serviceAccounts.list"
	ServiceAccountsGet       Permission = "iam.serviceAccounts.get"
	ServiceAccountsCreate    Permission = "iam.serviceAccounts.create"
	ServiceAccountsUpdate    Permission = "iam.serviceAccounts.update"
	ServiceAccountsDelete    Permission = "iam.serviceAccounts.delete"
	ServiceAccountsActAs     Permission = "iam.serviceAccounts.actAs"
	ServiceAccountKeysList   Permission = "iam.serviceAccountKeys.list"
	ServiceAccountKeysCreate Permission = "iam.serviceAccountKeys.create"
	ServiceAccountKeysDelete Permission = "iam.serviceAccountKeys.delete"
	APIKeysList              Permission = "iam.apiKeys.list"
	APIKeysCreate            Permission = "iam.apiKeys.create"
	APIKeysDelete            Permission = "iam.apiKeys.delete"
	RolesList                Permission = "iam.roles.list"
	RolesCreate              Permission = "iam.roles.create"
	RolesUpdate              Permission = "iam.roles.update"
	RolesDelete              Permission = "iam.roles.delete"
	GroupsList               Permission = "iam.groups.list"
	GroupsGet                Permission = "iam.groups.get"
	GroupsCreate             Permission = "iam.groups.create"
	GroupsUpdate             Permission = "iam.groups.update" // métadonnées et membres
	GroupsDelete             Permission = "iam.groups.delete"
	// Politiques de refus (iam.md §14).
	DenyPoliciesList   Permission = "iam.denyPolicies.list"
	DenyPoliciesUpdate Permission = "iam.denyPolicies.update"

	// compute : VPS revendus (docs/modules/compute.md). La commande, payée par
	// le solde, demande billing.payments.create.
	VPSList      Permission = "compute.vps.list"
	VPSGet       Permission = "compute.vps.get"
	VPSStart     Permission = "compute.vps.start"
	VPSStop      Permission = "compute.vps.stop"
	VPSReboot    Permission = "compute.vps.reboot"
	VPSReinstall Permission = "compute.vps.reinstall"
	VPSRestore   Permission = "compute.vps.restore"
	VPSSnapshot  Permission = "compute.vps.snapshot"
	VPSRescue    Permission = "compute.vps.rescue"
	VPSNetwork   Permission = "compute.vps.network"
	VPSDelete    Permission = "compute.vps.delete"

	// support : tickets de l'organisation (docs/modules/support.md) ; create
	// couvre aussi répondre, joindre un fichier, résoudre et rouvrir.
	SupportTicketsList   Permission = "support.tickets.list"
	SupportTicketsGet    Permission = "support.tickets.get"
	SupportTicketsCreate Permission = "support.tickets.create"

	// billing / logging
	BillingAccountsGet    Permission = "billing.accounts.get"
	BillingAccountsUpdate Permission = "billing.accounts.update"
	BillingPaymentsCreate Permission = "billing.payments.create"
	AuditLogsRead         Permission = "logging.auditLogs.read"

	// OrganizationsGrantAssistance : accorder, refuser ou révoquer un accès
	// d'assistance de l'équipe betorun sur l'organisation (ADR 0017).
	OrganizationsGrantAssistance Permission = "resourcemanager.organizations.grantAssistance"
	// OrganizationsRevokeAssistance : refuser une demande ou retirer un accès
	// d'assistance. Pas sensible : retirer un accès doit rester immédiat.
	OrganizationsRevokeAssistance Permission = "resourcemanager.organizations.revokeAssistance"
)

// PermissionInfo : métadonnées d'une permission (doc, UI, rôles personnalisés).
type PermissionInfo struct {
	Title string
	// CustomRoles : utilisable dans un rôle personnalisé client.
	CustomRoles bool
	// PlatformOnly : ne peut être accordée que sur la ressource "platform".
	PlatformOnly bool
	// Sensitive : action à fort impact (accès, clés, suppression, paiement) ;
	// une personne doit s'être authentifiée récemment avec double
	// authentification (step-up, iam.md §9).
	Sensitive bool
	// Irreversible : le geste ne peut pas être défait (données perdues).
	Irreversible bool
	// Guard, DataAccess : plan exploitant seulement (ADR 0021 §4) ; toute
	// permission de l'exploitant les déclare (operator_permissions.go).
	Guard      Guard
	DataAccess DataAccess
	// ContentByRequest : accès au contenu d'un client sans motif ni élévation,
	// parce que le client l'a envoyé pour être lu (ticket de support).
	// Exception déclarée, listée et testée.
	ContentByRequest bool
}

// Plane : plan de la permission : "operator" (équipe Bisorun, attribuable
// seulement sur platform) ou "customer".
func (i PermissionInfo) Plane() string {
	if i.PlatformOnly {
		return "operator"
	}
	return "customer"
}

// Service : premier segment du nom ("compute.fleet.get" → "compute").
func (p Permission) Service() string {
	s := string(p)
	if i := strings.IndexByte(s, '.'); i > 0 {
		return s[:i]
	}
	return s
}

// Family : service et ressource ("compute.fleet.get" → "compute.fleet").
func (p Permission) Family() string {
	s := string(p)
	if i := strings.LastIndexByte(s, '.'); i > 0 {
		return s[:i]
	}
	return s
}

var catalog = map[Permission]PermissionInfo{
	OrganizationsGet:          {Title: "Voir une organisation", CustomRoles: true},
	OrganizationsUpdate:       {Title: "Modifier une organisation", CustomRoles: true, Sensitive: true},
	OrganizationsGetIamPolicy: {Title: "Voir les accès d'une organisation", CustomRoles: true},
	OrganizationsSetIamPolicy: {Title: "Modifier les accès d'une organisation", CustomRoles: true, Sensitive: true},
	ProjectsCreate:            {Title: "Créer un projet", CustomRoles: true},
	ProjectsGet:               {Title: "Voir un projet", CustomRoles: true},
	ProjectsList:              {Title: "Lister les projets", CustomRoles: true},
	ProjectsUpdate:            {Title: "Modifier un projet", CustomRoles: true},
	ProjectsDelete:            {Title: "Supprimer un projet", CustomRoles: true, Sensitive: true},
	ProjectsUndelete:          {Title: "Restaurer un projet dont la suppression est programmée", CustomRoles: true},
	ProjectsGetIamPolicy:      {Title: "Voir les accès d'un projet", CustomRoles: true},
	ProjectsSetIamPolicy:      {Title: "Modifier les accès d'un projet", CustomRoles: true, Sensitive: true},

	WorkloadsList:           {Title: "Lister les conteneurs", CustomRoles: true},
	WorkloadsGet:            {Title: "Voir un conteneur", CustomRoles: true},
	WorkloadsCreate:         {Title: "Déployer un conteneur", CustomRoles: true},
	WorkloadsUpdate:         {Title: "Modifier un conteneur", CustomRoles: true},
	WorkloadsDelete:         {Title: "Supprimer un conteneur", CustomRoles: true},
	WorkloadsStart:          {Title: "Démarrer un conteneur", CustomRoles: true},
	WorkloadsStop:           {Title: "Arrêter un conteneur", CustomRoles: true},
	WorkloadsRestart:        {Title: "Redémarrer un conteneur", CustomRoles: true},
	WorkloadsRollback:       {Title: "Revenir à une version d'un conteneur", CustomRoles: true},
	WorkloadLogsRead:        {Title: "Lire les logs d'un conteneur", CustomRoles: true},
	WorkloadDomainsList:     {Title: "Voir les domaines d'un conteneur", CustomRoles: true},
	WorkloadDomainsUpdate:   {Title: "Modifier les domaines d'un conteneur", CustomRoles: true},
	WorkloadPortsList:       {Title: "Voir les ports publics TCP et UDP d'un conteneur", CustomRoles: true},
	WorkloadPortsUpdate:     {Title: "Publier ou retirer des ports TCP et UDP d'un conteneur (ouverts à Internet)", CustomRoles: true},
	WorkloadVariablesList:   {Title: "Voir les variables d'un conteneur (jamais la valeur des secrets)", CustomRoles: true},
	WorkloadVariablesUpdate: {Title: "Modifier les variables et les secrets d'un conteneur", CustomRoles: true},
	BuildsList:              {Title: "Lister les builds", CustomRoles: true},
	BuildsGet:               {Title: "Voir un build et son journal", CustomRoles: true},
	BuildsCreate:            {Title: "Construire une image", CustomRoles: true},
	BuildsCancel:            {Title: "Annuler un build", CustomRoles: true},
	BuildsDelete:            {Title: "Supprimer une image construite", CustomRoles: true},
	WorkloadsGitHubManage:   {Title: "Gérer la connexion GitHub et les dépôts liés aux conteneurs", CustomRoles: true},
	WorkloadsGitHubRead:     {Title: "Voir les comptes GitHub reliés au projet, leurs dépôts et leurs branches", CustomRoles: true},
	RegistriesList:          {Title: "Voir les registres d'images externes du projet", CustomRoles: true},
	RegistriesManage:        {Title: "Gérer les accès aux registres d'images externes", CustomRoles: true},
	WorkloadMetrics:         {Title: "Voir les métriques d'un conteneur", CustomRoles: true},

	SitesList:               {Title: "Lister les sites", CustomRoles: true},
	SitesGet:                {Title: "Voir un site", CustomRoles: true},
	SitesCreate:             {Title: "Créer un site", CustomRoles: true},
	DatabasesList:           {Title: "Lister les bases de données", CustomRoles: true},
	DatabasesGet:            {Title: "Voir une base de données", CustomRoles: true},
	DatabasesCreate:         {Title: "Créer une base de données", CustomRoles: true},
	DatabasesDelete:         {Title: "Supprimer une base de données (ses données sont perdues)", CustomRoles: true, Sensitive: true},
	DatabasesConnect:        {Title: "Brancher une base de données sur un conteneur", CustomRoles: true},
	DatabasesImport:         {Title: "Importer un dump dans une base de données (ses données peuvent être remplacées)", CustomRoles: true, Sensitive: true},
	DatabasesReset:          {Title: "Vider une base de données (copie de sécurité gardée 24 h)", CustomRoles: true, Sensitive: true},
	EgressAddressesGet:      {Title: "Voir l'IP de sortie dédiée du projet", CustomRoles: true},
	EgressAddressesManage:   {Title: "Demander ou rendre l'IP de sortie dédiée du projet (facturée)", CustomRoles: true},
	BisonetNodesEnroll:      {Title: "Inscrire une machine dans le réseau maillé Bisonet de l'organisation", CustomRoles: true},
	BisonetNodesList:        {Title: "Voir les machines du réseau Bisonet de l'organisation et leurs routes", CustomRoles: true},
	BisonetNodesManage:      {Title: "Approuver, étiqueter ou retirer une machine du réseau Bisonet, et ses routes", CustomRoles: true},
	BisonetKeysList:         {Title: "Voir les clés d'inscription du réseau Bisonet (jamais leur secret)", CustomRoles: true},
	BisonetKeysManage:       {Title: "Créer ou révoquer une clé d'inscription du réseau Bisonet", CustomRoles: true},
	BisonetPolicyGet:        {Title: "Lire les règles d'accès et le DNS du réseau Bisonet", CustomRoles: true},
	BisonetPolicyUpdate:     {Title: "Modifier les règles d'accès et le DNS du réseau Bisonet", CustomRoles: true},
	BisonetAuditRead:        {Title: "Lire le journal du réseau Bisonet", CustomRoles: true},
	BisonetLogStreamsManage: {Title: "Envoyer le journal du réseau Bisonet vers un webhook ou un stockage S3", CustomRoles: true},
	BisonetK8sOperate:       {Title: "Publier les services d'un cluster Kubernetes dans Bisonet (compte de service de l'opérateur)", CustomRoles: true},
	DatabasesStop:           {Title: "Arrêter et relancer une base de données (ses données sont gardées)", CustomRoles: true},
	StorageBucketsList:      {Title: "Lister les buckets de stockage", CustomRoles: true},
	StorageBucketsGet:       {Title: "Voir un bucket de stockage", CustomRoles: true},
	StorageBucketsCreate:    {Title: "Créer un bucket de stockage", CustomRoles: true},
	StorageBucketsUpdate:    {Title: "Changer le quota d'un bucket de stockage", CustomRoles: true},
	StorageBucketsConnect:   {Title: "Brancher un bucket sur un conteneur et gérer ses clés d'accès", CustomRoles: true},
	StorageBucketsDelete:    {Title: "Supprimer un bucket de stockage (son contenu est perdu)", CustomRoles: true, Sensitive: true},
	StorageBucketsSetPublic: {Title: "Ouvrir un bucket de stockage en lecture publique", CustomRoles: true, Sensitive: true},
	StorageObjectsList:      {Title: "Parcourir les fichiers d'un bucket", CustomRoles: true},
	StorageObjectsGet:       {Title: "Télécharger les fichiers d'un bucket", CustomRoles: true},
	StorageObjectsCreate:    {Title: "Envoyer des fichiers dans un bucket", CustomRoles: true},
	StorageObjectsDelete:    {Title: "Supprimer des fichiers d'un bucket", CustomRoles: true},
	StorageObjectsShare:     {Title: "Partager un fichier d'un bucket par un lien à durée limitée", CustomRoles: true},
	AddonsList:              {Title: "Lister les services d'un projet", CustomRoles: true},
	AddonsGet:               {Title: "Voir un service", CustomRoles: true},
	AddonsCreate:            {Title: "Ajouter un service (Redis, MariaDB, MySQL, Meilisearch, NATS…)", CustomRoles: true},
	AddonsUpdate:            {Title: "Mettre à jour la version d'un service", CustomRoles: true},
	AddonsDelete:            {Title: "Supprimer un service (ses données sont perdues)", CustomRoles: true, Sensitive: true},
	AddonsRestore:           {Title: "Restaurer la sauvegarde d'un service (ses données actuelles sont remplacées)", CustomRoles: true, Sensitive: true},
	AddonsConnect:           {Title: "Brancher un service sur un conteneur", CustomRoles: true},
	AppsList:                {Title: "Lister les applications d'un projet", CustomRoles: true},
	AppsGet:                 {Title: "Voir une application", CustomRoles: true},
	AppsCreate:              {Title: "Installer une application (WordPress…)", CustomRoles: true},
	AppsDelete:              {Title: "Supprimer une application (sa base et ses fichiers sont perdus)", CustomRoles: true, Sensitive: true},
	SitesUpdate:             {Title: "Modifier un site", CustomRoles: true},
	SitesDelete:             {Title: "Supprimer un site", CustomRoles: true},
	SiteDeploymentsList:     {Title: "Voir les déploiements d'un site", CustomRoles: true},
	SiteDeploymentsCreate:   {Title: "Déployer un site", CustomRoles: true},
	SiteDeploymentsActive:   {Title: "Activer une version d'un site", CustomRoles: true},
	SiteDomainsList:         {Title: "Voir les domaines d'un site", CustomRoles: true},
	SiteDomainsCreate:       {Title: "Ajouter un domaine", CustomRoles: true},
	SiteDomainsVerify:       {Title: "Vérifier un domaine", CustomRoles: true},
	SiteDomainsDelete:       {Title: "Retirer un domaine", CustomRoles: true},

	ServiceAccountsList:      {Title: "Lister les comptes de service", CustomRoles: true},
	ServiceAccountsGet:       {Title: "Voir un compte de service", CustomRoles: true},
	ServiceAccountsCreate:    {Title: "Créer un compte de service", CustomRoles: true},
	ServiceAccountsUpdate:    {Title: "Modifier un compte de service", CustomRoles: true},
	ServiceAccountsDelete:    {Title: "Supprimer un compte de service", CustomRoles: true, Sensitive: true},
	ServiceAccountsActAs:     {Title: "Agir en tant que compte de service", CustomRoles: true},
	ServiceAccountKeysList:   {Title: "Lister les clés d'un compte de service", CustomRoles: true},
	ServiceAccountKeysCreate: {Title: "Créer une clé de compte de service", CustomRoles: true, Sensitive: true},
	ServiceAccountKeysDelete: {Title: "Supprimer une clé de compte de service", CustomRoles: true},
	APIKeysList:              {Title: "Lister les clés API", CustomRoles: true},
	APIKeysCreate:            {Title: "Créer une clé API", CustomRoles: true, Sensitive: true},
	APIKeysDelete:            {Title: "Révoquer une clé API", CustomRoles: true},
	RolesList:                {Title: "Lister les rôles", CustomRoles: true},
	RolesCreate:              {Title: "Créer un rôle personnalisé", CustomRoles: true, Sensitive: true},
	RolesUpdate:              {Title: "Modifier un rôle personnalisé", CustomRoles: true, Sensitive: true},
	RolesDelete:              {Title: "Supprimer un rôle personnalisé", CustomRoles: true, Sensitive: true},
	GroupsList:               {Title: "Lister les groupes", CustomRoles: true},
	GroupsGet:                {Title: "Voir un groupe et ses membres", CustomRoles: true},
	GroupsCreate:             {Title: "Créer un groupe", CustomRoles: true},
	GroupsUpdate:             {Title: "Modifier un groupe et ses membres", CustomRoles: true, Sensitive: true},
	GroupsDelete:             {Title: "Supprimer un groupe", CustomRoles: true, Sensitive: true},
	DenyPoliciesList:         {Title: "Voir les politiques de refus", CustomRoles: true},
	DenyPoliciesUpdate:       {Title: "Créer, modifier et supprimer les politiques de refus", CustomRoles: true, Sensitive: true},

	BillingAccountsGet:    {Title: "Voir la facturation", CustomRoles: true},
	BillingAccountsUpdate: {Title: "Modifier la facturation", CustomRoles: true, Sensitive: true},
	BillingPaymentsCreate: {Title: "Effectuer un paiement", CustomRoles: true, Sensitive: true},
	AuditLogsRead:         {Title: "Lire le journal d'audit", CustomRoles: true},

	VPSList:      {Title: "Lister les VPS", CustomRoles: true},
	VPSGet:       {Title: "Voir un VPS", CustomRoles: true},
	VPSStart:     {Title: "Démarrer un VPS", CustomRoles: true},
	VPSStop:      {Title: "Arrêter un VPS", CustomRoles: true},
	VPSReboot:    {Title: "Redémarrer un VPS", CustomRoles: true},
	VPSReinstall: {Title: "Réinstaller un VPS (efface son disque)", CustomRoles: true, Sensitive: true},
	VPSRestore:   {Title: "Restaurer un VPS depuis une sauvegarde ou son snapshot", CustomRoles: true, Sensitive: true},
	VPSSnapshot:  {Title: "Créer ou supprimer le snapshot d'un VPS", CustomRoles: true},
	VPSRescue:    {Title: "Mode secours d'un VPS et son mot de passe", CustomRoles: true, Sensitive: true},
	VPSNetwork:   {Title: "Réseau d'un VPS : DNS inverse, réseau privé du projet", CustomRoles: true},
	VPSDelete:    {Title: "Résilier un VPS", CustomRoles: true, Sensitive: true},

	SupportTicketsList:   {Title: "Lister les tickets de support", CustomRoles: true},
	SupportTicketsGet:    {Title: "Voir un ticket de support", CustomRoles: true},
	SupportTicketsCreate: {Title: "Ouvrir un ticket de support et y répondre", CustomRoles: true},

	OrganizationsGrantAssistance:  {Title: "Accorder un accès d'assistance à l'équipe Bisorun", CustomRoles: true, Sensitive: true},
	OrganizationsRevokeAssistance: {Title: "Refuser ou retirer un accès d'assistance de l'équipe Bisorun", CustomRoles: true},
}

// Known : la permission figure au catalogue.
func Known(p Permission) bool {
	_, ok := catalog[p]
	return ok
}

// Info : métadonnées d'une permission connue.
func Info(p Permission) (PermissionInfo, bool) {
	i, ok := catalog[p]
	return i, ok
}

// AllPermissions : catalogue trié (API /iam/v1/permissions, doc, UI).
func AllPermissions() []Permission {
	out := make([]Permission, 0, len(catalog))
	for p := range catalog {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ReadOnly : la permission ne fait que lire (verbe get, list, read ou
// getIamPolicy). Sert à borner un jeton délégué en lecture (sts.ScopeRead).
func (p Permission) ReadOnly() bool {
	s := string(p)
	verb := s[strings.LastIndexByte(s, '.')+1:]
	switch verb {
	case "get", "list", "read", "getIamPolicy":
		return true
	}
	return false
}
