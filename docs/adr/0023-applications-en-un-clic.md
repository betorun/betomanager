# ADR 0023 — Applications en un clic (WordPress d'abord)

Statut : accepté. Date : 2026-12-04. Décisions du propriétaire : voir
« Décisions (2026-12-04) ».

## Contexte

La roadmap annonce des **applications prêtes à l'emploi** : WordPress (avec
WooCommerce), Odoo Community, Dolibarr, Chatwoot. Elles figurent déjà au
catalogue des Services en « Bientôt », avec « Me prévenir »
(`addons/domain.Announced`). La demande n°1 des PME est un site vitrine ou
une boutique : WordPress sert de pilote, les autres suivent le même modèle.

Aujourd'hui, un client peut déjà monter WordPress à la main : un conteneur
`web` avec un disque, un service MariaDB branché, un domaine. Mais il doit
connaître les variables de l'image, le port, l'utilisateur non root, et
rien ne sauvegarde ses fichiers (images, extensions). L'application en un
clic assemble tout cela, et le maintient.

## Ce qui existe déjà et qu'on réutilise

- **Conteneurs** (chart `standard-app`) : sortes `web`, `worker`, `cron`,
  `service` ; disque persistant à taille fixe ; pods non root
  (`runAsUser: 1000` par défaut, réglable par modèle comme MariaDB en 999) ;
  adresse `*.apps.bisocloud.com` en https ; domaines du client avec
  certificat.
