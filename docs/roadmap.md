# Roadmap produit Bisorun

Mise à jour : 2026-12-02. Ce document dit où va le produit ; les décisions
détaillées sont dans les ADR (`docs/adr/`).

**Cap** : l'hébergeur des développeurs et des entreprises en Afrique, pour
devenir à terme un cloud provider complet. Paiement en mobile money, prix en
XAF et XOF (jamais « FCFA »), support en français.

## 1. En production (V1)

- **Conteneurs** : déploiement d'une image ou depuis GitHub (redéploiement à
  chaque push), web, worker et cron, sur `<nom>-<projet>.apps.bisocloud.com`.
- **Sites statiques**, **bases PostgreSQL**, **services** (Redis via Valkey,
  MariaDB, Meilisearch, NATS sur dev), **stockage objet S3**, **registres d'images privés**.
- **Domaines** apportés par le client (preuve TXT).
- **Projets** : plusieurs par organisation (3 par défaut).
- **IAM** : rôles, groupes, comptes de service, clés API, fédération OIDC
  pour la CI (ADR 0021 pour le personnel).
- **Copilot** client, **CLI** v1.0.0 (`curl -fsSL https://get.bisocloud.com | sh`),
  **MCP** pour Claude Code et les autres agents.
- **Documentation** sur docs.bisocloud.com.
- **Exploitation** : back-office, accès d'assistance, sauvegardes chiffrées
  hors site, alertes Telegram.

## 2. Codé, pas encore ouvert

| Sujet | État | Ce qui manque |
|---|---|---|
| Facturation prépayée (ADR 0012) | portefeuille, grand livre, page `/billing`, activation par organisation | entité légale et pays, agrégateur mobile money (XYKPay candidat), grille de prix, gratuité des sites statiques |
| VPS et réseau privé VPC (ADR 0019) | codé, coupé en prod (`COMPUTE_ENABLED=false`) | facturation active, clés OVH |
| Opérateur IA d'exploitation et node-agent (ADR 0016) | lots 1 à 3b sur `dev` | décision : pas en V1 |
| App mobile du back-office (ADR 0020) | maquettes validées, lot 1 en local | essai de bout en bout, push, dépôt |

**Prochaine étape : la facturation.** Elle conditionne tout ce qui suit
(VPS, applications, messagerie, revente de domaines).

## 3. Annoncé dans la console (« Me prévenir »)

Le catalogue des Services affiche ces entrées « Bientôt » ; les inscriptions
mesurent la demande avant de construire.

- **Bases de données** : MySQL (le vrai MySQL 8, à côté de MariaDB).
- **Courtiers de messages** : RabbitMQ et Apache Kafka (ADR 0026 ; NATS est
  ouvert).
- **Applications prêtes à l'emploi** :
  - **WordPress** (avec WooCommerce) : sites vitrines et boutiques, la demande
    n°1 des PME ;
  - **Odoo Community** (LGPL) : ERP complet, ventes, stock, compta, RH ;
  - **Dolibarr** (GPL) : ERP et CRM léger, très répandu en Afrique
    francophone ;
  - **Chatwoot** (MIT pour le cœur) : support client multicanal, dont
    WhatsApp.
  - **Keycloak** (Apache 2.0) : authentification et SSO pour les
    applications du client (OIDC, SAML, double authentification).

SMS et WhatsApp ne sont plus annoncés (2026-12-04, décision du propriétaire) : les webhooks suffisent pour brancher le fournisseur de son choix (voir section 4).

Une application = un conteneur et sa base branchée automatiquement, https,
sauvegarde nocturne, bouton « Mettre à jour ». WordPress sert de pilote, les
autres suivent le même modèle.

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

## 6. Restes de la mise en production

- Rotation des certificats k3s, publication de static-edge, organisation de
  test en prod.
- Ménage de l'ancien cluster de dev et du tunnel SSH inverse du poste.
- Contrôles IAM de l'exploitant : passer d'« avertir » à « bloquer » vers le
  2026-12-09.
