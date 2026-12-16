# Module bisonet : réseau maillé Bisonet

Trois rôles : remettre à la CLI Bisonet un jeton d'inscription, relayer
l'administration du réseau d'une organisation vers le control, et lire les
événements de Bisonet.

## Jeton d'inscription (ADR 0002 de Bisonet)

`POST /organizations/{id}/bisonet/enroll-token` : jeton que la CLI Bisonet
présente à `EnrollNode` pour relier la machine de la personne au réseau de
l'organisation.

- Permission `bisonet.nodes.enroll` sur l'organisation (rôle développeur et
  au-delà, accordé sur l'organisation).
- La personne elle-même (session) : ni compte de service, ni clé API, ni
  Copilot. Hors Copilot (`outTechnics`).
- JWT ES256 du STS, 5 minutes, `aud = bisonet`, `btr_org` = organisation,
  `btr_auth = bisonet-enroll` (`internal/iam/sts/bisonet.go`). L'API refuse ces
  jetons : audience différente, et aucun jeton qu'elle accepte ne porte `btr_org`.
- Route présente seulement si `bisonet.endpoint` est configuré.

## Connexion d'un appareil par le navigateur (lot 5 de Bisonet)

`sudo bisonet up` sans clé : l'agent demande un code (RFC 8628), affiche le
lien de la console Bisonet, puis sonde. Code `internal/modules/bisonet/device.go`.

| Route | Accès | Rôle |
|---|---|---|
| `POST /bisonet/device/code` | publique, 20 demandes/h par adresse | `{hostname, os}` → `device_code`, `user_code` (8 lettres sans voyelle), lien `<app mesh>/app/connect?code=…`, 10 min, intervalle 5 s |
| `POST /bisonet/device/token` | publique | `authorization_pending`, `slow_down`, `access_denied`, `expired_token` (400, format RFC 8628), puis le jeton **une seule fois** |
| `GET /organizations/{id}/bisonet/device?code=` | personne, `bisonet.nodes.enroll` | nom, système, adresse d'origine, heure : montrés avant l'accord |
| `POST /organizations/{id}/bisonet/device/approve` | personne, `bisonet.nodes.enroll` | accord (émet le jeton d'inscription de la personne pour l'organisation) ou refus |

- L'agent ne reçoit jamais une session Bisorun : seulement le jeton
  d'inscription de 5 minutes décrit plus haut (différent de
  `/identity/device`, qui ouvre une session complète de la CLI `betorun`).
- État dans Redis (`bisonet:device:*`, 10 minutes) ; le code secret de l'agent
  n'y figure que haché (SHA-256). Le jeton émis y reste jusqu'au relevé (au
  plus 5 minutes de validité).
- Lectures et accords limités à 60 par personne et par heure.
- Routes présentes si Bisonet est configuré, avec Redis et une application web
  `mesh` dans `frontend.apps` (sinon un avertissement au démarrage). Hors
  Copilot : `outBisonet` pour l'accord, `outTechnics` pour l'agent.

## Administration du réseau (ADR 0004 de Bisonet)

Routes sous `/organizations/{id}/bisonet`, relayées vers `AdminService`,
`NetworkService` et `PolicyEngineService` (`internal/modules/bisonet/admin.go`).
Servies à l'application web Bisonet (kweb, domaine Bisonet), jamais par le
navigateur vers le control.

