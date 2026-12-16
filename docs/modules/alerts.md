# Module `alerts`

> Alertes email minimales aux propriétaires et éditeurs d'un projet : conteneur en incident (crash en boucle, mémoire, image, configuration, éviction, arrêt, tâche planifiée échouée) et build échoué. Textes fixes FR/EN, fréquence limitée, jamais le message brut du cluster ni un extrait de journal. Décision : [ADR 0009](../adr/0009-alertes-email.md).

## Modèle

Le cœur est un `Notifier` appelé par d'autres modules, et un `Store` en base. Les routes HTTP du module servent aux préférences, au désabonnement et aux webhooks (voir plus bas).

- **Table** `alert_deliveries (subject_id, kind, sent_at)`, clé primaire `(subject_id, kind)` (migration 000024). Une ligne par sujet et par type d'alerte ; elle sert uniquement à limiter la fréquence, y compris entre plusieurs instances de l'API et après un redémarrage.
- **Types** (`kind`) :
  - `workload.incident` : sujet = le conteneur, au plus une alerte toutes les **6 h** (`WorkloadEvery`) ;
  - `build.failed` : sujet = **le projet** (pas le build), au plus une alerte par **heure** (`BuildEvery`).
- **Réservation atomique** (`Store.Claim`) : `INSERT … ON CONFLICT (subject_id, kind) DO UPDATE SET sent_at = now() WHERE sent_at < now() - période RETURNING`. Une ligne renvoyée = envoi réservé ; sinon l'alerte est abandonnée.
- **Destinataires** (`Store.Recipients`) : personnes ayant le rôle `roles/owner` ou `roles/editor` sur `projects/<id>` (table `iam_bindings`), directement ou par un groupe (`iam_group_members`), liaison en cours de validité, comptes actifs et non supprimés, dédoublonnées et triées par email, **20 au plus** (`maxRecipients`).

## Déclencheurs

