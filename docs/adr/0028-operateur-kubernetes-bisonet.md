# ADR 0028 — Accès de l'opérateur Kubernetes au réseau Bisonet

Statut : accepté (2026-12-13). Pendant d'ADR 0020
de Bisonet (opérateur Kubernetes, lot 1 « entrée »).

## Contexte

L'opérateur Kubernetes de Bisonet transforme un Service annoté
`bisonet.io/expose: "true"` en service virtuel Bisonet (ADR 0019 de
Bisonet). Il est servi par deux pods proxy (agents étiquetés `tag:k8s`) que
l'opérateur inscrit et approuve lui-même. Pour cela, il appelle l'API
Bisorun avec la clé (`btr_live_…`, en `X-API-Key`) d'un **compte de
service** :

- créer et révoquer des clés d'inscription ;
- créer, modifier et supprimer des services virtuels ;
- approuver les pods qui les servent ;
- lister et retirer des appareils.

### Ce qui existe (2026-12-13)

- **Routes** : toutes les routes d'administration Bisonet sont réservées à
  une **personne**. Les changements passent par `g.PersonPerm` (permission
  IAM, jamais un jeton délégué). `AdminController.acting` refuse tout
  appelant sans `InternalUserID` : un compte de service reçoit 403 après le
  contrôle IAM.
- **Rôle transmis au control** : `admin` si la personne a
  `bisonet.policy.update`, sinon `member`. Le control ne s'en sert que pour
  `autogroup:admin`.
- **Côté control**, déjà en place :
  - `sa:<uuid>` est accepté comme auteur ;
  - un `sa:` ne possède une étiquette que s'il est cité dans `tagOwners`
    (`autogroup:admin` ne le couvre pas) ;
  - il ne peut pas confirmer un check SSH.

  Le control garde aussi l'auteur des objets : `created_by` des clés et
  des services, `pre_auth_key_id` des appareils.
- **Comptes de service** :
  - ils appartiennent à un projet ;
  - leurs clés expirent (1 à 365 jours) ;
  - un rôle peut leur être donné sur l'organisation (principal
    `serviceAccount:<uuid>`).

### Le risque

La demande initiale est de transmettre `admin` pour le compte de service.
Avec ce seul rôle, une clé d'opérateur volée (Secret Kubernetes lu, CI
compromise) pourrait :

- supprimer **tous** les services de l'organisation ;
- révoquer **toutes** les clés et retirer **tous** les appareils ;
- créer des clés pré-approuvées pour les étiquettes qu'elle possède.

Elle ferait donc entrer des machines sans regard humain. Une clé de
machine doit valoir le strict nécessaire, pas les droits d'un
administrateur.

## Décision

### 1. Une permission et un rôle dédiés

- **Permission** `bisonet.k8s.operate`, vérifiée sur l'organisation.
- **Rôle** `roles/bisonet.k8sOperator`, « Opérateur Kubernetes Bisonet ».
  Il ne contient que cette permission et `bisonet.nodes.list`.
- **Hors des rôles de base** : ni propriétaire, ni éditeur, ni
  développeur ne l'héritent. On le donne explicitement à un compte de
  service.

### 2. Un compte de service seulement

- Les routes ci-dessous acceptent **soit** une personne, comme
  aujourd'hui, **soit** un compte de service qui a `bisonet.k8s.operate`.
- Une personne ne gagne rien à avoir cette permission : pour elle, la
  route demande sa permission habituelle.
- Un jeton délégué reste refusé.

Nouvelle garde, `PersonOrServiceAccount(personPerm, saPerm)` :

1. Le principal est un compte de service : il doit avoir `saPerm` sur
   l'organisation. Sinon 403 et **arrêt** : le handler ne tourne pas.
2. Sinon, la garde est `PersonPerm(personPerm)`, inchangée.

Elle respecte l'ordre « contrôle des droits, puis action », corrigé le
2026-12-13 : pas de `c.Next()`, un test vérifie que le handler ne tourne
pas après un refus (comme `TestAccess_ComposedGuardStopsHandler`).

`acting` accepte alors un compte de service. Il transmet au control
`x-bisonet-acting-user: sa:<uuid>` et un rôle **`operator`**, pas `admin`
(voir § 4).

### 3. Surface ouverte au compte de service

| Route | Personne (inchangé) | Compte de service | Limites côté API (défense en profondeur) |
|---|---|---|---|
| `POST keys` | `bisonet.keys.manage` | `bisonet.k8s.operate` | `tags` obligatoires ; durée ≤ **1 h** |
| `DELETE keys/{key}` | `bisonet.keys.manage` | `bisonet.k8s.operate` | — |
| `GET services` | `bisonet.nodes.list` | `bisonet.nodes.list` | — |
| `POST services`, `PUT`/`DELETE services/{service}` | `bisonet.policy.update` | `bisonet.k8s.operate` | description `bisonet-operator: <cluster>/<espace>/<service>` imposée à la création |
| `PUT services/{service}/hosts/{node}` | `bisonet.policy.update` | `bisonet.k8s.operate` | approbation seulement (le retrait reste aux personnes) |
| `GET nodes?tag=…` | `bisonet.nodes.list` | `bisonet.nodes.list` | — |
| `DELETE nodes/{node}` | `bisonet.nodes.manage` | `bisonet.k8s.operate` | — |

Tout le reste reste réservé aux personnes : règles d'accès, DNS, journal,
étiquettes, routes, relais, SSH, connexion d'un appareil.

### 4. Le compte de service ne touche que ce qu'il a créé (côté control)

C'est la vraie barrière, et seul le control peut la tenir : il connaît
l'auteur de chaque objet. Avec le rôle `operator`, pour un auteur `sa:` :

