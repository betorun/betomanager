# ADR 0024 — Tâches de fond avec plusieurs instances de l'API

Statut : accepté (à réaliser avant la deuxième instance). Date : 2026-12-05.
Décision du propriétaire : verrou PostgreSQL par tâche (option robuste).

## Contexte

Aujourd'hui, une seule instance de l'API tourne en prod (serveur 1, compose).
Le jour où la charge ou la disponibilité l'exigera, on mettra plusieurs
instances derrière un répartiteur de charge.

**L'authentification est déjà prête pour plusieurs instances**, sans code à
changer (vérifié le 2026-12-05) :

- sessions en base (`auth_sessions` : création, rotation, révocation,
  « déconnecter partout ») ;
- jetons d'accès JWT signés par des clés lues dans le coffre, vérifiables par
  toute instance, sans session collante ; la création des clés de signature
  est déjà sérialisée (`pg_advisory_xact_lock('iam_signing_keys')`) ;
- défis WebAuthn dans Redis (usage unique, 5 min) ;
- caches IAM locaux invalidés entre process par Redis (`iam:invalidate`,
  `startIAMSync`) : un droit retiré l'est partout aussitôt ;
- limite de débit comptée dans Redis (`RateLimitMiddleware`).

Ce qu'il faudra **configurer** (pas coder) : même PostgreSQL, même Redis,
même coffre pour toutes les instances ; le répartiteur transmet
`X-Forwarded-For` et `X-Forwarded-Proto`, et l'API ne fait confiance qu'à lui
comme proxy (sinon limite de débit et audit verraient son adresse).
Keycloak (annuaire derrière le backend) reste à une instance ; plusieurs
instances = configuration de son cache de cluster, sans code Bisorun.

**Le problème est ailleurs : les tâches de fond.** `App.goWith` lance dans
chaque process une vingtaine de boucles périodiques (relevé de
consommation, débit des portefeuilles, renouvellements, purges, sauvegardes,
rattrapage des conteneurs, revue des accès…). Avec N instances, chacune
tournerait N fois : travail en double, e-mails et alertes en double, et
pour certaines des actions extérieures en double (Kubernetes, fournisseurs).

S'y ajoutent quelques **états en mémoire du process** qui servent les
requêtes, pas les boucles : verrous `addonLocks` et `dbLocks`, transferts
`backupTransfers` et `pendingUploads` (`sync.Map`). Avec plusieurs instances,
deux requêtes du même client peuvent arriver sur deux instances différentes.

## Décision

### 1. Un exécuteur de tâches unique : `internal/infrastructure/jobs`

Toute boucle périodique passe par un exécuteur commun :

```go
jobs.Every(ctx, "billing-sample", billingSvc.DefaultSampleEvery, func(ctx context.Context) error { … })
```

À chaque échéance, sur chaque instance :

1. **Connexion dédiée** prise dans le pool (`*sql.Conn`) : un verrou de
   session PostgreSQL appartient à une connexion ; avec le pool partagé,
   le déverrouillage pourrait partir sur une autre connexion.
2. `SELECT pg_try_advisory_lock(hashtextextended('betorun:job:' || $1, 0))`
   (**non bloquant**). Refusé : une autre instance travaille, on passe son
   tour.
3. Sous le verrou, lecture de la ligne de la tâche dans `background_jobs`.
   Si le dernier départ date de moins de l'intervalle (avec 10 % de marge),
   on relâche et on passe : **une autre instance vient de la faire**. Sans
   cette table, le verrou seul n'empêche pas deux passages rapprochés
   (A finit, B arrive une seconde après et recommence).
4. Sinon : `last_started_at = now()`, `holder = <instance>`, exécution,
   puis `last_finished_at`, `last_status`, `last_error`, durée.
5. `pg_advisory_unlock`, connexion rendue au pool.

Une instance qui tombe perd sa connexion : PostgreSQL relâche le verrou
tout seul, la tâche est reprise à l'échéance suivante par une autre.

**Perte de la connexion pendant le travail** : une sentinelle vérifie la
connexion dédiée toutes les 15 s ; si elle est perdue (le verrou avec), le
contexte de la tâche est annulé. Les tâches restent de toute façon
**idempotentes** (point 3), c'est la seconde barrière.

