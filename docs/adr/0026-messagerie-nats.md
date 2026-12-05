# ADR 0026 — Messagerie entre services : NATS d'abord, RabbitMQ et Kafka annoncés

Statut : accepté (2026-12-04). Lot 1 réalisé sur `dev` (voir « État de réalisation »).

## Contexte

Les clients qui découpent leur application (API, workers, microservices) ont
besoin d'un **courtier de messages** : publier un événement, le distribuer à
plusieurs abonnés, garder une file de travaux qui survit à un redémarrage,
faire des requêtes-réponses entre services.

Aujourd'hui, la plateforme propose Valkey, compatible Redis (ADR 0013) :
il couvre les files de tâches simples (Laravel, BullMQ, Sidekiq, Celery) et
les flux Redis. Il ne remplace pas un vrai courtier : pas de sujets
hiérarchiques, pas de consommateurs durables avec accusé de réception par
message, pas de requête-réponse.

Le catalogue des Services (module `addons`, ADR 0013) sait déjà installer un
logiciel à état dans l'espace du projet : conteneur de sorte `service`
joignable seulement dans le réseau du projet, mot de passe généré, variable
posée sur les conteneurs branchés, disque, tailles, sauvegarde nocturne,
facturation des ressources. Un courtier y entre comme un modèle de plus.

### Candidats

| | NATS (avec JetStream) | RabbitMQ | Kafka |
| --- | --- | --- | --- |
| Poids | Un seul programme, quelques dizaines de Mo | Erlang, environ 150 à 300 Mo au repos | JVM, pensé pour une grappe |
| Usages | Événements, requête-réponse, flux persistants, clé-valeur, objets | Files de tâches, routage avancé (échanges) | Gros volumes d'événements, analytique |
| Écosystème des clients | Go, Node, Rust, Python, .NET, Java ; moins connu en PHP | Celery, Symfony Messenger, Spring, MassTransit (.NET), Laravel par paquet | Équipes data, grandes entreprises |
| Licence | Apache 2.0 (projet de la CNCF) | MPL 2.0 | Apache 2.0 |

## Décision

### 1. NATS, nouveau modèle du catalogue des Services

Un modèle `nats` dans `addons/domain/catalog.go`, catégorie `messaging`
(nouvelle catégorie du catalogue, affichée « Files de messages » / « Message queues »), logo NATS. Il hérite de tout ce
que fait le catalogue : création, branchement, tailles, agrandissement du
disque, garde-fous, CLI, Copilot. **Aucune nouvelle route.**

| Champ | Valeur |
| --- | --- |
| `ID`, `Title`, `Logo` | `nats`, « NATS », `nats` |
| `Port`, `Scheme` | 4222, `nats` |
| `User` | `app` (un seul compte en V1) |
| `Variable` | `NATS_URL` = `nats://app:<mot de passe>@<nom>:4222` |
| `Versions` | dernière 2.x stable, étiquette précise de l'image officielle, figée au lot 1 ; la recommandée d'abord |
| `Modes` | `persistent` (défaut) ; `memory` |
| `Disks` | 1, 2, 5 et 10 Gi ; `DiskPath` `/data` |
| `RunAsUser` | utilisateur non root, propriétaire du disque (fixé à l'essai) |
| Tailles | celles de tous les services (`mini`, `small`, `medium`) |

**Modes** :

- `persistent` : JetStream activé sur disque (`store_dir` `/data`). Les flux,
  le clé-valeur et le stockage d'objets survivent au redémarrage. Limites
  calées sur la taille et le disque choisis, pour que NATS refuse proprement
  une écriture au lieu d'être tué : `max_file_store` ≈ 90 % du disque,
  `max_memory_store` ≈ 25 % de la mémoire, `GOMEMLIMIT` ≈ 80 % de la
  mémoire.
- `memory` : sans disque. Publication et abonnement, requête-réponse ;
  JetStream en mémoire seulement, rien ne survit à un redémarrage. Pas de
  sauvegarde. Pour les événements qu'on peut perdre.

**Configuration** : générée par la plateforme, jamais écrite par le client.

- Mot de passe : lu dans l'environnement par la configuration (référence à
  `ADDON_PASSWORD`), **jamais en argument** de la commande.