| Appelant | Méthode | Statuts signalés |
|---|---|---|
| `clusters` (serveur, événement de pod, au passage dans le statut) | `WorkloadIncident` | `CRASHLOOP`, `OOM_KILLED`, `IMAGE_PULL_FAILED`, `CONFIG_ERROR`, `EVICTED`, `FAILED` |
| `workloads/service.Recoverer` (worker, chaque minute) | `WorkloadIncident` | `RUN_FAILED` (dernière exécution d'un cron en échec) |
| `builds/activities.Finish` (worker) | `BuildFailed` | `BUILD_FAILED`, `TIMEOUT`, `DISK_LIMIT`, `NO_BUILD_PLAN`, `GIT_ACCESS_LOST`, `INTERNAL` |

Tout autre statut est ignoré sans bruit, notamment `SUPERSEDED` et `TOO_MANY_BUILDS` côté build (rien à faire pour le client). Le `Recoverer` remet aussi un conteneur à `RUNNING` (phase `RECOVERED`) après 2 min de stabilité, mais ce retour à la normale n'envoie **aucun** email.

## Déroulé d'un envoi

1. L'appelant invoque le `Notifier` ; un `Notifier` nil (alertes désactivées) ne fait rien.
2. L'envoi part en arrière-plan (goroutine), avec un contexte détaché de la requête et un délai de **30 s** (`sendTimeout`). En test, `Sync: true` l'exécute dans l'appel.
3. `Claim` réserve l'envoi ; puis lecture des destinataires et du nom du projet.
4. Pour chaque destinataire : rendu texte + HTML (gabarit à la couleur de la console), envoi SMTP. Un échec est journalisé (`alert email failed`) et n'interrompt pas les autres envois.

Contenu : titre, salutation (nom complet, sinon partie locale de l'email), corps fixe reprenant le **nom du projet** et le **nom du conteneur**, bouton vers `<frontend.url>/workloads/<id>` ou `<frontend.url>/builds/<id>`, mention « vous recevez cet email parce que vous êtes propriétaire ou éditeur ». Les noms sont insérés par `text/template` puis échappés par `html/template` dans la version HTML.

Langue : celle enregistrée sur le compte du destinataire (`users.locale`, mise à jour par la console à chaque changement de langue) ; à défaut celle du contexte (`i18n.From(ctx)`), anglais si `EN`, français sinon.

## Préférences, désabonnement

- **Catégories** coupables par personne : `containers` (incidents de conteneur), `builds`, `disk`, `api_keys` (`categoryOf`). Table `alert_mutes (user_id, category)` (migration 000049). Les e-mails de sécurité du compte, de changement d'accès et de facturation ne se coupent pas.
- **Routes** : `GET`/`PATCH /identity/me/preferences` (`{locale, alerts: {catégorie: bool}}`) ; `POST /alerts/unsubscribe` (public, jeton en paramètre ou dans le corps).
- **Lien de désabonnement** dans chaque alerte d'une catégorie : jeton HMAC-SHA256 (clé dérivée du poivre des clés API, 16 octets) sur `<user>.<catégorie>`, sans expiration. Pied de l'e-mail vers la page console `/unsubscribe?token=…` ; en-têtes `List-Unsubscribe` + `List-Unsubscribe-Post: List-Unsubscribe=One-Click` vers `<builds.public_api_url>/alerts/unsubscribe?token=…` (RFC 8058, un clic dans le client de messagerie).
- Le filtre `Store.Muted` s'applique après la réservation : une personne qui a tout coupé ne débloque pas l'envoi pour les autres.

## Webhooks (Slack, Telegram, WhatsApp, Discord, Mattermost, e-mail, JSON signé)

- Table `alert_webhooks` (migration 000050), **5 par projet** au plus. L'adresse est chiffrée (`auth.Sealer`, clé `iam.sts_key_encryption_key`) ; seul un indice (`hooks.slack.com/…/abcd`) est rendu.
- **Routes** : `GET /projects/:id/alert-webhooks` (lecture du projet), `POST`, `POST /:webhookID/test`, `DELETE /:webhookID` (modification du projet).
- **Slack** : `{"text": "*titre*\ntexte\n<lien|projet>"}`, caractères `& < >` échappés.
- **JSON** : `{type, project_id, project, subject_id, title, text, link, sent_at}` ; en-têtes `X-Betorun-Timestamp` et `X-Betorun-Signature: sha256=<hmac(timestamp + "." + corps)>` avec le secret `whsec_…` montré une seule fois à la création.
- **Sécurité** : `https` seulement, pas d'identifiants dans l'adresse ; le client HTTP refuse à la connexion les adresses privées, de bouclage, locales, CGNAT et multicast (y compris après résolution DNS), ne suit pas les redirections, délai de 10 s. Dernier statut et date d'envoi gardés pour la console.
- Les webhooks reçoivent toutes les alertes du projet (pas de préférence par catégorie), dans la langue choisie à la création.
- **Discord** (migration 000107) : adresse `https://discord.com/api/webhooks/…` vérifiée à l'ajout ; corps `{"embeds": [{title, description, url, color}], "allowed_mentions": {"parse": []}}` (aucune mention possible, même `@everyone` dans un nom d'appareil).
- **Mattermost** : webhook entrant `https://<serveur>/hooks/<id>` (serveur joignable depuis Internet) ; corps `{"text": "#### titre\ntexte\n[projet](lien)"}`, texte échappé (ni lien, ni mention, ni mise en forme venus d'un nom choisi par le client).
- **WhatsApp** (ADR 0029 de Bisonet, lot 5) : le **compte WhatsApp Business du client** (API Cloud de Meta). Champs : `phone_number_id`, `access_token` (jeton d'utilisateur système conseillé : il n'expire pas), `to` (numéro avec indicatif, normalisé en `+…`), `template` (modèle approuvé), `language` (vide : langue de la console), `variables` (0 à 3).
  - À l'ajout, `GET https://graph.facebook.com/v25.0/<phone_number_id>?fields=display_phone_number,verified_name` vérifie numéro et jeton ; libellé `WhatsApp · <nom vérifié> → …<4 derniers chiffres>`. Le jeton est chiffré à part (comme le secret du JSON) et jamais rendu.
  - Envoi : `POST …/<phone_number_id>/messages`, `Authorization: Bearer`, message de modèle (`type: template`). Variables du corps : 1 = « titre : texte lien » ; 2 = titre, puis « texte lien » ; 3 = titre, texte, lien ; 0 = modèle sans variable (ex. `hello_world`). Retours à la ligne, tabulations et suites d'espaces remplacés par un espace (Meta les refuse), textes coupés.
  - État : `ok`, ou `HTTP <code> (<code Meta>)`, par ex. `HTTP 404 (132001)` modèle inconnu dans cette langue, `HTTP 400 (132000)` nombre de variables différent du modèle, `HTTP 401 (190)` jeton expiré.
  - Meta facture les conversations au client ; Bisorun n'envoie rien en son nom.

### Webhooks d'une organisation (alertes Bisonet)

ADR 0029 de Bisonet, lot 4. Un webhook appartient à un projet **ou** à une organisation (contrainte `alert_webhooks_scope`, migration 000107).

- **Routes** : `GET /organizations/:id/bisonet/alert-webhooks` (`bisonet.policy.get`, outil du Copilot `list_bisonet_alert_webhooks`), `POST`, `POST /telegram/chats`, `PUT /:webhookID/events`, `POST /:webhookID/test`, `DELETE /:webhookID` (`bisonet.policy.update`, par la personne seulement : hors Copilot).
- Sortes : Slack, Telegram, WhatsApp, Discord, Mattermost, JSON signé ; pas d'« email » (les propriétaires et éditeurs reçoivent déjà les e-mails). **5 par organisation**.
- **Alertes au choix** (`events`) : `node_pending`, `node_enrolled`, `node_offline` (et le retour), `routes_pending`, `key_expiry`, `acl_updated`. Par défaut : toutes sauf `node_enrolled`. Liste vide : webhook en pause.
- **Envoi** : dans `deliverBisonet`, juste après la réservation de l'e-mail (mêmes limites d'envoi), même si chaque personne a coupé la catégorie `bisonet`.
- **JSON signé** d'organisation : `{type (bisonet.node_offline…), id, organization_id, organization, device_id, device, title, text, link, sent_at}`, mêmes en-têtes de signature ; `id` est le même pour tous les webhooks d'une alerte (dédoublonnage chez le destinataire).

## Accès et clés API

Hors des alertes de projet ci-dessus (même `Notifier`, même gabarit) :

- **Nouvelle clé API d'un compte de service** (`APIKeyCreated`, type `iam.api_key_created`, sujet = la clé) : aux propriétaires et éditeurs du projet ; nom de la clé, compte, auteur (adresse e-mail), date d'expiration ; lien `/service-accounts`. Appelé par `iam.ServiceAccountService.OnKeyCreated` (pas pour les clés des agents de cluster).
- **Accès d'une personne** (`AccessChanged`) : à la personne concernée, à chaque changement de sa policy IAM sur un **projet** ou une **organisation** (pas les sous-ressources) : accès accordé, rôle modifié (rôles affichés, titres traduits), accès retiré. Calculé dans `iam.PolicyService.Set` (personnes `user:` seulement ; l'auteur du changement n'est pas prévenu). Sans limite de fréquence.
- **Groupes** (`GroupMembershipChanged`) : ajout à un groupe (une fois : un ré-ajout ne renvoie rien) ou retrait.
- Non couverts : l'ancien chemin RBAC (`/rbac/assign-role`, `DELETE /rbac/:projectID/members/:userID`) et la création d'un projet (l'auteur devient propriétaire).

Les valeurs saisies par les clients (nom de clé, titre d'un rôle personnalisé, auteur) sont insérées sans accolades (`plainValue`) : pas d'injection de modèle.

## Configuration

Le `Notifier` est construit par `alertNotifier()` ([alerts_wiring.go](../../internal/infrastructure/router/alerts_wiring.go)) à trois endroits : contrôleur des clusters (serveur), activités de build et `Recoverer` (worker). Il vaut nil, avec un avertissement au démarrage, si :

- `mail.enabled` est faux, ou la configuration SMTP est invalide (`mail.smtp_host`, `mail.smtp_port`, `mail.smtp_user`, `mail.smtp_password`, `mail.from_email`, `mail.from_name`) ;
- `frontend.url` est vide (liens impossibles).

Aucun réglage propre aux alertes (périodes, nombre de destinataires) : ce sont des constantes du code.

## Pièges

- **Désabonnement par catégorie et par personne**, pour tous ses projets à la fois (pas par projet).
- **Destinataires** : propriétaires et éditeurs du projet, directs ou membres d'un groupe lié au projet ; une liaison expirée (condition) est ignorée ; dédoublonnés par email, 20 au plus. Les rôles hérités de l'organisation ne sont pas lus.
- **Build : limitation par projet**. Deux conteneurs qui échouent leur build dans l'heure ne produisent qu'une alerte, qui pointe vers le premier build.
- **Réservation avant envoi** : si le SMTP échoue après `Claim`, la période est consommée ; l'alerte n'est pas renvoyée avant 6 h (ou 1 h).
- **Langue** : un compte qui n'a jamais ouvert la console depuis l'ajout de `users.locale` n'a pas de langue : l'e-mail suit alors le contexte (souvent le français).
- **Jamais de message brut** : ne pas ajouter au texte le message du pod, la raison Kubernetes ou un extrait de journal (chemins, variables, secrets possibles).
- Une erreur de lecture (`Claim`, destinataires, nom du projet) est seulement journalisée : l'alerte est perdue, l'appelant n'en sait rien.

## Fichiers clés

- [alerts.go](../../internal/modules/alerts/alerts.go) — `Notifier`, types, périodes, textes FR/EN, gabarits.
- [store.go](../../internal/modules/alerts/store.go) — réservation atomique, destinataires, nom du projet.
- [preferences.go](../../internal/modules/alerts/preferences.go) — catégories, préférences, jetons de désabonnement.
- [webhooks.go](../../internal/modules/alerts/webhooks.go) — webhooks, signature, garde contre les adresses privées.
- [controller.go](../../internal/modules/alerts/controller.go) — routes HTTP.
- [alerts_wiring.go](../../internal/infrastructure/router/alerts_wiring.go) — construction et conditions d'activation.
- [clusters/service.go](../../internal/modules/clusters/service.go), [workloads/service/recover.go](../../internal/modules/workloads/service/recover.go), [builds/activities/activities.go](../../internal/modules/builds/activities/activities.go) — appelants.
- [000024_alert_deliveries.up.sql](../../migrations/000024_alert_deliveries.up.sql) — table de limitation.
