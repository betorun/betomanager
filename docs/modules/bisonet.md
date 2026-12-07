# Module bisonet : réseau maillé Bisonet

Deux rôles : remettre à la CLI Bisonet un jeton d'inscription, et lire les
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
- 90 jours au plus : le renouveler avant (même commande), puis redémarrer
  l'API et le worker. Un certificat compromis se coupe par
  `pki.revoked_service_serials` côté control.
- Le nom (`-name`) doit figurer dans `pki.services` du control
  (`bisocloud` par défaut) et le domaine de confiance être le sien.
- `insecure` ne sert qu'aux tests contre un faux control : le vrai exige
  TLS et l'identité de service.

## Appels pour une personne, langue

Le client (`internal/infrastructure/bisonet`) joint à chaque appel :

- `x-bisonet-acting-user: user:<uuid>` (identifiant interne) et
  `x-bisonet-acting-role: admin | member` quand le contexte vient de
  `bisonet.WithActingUser(ctx, user, role)`. **Obligatoire pour
  `AdminService` et `PolicyEngineService`** (Bisonet refuse sinon) et
  réservé à eux : les appels de la plateforme (`CloudSyncService`, worker)
  n'en portent pas. Bisocloud vérifie la permission de la personne sur
  l'organisation **avant** l'appel ; Bisonet inscrit la personne à son
  audit.
- Le rôle vient de `bisonet.RoleFor(rôles IAM…)` : `admin` pour
  `roles/owner` et `roles/editor`, `member` pour tout autre. Bisonet s'en
  sert seulement pour `autogroup:admin`, propriétaire par défaut des
  étiquettes (ADR 0005 de Bisonet) : sans `admin`, seules les personnes
  citées nommément ou par groupe peuvent poser une étiquette.
- `accept-language` = langue de la requête de la console (`i18n.From`),
  seulement si elle en a une : Bisonet renvoie ses messages d'erreur dans
  cette langue (ADR 0003 de Bisonet), le code gRPC ne change pas.

    ctx = bisonet.WithActingUser(c, userID, bisonet.RoleFor(orgRoles...)) // c : *gin.Context de la requête
    nodes, err := client.Admin.ListNodes(ctx, &bisonetv2.ListNodesRequest{TenantId: org.String()})

## Reste à faire

Aucun `Handler` n'est encore branché : les événements sont lus, notés
`ignored` et le curseur avance. Les e-mails (module `alerts`) viendront avec
le catalogue des événements de Bisonet (types et contenu de `payload_json`)
et la correspondance tenant → organisation. Aucune route de la console
n'appelle encore `AdminService` (nœuds, clés) : le client est prêt.