- Ouverts : le port client 4222 seulement, dans le réseau du projet
  (conteneurs, et VPS rattachés au réseau privé, ADR 0019). Port de
  supervision 8222 réservé aux sondes, jamais branché.
- Fermés : grappe, passerelles, nœuds feuilles, WebSocket, MQTT.
- Taille maximale d'un message : celle par défaut (1 Mo).

**Santé** : sonde HTTP `/healthz` sur le port de supervision. L'image
officielle n'a pas de shell : le modèle gagne un champ de sonde HTTP à côté
de la sonde par commande (`Process.Health`), dans le même lot.

**Identifiants dans l'adresse** : `nats://user:pass@hôte:port` est lu par
les clients officiels. Le lot 1 le vérifie avec Go, Node, Python, .NET et
Java ; si l'un d'eux ne le lit pas, le modèle passe au rangement de
Meilisearch (`KeySuffix` : adresse sans identifiants, mot de passe dans une
seconde variable).

### 2. Sauvegardes (mode `persistent`)

Une copie de fichiers d'un JetStream en marche peut être incohérente. La
sauvegarde passe par NATS lui-même :

- Job de sauvegarde du module (même circuit que MariaDB : URL signée, 7
  copies gardées, une à la fois) avec l'outil en ligne de commande de NATS :
  sauvegarde de **tous les flux du compte** (flux, consommateurs,
  clé-valeur et objets compris), archivée puis envoyée.
- Restauration : nom retapé, double authentification, copie de l'état actuel
  d'abord, comme MariaDB. Les flux sont recréés depuis la sauvegarde.
- Le mode `memory` n'est jamais sauvegardé ; la carte le dit.

### 3. Facturation

Comme les autres services : ressources réservées (taille) et disque, mêmes
compteurs et même grille. **Aucun nouveau prix.**

### 4. Console, CLI, doc, Copilot

- Carte NATS dans la catégorie « Files de messages » du catalogue ; texte court qui
  dit quand choisir NATS plutôt que Redis (via Valkey).
- `betorun services create nats …` sans changement de la CLI.
- Guide dans la documentation : se brancher depuis Go, Node, Python, PHP et
  .NET ; créer un flux et un consommateur durable ; limites des modes.
- Copilot : les routes des services couvrent déjà NATS ; une question
  « Je veux un courtier de messages » est ajoutée à `TestCopilotFeatureMap`
  pour vérifier qu'il propose NATS et son prix tiré de la grille.

### 5. RabbitMQ et Kafka annoncés

- **RabbitMQ** entre dans `Announced` (« Bientôt », catégorie `messaging`)
  dès le lot 1 : « Me prévenir » mesure la demande. Il sera construit sur le
  même modèle quand elle sera là (version 4.x, files quorum, seuil mémoire
  calé sur la taille, sauvegarde des définitions). L'ouverture de son
  interface d'administration se décidera à ce moment-là.
- **Kafka** : annoncé aussi (« Bientôt », « Me prévenir »). Construit si la
  demande vient : un Kafka sans ZooKeeper, en service dédié.

## Découpage