| Route | Permission (sur l'organisation) | Rôle par défaut |
|---|---|---|
| `GET nodes`, `GET nodes/{node}` | `bisonet.nodes.list` | lecteur |
| `POST nodes/{node}/approve`, `PUT …/tags`, `PUT …/expiry`, `PUT …/name`, `PUT …/routes`, `DELETE …/routes?prefix=`, `PUT …/relay`, `DELETE …/relay`, `DELETE nodes/{node}` | `bisonet.nodes.manage` | éditeur |
| `GET keys` (sans secret) | `bisonet.keys.list` | lecteur |
| `POST keys` (secret montré une fois), `DELETE keys/{key}` | `bisonet.keys.manage` | éditeur |
| `GET acl`, `GET dns`, `GET offline-alerts`, `GET file-sharing` | `bisonet.policy.get` | lecteur |
| `POST acl/validate` | `bisonet.policy.get` | lecteur |
| `GET acl/versions`, `GET acl/versions/{version}`, `GET acl/evaluate`, `GET acl/preview` (règles en vigueur) | `bisonet.policy.get` | lecteur |
| `POST acl/evaluate`, `POST acl/preview` (règles en vigueur ou brouillon `policy`) | `bisonet.policy.get` | lecteur |
| `POST acl/rollback` (`expected_version` : 409 si changée) | `bisonet.policy.update` | éditeur |
| `PUT acl` (version lue : 409 si changée), `PUT dns`, `PUT offline-alerts`, `PUT file-sharing` | `bisonet.policy.update` | éditeur |
| `GET audit` | `bisonet.audit.read` | éditeur |
| `GET ssh-checks/{check}`, `POST …/approve`, `POST …/deny` | `bisonet.nodes.list` (la personne elle-même) | lecteur |
| `GET services` | `bisonet.nodes.list` | lecteur |
| `POST services`, `PUT`/`DELETE services/{service}`, `PUT`/`DELETE services/{service}/hosts/{node}` | `bisonet.policy.update` | éditeur |
| `GET alert-webhooks` | `bisonet.policy.get` | lecteur |
| `POST alert-webhooks`, `POST …/telegram/chats`, `PUT …/{webhookID}/events`, `POST …/{webhookID}/test`, `DELETE …/{webhookID}` (module alerts, voir alerts.md) | `bisonet.policy.update` | éditeur |

- Une **personne** seulement (`InternalUserID`) : Bisonet inscrit chaque
  action à son nom. Les changements refusent en plus un agent en son nom
  (`PersonPerm`) ; les lectures sont des outils du Copilot
  (`list_bisonet_nodes`, `get_bisonet_node`, `list_bisonet_keys`,
  `get_bisonet_acl`, `get_bisonet_dns`, `get_bisonet_offline_alerts`,
  `get_bisonet_file_sharing`,
  `list_bisonet_audit`, `list_bisonet_acl_versions`,
  `get_bisonet_acl_version`, `check_bisonet_access`,
  `preview_bisonet_access`), les
  changements sont hors Copilot (`outBisonet` : faits dans l'application
  Bisonet, sans écran console).
- Règles d'accès (ADR 0030 de Bisonet) :
  - `versions` : de la plus récente à la plus ancienne, sans les textes
    (`page_size` 20 par défaut, 100 au plus ; `next_page_token` vide à la
    fin) ; `created_by` = `user:<id>` sans le service ; pas de diff
    serveur : la console compare deux textes lus par `versions/{version}`.
  - `rollback` `{version, expected_version, reason}` : l'ancienne version
    est recopiée dans une nouvelle, revalidée contre les appareils
    d'aujourd'hui (400 avec `issues` sinon).
  - `evaluate` : `src` et `dst` sont un sélecteur (`user:`, `group:`,
    `tag:`, `project:` ; `app:` en destination) ou un appareil (identifiant,
    adresse en destination). Par sélecteur, la réponse se calcule sur les
    règles seules (une règle écrite en adresse ne compte pas). Avec
    `policy`, le brouillon est simulé.
  - `preview` : sujet `user:`, `tag:` ou `project:` ; `outbound` (ce qu'il
    peut joindre) et `inbound` (qui le joint), une ligne par règle avec
    l'autre côté tel qu'écrit et les appareils d'aujourd'hui (50 au plus).
    Ce que les règles permettent, pas ce qui est joignable.
  - Erreurs situées : `validate` rend `issues` (`severity`, `message`,
    `line`, `column` en caractères, `path`) ; un refus de `PUT acl`,
    `rollback`, `evaluate` ou `preview` avec brouillon porte le même
    tableau dans le champ `issues` de l'erreur (`apierr.WithIssues`).
  - Le Copilot n'a que les GET (règles en vigueur) ; les POST (brouillon)
    et le retour arrière sont hors Copilot.
- Rôle transmis : `admin` si la personne a `bisonet.policy.update` sur
  l'organisation (moteur IAM, donc aussi par rôle personnalisé), `member`
  sinon. IAM indisponible : 503, jamais `admin` par défaut.
- Erreurs du control : code gRPC traduit (`grpcerr.go`) ; le message est
  gardé quand il parle de la demande (déjà dans la langue de la requête),
  remplacé par un message générique sinon (indisponible, certificat refusé).
- `PUT dns` remplace tout le réglage : la console renvoie tous les champs
  lus, y compris `search_domains` (8 au plus, le domaine du réseau toujours
  en tête sans y figurer) et `routes` (split DNS : 32 domaines au plus, 1 à
  4 serveurs chacun, zones inverses permises). Un champ omis est effacé.
  Un domaine de recherche sans serveur pour le résoudre est refusé par
  Bisonet (400, message traduit).
- `route_approved_by` d'un appareil : `rules` quand les règles d'accès
  (`autoApprovers`) ont approuvé la route, `user:<id>` pour une personne ;
  le service par lequel elle est passée (« via … ») est retiré.
- `relay` d'un appareil (ADR 0015 de Bisonet, relais chez le client) :
  adresse publique, port STUN, `state` = `pending` (annoncé, à approuver),
  `active` (annoncé et approuvé) ou `idle` (approuvé, plus annoncé),
  `approved_by` simplifié comme `route_approved_by`. Absent quand l'appareil
  n'annonce rien et n'est pas approuvé. Plafond de 16 relais par
  organisation : 422 avec le message de Bisonet.
- Connexions SSH à confirmer (ADR 0017 de Bisonet, mode `check`) : le
  terminal SSH montre un lien vers la console (`ssh/check/<id>`) ; seule la
  personne propriétaire de l'appareil client voit la demande (404 pour toute
  autre, décidé par Bisonet). `approve` exige une authentification de moins
  de 10 minutes, connexion ou confirmation d'identité (garde
  `RecentAuthentication`, sinon 401 `STEP_UP_REQUIRED` : la console demande
  la confirmation et rejoue) ; l'instant (`auth_time` de la session) part au
  control, qui exige la même fraîcheur. `deny` n'exige rien. Demande déjà
  répondue ou expirée (10 minutes) : 422 avec le message de Bisonet.