- **Services** (ADR 0013, module `addons`) : modèles fermés dans le code,
  MariaDB avec **sauvegarde nocturne** (dump vers le stockage objet, 7 gardées,
  restauration précédée d'une copie), Valkey, branchement par variable
  secrète, plafond par projet.
- **Bases PostgreSQL gérées** (CloudNativePG, sauvegardes, restauration).
- **Conteneurs gérés** : `workloads.managed_by` bloque les actions qui
  casseraient un porteur (image, commande, variables, suppression), 409
  `MANAGED_BY_SERVICE`.
- **Facturation** à l'usage : conteneur, disque et service sont déjà comptés.
- **« Me prévenir »** : passer un modèle dans le catalogue envoie un e-mail à
  chaque demande.

## Décision proposée

### 1. Une application = un modèle fermé, qui compose l'existant

Comme les services : des **modèles dans le code**, revus et maintenus par
Bisorun ; jamais de chart Helm tiers (ADR 0013, options écartées). Une
application ne crée aucune ressource nouvelle : elle crée des conteneurs,
des services et des branchements ordinaires, marqués
`managed_by = app/<modèle>/<id>`.

```go
type AppTemplate struct {
    ID         string        // "wordpress"
    Title      string        // « WordPress »
    Versions   []AppVersion  // images figées, la plus récente d'abord
    Containers []AppContainer // web (et worker, cron pour Chatwoot, Odoo)
    Services   []AppService  // {Template: "mariadb"} ; Odoo, Chatwoot : PostgreSQL géré, Valkey
    Wiring     func(ctx Wiring) map[string]Secret // variables propres à l'image (WORDPRESS_DB_HOST…)
    Setup      *AppJob        // première installation (ex. migrations Chatwoot), facultatif
    Upgrade    *AppJob        // mise à jour (ex. wp core update-db), facultatif
    Sizes      []string       // tailles proposées, une recommandée
    DiskPath   string         // "/var/www/html"
}
```

Table `project_apps` (id, projet, modèle, version, nom, état, créé par) et
rattachement des objets créés par `managed_by`. Supprimer l'application
supprime ses conteneurs, ses services et ses disques (saga existante),
après double authentification et une dernière sauvegarde.

### 2. WordPress, le pilote

- **Ce qui est créé** : un conteneur `web` (image WordPress, disque sur
  `/var/www/html`), un service MariaDB (sauvegardé chaque nuit), un `cron`
  toutes les 5 minutes qui appelle `wp-cron.php` par le réseau du projet
  (avec `DISABLE_WP_CRON` : sans visiteurs, les tâches tournent quand même ;
  le cron n'a pas besoin du disque, qu'un seul pod monte).
- **Image** : l'image officielle écoute sur le port 80 et démarre en root,
  ce que la plateforme refuse. On publie **notre image**, dérivée de
  l'officielle (`wordpress:<version>-php<x>-apache`) : Apache sur le port
  8080, utilisateur `www-data` (33), `wp-cli` inclus, réglages PHP (taille
  d'envoi, mémoire). Construite par la CI, étiquette figée, reconstruite à
  chaque correctif de sécurité de l'image officielle.
- **Configuration** : l'image officielle lit `WORDPRESS_DB_*` et les clés
  de salage `WORDPRESS_AUTH_KEY`… ; elles sont générées à la création et
  posées en variables secrètes, jamais renvoyées par l'API. Adresse du site
  (`WP_HOME`, `WP_SITEURL`) : l'adresse https du conteneur, puis le domaine
  du client quand il en branche un (WordPress mémorise son adresse en base :
  le changement passe par `wp search-replace`, lancé par la plateforme).
- **Premier administrateur** : la console ouvre la page d'installation de
  WordPress (« Terminer l'installation »), où le client choisit son
  identifiant et son mot de passe. Bisorun ne connaît jamais ce mot de passe.
  Tant que l'installation n'est pas terminée, le site n'est joignable que
  par un lien à jeton donné dans la console (sinon n'importe qui pourrait
  prendre la main sur un WordPress neuf).
- **Taille** : `small` recommandée (512 Mi), disque 5 Gi par défaut ;
  WooCommerce : `medium` conseillée.

### 3. Mises à jour

- **WordPress lui-même** : les mises à jour mineures automatiques de
  WordPress restent actives (correctifs de sécurité). Le bouton
  « Mettre à jour » de la console passe à la version majeure suivante
  (`wp core update`, puis `wp core update-db`), après une sauvegarde.
- **Extensions et thèmes** : gérés par le client dans WordPress, comme
  partout ailleurs. La console affiche combien attendent une mise à jour.
- **Notre image** (PHP, Apache) : reconstruite et proposée par le même
  bouton ; jamais de retour en arrière.

### 4. Sauvegardes : la base ET les fichiers

La sauvegarde de MariaDB existe. Il manque **celle du disque** (images
envoyées, extensions, thèmes) : une sauvegarde d'application = la copie de
la base + une archive du disque, prises la même nuit, gardées ensemble
(7), restaurées ensemble. L'archive est prise par un Job dans l'espace du
projet, sur le même nœud que le disque (stockage `local-path`), disque monté
en lecture seule, vers le stockage objet. Restauration : copie de l'état
courant d'abord, comme pour les services.

Ce mécanisme servira aussi aux disques des conteneurs ordinaires plus tard.

### 5. Prix

Les ressources réelles, à l'usage : conteneur, cron, disque, MariaDB.
Le prix estimé est affiché avant la création (grille existante). Une
**formule à prix fixe** (« WordPress Essentiel » à N XAF par mois) est une
étape commerciale suivante, pas un préalable.

### 6. Console, CLI, Copilot

- Console : catégorie « Applications » de la page Services (les cartes
  « Bientôt » deviennent « Installer »). Création : nom, taille, prix
  estimé. Page de l'application : adresse, « Terminer l'installation »,
  domaine, sauvegardes, « Mettre à jour », extensions à mettre à jour,
  suppression. Les conteneurs et le service créés restent visibles,
  marqués « Géré par l'application … ».
- CLI : `betorun apps list | create wordpress <nom> | backups | upgrade | delete`.
- Copilot : `list_apps`, `get_app` en outils ; création en carte d'action ;
  suppression et restauration en carte sensible.

## Ensuite, sur le même modèle

| Application | Composition | Particularités |
|---|---|---|
| **Dolibarr** (GPL) | web + MariaDB + disque des documents | le plus proche de WordPress : à faire en 2e |
| **Odoo Community** (LGPL) | web + worker (longpolling) + PostgreSQL géré + disque (filestore) | mémoire plus élevée, modules installés depuis Odoo |
| **Chatwoot** (MIT pour le cœur) | web + worker Sidekiq + PostgreSQL géré + Valkey + stockage objet | migrations au premier démarrage, envoi d'e-mails nécessaire |
| **Keycloak** (Apache 2.0) | web + PostgreSQL géré | Java (1 Gi au moins), une seule instance, premier administrateur choisi par le client |
| **Uptime Kuma** (MIT) | web + MariaDB + disque | catégorie « Observabilité et supervision » de la console ; Grafana ensuite |
| **Grafana** (AGPL v3, édition OSS) | web + PostgreSQL géré + disque | serveur recompilé tant que l'officiel porte une faille corrigée ailleurs |
| **VictoriaMetrics** (Apache 2.0) | web + disque, sans base | base de métriques compatible Prometheus, source de Grafana |

## Ce qui n'est PAS promis en V1

- Pas d'e-mail sortant fourni : WordPress a besoin d'un SMTP pour les mots de
  passe oubliés et les commandes WooCommerce. La console conseille une
  extension SMTP avec le fournisseur du client, en attendant l'e-mail
  transactionnel de la roadmap.
- Pas de haute disponibilité (une instance), pas de cache de pages fourni
  (extensions de cache possibles), pas d'agrandissement du disque (limite du
  stockage `local-path`, ADR 0013).
- Pas de migration depuis un autre hébergeur en V1 (import d'une archive
  et d'un dump : lot suivant).

## Décisions (2026-12-04)

1. **Image** : notre image, dérivée de l'officielle (port 8080, non root,
   wp-cli), construite par la CI et reconstruite à chaque correctif. Jamais
   de root ni de port 80 dans un conteneur client.
2. **Ouverture dès l'essai gratuit**, comme les conteneurs : les quotas du
   projet limitent l'usage.
3. **Ordre** : WordPress, puis Dolibarr, Odoo, Chatwoot.
4. **Sauvegardes** : 7 nuits gardées (base et fichiers ensemble), comme les
   services.
5. **Marque WordPress** (à vérifier avant l'ouverture) : nom descriptif
   « WordPress » sur la carte, jamais dans un nom de produit ou de formule,
   selon la politique de marque de la Fondation WordPress.

## État de réalisation

- **Étape 1, image (2026-12-04, en local)** : `docker/apps/wordpress/`
  (Dockerfile, réglages Apache et PHP, `test-local.sh`). Base
  `wordpress:7.1.5-php8.4-apache`, correctifs Debian appliqués à la
  construction, wp-cli 3.0.1 vérifié par son empreinte SHA-512, Apache sur
  8080 en `www-data` (33), versions d'Apache et de PHP masquées,
  `wp-config.php`, `readme.html` et `xmlrpc.php` refusés (403 ; Jetpack, qui
  utilise XML-RPC, ne fonctionnera pas : à rouvrir sur demande), sonde
  `/_bisorun/health` hors du site. Essai local dans les conditions du
  cluster (utilisateur 33, aucune capacité, `no-new-privileges`, disque
  monté, MariaDB en 999) : installation, accueil, https derrière un
  mandataire, envoi d'image, extension, redémarrage (site, image et
  extension intacts), tâches planifiées. Trivy : aucune faille HIGH ou
  CRITICAL corrigible.
- **Publication** : `ghcr.io/betorun/wordpress`, public (les nœuds le
  tirent sans identifiants), par le workflow `app-images.yml` : construction,
  Trivy bloquant, essai non root, puis envoi sur `dev` et `main` ;
  reconstruction chaque lundi pour les correctifs. Étiquette figée
  `<version>-<date>-<commit>`, jamais réécrite.
- **Étape 2, module `apps` (2026-12-04, en local)** : migration 000100
  (`project_apps`, `project_addons.managed_by`), routes
  `/projects/:id/apps` (catalogue, liste, création, détail, suppression),
  IAM `apps.instances.{list,get,create,delete}` (lecture : lecteur ;
  création et suppression : éditeur ; suppression sensible), 3 applications
  au plus par projet. Création de `<nom>` (web, 8080, utilisateur et
  `fsGroup` 33, disque 5 Gi sur `/var/www/html`, sonde
  `/_bisorun/health`, attend `<nom>-db:3306`), `<nom>-db` (MariaDB `mini`,
  disque 2 Gi, sauvegardée chaque nuit) et `<nom>-cron` (toutes les
  5 minutes, `curl http://<nom>/wp-cron.php`), tous marqués
  `app/wordpress/<id>` ; mot de passe de la base et 8 clés de salage en
  variables secrètes ; un échec en route défait ce qui a été créé. La base
  d'une application ne se supprime ni ne change de version par la page
  Services (409). Copilot : `list_app_templates`, `list_apps`, `get_app`,
  création en carte d'action, suppression en carte sensible.
- **Essai sur k3d (2026-12-04)** : deux WordPress créés par l'API ;
  installation, https par l'ingress, envoi d'image, extension, redémarrage
  du pod (tout conservé), cron qui exécute les tâches de WordPress,
  sauvegardes manuelle et nocturne de la base, refus (409) de changer
  l'image du web ou la version de la base hors de l'application,
  suppression soumise à la double authentification. Corrections : copie
  de WordPress sur un disque `local-path` (racine à root), attente du site
  par le cron, sauvegarde nocturne des services lancée par l'API (dans le
  worker, l'envoi du Job tombait en 404 : défaut antérieur, prod comprise).
- **Dolibarr (préparé, 2026-12-04)** : image `docker/apps/dolibarr`,
  dérivée de `dolibarr/dolibarr` (23.0.4) : Apache sur 8080 en www-data,
  code à root en lecture seule, disque sur `/var/www/documents` (documents,
  modules externes via le lien `/var/www/html/custom`, configuration
  `.bisorun/conf.php` via le lien `/var/www/html/conf/conf.php`). Pas
  d'installation automatique de l'image officielle (mot de passe admin en
  md5, root requis) : c'est l'**assistant de Dolibarr** qui installe, avec
  la base imposée et non modifiable (`install.forced.php`, aucun mot de
  passe de base dans la page) ; le client n'y choisit que son compte
  administrateur (hachage `password_hash`). Assistant fermé sans le jeton
  de la console (Apache), puis pour de bon par `install.lock`. Cron :
  `/_bisorun/cron` (réseau privé et clé `BISORUN_CRON_TOKEN` lue sur
  l'entrée standard par curl) lance `cron_run_jobs_by_url.php` avec la clé
  `CRON_KEY` de Dolibarr et le premier administrateur actif. Trivy : clés
  d'exemple de `stripe.php` écartées ; manifestes composer ramenés aux
  paquets présents (dépendances de développement listées mais absentes).
  Essai local (`test-local.sh`, 21 points) : assistant, jeton, connexion,
  cron, redémarrage. Essai k3d : containerd monte un dossier à root sur
  chaque VOLUME déclaré par l'image officielle (`/var/www/html/custom`,
  donc sur le disque à travers le lien) : modules externes impossibles.
  Image désormais aplatie (`FROM scratch` + copie), sans VOLUME.
  **Ouvert au catalogue** avec `dolibarr:23.0.4-php8.4-20261204-eab3187`
  (retiré de « Bientôt » : les inscrits sont prévenus). Essai k3d :
  création par l'API, assistant en https derrière Traefik (403 sans jeton),
  connexion, cron de la plateforme, redémarrage du pod, modules externes. Mise à jour de version (upgrade de Dolibarr) : à faire
  avec l'étape 4.
- **Quota (tranché le 2026-12-04)** : disques par défaut plus petits,
  fichiers 2 Gi (2, 5, 10 ou 20 Gi au choix) et base MariaDB 1 Gi : trois
  applications tiennent dans les 10 Gi d'un projet par défaut. Les plafonds
  des projets ne changent pas.
- **Odoo (préparé, 2026-12-04)** : image `docker/apps/odoo`, dérivée de
  `odoo:20.0` (Community), aplatie, Odoo sur 8069 en `odoo` (100),
  filestore sur le disque `/var/lib/odoo`. Base **PostgreSQL gérée**
  (module `databases`, CloudNativePG, sauvegardes continues) et non un
  service du catalogue : `<nom>-db`, disque 2 Gi (journaux WAL compris),
  propriétaire `app` sans droits de superutilisateur, mot de passe choisi
  par l'application et fourni à CloudNativePG par le secret
  `db-<nom>-db-app` (basic-auth, lu par `initdb`) : le conteneur est câblé
  sans attendre la base, qu'il attend (`db-<nom>-db-rw:5432`). La base porte
  `managed_by` (migration 000101) : la page Bases de données la montre mais
  ne la supprime pas (409), seule l'application le fait ; son état est
  celui de la base gérée. Configuration écrite au démarrage (fichier 0600) :
  base unique `app` (`dbfilter`), gestionnaire de bases fermé
  (`list_db = False`), mot de passe maître aléatoire jamais montré,
  `proxy_mode`. Premier démarrage : base initialisée en français avec le
  module `bisorun_setup` ; la page `/bisorun/setup`, ouverte par le jeton de
  la console, fait choisir au client sa société, son identifiant et son mot
  de passe d'administrateur (celui posé à l'initialisation est aléatoire et
  jamais connu), puis se ferme. Pas de worker séparé ni de cron : Odoo
  exécute ses tâches planifiées lui-même (`max_cron_threads = 1`). Essai
  local (`test-local.sh`, 17 points, PostgreSQL 18 sans superutilisateur,
  conteneur en 100 sans capacités) ; Trivy : aucune faille HIGH ou CRITICAL
  corrigible. **Ouvert au catalogue** avec
  `odoo:20.0-20261203-20261204-4ca1464` (retiré de « Bientôt »). La base
  gérée est rattachée par `project_apps.database_id` (migration 000102 ;
  `addon_id` reste celle d'un service du catalogue). Essai k3d (projet aux
  quotas par défaut) : création par l'API, base prête en 30 s, Odoo
  initialisé en moins d'une minute, page de mise en service en https
  (403 sans jeton ou avec un mauvais), société et compte choisis,
  `admin/admin` refusé, gestionnaire de bases fermé, page refermée après
  usage, redémarrage du pod sans réinitialisation. Un Odoo prend 4 Gi
  (fichiers 2 Gi, base 2 Gi) : deux par projet de 10 Gi, ou un Odoo et
  deux autres applications.
- **Chatwoot (préparé, 2026-12-04)** : image `docker/apps/chatwoot`, dérivée
  de `chatwoot/chatwoot:v4.20.3-ce` (édition communautaire, MIT), aplatie,
  utilisateur `chatwoot` (1000), port 3000, pièces jointes sur le disque
  `/app/storage`. Rails et Sidekiq tournent **dans le même conteneur** (si
  l'un s'arrête, le conteneur s'arrête) : ils partagent le disque, qu'un
  seul pod peut monter ; pas de worker séparé. Gems corrigées à la
  construction (`rack` 3.2.9, `oauth2` 2.1.0, `image_processing` 2.x ;
  vignettes libvips vérifiées), clé de test de `web-push` retirée. Base
  PostgreSQL gérée avec les extensions du schéma de Chatwoot (`vector`,
  `pg_trgm`, `pgcrypto`, `pg_stat_statements`), créées par le
  superutilisateur à l'initialisation (`postInitApplicationSQL` de
  CloudNativePG ; liste fermée `ManagedExtensions`). Valkey du catalogue
  (`<nom>-kv`, `mini`, 1 Gi, persistant) pour Sidekiq et l'état de la mise
  en service (`project_apps.cache_addon_id`, migration 000103). Adresse du
  site (`FRONTEND_URL`) calculée avant le déploiement (adresse automatique ;
  un domaine ajouté plus tard ne la change pas : à reprendre avec l'étape 4).
  Mise en service : `/installation/onboarding` fermée sans le jeton (middleware
  Rack ; le lien pose un cookie d'empreinte et renvoie vers l'adresse sans le
  jeton), inscription publique fermée (`ENABLE_ACCOUNT_SIGNUP=false`).
  Essai local (`test-local.sh`, 18 points, PostgreSQL 18 + pgvector sans
  superutilisateur, Valkey avec mot de passe) ; Trivy : aucune faille HIGH
  ou CRITICAL corrigible. Environ 800 Mi au repos : taille `small` 1,5 Gi.
  Un Chatwoot prend 5 Gi (fichiers 2, base 2, Valkey 1). **Ouvert au
  catalogue** avec `chatwoot:4.20.3-20261204-40707df` (retiré de
  « Bientôt »). Essai k3d : création par l'API (web, base gérée, Valkey),
  `FRONTEND_URL` égale à l'adresse réelle, mise en service en https (403
  sans jeton ou avec un mauvais, cookie `Secure` limité à `/installation`),
  connexion, page refermée, redémarrage du pod. Corrigé en route :
  `pg_stat_statements` supprimée par CloudNativePG faute de réglage
  `pg_stat_statements.*` (#181). Quota : en CPU, un projet par défaut
  (2 000 m de limite) accueille un Chatwoot (1 500 m + Valkey 250 m), mais
  pas un Chatwoot et un Odoo (1 000 m) ensemble. E-mails : SMTP réglé par
  variables d'environnement chez Chatwoot, or les variables d'un conteneur
  d'application sont verrouillées ; en attendant, comptes des agents créés
  avec mot de passe dans `/super_admin`.
- **Variables d'une application (tranché le 2026-12-04)** : le client ajoute
  ses propres variables au conteneur web d'une application (SMTP de
  Chatwoot…) ; celles posées par l'application (base, Valkey, clés, jeton,
  adresse : les noms produits par son câblage) restent verrouillées (409
  `PROTECTED_VARIABLE`). Cron d'une application et porteurs de services :
  toujours verrouillés.