| Lot | Contenu |
| --- | --- |
| 1 | Essai sur un cluster de dev (image figée, Trivy, non root, mot de passe hors arguments, limites JetStream, sonde HTTP, adresse lue par les cinq clients). Modèle `nats` (modes, disques, configuration), sonde HTTP du modèle, logo, traductions, guide, question Copilot, RabbitMQ annoncé. |
| 2 | Sauvegarde et restauration JetStream, essai de restauration de bout en bout. |
| Plus tard | Grappe de 3 nœuds (haute disponibilité), plusieurs utilisateurs avec droits par sujet, WebSocket pour les navigateurs, accès depuis le poste du client (question ouverte de l'ADR 0013), RabbitMQ selon la demande. |

## Options écartées

- **RabbitMQ d'abord** : probablement plus demandé par les devs web, mais
  plus lourd (donc plus cher pour le client) ; « Me prévenir » dira s'il
  faut l'avancer.
- **Kafka ou Redpanda** : Kafka est lourd pour un service à un nœud ;
  Redpanda est sous licence BSL, qui interdit de le revendre comme service
  géré.
- **Valkey seul (flux Redis)** : déjà proposé et suffisant pour les files
  simples, mais pas un courtier (sujets, accusés par message,
  requête-réponse).
- **Une grappe NATS partagée entre clients, un compte NATS par projet** :
  moins cher à opérer, mais voisins bruyants, isolement qui repose sur la
  configuration d'un seul serveur, et une panne touche tous les clients. Une
  offre partagée pourra venir plus tard, à part.
- **NATS sans JetStream** : perd ce que les clients attendent d'un courtier
  (messages gardés, consommateurs durables).

## Conséquences

- Un modèle de plus à maintenir : suivre les versions de NATS et monter
  l'image à chaque correctif, comme Valkey et MariaDB.
- La licence de NATS est vérifiée à chaque nouvelle version majeure : elle
  est Apache 2.0 sous la CNCF depuis l'accord de 2025 entre l'éditeur et la
  fondation, après une tentative de changement de licence.
- La sonde HTTP ajoutée au modèle servira aux prochains logiciels dont
  l'image n'a pas de shell.

## État de réalisation

### Lot 1 (2026-12-04)

Écarts avec le texte ci-dessus, décidés à l'essai :

- **Image maison** `ghcr.io/betorun/nats` ([docker/apps/nats](../../docker/apps/nats)),
  et non l'image officielle telle quelle : la variante « alpine » officielle
  avait 7 failles HIGH corrigées en amont (busybox, openssl), la variante
  « scratch » aucune mais pas de shell. L'image maison prend le binaire de
  la variante « scratch » et le pose sur un Alpine mis à jour à chaque
  construction (reconstruction hebdomadaire de la CI des images, Trivy
  bloquant). Licence vérifiée : Apache 2.0.
- **Sonde par commande**, pas de nouveau champ de sonde HTTP : l'image
  maison a `wget`, la supervision écoute sur `127.0.0.1:8222` seulement
  (jamais joignable du réseau) et la sonde de vivacité interroge
  `/healthz?js-enabled-only=true`.
- **Configuration écrite par le script de démarrage** de l'image
  (`bisorun-nats`) : mot de passe vérifié (hexadécimal, 32 caractères au
  moins), écrit dans un fichier `600` puis retiré de l'environnement du
  serveur ; jamais en argument. Flux sur disque limités à 90 % du disque
  (calculé au démarrage), refusés en mode `memory`.
- **Adresse `NATS_URL` complète** (`nats://app:<mot de passe>@<nom>:4222`),
  essayée avec les clients officiels : Go (nats.go 1.56), Python (nats-py),
  .NET (NATS.Net 2) et Java (jnats 2.21) la lisent telle quelle. nats.js 3
  (Node) refuse les identifiants dans l'adresse : plutôt que de séparer
  l'adresse et le mot de passe pour tous (rangement de Meilisearch), la doc
  donne à Node les deux lignes qui la lisent avec `new URL()` (essayé).
- **Kafka annoncé** comme RabbitMQ (« Bientôt », « Me prévenir »), à la
  demande du propriétaire.
- Essais de l'image (`test-local.sh`, CI) : refus sans mot de passe ou avec un
  mot de passe non hexadécimal, utilisateur 1000, aucune capacité, mot de
  passe absent des arguments et de l'environnement du serveur, limites,
  supervision fermée au réseau, connexion anonyme et mauvais mot de passe
  refusés, publication, clé-valeur, flux sur disque gardé après
  redémarrage, mode mémoire.
- **Essai sur le cluster de dev (k3d, 2026-12-05)** : création par la CLI,
  pods non root avec les bonnes sondes, `NATS_URL` branchée, publication,
  clé-valeur, flux gardés après redémarrage du pod, mode mémoire, supervision
  et connexion anonyme refusées, service injoignable depuis un autre projet.
  Il a montré que la limite des flux suivait `df` : le stockage du cluster
  (local-path) n'impose pas la taille, `df` voyait le disque du nœud
  (882 Go permis pour un disque de 1 Gi). Corrigé : la plateforme pose la
  taille choisie (`ADDON_DISK_BYTES`, suivie à l'agrandissement du disque) et
  le script prend 90 % du plus petit des deux.
- Le Copilot propose NATS dans le plan de lancement et le diagnostic
  (port 4222, `NATS_URL`, `NATS_SERVERS`) ; la CLI et son MCP l'acceptent.
- Reste : logo, catégorie « Files de messages » (libellé choisi par le
  propriétaire, clé `messaging` inchangée) et guide de branchement côté
  console (session kweb) ; sauvegardes (lot 2).
