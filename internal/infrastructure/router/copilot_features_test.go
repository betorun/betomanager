package router

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/modules/copilot/tools"
)

// Carte des fonctionnalités construite depuis la VRAIE spécification :
// questions de débutant (français, sans accents, pluriels), et fonctionnalités
// qui n'existent pas, pour lesquelles la réponse doit être « NO MATCH ».
func TestCopilotFeatureMap(t *testing.T) {
	spec, err := publicSpec(documentedAPI(t).Generator().API(), i18n.EN)
	require.NoError(t, err)
	cat, err := tools.Build(CopilotRoutes(AllGroups), spec)
	require.NoError(t, err)
	require.NoError(t, tools.AddDiagnose(cat))
	added, err := tools.AddLaunchPlan(cat)
	require.NoError(t, err)
	require.True(t, added, "propose_launch_plan : un outil dont il dépend manque au catalogue")
	fr, guides := CopilotFeatureInput(AllGroups)
	require.NoError(t, tools.AddFeatureMap(cat, spec, fr, guides, CopilotScreens()))

	find := func(q string) string {
		args, _ := json.Marshal(map[string]string{"query": q})
		r := cat.Call(context.Background(), tools.Invoker{}, tools.ToolFindFeatures, args)
		require.False(t, r.IsError, r.Content)
		return r.Content
	}

	out := find("créer une base de données")
	assert.Contains(t, out, "action card: create_database")

	out = find("supprimer ma base")
	assert.Contains(t, out, "action card: delete_database (sensitive")
	assert.Contains(t, out, "retype the resource name")

	// Reste à la console : recharge par mobile money (téléphone, prestataire).
	out = find("recharger le solde mobile money")
	assert.Contains(t, out, "done by the person in the console: /billing")
	assert.Contains(t, out, "needs two-factor authentication")

	// Applications en un clic (ADR 0023) : installation en carte d'action,
	// suppression en carte sensible.
	out = find("installer wordpress")
	assert.Contains(t, out, "action card: create_app")

	out = find("supprimer mon application wordpress")
	assert.Contains(t, out, "action card: delete_app (sensitive")

	// Courtier de messages (ADR 0026) : NATS par le catalogue des Services.
	out = find("courtier de messages nats")
	assert.Contains(t, out, "create_addon")

	// MySQL (le vrai, à côté de MariaDB) par le catalogue des Services.
	out = find("ajouter un service mysql")
	assert.Contains(t, out, "create_addon")

	// Ports publics TCP et UDP (ADR 0027) : lecture par outil, publication
	// par la personne sur la fiche du conteneur (ouverte à Internet).
	out = find("ouvrir un port udp pour mon serveur de jeu")
	assert.Contains(t, out, "list_workload_public_ports")
	assert.Contains(t, out, "/workloads")

	out = find("reseau ip de sortie")
	assert.Contains(t, out, "request_egress_ip")
	assert.Contains(t, out, "/network")

	// Réseau privé des VPS (ADR 0019) : lecture par outil, rattachement à
	// l'écran (jeton d'inscription montré une seule fois).
	out = find("relier mon vps au reseau prive")
	assert.Contains(t, out, "get_project_vpc")
	assert.Contains(t, out, "/vps")

	out = find("factures")
	assert.Contains(t, out, "list_billing_documents")

	// ADR 0022, lot A : consommation jour par jour (outil), code d'invitation
	// (saisi par la personne dans la page Facturation).
	out = find("consommation par jour")
	assert.Contains(t, out, "get_daily_consumption")

	out = find("code d'invitation")
	assert.Contains(t, out, "/billing")

	// ADR 0022, lot B : pro forma et export CSV, depuis la page Facturation.
	out = find("pro forma virement")
	assert.Contains(t, out, "/billing")
	out = find("export csv des mouvements")
	assert.Contains(t, out, "/billing")

	// ADR 0022, lot C : seuil d'alerte (outil), contacts de facturation (page).
	out = find("seuil d'alerte du solde")
	assert.Contains(t, out, "set_billing_alert_threshold")
	out = find("ajouter le comptable aux contacts de facturation")
	assert.Contains(t, out, "/billing")

	// ADR 0022, lot D : lien de paiement (page), opérateurs (outil).
	out = find("envoyer un lien de paiement à mon patron")
	assert.Contains(t, out, "/billing")
	out = find("quels opérateurs mobile money pour recharger")
	assert.Contains(t, out, "get_topup_operators")

	out = find("prix")
	assert.Contains(t, out, "get_price_catalog")

	out = find("deployer depuis github")
	assert.Contains(t, out, "create_workload_from_github")

	out = find("mettre en ligne mon application")
	assert.Contains(t, out, "action card: propose_launch_plan")

	out = find("depots github")
	assert.Contains(t, out, "read tool: list_github_repositories")

	// Les requêtes que le plan construit passent le contrôle du vrai catalogue.
	for tool, args := range map[string]string{
		tools.ToolCreateWorkloadGitHub: `{"id":"p","name":"web-app","installation_id":1,"repo_id":2,"branch":"main","kind":"web","target_port":3000,"context_dir":"app","dockerfile":"Dockerfile"}`,
		tools.ToolCreateDatabase:       `{"id":"p","name":"web-db"}`,
		tools.ToolAttachDatabase:       `{"id":"p","databaseID":"d","workload_id":"w"}`,
		tools.ToolCreateAddon:          `{"id":"p","template":"redis","name":"cache"}`,
		tools.ToolAttachAddon:          `{"id":"p","addonID":"a","workload_id":"w"}`,
		tools.ToolAddWorkloadDomain:    `{"id":"w","hostname":"app.example.com"}`,
	} {
		_, err := cat.Prepare(tool, json.RawMessage(args))
		require.NoError(t, err, tool)
	}

	out = find("mot de passe")
	assert.Contains(t, out, "/settings")

	// Origines liées des passkeys : fichier technique servi par la console,
	// jamais proposé comme outil.
	out = find("passkey sur le reseau prive")
	assert.NotContains(t, out, "related-origins")

	// Bisonet : le jeton d'inscription est remis à la CLI de la personne, hors
	// Copilot ; il ne doit jamais être proposé comme outil.
	out = find("relier mon ordinateur au reseau bisonet")
	assert.NotContains(t, out, "enroll-token")
	assert.NotContains(t, out, "bisonet/enroll")

	// Administration Bisonet (ADR 0004 de Bisonet) : lectures par outil ; les
	// changements se font dans l'application Bisonet, jamais par carte.
	out = find("quelles machines sont dans mon reseau bisonet")
	assert.Contains(t, out, "list_bisonet_nodes")

	out = find("regles d acces bisonet")
	assert.Contains(t, out, "get_bisonet_acl")

	// Journal filtré par auteur ou par cible : lecture par outil, jamais de carte.
	for _, q := range []string{"journal bisonet de ce qu'a fait une personne", "qui a fait quoi sur un appareil bisonet"} {
		out = find(q)
		first, _, _ := strings.Cut(out, "\n")
		assert.Contains(t, first, "read tool: list_bisonet_audit", q)
	}

	// Alertes « appareil hors ligne » (ADR 0029 de Bisonet) : lecture par
	// outil, réglage dans l'application Bisonet.
	out = find("alerte quand mon serveur bisonet est hors ligne")
	assert.Contains(t, out, "get_bisonet_offline_alerts")
	assert.NotRegexp(t, `(?i)offline[^\n]*action card`, out)

	// Webhooks d'organisation (ADR 0029 de Bisonet, lot 4) : liste par
	// outil, ajout dans l'application Bisonet (adresse secrète).
	out = find("recevoir les alertes bisonet sur discord")
	assert.Contains(t, out, "list_bisonet_alert_webhooks")
	assert.NotRegexp(t, `(?i)bisonet[^\n]*webhook[^\n]*action card`, out)

	// Historique, test et aperçu des règles (ADR 0030 de Bisonet) : lectures
	// par outil ; le retour arrière se fait dans l'application Bisonet.
	// Export du journal (ADR 0031 de Bisonet) : lecture par le Copilot,
	// réglages dans l'application Bisonet (adresses et clés secrètes).
	out = find("envoyer le journal bisonet vers mon siem ou un bucket s3")
	assert.Contains(t, out, "list_bisonet_log_streams")
	assert.NotRegexp(t, `(?i)log-streams[^\n]*action card`, out)
	out = find("les derniers envois du journal bisonet ont ils echoue")
	assert.Contains(t, out, "list_bisonet_log_stream_deliveries")
	// Journal des flux réseau (ADR 0031 de Bisonet, lot 3) : état lu par
	// outil, activation dans l'application Bisonet.
	out = find("le journal des flux reseau bisonet est il active")
	assert.Contains(t, out, "get_bisonet_network_flow_logs")
	assert.NotRegexp(t, `(?i)network-flow-logs[^\n]*action card`, out)
	// Envoi de fichiers entre appareils (ADR 0032 de Bisonet, lot 2) : état
	// lu par outil, interrupteur dans l'application Bisonet.
	out = find("l envoi de fichiers entre appareils bisonet est il active")
	assert.Contains(t, out, "get_bisonet_file_sharing")
	assert.NotRegexp(t, `(?i)file-sharing[^\n]*action card`, out)

	// Offre Bisonet (page Réglages) : lue par outil ; changer d'offre ne
	// se fait ni par le Copilot ni par le client.
	out = find("combien d appareils et d adresses publiques mon offre bisonet comprend elle")
	assert.Contains(t, out, "get_bisonet_plan")
	assert.NotRegexp(t, `(?i)bisonet/plan[^\n]*action card`, out)

	// Réglages du réseau (approbation, durée des clés) : lus par outil,
	// changés dans l'application Bisonet.
	out = find("les nouveaux appareils bisonet doivent ils etre approuves et combien de jours durent les cles")
	assert.Contains(t, out, "get_bisonet_settings")
	assert.NotRegexp(t, `(?i)bisonet/settings[^\n]*action card`, out)
	// Rotation de la clé WireGuard : date lue sur la fiche de l'appareil,
	// la demande se fait dans l'application Bisonet.
	out = find("quand la cle wireguard de cet appareil bisonet a t elle change")
	assert.Contains(t, out, "get_bisonet_node")
	assert.NotRegexp(t, `(?i)rotate-key[^\n]*action card`, out)
	out = find("tous les combien de jours les appareils bisonet changent ils leur cle")
	assert.Contains(t, out, "get_bisonet_settings")

	out = find("historique des regles d acces bisonet")
	assert.Contains(t, out, "list_bisonet_acl_versions")
	assert.Contains(t, out, "get_bisonet_acl_version")
	out = find("est ce que tag:api peut joindre tag:db sur bisonet")
	assert.Contains(t, out, "check_bisonet_access")
	out = find("que peut joindre ce serveur bisonet")
	assert.Contains(t, out, "preview_bisonet_access")
	out = find("revenir a l ancienne version des regles bisonet")
	assert.NotRegexp(t, `(?i)rollback[^\n]*action card`, out)

	out = find("approuver une machine bisonet")
	assert.NotContains(t, out, "action card")

	out = find("renommer un appareil bisonet")
	assert.NotContains(t, out, "action card")

	// Relais chez le client (ADR 0015 de Bisonet) : accepté ou retiré dans l'application Bisonet.
	for _, q := range []string{"approuver le relais d un appareil bisonet", "retirer le relais d un appareil bisonet"} {
		out = find(q)
		assert.NotRegexp(t, `(?i)relay[^\n]*action card`, out, q)
	}

	// Connexion SSH à confirmer (ADR 0017 de Bisonet) : la personne qui se
	// connecte l'accepte elle-même, identité confirmée, jamais le Copilot.
	for _, q := range []string{"accepter une connexion ssh bisonet", "refuser une connexion ssh bisonet"} {
		out = find(q)
		assert.NotRegexp(t, `(?i)ssh[^\n]*action card`, out, q)
	}

	// Services virtuels (ADR 0019 de Bisonet) : liste par outil ; création,
	// ports et machines se règlent dans l'application Bisonet.
	out = find("services virtuels bisonet")
	assert.Contains(t, out, "list_bisonet_services")
	// Santé de l'application (lot 2) : l'outil dit quelles machines sont en panne.
	out = find("pourquoi mon service bisonet ne repond plus")
	assert.Contains(t, out, "list_bisonet_services")
	// Exposition publique (ADR 0021 de Bisonet) : le Copilot lit les
	// adresses ; les fermer se fait dans la console Bisonet.
	out = find("adresses publiques bisonet de mes appareils")
	assert.Contains(t, out, "list_bisonet_public_exposures")
	out = find("fermer l'adresse publique d'un appareil bisonet")
	assert.NotRegexp(t, `\[Bisonet[^\n]*action card`, out)

	// Opérateur Kubernetes (ADR 0028) : il agit par son compte de service,
	// jamais par le Copilot (aucune carte Bisonet) ; le Copilot voit les
	// services qu'il publie. « Kubernetes » reste hors de la doc publique.
	for _, q := range []string{"installer l'operateur kubernetes bisonet", "exposer un service kubernetes dans bisonet"} {
		out = find(q)
		assert.Contains(t, out, "list_bisonet_services", q)
		assert.NotRegexp(t, `\[Bisonet[^\n]*action card`, out, q)
	}
	for _, q := range []string{"creer un service virtuel bisonet", "approuver une machine pour un service bisonet"} {
		out = find(q)
		assert.NotRegexp(t, `\[Bisonet[^\n]*action card`, out, q)
	}

	// Connexion d'un appareil (bisonet up) : accord donné par la personne
	// dans la console Bisonet, jamais par le Copilot.
	out = find("connecter mon ordinateur a bisonet")
	assert.NotContains(t, out, "action card")

	for _, q := range []string{"serverless lambda", "GPU", "kubernetes helm chart", "machine learning notebook"} {
		assert.True(t, strings.HasPrefix(find(q), "NO MATCH"), q)
	}

	out = find("")
	assert.Contains(t, out, "Areas of Bisorun")
	assert.Contains(t, out, "/network:")

	// Noyau : chaque outil du noyau existe (un nom faux le ferait disparaître
	// sans bruit), et il reste petit.
	core := cat.Core()
	require.Len(t, core, len(tools.CoreTools))
	require.LessOrEqual(t, len(core), 30)
	// Ce que find_features nomme existe dans le catalogue.
	for _, n := range tools.NamedTools(find("base de donnees conteneur domaine vps facture")) {
		_, ok := cat.Lookup(n)
		require.True(t, ok, n)
	}

	def, ok := cat.Lookup(tools.ToolFindFeatures)
	require.True(t, ok)
	assert.Contains(t, def.Description, "never invent")
}