- Services virtuels (ADR 0019 de Bisonet) : un nom, 1 à 16 ports
  (`tcp:443`, `udp:53`), une adresse IPv4 et IPv6 propre et un nom
  `<nom>.svc.<domaine>` (vide sans MagicDNS), servis par plusieurs machines.
  Une machine le propose dans la config de son agent (`services: [web]`) ;
  un administrateur l'approuve (`PUT …/hosts/{node}`) ou les règles
  (`autoApprovers.services`). `serving` = annoncé, approuvé, en ligne et sain ;
  `approved_by` simplifié comme pour les routes. Santé (lot 2) : chaque machine teste
  toutes les 10 s une connexion à chaque port TCP (`healthy`,
  `health_detail`, `health_checked_at`) ; un service seulement UDP n'est
  jamais vérifié. Nom pris : 409 ; plafond de
  64 services par organisation : 422, avec le message de Bisonet. Lecture par
  le Copilot (`list_bisonet_services`) ; les changements se font dans la
  console Bisonet.
- Exposition publique (ADR 0021 de Bisonet) : un appareil sert un port web
  sur internet (`bisonet expose 8080`), à `https://<machine>-<org>.<domaine
  public>` ; TLS terminé sur l'appareil. Les appareils portent `public_name`
  et `public_status` (lus aussi par l'opérateur Kubernetes).
  `GET public-exposures` (membres, Copilot `list_bisonet_public_exposures`) :
  état, trafic par jour sur 30 jours et `max_public_nodes` de l'offre (0 :
  aucune). `PUT public-exposures/{node}` (`blocked`, `reason`) : un
  administrateur ferme l'adresse, que l'appareil ne peut plus rouvrir, ou la
  réautorise. Les comptes de service n'y ont pas accès. La suspension et la
  recherche par l'exploitation relèvent du back-office (ci-dessous).