Départs étalés : un décalage aléatoire au démarrage (jusqu'à 10 % de
l'intervalle) évite que toutes les instances se ruent sur la même seconde.

### 2. Table `background_jobs`

```sql
CREATE TABLE background_jobs (
    name             TEXT PRIMARY KEY,
    every_seconds    INTEGER     NOT NULL,
    last_started_at  TIMESTAMPTZ,
    last_finished_at TIMESTAMPTZ,
    last_status      TEXT,        -- ok | failed | cancelled
    last_error       TEXT,        -- message court, jamais de secret
    last_duration_ms INTEGER,
    holder           TEXT,        -- instance (hôte + identifiant de process)
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

Elle sert aussi à la **surveillance** : le back-office liste les tâches
(dernier passage, durée, instance, erreur) ; une tâche sans passage réussi
depuis 3 intervalles déclenche une alerte (Telegram de l'exploitant).

### 3. Ce qui ne passe PAS par l'exécuteur

- **`iam-sync`** : abonnement Redis qui invalide le cache IAM **local** ;
  il doit tourner sur **chaque** instance.
- Les Workflows Temporal : déjà sérialisés par Temporal (identifiants de
  workflow), hors sujet.

### 4. Les barrières existantes restent

L'exécuteur n'enlève rien : les tâches gardent leur idempotence et leurs
verrous propres (défense en profondeur). Inventaire au 2026-12-05 :

| Tâche | Fréquence | Protection actuelle | Risque sans exécuteur |
|---|---|---|---|
| `billing-sample` | 5 min | idempotente : `UNIQUE (meter, resource_id, hour)`, `GREATEST` sur le montant de l'heure | travail en double seulement |
| `billing-wallet` | 5 min | référence unique du débit (`ON CONFLICT DO NOTHING`) + verrou du grand livre par organisation | travail en double seulement |
| `compute-relay` | 2 s | `ClaimPending` (`FOR UPDATE SKIP LOCKED`) | aucun (déjà sûr) |
| `compute-renewals` | 15 min | verrou par organisation sur les commandes | à vérifier au lot |
| `vpc-reconcile` | 2 min | verrou `compute:reconcile` (partie compute) | à vérifier au lot |
| `domain-sales` | 1 min | à vérifier au lot | **commande en double chez le registraire** si non protégée |
| `addon-backups` | nuit | état « en cours » en base, `addonLocks` en mémoire | **deux sauvegardes simultanées** du même service |
| `workload-recovery` | 1 min | aucune | alertes d'incident en double |
| `cluster-health` | 1 min | aucune | alertes en double |
| `project-purge` | — | à vérifier au lot | suppressions Kubernetes concurrentes |
| `billing-purge` | 1 h | à vérifier au lot | travail en double |
| `database-archives-expiry` | — | à vérifier au lot | travail en double |
| `disk-usage` | 1 h | clé `(namespace, pvc)` | alertes en double |
| `egress-sweep` | 5 min | à vérifier au lot | travail en double |
| `addon-waitlist` | — | à vérifier au lot | **e-mails « Me prévenir » en double** |
| `access-reviews` | — | à vérifier au lot | relances en double |
| `platform-roles` | — | à vérifier au lot | suspensions et e-mails en double |

« À vérifier au lot » : le lot de réalisation relit chaque tâche, écrit sa
protection dans ce tableau et ajoute ce qui manque (référence unique, état
réclamé en base).

### 5. États en mémoire des requêtes

- `addonLocks`, `dbLocks` (une opération à la fois par service ou base) :
  remplacés par `pg_advisory_xact_lock` dans la transaction qui réclame
  l'opération, ou par un état réclamé en base (`status = 'running'` posé par
  un `UPDATE … WHERE status = 'idle'`).
- `backupTransfers`, `pendingUploads` (transferts en plusieurs requêtes) :
  état en Redis avec durée de vie, comme les défis WebAuthn, pour qu'une
  requête suivante puisse arriver sur une autre instance.
- `sessionUsers`, `internalIDs`, `clusterOf` : simples caches de valeurs qui
  ne changent pas (ou fraîcheur 5 min sans enjeu de droit) : inchangés.

## Options écartées

- **Une seule instance « tâches » désignée par un réglage** : simple, mais
  pas de reprise automatique si elle tombe, et une erreur de configuration
  (zéro ou deux instances désignées) passe inaperçue.
- **Verrou Redis** (SETNX ou Redlock) : Redis n'est pas la source de vérité
  et ne persiste pas ; PostgreSQL l'est déjà et relâche le verrou à la
  perte de connexion.
- **Leadership longue durée** (une instance garde le verrou de chaque tâche
  tant qu'elle vit) : une connexion occupée en permanence par tâche (une
  vingtaine), et une tâche bloquée bloque son leader sans que les autres
  reprennent. Le verrou par passage coûte une connexion le temps du travail
  seulement.
- **Un seul verrou global pour toutes les tâches** : une tâche lente
  retarderait toutes les autres.

## Points d'attention

- **PgBouncer en mode transaction** casserait les verrous de session : si
  un jour un pooler est ajouté, l'exécuteur passe par une connexion directe
  ou un pool en mode session.
- **Pool de connexions** : chaque tâche en cours occupe une connexion de
  plus ; prévoir la taille du pool (nombre de tâches simultanées max + marge).
- **Horloges** : la comparaison « moins d'un intervalle » utilise `now()` de
  PostgreSQL, jamais l'horloge des instances.
- **Arrêt propre** : à l'arrêt d'une instance, le contexte annule la tâche en
  cours ; le verrou est relâché et `last_status = cancelled`.

## Réalisation (un lot, avant la deuxième instance)

1. Paquet `jobs` (exécuteur, sentinelle, décalage), migration
   `background_jobs`.
2. Toutes les boucles de `goWith` sauf `iam-sync` passent par `jobs.Every`.
3. Relecture de chaque tâche, tableau du point 4 complété, protections
   manquantes ajoutées (`domain-sales`, `addon-backups`, `addon-waitlist`
   en priorité).
4. États en mémoire du point 5.
5. Back-office : liste des tâches ; alerte « tâche en retard ».
6. Essais :
   - e2e sur une vraie base : deux exécuteurs sur la même tâche, une seule
     exécution par intervalle ; process tué pendant le travail, reprise par
     l'autre à l'échéance suivante ; connexion coupée, contexte annulé ;
   - essai local de deux instances de l'API derrière un répartiteur
     (Caddy) : connexion, rafraîchissement, révocation, passkey commencée
     sur l'une et finie sur l'autre, droit retiré visible partout, tâches
     non doublées.
