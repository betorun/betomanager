# Roadmap produit Bisorun

Mise à jour : 2026-12-13. Ce document dit où va le produit ; les décisions
détaillées sont dans les ADR (`docs/adr/`).

**Cap** : l'hébergeur des développeurs et des entreprises en Afrique, pour
devenir à terme un cloud provider complet. Paiement en mobile money, prix en
XAF et XOF (jamais « FCFA »), support en français.

## 1. En production (V1)

- **Conteneurs** : déploiement d'une image ou depuis GitHub (redéploiement à
  chaque push), web, worker et cron, sur `<nom>-<projet>.apps.bisocloud.com`.
- **Ports publics TCP et UDP** des conteneurs (ADR 0027, prouvés depuis
  l'extérieur le 2026-12-05).
- **Sites statiques** servis depuis le cluster (static-edge, `*.sites.bisocloud.com`,
  publié le 2026-12-12), **bases PostgreSQL**, **stockage objet S3**,
  **registres d'images privés**.
- **Services** (ADR 0026) : Redis via Valkey, MariaDB, Meilisearch, MySQL
  (9.7 et 8.4), NATS.
- **Applications en un clic** (ADR 0023) : WordPress, Dolibarr, Odoo,
  Chatwoot, Keycloak, Uptime Kuma, Grafana, VictoriaMetrics. Une application =
  un conteneur et sa base branchée automatiquement, https, mise en service
  protégée par un jeton de la console.
- **Domaines** apportés par le client (preuve TXT).
- **Projets** : plusieurs par organisation (3 par défaut).
- **IAM** : rôles, groupes, comptes de service, clés API, fédération OIDC
  pour la CI (ADR 0021 pour le personnel).
- **Copilot** client, **CLI** v1.0.0 (`curl -fsSL https://get.bisocloud.com | sh`),
  **MCP** pour Claude Code et les autres agents.
- **Documentation** sur docs.bisocloud.com.
- **Exploitation** : back-office (joignable par Tailscale seulement), accès
  d'assistance, sauvegardes chiffrées hors site, alertes Telegram. Contrôles
  IAM de l'exploitant : double authentification et élévation **bloquantes**
  depuis le 2026-12-09 ; approbation par un second membre et revue des accès
  en « avertir » (équipe d'une personne ; revue à passer en « bloquer » avant
  le 2027-03-02).

## 2. Codé, pas encore ouvert

| Sujet | État | Ce qui manque |
|---|---|---|
| Facturation prépayée (ADR 0012) | portefeuille, grand livre, page `/billing`, activation par organisation | entité légale et pays, agrégateur mobile money (XYKPay candidat), grille de prix, gratuité des sites statiques |
| VPS et réseau privé VPC (ADR 0019) | codé, coupé en prod (`COMPUTE_ENABLED=false`) | facturation active, clés OVH |
| Opérateur IA d'exploitation et node-agent (ADR 0016) | lots 1 à 3b sur `dev` | décision : pas en V1 |
| App mobile du back-office (ADR 0020) | maquettes validées, lot 1 en local | essai de bout en bout, push, dépôt |
| Bisonet, réseau privé maillé (dépôt `betorun/bisonet`) | contrôle, relais (dont relais chez le client, ADR 0015), agent Linux ; agents macOS, Windows et Android en local (ADR 0018, bêta ; iOS plus tard) ; console sur son propre domaine : appareils, clés, règles d'accès, DNS fractionné, journal, envoi de fichiers, SSH par le réseau avec confirmation dans le navigateur (ADR 0017) et enregistrement des sessions ; services virtuels avec vérification de santé (ADR 0019) ; opérateur Kubernetes, lot 1 : services du cluster publiés dans le réseau (ADR 0020 de Bisonet, ADR 0028) ; adresses publiques des appareils (ADR 0021 de Bisonet) avec page console, suspension et offre depuis le back-office ; offres gratuit, standard, premium (adresses publiques sur les offres payantes) ; e-mails. Branché à betorunapi sur `dev`, configuration de prod prête (compose, `mesh.bisocloud.com`) | paquets de l'agent publiés et signés (clé de signature de prod, APK, paquet macOS), control sur son VPS dédié (ADR 0014), certificat client de Bisocloud et `MESH_HOST` dans le coffre, DNS et retours OAuth de `mesh.bisocloud.com`, page « Télécharger » par système, documentation ; domaine public des adresses publiques (dédié, jamais bisocloud.com) et certificat « bisocloud-ops » du back-office ; valeurs des offres (fin des fonctionnalités). **Avant d'annoncer la page Kubernetes aux clients** : publier la charte Helm de l'opérateur (GHCR, OCI) et vérifier que `agent.controlEndpoint` (défaut `control.bisocloud.com:443`) est bien le control de prod (ADR 0014) ; opérateur lots 2 (sortie) et 3 (API Kubernetes par le réseau) à suivre |

**Prochaine étape : la facturation.** Elle conditionne tout ce qui suit
(VPS, applications, messagerie, revente de domaines).

## 3. Annoncé dans la console (« Me prévenir »)

Le catalogue des Services affiche ces entrées « Bientôt » ; les inscriptions
mesurent la demande avant de construire.

- **Courtiers de messages** : RabbitMQ et Apache Kafka (ADR 0026 ; NATS est
  ouvert).

SMS et WhatsApp ne sont plus annoncés (2026-12-04, décision du propriétaire) : les webhooks suffisent pour brancher le fournisseur de son choix (voir section 4).

**Modèle économique** : ressources consommées (facturation à l'usage),
formules packagées à prix fixe mensuel, ventes additionnelles (domaine,
e-mail pro, options), programme revendeur pour les agences et intégrateurs.

## 4. Messagerie (retirée des annonces le 2026-12-04)

Plus annoncée ni sur la landing ni dans la console : les clients branchent
leur fournisseur de SMS ou WhatsApp par les webhooks. Pistes gardées pour
plus tard :

Une API unique pour parler aux utilisateurs des clients, facturée au message
sur le portefeuille prépayé. Ordre retenu :

1. **SMS et code de vérification (OTP)**, via un agrégateur (Africa's
   Talking, Infobip, API Orange ou MTN) : routage par pays, marge par SMS,
   noms d'expéditeur enregistrés pays par pays. Connexions directes aux
   opérateurs plus tard.
2. **WhatsApp** : Bisorun « Tech Provider » chez Meta (WhatsApp Cloud API,
   Embedded Signup) ; chaque client connecte son compte WhatsApp Business,
   Meta facture les conversations, Bisorun l'outil. Connexion des comptes
   faite nous-mêmes (un échange de code de l'Embedded Signup), sans outil
   tiers.

Plus tard : e-mail transactionnel (API d'envoi, IP séparées de
l'hébergement), puis boîtes mail pro (service « Mail »).

**À cadrer dès la note de conception** : anti-fraude (KYC, plafonds,
prépayé uniquement, fraude au SMS vers numéros surtaxés), réglementation
télécom pays par pays, protection des données, politiques de Meta.

## 5. Plus tard

- **Revente de noms de domaine** via OVH (interface prête, ouverte avec la
  facturation).
- **Domaine des applications par cluster**, à l'arrivée d'un deuxième
  cluster.
- **Plateforme LLM**, **clouds privés et souverains**.
- Autres applications envisagées : PocketBase ou Appwrite, Strapi,
  Metabase, Ghost, Moodle (Uptime Kuma, Grafana et VictoriaMetrics : faits, ADR 0023). À vérifier avant : n8n (licence
  Sustainable Use) et Directus (licence BSL).

## 6. Infrastructure

- **Correctif de sécurité** (2026-12-13) : sur les routes réservées à la
  personne elle-même, le contrôle des droits et du second facteur passe
  désormais avant l'action (PR #213 sur `dev`, #214 sur `main`, API
  `2298385` publiée en prod).
- Restes de la mise en production : faits le 2026-12-12 (static-edge publié,
  bloc visio d'un client hébergé à part sorti du dépôt vers
  `/opt/betorun/caddy-local/`, ancien tunnel du poste et clés temporaires
  supprimés).
- **Réinstallation du cluster de prod** (serveur 2) une fois les
  fonctionnalités terminées : repartir de zéro, ce qui remplace la rotation de
  l'autorité de certificats k3s et le ménage des projets d'essai. Purger les
  projets en base, pas seulement dans le cluster. La préprod SykEdu y sera
  réinstallée ensuite ; d'ici là, développement en local.