- Back-office (`/admin`, équipe ; ADR 0021 de Bisonet) :
  `GET /admin/bisonet/public-exposures?q=` (`bisonet.publicExposures.list`)
  cherche une adresse publique dans toutes les organisations (nom complet,
  adresse `https://…` ou début du nom, 3 caractères au moins ; 100 résultats
  au plus), avec le nom de l'organisation ;
  `PUT /admin/organizations/{id}/bisonet/public-exposures/{node}/suspension`
  (`bisonet.publicExposures.suspend` ; `suspended`, `reason` obligatoire pour
  suspendre, montré à l'organisation) suspend une adresse pour abus ou la
  rétablit : les relais coupent aussitôt les connexions ouvertes,
  l'organisation ne peut pas la lever ;
  `GET`/`PUT /admin/organizations/{id}/bisonet/plan`
  (`bisonet.tenantPlans.get`, `bisonet.tenantPlans.update`) lit l'offre
  Bisonet d'une organisation ou la change (`free`, `standard`, `premium`,
  avec les valeurs de `bisonet.plans` ; `hide_public_warning` est gardé tel
  quel). Ces appels partent avec le certificat du back-office
  (`bisonet.platform_cert_file`), sans personne agissante (le control les
  refuse avec `x-bisonet-acting-user`) ; la personne de l'équipe est jointe
  par `x-bisonet-staff: staff:<uuid>`, pour le journal de Bisonet. Les routes
  d'une organisation sont inscrites à son journal (accès de l'équipe, motif
  `X-Betorun-Justification`). Rôles : astreinte et exploitation (recherche,
  suspension), support N2 (lecture), facturation (offre). Opérateur :
  `search_bisonet_public_exposures` et `get_organization_bisonet_plan` en
  lecture, cartes sensibles pour suspendre et changer l'offre.
- Opérateur Kubernetes (ADR 0028) : un compte de service avec
  `roles/bisonet.k8sOperator` (`bisonet.k8s.operate` + `bisonet.nodes.list`,
  sur l'organisation) peut créer et révoquer des clés, créer, modifier et
  supprimer des services, approuver une machine d'un service, lister et
  retirer des appareils (garde `PersonOrServiceAccount`). Limites de l'API :
  clé étiquetée, `ttl_seconds` de 1 à 3600 ; description
  `bisonet-operator: <cluster>/<espace>/<service>`. Le control le borne à ce
  qu'il a créé. Tout le reste (règles, DNS, journal, étiquettes, retrait
  d'une machine d'un service…) reste aux personnes : 403.
  Sortie (lot 2) : rien de neuf côté API. Proxy de l'API Kubernetes (lot 3,
  description `bisonet-operator: <cluster>/kubernetes-api`, service
  `k8s-<cluster>`) : les services portent `tls_ca_pem` (autorités PEM du
  certificat servi, 1 à 4, 16 Kio au plus ; vide à la modification :
  inchangées), en entrée de la création et de la modification et en
  sortie ; la console Bisonet en fait le kubeconfig. La section
  `kubernetes` des règles passe telle quelle (validée par Bisonet).
- `advertise_connector`, `connector_apps` d'un appareil (ADR 0024 de
  Bisonet, connecteurs d'applications) : l'appareil se déclare connecteur,
  et les applications qu'il sert d'après les règles en vigueur (triées,
  liste vide sinon). Renseignés par `GET nodes` et `GET nodes/{node}`
  seulement ; les réponses des modifications les laissent à faux et vide.