// Boutique de domaines fermée (domains.store_enabled faux) : le Copilot ne
// connaît ni la recherche ni l'achat ; ouverte, il les propose.
func TestCopilotHiddenDomainStore(t *testing.T) {
	spec, err := publicSpec(documentedAPI(t).Generator().API(), i18n.EN)
	require.NoError(t, err)
	fr, guides := CopilotFeatureInput(AllGroups)
	app := &App{Config: &configs.GlobalConfig{}}
	routes, g, screens := withoutHiddenFeatures(CopilotRoutes(AllGroups), guides, CopilotScreens(), app.hiddenCopilotPaths())
	cat, err := tools.Build(routes, spec)
	require.NoError(t, err)
	require.NoError(t, tools.AddDiagnose(cat))
	require.NoError(t, tools.AddFeatureMap(cat, spec, fr, g, screens))
	for _, name := range []string{"buy_domain", "search_domain", "suggest_domains", "list_organization_domains"} {
		_, ok := cat.Lookup(name)
		assert.False(t, ok, name)
	}
	args, _ := json.Marshal(map[string]string{"query": "acheter un nom de domaine"})
	out := cat.Call(context.Background(), tools.Invoker{}, tools.ToolFindFeatures, args).Content
	assert.NotContains(t, out, "buy_domain")
	assert.NotContains(t, out, "/domains:")
	// Brancher son propre domaine reste possible.
	assert.Contains(t, out, "add_workload_domain")

	app.Config.Domains.StoreEnabled = true
	assert.Empty(t, app.hiddenCopilotPaths())
}