- **Place dans le projet (tranché le 2026-12-04)** : quotas par défaut
  inchangés. L'API vérifie la place **avant** de créer quoi que ce soit (CPU,
  mémoire, stockage : site, MariaDB ou Valkey en `mini`, cron ; la base
  gérée ne compte pas dans le quota de l'API) et répond 422 avec un message
  clair. Le catalogue donne le besoin de chaque taille (`sizes[].need`), la
  liste la place libre (`room`) : la console prévient avant le clic.
- **Constat (préexistant)** : les instances CloudNativePG (500 m chacune)
  comptent dans le quota Kubernetes de l'espace de noms (deux fois la
  limite du projet, marge des mises à jour progressives) mais pas dans le
  quota de l'API ; plusieurs bases réduisent donc la marge d'une mise à jour
  d'un gros conteneur. À surveiller ; sans effet pour un projet par défaut
  avec une application.

- **Keycloak (2026-12-04, en local)** : `docker/apps/keycloak/`, image
  dérivée de l'officielle 26.8.2 (utilisateur 1000, port 8080, une seule
  instance avec `KC_CACHE=local`, réglé au démarrage, pas à la
  construction). Base PostgreSQL gérée lue dans `KC_DB_URL_*` (rien dans les
  arguments du processus). Adresse déduite de la requête
  (`KC_PROXY_HEADERS=xforwarded`, `KC_HOSTNAME_STRICT=false`) : l'adresse
  automatique et un domaine du client marchent sans reconfiguration, et
  l'émetteur des jetons suit l'hôte demandé (le cluster ne route que les
  hôtes connus). Aucun compte au démarrage. La page de bienvenue de Keycloak
  ne crée un administrateur que depuis localhost, et `KC_BOOTSTRAP_ADMIN_*`
  ferait connaître un mot de passe à Bisorun. D'où l'extension
  `bisorun-setup` (Java, `RealmResourceProvider`, index Jandex et
  `@Path("")` exigés par RESTEasy Reactive), qui sert
  `/realms/master/bisorun-setup` : fermée sans le jeton (403), refermée dès
  qu'un utilisateur existe dans master, identifiant et mot de passe
  (12 caractères au moins) choisis par le client, rôle `admin` du realm
  master. Interface d'extension interne à Keycloak : la recompiler et
  rejouer l'essai à chaque montée de version. Sécurité de l'image : paquets
  du système mis à jour par `dnf --installroot` (UBI micro sans gestionnaire
  de paquets) ; Guava 33.6.0 de Keycloak remplacé par 33.7.2 (faille HIGH),
  à retirer quand Keycloak l'embarque. Essai local (`test-local.sh`,
  21 points : non root, 1 Gio, admin/admin refusé, jeton, confirmation,
  mot de passe court, pas de second administrateur, API d'administration,
  émetteur derrière le proxy, redémarrage). Trivy : aucune faille HIGH ou
  CRITICAL corrigeable. Modèle `domain.Keycloak` (small 1 Gi, medium 2 Gi,
  disque 1 Gi pour `/opt/keycloak/data`, base gérée 2 Gi, sonde
  `/realms/master`, car `/health/ready` est sur le port 9000), testé.
  **Ouvert au catalogue** avec `keycloak:26.8.2-20261204-9f132e4` (paquet
  GHCR public). Essai k3d (projet neuf aux quotas par défaut) : création
  par l'API (web et base gérée), prêt en 90 s ; lien de mise en service
  donné par l'API ; en https derrière Traefik, 403 sans jeton ou avec un
  mauvais, administrateur créé, page refermée, connexion, API
  d'administration, console servie ; émetteur des jetons égal à l'adresse
  https publique ; pod non root (1000, fsGroup 1000, aucune capacité) ;
  redémarrage du pod (prêt en 30 s, connexion intacte). Environ 330 Mi au
  repos pour 1 Gi : `small` suffit. Un Keycloak prend 3 Gi de stockage
  (disque 1, base 2) : un projet déjà chargé refuse la création (422,
  message clair). E-mails : le SMTP
  se règle dans la console d'administration du realm, sans variable
  d'environnement. Pas promis : haute disponibilité (cluster Infinispan),
  thèmes et extensions du client, montées de version majeures automatiques.