- Envoi de fichiers entre appareils (ADR 0032 de Bisonet) : `GET`/`PUT
  file-sharing` lit ou change `{"enabled"}` (`AdminService.Get/
  UpdateFileSharing`), avec `updated_by` et `updated_at` en réponse.
  Activé par défaut. Coupé, aucun appareil de l'organisation ne peut plus
  envoyer de fichier, règles `bisodrop` comprises. Seul un administrateur
  Bisonet peut le changer : 403 sinon. Le changement est audité dans le
  journal de Bisonet (`FileSharingUpdated`). Chaque fichier reçu ou refusé
  y entre aussi (`FileReceived`, et `FileSendFailed` quand l'envoi n'a pas
  joint l'autre appareil ; `resource_type` = `file`) avec les deux
  appareils, le nom, la taille et le résultat, jamais le contenu ; ces
  événements partent avec l'export du journal (`kind: configuration`).
- Appel limité à 15 s ; connexion paresseuse (un control absent au démarrage
  ne bloque pas l'API).

## Export du journal (ADR 0031 de Bisonet)

Le journal du réseau part en continu vers un outil du client. Code :
`internal/modules/bisonetlogs`, tables `bisonet_log_streams` et
`bisonet_log_deliveries` (migrations 108 et 109).

| Route (sous `/organizations/{id}/bisonet`) | Permission | Copilot |
|---|---|---|
| `GET log-streams` | `bisonet.audit.read` | `list_bisonet_log_streams` |
| `POST log-streams` | personne, `bisonet.logStreams.manage` (éditeur) | hors Copilot |
| `PATCH log-streams/{stream}` | idem | hors Copilot |
| `DELETE log-streams/{stream}` | idem | hors Copilot |
| `POST log-streams/{stream}/test` | idem | hors Copilot |
| `GET log-streams/{stream}/deliveries` | `bisonet.audit.read` | `list_bisonet_log_stream_deliveries` |
| `GET network-flow-logs` | `bisonet.policy.get` | `get_bisonet_network_flow_logs` |
| `PUT network-flow-logs` | personne, `bisonet.logStreams.manage` | hors Copilot |

- **Création** : `{"name", "kind": "configuration"|"network", "destination_type",
  <réglages de la sorte>}`, une seule sorte de réglages par requête :

  | `destination_type` | Réglages | Montré dans la liste |
  |---|---|---|
  | `webhook` | `webhook: {url}` | `url_hint` |
  | `s3` | `s3: {endpoint, region, bucket, prefix, access_key_id, secret_access_key}` | sans la clé secrète, `access_key_hint` |
  | `splunk` | `splunk: {url, index, token}` (adresse HEC ; sans chemin : `/services/collector/event`) | `url_hint`, `index`, `token_hint` |
  | `datadog` | `datadog: {site, api_key}` (`datadoghq.com`, `us3.`, `us5.`, `datadoghq.eu`, `ap1.`, `ap2.`, `ddog-gov.com`) | `site`, `api_key_hint` |
  | `axiom` | `axiom: {region, dataset, token}` (`us-east-1` par défaut, ou `eu-central-1`) | `region`, `dataset`, `token_hint` |
  | `elasticsearch` | `elasticsearch: {url, index, api_key}` (clé encodée) | `url_hint`, `index`, `api_key_hint` |

  - La réponse porte `signing_secret` (webhook) une seule fois.
  - Les adresses et les clés sont chiffrées et ne sont jamais relues : la
    liste montre `webhook.url_hint` et `s3.access_key_hint`.
  - `kind: network` : 409 tant que le journal des flux réseau n'est pas
    activé pour l'organisation (`PUT network-flow-logs {"enabled": true}`) ;
    503 si Bisonet est injoignable.
- **Erreurs** : 400 réglages invalides (adresse non https ou privée,
  bucket, préfixe, région, clés manquantes) ; 404 ; 409 journal réseau ;
  422 plafond de 5 destinations par organisation.
- **Envoi** (worker, une instance à la fois, verrou
  `bisonet:log-streams`) :
  - toutes les 10 s, lecture de `CloudSyncService.ReadLogStream` après
    `after_seq` ; une nouvelle destination part du plus ancien événement
    gardé par Bisonet ;
  - lots de 1 000 événements ou 1 Mo ; `after_seq` n'avance qu'après un
    envoi réussi (au moins une fois : la destination dédoublonne par `id`) ;
  - webhook : `POST` JSON `{stream_id, organization_id, kind, gap, sent_at,
    events}`, en-têtes `X-Betorun-Timestamp` et `X-Betorun-Signature`
    (`sha256=` HMAC de `<timestamp>.<corps>`), comme les webhooks
    d'alertes ;
  - S3 : objet `<prefix>/<kind>/AAAA/MM/JJ/HH/<premier>-<dernier>.ndjson.gz`
    (une ligne JSON par événement), métadonnées `stream-id` et `gap` ;
  - Splunk : `POST` HEC, `Authorization: Splunk <jeton>`, un objet par
    événement (`time`, `host: bisonet`, `source: bisonet`,
    `sourcetype: bisonet:<kind>`, `index` s'il est donné, `event`) ;
    attention : un index inexistant est accepté par HEC et les
    événements sont jetés (vu à l'essai réel) ;
  - Datadog : `POST https://http-intake.logs.<site>/api/v2/logs`,
    `DD-API-KEY` ; par événement `ddsource`/`service: bisonet`, `hostname`
    (appareil, sinon `bisonet`), `ddtags` (`kind`, `organization`,
    `stream`), `message` (type), `timestamp` (ms) et l'événement sous
    `bisonet` ;
  - Axiom : `POST https://<région>.aws.edge.axiom.co/v1/ingest/<dataset>`,
    `Bearer` ; l'événement avec `_time` ;
  - Elasticsearch : `POST <url>/_bulk` en `create` avec `_id` = `id` de
    l'événement (un renvoi répond 409 : compté comme reçu),
    `Authorization: ApiKey`, `@timestamp`, `payload` en texte (sa forme
    change d'un type d'événement à l'autre et casserait le mapping) ;
  - `partial` : Axiom (`failed`) ou Elasticsearch (refus propre à un
    document, 4xx hors 401/403/404/409/429) ont refusé une partie du lot :
    noté avec le nombre et le type d'erreur, la position avance quand
    même. Surcharge (429), panne (5xx), droits ou index absent : le lot
    entier est renvoyé plus tard ;
  - échec : nouvel essai après 10 s, puis attente doublée jusqu'à 10 min ;
    après 24 h d'échecs, `paused_reason: failing` (reprise par un `PATCH`) ;
  - `gap: true` : des événements après la position ont été purgés par la
    rétention de Bisonet avant d'être envoyés.
- `PATCH` : un champ absent reste inchangé, une clé absente aussi ; toute
  modification lève la suspension et relance l'envoi.
- Création, modification et suppression entrent au journal d'audit de
  l'organisation (écritures d'une personne).

### Journal des flux réseau (lot 3)

- Désactivé par défaut. `GET`/`PUT network-flow-logs` lit ou change
  `{"enabled"}` dans Bisonet (`AdminService.GetFlowLogs`/`UpdateFlowLogs`) ;
  la réponse porte aussi `updated_by` et `updated_at`. Le changement est
  audité dans le journal de Bisonet (`NetworkFlowLogsUpdated`), comme les
  alertes hors ligne.
- Activé, chaque appareil compte, par minute, ses flux dans le tunnel
  (adresses, protocole, port, octets et paquets dans les deux sens, chemin
  direct ou relais) ; jamais le contenu. Bisonet garde 7 jours.
- Une destination `kind: network` reçoit un événement par flux :
  `type: "NetworkFlow"`, `occurred_at` = fin de la minute, `node_id` =
  appareil qui rapporte, et `flow` : `src_node_id`, `dst_node_id`,
  `src_addr`, `dst_addr`, `protocol` (`tcp`, `udp`, `icmp`, `icmpv6` ou le
  numéro), `protocol_number`, `dst_port`, `tx_bytes`, `tx_packets`,
  `rx_bytes`, `rx_packets`, `path` (`direct`/`relay`), `window_start`,
  `window_end`, `dropped` (flux non détaillés de la minute, au-delà de
  5 000). Les deux bouts d'un même flux le rapportent chacun.
- Couper le réglage arrête les rapports ; la destination reste et reprend
  si on le rallume.

## Événements

Bisonet (dépôt `bisonet`) publie ses événements de domaine (`NodeEnrolled`,
`NodeApproved`, `NodeRevoked`…) ; Bisocloud les lit pour envoyer les e-mails
aux clients et alimenter la console. Bisonet n'envoie aucun e-mail
(ADR 0001 de Bisonet).

## Lecture

- Flux gRPC `CloudSyncService.WatchEvents`, ouvert par le **worker** vers le
  control Bisonet, en mTLS (identité de service Bisocloud).
- **Une seule instance lit** : verrou de session PostgreSQL
  (`pg_try_advisory_lock`) sur une connexion dédiée, vérifiée toutes les
  15 s ; les autres réessaient toutes les 30 s.
- **Reprise** : le curseur du dernier événement traité est enregistré
  (`bisonet_event_cursors`) et renvoyé à la reconnexion.
- **Au moins une fois** : Bisonet peut relivrer un événement ; un `event_id`
  déjà vu (`bisonet_events_seen`, gardé 30 jours) n'est pas retraité.
- **Traitement** : un `Handler` par type d'événement (`Watcher.Handlers`,
  câblage dans `router/bisonet_wiring.go`). Type sans traitement : noté
  `ignored`. Échec : 5 essais espacés (1 s à 1 min), puis noté `failed` et le
  flux continue ; un événement en échec ne bloque pas les suivants.
- **Reconnexion** : attente croissante de 1 s à 1 min, avec ±20 % d'aléa ;
  remise à zéro après un événement traité ou un flux resté ouvert 1 min.

## Contrat

Copie du `.proto` de Bisonet dans
`internal/infrastructure/bisonet/proto/bisonet/v2/bisonet.proto`, client Go
généré dans `internal/infrastructure/bisonet/bisonetv2` :

    make bisonet-proto        # recopie depuis ../bisonet et régénère
    make bisonet-proto-check  # échoue si la copie a divergé

## Configuration

| Clé | Variable | Rôle |
|---|---|---|
| `bisonet.endpoint` | `KUBEMANAGER_BISONET_ENDPOINT` | hôte:port du control ; vide : désactivé |
| `bisonet.server_name` | `KUBEMANAGER_BISONET_SERVER_NAME` | nom du certificat du control (défaut : l'hôte) |
| `bisonet.ca_file` | `KUBEMANAGER_BISONET_CA_FILE` | AC du control |
| `bisonet.cert_file`, `bisonet.key_file` | `KUBEMANAGER_BISONET_CERT_FILE`, `…_KEY_FILE` | certificat client de Bisocloud |
| `bisonet.event_types` | `KUBEMANAGER_BISONET_EVENT_TYPES` | filtre, séparé par des virgules ; vide : tous |
| `bisonet.insecure` | `KUBEMANAGER_BISONET_INSECURE` | en clair, développement seulement ; refusé en production |
| `bisonet.renew_dir` | `KUBEMANAGER_BISONET_RENEW_DIR` | dossier inscriptible des certificats renouvelés (`<service>.crt`, `<service>.key`) ; vide : pas de renouvellement automatique |
| `bisonet.platform_cert_file`, `bisonet.platform_key_file` | `KUBEMANAGER_BISONET_PLATFORM_CERT_FILE`, `…_KEY_FILE` | certificat de service du back-office (« bisocloud-ops », `pki.platform_services` du control) ; vides : celui de la console |
| `bisonet.plans.<offre>.relay_bytes_per_second`, `…relay_burst_bytes`, `…relay_tenant_bytes_per_second` | `KUBEMANAGER_BISONET_PLANS` (JSON, toutes les offres) | débit relayé de chaque offre (`free`, `standard`, `premium`), en octets ; absente ou 0 : débit par défaut du relais |
| `bisonet.plans.<offre>.max_public_nodes` | idem | appareils qui peuvent avoir une adresse publique ; toujours 0 pour `free` |

### Certificat de service

Bisonet reconnaît Bisocloud à son certificat client (ADR 0002 §7 de
Bisonet), émis par l'AC émettrice du control :

    bisonet pki issue-service -issuer-cert issuer.crt -issuer-key issuer.key \
        -name bisocloud -trust-domain <pki.trust_domain du control> -days 90 -out .

- Sur la machine qui garde `issuer.key` (le control) ; produit
  `bisocloud.crt` (certificat puis AC émettrice) et `bisocloud.key` (0600).
- `cert_file` = `bisocloud.crt`, `key_file` = `bisocloud.key` ; `ca_file`
  = l'AC qui a signé le certificat **serveur** du control (`tls.cert_file`
  de Bisonet), pas la racine des nœuds.
- 90 jours au plus. Avec `bisonet.renew_dir`, l'API le renouvelle seule
  (`CryptoService.RenewServiceCertificate`, ADR 0014 de Bisonet) : aux deux
  tiers de sa validité, sur une clé ECDSA P-256 neuve dont seule la CSR
  part ; la chaîne rendue est écrite (clé puis chaîne, fichier temporaire
  puis rename, 0600) dans `renew_dir/<service>.{key,crt}`, puis le client
  bascule sans redémarrer (`GetClientCertificate` : vaut pour les
  connexions suivantes ; l'ancien reste accepté 24 h). Un verrou PostgreSQL
  par identité : un seul processus renouvelle ; les autres relisent le
  dossier toutes les 10 minutes et gardent le certificat valide qui finit
  le plus tard (au démarrage aussi). `ALREADY_EXISTS` (déjà renouvelé par
  quelqu'un d'autre) : alerte « possible key theft », jamais redemandé ;
  écriture impossible : alerte, le nouveau sert jusqu'à l'arrêt.
  Sans `renew_dir` : renouveler à la main (même commande), puis redémarrer.
  Le back-office (`bisocloud-ops`) suit le même mécanisme, sous son nom. Un
  certificat compromis se coupe par `pki.revoked_service_serials` côté
  control.
- Le nom (`-name`) doit figurer dans `pki.services` du control
  (`bisocloud` par défaut) et le domaine de confiance être le sien.
- `insecure` ne sert qu'aux tests contre un faux control : le vrai exige
  TLS et l'identité de service.

## Appels pour une personne, langue

Le client (`internal/infrastructure/bisonet`) joint à chaque appel :

- `x-bisonet-acting-user: user:<uuid>` (identifiant interne) et
  `x-bisonet-acting-role: admin | member` quand le contexte vient de
  `bisonet.WithActingUser(ctx, user, role)` ; pour le compte de service de
  l'opérateur Kubernetes, `x-bisonet-acting-user: sa:<uuid>` et
  `x-bisonet-acting-role: operator` (`bisonet.WithActingServiceAccount`,
  ADR 0028). **Obligatoire pour
  `AdminService` et `PolicyEngineService`** (Bisonet refuse sinon) et
  réservé à eux : les appels de la plateforme (`CloudSyncService`, worker)
  n'en portent pas. Bisocloud vérifie la permission de la personne sur
  l'organisation **avant** l'appel ; Bisonet inscrit la personne à son
  audit.
- Le rôle vient des routes d'administration (permission
  `bisonet.policy.update`, voir plus haut) ; `bisonet.RoleFor(rôles IAM…)`
  reste pour un appel hors requête (`admin` pour `roles/owner` et
  `roles/editor`, `member` pour tout autre). Bisonet s'en
  sert seulement pour `autogroup:admin`, propriétaire par défaut des
  étiquettes (ADR 0005 de Bisonet) : sans `admin`, seules les personnes
  citées nommément ou par groupe peuvent poser une étiquette.
- `accept-language` = langue de la requête de la console (`i18n.From`),
  seulement si elle en a une : Bisonet renvoie ses messages d'erreur dans
  cette langue (ADR 0003 de Bisonet), le code gRPC ne change pas.

    ctx = bisonet.WithActingUser(c, userID, bisonet.RoleFor(orgRoles...)) // c : *gin.Context de la requête
    nodes, err := client.Admin.ListNodes(ctx, &bisonetv2.ListNodesRequest{TenantId: org.String()})

## Reste à faire

Huit types ont un `Handler` (`internal/modules/bisonet/service/alerts.go`)
qui passe la main au module `alerts` : `NodePendingApproval` (appareil en
attente), `NodeEnrolled` (appareil approuvé à l'inscription par une personne)
et `ACLPolicyUpdated` (règles d'accès), puis `RoutesAdvertised` (routes de
sous-réseau ou nœud de sortie proposés : e-mail seulement si
`pending_routes` n'est pas vide ou `exit_node_pending` est vrai, au plus un
par appareil et par heure), `NodeKeyExpiring` et `NodeKeyExpired`
(échéance de la clé d'un appareil : 7 jours avant, puis à l'échéance ; date
en UTC dans l'e-mail ; jusqu'à 1 h de retard, Bisonet les publie par son
passage périodique), `NodeOffline` et `NodeOnline` (appareil portant une
étiquette surveillée, réglée par `PUT offline-alerts`, muet depuis le délai
de l'organisation, puis revenu : date du dernier contact et durée sans
nouvelles dans l'e-mail ; Bisonet publie une fois par passage, la limite
d'une minute ne garde que d'un doublon). E-mails signés « Bisonet », catégorie
de préférences `bisonet`, liens vers l'application `mesh` de
`frontend_apps` (sans elle, rien n'est branché). Les autres types restent
`ignored`. Aucune route du reste du
contrat n'est relayée : quarantaine, posture, partages entre
organisations (V2 ou réservés à la plateforme). Les comptes de
service et clés d'organisation ne peuvent pas administrer le réseau (pas de
personne à inscrire au journal de Bisonet).

Offre du réseau (ADR 0013 de Bisonet) : `service.Plans.Apply` pose l'offre
d'une organisation (`GetTenantPlan`, puis `UpdateTenantPlan` qui remplace
l'offre entière ; seuls l'offre, son débit relayé et son nombre d'adresses
publiques changent). Trois offres, `free`, `standard` et `premium` (décision
du 2026-12-12) ; leurs valeurs seront fixées à la fin, quand toutes les
fonctionnalités seront faites : aucune n'est en dur, elles viennent de
`bisonet.plans`. L'offre gratuite n'a jamais d'adresse publique, quelle que
soit la configuration. Appelé par le back-office
(`PUT /admin/organizations/{id}/bisonet/plan`) ; Bisocloud n'a pas encore
d'offre Bisonet à souscrire : à brancher aussi à l'activation du réseau
d'une organisation et à chaque changement d'offre payé.