- **clés** : il ne révoque que les clés qu'il a créées (`created_by`), et
  leurs étiquettes doivent lui appartenir (`tagOwners`, déjà en place) ;
- **services** : il ne modifie ou supprime que les services qu'il a créés ;
- **machines d'un service** : il n'approuve que des appareils inscrits avec
  l'une de ses clés (`pre_auth_key_id`) ;
- **appareils** : il ne retire que ceux-là.

Sans ces règles, une clé d'opérateur reste une clé d'administrateur du
réseau. **À demander à la session Bisonet avant le code de l'API.**

### 5. Traçabilité

- **Journal d'audit Bisorun** : le compte de service et la route (déjà fait
  par la garde).
- **Journal Bisonet** : auteur `sa:<uuid>`. La console l'affiche comme
  « compte de service <nom> » (nom lu dans l'IAM de l'organisation ; à
  défaut, les 8 premiers caractères).
- **Alertes** (ADR 0009) : rien de nouveau dans ce lot. Un suivi possible
  plus tard : alerter les propriétaires quand un compte de service supprime
  un service.

### 6. Hygiène de la clé

- **Clé du compte de service** : la console conseille 90 jours et un Secret
  Kubernetes dédié (`existingSecret`, clé `api-key`). La rotation se fait
  en créant une nouvelle clé, en mettant le Secret à jour, puis en
  supprimant l'ancienne.
- **Clés d'inscription des pods** :
  - durée de 1 h au plus, étiquetées `tag:k8s`, réutilisables ;
  - elles ne servent qu'à la première inscription d'un pod : nouveau
    service, ou pod qui a perdu son Secret ;
  - l'opérateur en crée une seulement quand des pods ne sont pas encore
    inscrits, la renouvelle quand il lui reste moins de 30 minutes et
    retire l'ancienne ;
  - **pas** `ephemeral` : un pod garde son identité dans un Secret pour
    rester le même appareil après un redémarrage, alors qu'un appareil
    éphémère disparaît une fois hors ligne (réponse de Bisonet,
    2026-12-13).

### 7. Console

- **Page Kubernetes** (sous Services), avec les étapes :
  1. créer le compte de service et sa clé ;
  2. lui donner le rôle « Opérateur Kubernetes Bisonet » sur
     l'organisation ;
  3. citer `sa:<uuid>` dans `tagOwners` pour `tag:k8s` ;
  4. ajouter une règle vers `svc:<nom>` ;
  5. lancer `helm install …` avec le Secret.
- **Liste des services** : badge « Kubernetes » quand la description
  commence par `bisonet-operator:`. Les machines sont les pods.
- **Éditeur de règles** : sélecteur des comptes de service, affichés par
  leur nom, pour écrire `sa:<uuid>` dans `tagOwners`.
- **Journal** : « compte de service <nom> ».

### 8. Copilot

Les routes rouvertes restent **hors Copilot** (`outBisonet`). Questions dans
`TestCopilotFeatureMap` : « installer l'opérateur kubernetes bisonet » et
« exposer un service kubernetes dans bisonet », sans carte d'action.

## Conséquences

- Une clé d'opérateur volée ne peut agir que sur les objets de
  l'opérateur : ses services, ses clés, ses pods. Elle ne peut ni ouvrir
  l'accès (les règles restent aux personnes), ni toucher au reste du
  réseau.
- Le lot dépend d'un changement côté control : le rôle `operator` et les
  limites de création du § 4. Tant qu'il manque, l'API ne transmet pas
  `admin` pour un compte de service : la route renvoie 403.
- UDP : l'opérateur n'expose que TCP (limite notée côté Bisonet).

## Réponses de Bisonet (2026-12-13)

- Rôle `operator` et limites « ce qu'il a créé » (§ 4) : faisables côté
  control. Lister les services et les appareils reste ouvert. Bisonet ne
  le code qu'après l'accord du propriétaire.
- Clés : 1 h suffit, non éphémères. L'opérateur s'aligne : création au
  besoin, renouvellement à 30 minutes de la fin.
- `DELETE services/{service}/hosts/{node}` : inutile pour l'opérateur, qui
  n'utilise que l'approbation et `DELETE nodes/{node}`. Le retrait reste
  aux personnes.
- La description `bisonet-operator: <cluster>/<espace>/<service>` est
  déjà écrite par l'opérateur.

## Validation (2026-12-13)

Validé par le propriétaire en entier :

1. Limites « ce qu'il a créé » tenues par le control : rôle `operator`
   codé côté Bisonet, limité à 9 méthodes (CreatePreAuthKey,
   RevokePreAuthKey, ListServices, CreateService, UpdateService,
   DeleteService, DecideServiceHost, ListNodes, DeleteNode). Un auteur
   `sa:` avec un autre rôle, ou `operator` pour un `user:`, reçoit
   InvalidArgument.
2. Clés d'inscription créées par l'opérateur : 1 h au plus, non éphémères.
3. Retrait d'une machine d'un service réservé aux personnes.

## Mise en œuvre (API)

- `bisonet.k8s.operate` est aussi dans `roles/owner` : le propriétaire
  détient toutes les permissions client (invariant de l'IAM) et doit la
  détenir pour donner `roles/bisonet.k8sOperator`. Elle ne lui ouvre rien :
  pour une personne, `PersonOrServiceAccount` ne regarde que la permission
  habituelle.
- La description `bisonet-operator: …` est exigée à la création **et** à
  la modification, comme le control.
- `GET keys` et `GET nodes/{node}` restent fermés au compte de service :
  le control ne les lui ouvre pas.
- « Kubernetes » reste hors de la documentation publique de l'API (règle
  du jargon) ; seul l'indice de l'outil `list_bisonet_services`, lu par le
  Copilot, le mentionne.