- **Uptime Kuma (2026-12-04)** : ouvre la catégorie
  « Observabilité et supervision » demandée par le propriétaire (Uptime Kuma,
  puis Grafana). `docker/apps/uptime-kuma/`, image dérivée de l'officielle
  2.5.13 « slim-rootless » (sans MariaDB embarquée ni navigateur),
  utilisateur 1000, port 8080, MariaDB d'application imposée par
  l'environnement (`UPTIME_KUMA_DB_*`) : pas d'écran de choix de base.
  Uptime Kuma laisse le premier venu créer l'administrateur (événement
  `setup` du socket) : la porte `bisorun-gate.js`, chargée avant le serveur
  (`node -r`), ferme tout (pages, socket.io en polling et en WebSocket)
  tant qu'aucun compte n'existe, sauf à qui ouvre le lien de la console
  (`/?bisorun_setup=<jeton>`, cookie HMAC HttpOnly, Secure, SameSite
  Strict, renvoi vers `/setup`) ; elle s'efface dès qu'un compte existe (lu
  dans la base). Sonde `/_bisorun/health` servie par la porte. Sécurité de
  l'image : npm, yarn et la sonde Go de l'image officielle retirés,
  dépendances corrigées par `overrides` (axios, ws, engine.io, mysql2,
  nodemailer 10, protobufjs, grpc-js, jsonata, tar, lodash…), image
  aplatie ; Trivy : aucune faille HIGH ou CRITICAL corrigeable. Essai local
  (`test-local.sh`, 25 points : non root, 512 Mio, tout fermé sans le lien,
  mauvais jeton et cookie forgé refusés, administrateur créé par le lien,
  porte effacée, pas de second administrateur, connexion, alerte e-mail
  reçue par un SMTP d'essai, surveillance HTTP en ligne, redémarrage).
  Modèle `domain.UptimeKuma` (small 512 Mi, medium 1 Gi, disque 1 ou 2 Gi,
  MariaDB mini 1 Gi). **Ouvert au catalogue** avec
  `uptime-kuma:2.5.13-20261204-350c5bd` (paquet GHCR public) et retiré des
  annonces « Bientôt ». Essai k3d (projet neuf aux quotas par défaut) :
  création par l'API (web et MariaDB), en marche en 41 s ; en https
  derrière Traefik, pages, socket.io et sonde : 403 sans le lien, 200 pour
  la sonde ; lien de la console : renvoi vers `/setup`, cookie HttpOnly,
  Secure, SameSite Strict ; création de l'administrateur refusée sans le
  cookie, faite avec ; porte effacée ; connexion ; pod non root (1000,
  fsGroup 1000, aucune capacité) ; redémarrage du pod (15 s, connexion
  intacte). Environ 110 Mi au repos pour 512 Mi : `small` suffit. Pas promis : surveillance par ping ICMP (conteneur sans capacité
  NET_RAW), supervision Docker, navigateur intégré (image slim).
- **Grafana (2026-12-04)** : deuxième application de la catégorie
  « Observabilité et supervision ». `docker/apps/grafana/`, image dérivée de
  l'officielle 13.3.2 (OSS, AGPL v3 : seule modification, le correctif de
  sécurité ci-dessous, publié avec le Dockerfile dans ce dépôt public, ce
  qui tient lieu de sources du serveur modifié), utilisateur 472, PostgreSQL gérée par
  l'environnement (`GF_DATABASE_*`, TLS exigé). Grafana crée son
  administrateur `admin` au premier démarrage avec le mot de passe de
  l'environnement (`admin` par défaut) : le point d'entrée Go
  `bisorun-grafana` tire ce mot de passe au hasard **dans le conteneur**
  (fichier 0600 sur le disque, passé par `GF_SECURITY_ADMIN_PASSWORD__FILE`,
  jamais en argument), lance Grafana sur 127.0.0.1:3000 et relaie le port
  8080 (WebSocket de Grafana Live comprise) ; le jeton de mise en service
  n'est pas transmis à Grafana. `/_bisorun/setup` (jeton de la console)
  fait choisir au client son identifiant et son mot de passe (12
  caractères au moins), puis efface le mot de passe initial et se referme ;
  ensuite `GF_SECURITY_DISABLE_INITIAL_ADMIN_CREATION` : aucun compte par
  défaut recréé. Inscription, accès anonyme et télémétrie coupés. Sécurité
  de l'image : Grafana 13.3.2 (dernière version) porte des failles HIGH
  corrigées en amont mais pas encore livrées : serveur **recompilé depuis
  les sources du tag** (commit épinglé) avec openfga 1.23.0
  (CVE-2026-137181, une seule adaptation : `server/openfga-logger.patch`) ;
  greffons de sources de données PostgreSQL 14.0.0, MySQL, MSSQL, Loki,
  OpenTSDB, Pyroscope repris du catalogue grafana.com dans leurs versions
  corrigées (sha256 vérifiés) ; tempo et jaeger retirés (aucune version
  corrigée à date ; installables par le client depuis le catalogue de
  Grafana, sur son disque) ; code et greffons en lecture seule (0777 dans
  l'image officielle) ; image aplatie. Trivy : aucune faille HIGH ou
  CRITICAL corrigeable. Ces correctifs sont à retirer dès qu'une version
  officielle les embarque. Essai local (`test-local.sh`, 29 points : non
  root, 512 Mio, secrets hors des arguments, jeton hors de Grafana, code en
  lecture seule, admin/admin refusé, mise en service fermée sans jeton,
  contrôles du formulaire, administrateur choisi, mot de passe initial
  effacé, adresse publique `GF_SERVER_ROOT_URL`, source PostgreSQL
  interrogée, WebSocket relayée, redémarrage sans compte recréé). Modèle
  `domain.Grafana` (small 512 Mi, medium 1 Gi, disque 1 ou 2 Gi, PostgreSQL
  gérée 1 Gi). **Ouvert au catalogue** avec
  `grafana:13.3.2-20261204-7bf6d96` (paquet GHCR public) et retiré des
  annonces « Bientôt ». Essai k3d (projet neuf aux quotas par défaut) :
  création par l'API (web et PostgreSQL gérée, TLS), en marche en 61 s ;
  en https derrière Traefik : sonde 200, mise en service 403 sans jeton ou
  avec un mauvais, admin/admin refusé ; lien de la console : formulaire,
  administrateur choisi (administrateur Grafana), page refermée ; adresse
  publique juste (`appUrl`) ; WebSocket Grafana Live 101 ; pod non root
  (472, fsGroup 472, aucune capacité) ; redémarrage du pod (18 s,
  connexion intacte, page toujours fermée, un seul compte). Environ
  260 Mi au démarrage pour 512 Mi : `small` suffit pour un usage courant.
  Pas promis : traces (tempo, jaeger : à installer par le client),
  greffons d'entreprise, rendu d'images (greffon image-renderer non
  embarqué), haute disponibilité.
- **VictoriaMetrics (2026-12-04)** : base de métriques de la catégorie
  « Observabilité et supervision », pour que Grafana ait des données à
  afficher (décision du propriétaire : VictoriaMetrics plutôt que
  Prometheus, plus léger, même PromQL ; collecte par envoi d'abord, les
  métriques des conteneurs du projet viendront avec une conception IAM à
  part). `docker/apps/victoria-metrics/`, binaire officiel v1.157.0 sur
  Alpine à jour, utilisateur 1000, disque `/storage`, **aucune base
  d'application** : le module apps accepte désormais un modèle sans
  `Database.Template` (pas de base créée, rien à attendre, quota sans
  compagnon). VictoriaMetrics n'a pas de comptes : le point d'entrée Go
  `bisorun-vm` le lance sur 127.0.0.1:8428 (ligne de commande prioritaire :
  `VM_httpListenAddr` du client sans effet) et relaie 8080 derrière une
  authentification Basic obligatoire (tout fermé avant les identifiants,
  sauf la sonde). `/_bisorun/setup` (jeton de la console) génère dans le
  conteneur un mot de passe de 256 bits, affiché une seule fois avec
  l'adresse publique et les instructions (source Prometheus de Grafana,
  `remote_write`, import) ; seule son empreinte SHA-256 est sur le disque
  (0600). Le même lien régénère les identifiants (confirmation exigée,
  l'ancien mot de passe coupé aussitôt) : contrairement aux pages des
  autres applications, celle-ci ne se referme pas, la console (éditeurs
  du projet) gardant la main sur l'accès. Réglages par variables
  `VM_<drapeau>` que le client ajoute lui-même (rétention par défaut
  1 mois : `VM_retentionPeriod`). Arrêt propre (SIGTERM transmis). Trivy :
  aucune faille HIGH ou CRITICAL corrigeable. Essai local
  (`test-local.sh`, 26 points : non root, 256 Mio, jeton hors de
  VictoriaMetrics, injoignable en direct, tout fermé avant les
  identifiants, page par jeton, mot de passe absent du disque, mauvais
  mot de passe refusé, envoi puis lecture PromQL, réglage
  `VM_retentionPeriod`, arrêt propre, données intactes après
  redémarrage, régénération). Modèle `domain.VictoriaMetrics` (small
  256 Mi, medium 1 Gi, disque 2 à 20 Gi). **Ouvert au catalogue** avec
  `victoria-metrics:1.157.0-20261204-20f395a` (paquet GHCR public). Essai
  k3d (dans le projet du Grafana d'essai) : création par l'API sans base,
  en marche en 21 s ; en https : sonde 200, requêtes 401 avant les
  identifiants, page 403 sans jeton ou avec un mauvais ; identifiants
  générés par le lien de la console, instructions à l'adresse https ;
  mauvais mot de passe 401 ; envoi puis lecture PromQL ; **source
  Prometheus du Grafana du projet par l'adresse interne
  `http://metriques`** : valeur relue par Grafana ; pod non root (1000,
  fsGroup 1000, aucune capacité), environ 8 Mi au repos ; redémarrage du
  pod (8 s, arrêt propre, données intactes). Pas promis : collecte des métriques du cluster
  ou des conteneurs du projet, alertes (vmalert), haute disponibilité.

## Ordre de réalisation (WordPress)

1. Image `bisorun/wordpress` (port 8080, non root, wp-cli) et essai à la main
   sur le cluster : installation, envoi d'images, extension, redémarrage.
2. Module `apps` : modèle, table, création (conteneur, MariaDB, cron,
   variables), `managed_by`, suppression ; IAM `apps.instances.*` ; journal.
3. Sauvegarde du disque et sauvegarde d'application (base + fichiers),
   restauration.
4. Installation protégée par jeton, changement d'adresse (`search-replace`),
   mise à jour.
5. Console (catégorie Applications, page de l'application), CLI, Copilot,
   aides ; e-mail « Me prévenir » au passage dans le catalogue.
