# ADR 0021 — IAM de l'exploitant : personnel, rôles fins, garde-fous, fondations pour tous les services

Statut : proposé (2026-12-02). Complète [iam.md](../architecture/iam.md) (§5 permissions, §10 accès du staff) et [ADR 0017](0017-acces-assistance.md).

## Contexte

Bisorun vise à devenir un très grand cloud : aujourd'hui conteneurs, sites, bases, VPS, réseau privé, stockage objet ; demain une offre Mail, une plateforme LLM, des clouds privés et souverains, puis beaucoup d'autres services. Chaque service aura des clients **et** des équipes qui l'exploitent. L'IAM doit tenir cette croissance sans refonte : ce qu'on fige ici est la base de tout le reste.

Le moteur est déjà au bon niveau pour les clients : hiérarchie organisation → projet, liaisons avec expiration, rôles personnalisés, politiques de refus, MFA et step-up, journal d'audit, accès du personnel visible par le client.

Côté **exploitant** (l'équipe Bisorun), en revanche, quatre défauts empêcheraient de grandir :

1. **Une racine plate.** `platform` est une ressource unique. On ne peut pas limiter une équipe à une région, à un cluster ou à un cloud privé.
2. **Un faux service.** Les permissions du personnel s'appellent `platform.*`, alors que la règle du catalogue est `<service>.<ressource>.<verbe>` (iam.md §5). Avec vingt services, `platform.*` deviendrait un fourre-tout sans propriétaire.
3. **Des permissions trop larges.** Une même permission couvre des gestes de gravité très différente :

| Permission actuelle | Ce qu'elle autorise aujourd'hui |
|---|---|
| `platform.compute.manage` | Limites VPS, rapprochement, déblocage SMTP, suspension pour abus, **résiliation** et rattachement d'un VPS client, courriels du fournisseur |
| `platform.clusters.manage` | Registre des clusters, **dépôt d'un kubeconfig**, contrôle de santé, régions, table pays → région, IP de sortie |
| `platform.billingAccounts.update` | Paiement reçu, **crédit offert**, ajustement, postpayé, facturation active, changement de plan |
| `platform.projects.setLimits` | Limites d'un projet, d'une organisation, modules complémentaires, levée d'une dérogation |

4. **Des personnes gérées en configuration.** Deux rôles (`roles/platform.admin`, `roles/platform.support`), attribués par listes d'e-mails. `platform.admin` a tout. Personne ne se crée depuis le back-office.

Les permissions du personnel ne sont jamais exposées aux clients (`PlatformOnly`) : **les renommer maintenant ne casse rien**. Après cet ADR, elles sont figées comme celles des clients.

## Décisions de l'utilisateur (2026-12-01)

1. Un « opérateur » est **une personne de l'équipe** qui exploite la plateforme. L'agent IA Opérateur ([ADR 0016](0016-operateur-back-office.md)) agit avec les droits de la personne qui l'utilise, jamais plus.
2. **Socle en configuration, le reste dans le back-office.**
3. **Rôles prédéfinis et rôles sur mesure.**
4. **Quatre garde-fous** : élévation temporaire, validation à deux, MFA obligatoire, revue périodique.
5. (2026-12-02) Les fondations doivent tenir l'arrivée de **nombreux services** (Mail, LLM, clouds privés…) sans refonte.

## Décision

### 1. Deux plans, un seul moteur

| | Plan client | Plan exploitant |
|---|---|---|
| Qui | Clients, leurs comptes de service | Personnel Bisorun, ses automates, plus tard les opérateurs d'un cloud privé |
| Racine | `organizations/{o}` → `projects/{p}` → ressources | `platform` → zones d'exploitation (§2) |
| Permissions | `<service>.<ressource>.<verbe>` | **Même format**, marquées `Plane: operator` |
| Décision | `iam.Check` | `iam.Check`, mêmes caches, même audit |

**Étanchéité** :
- une permission `operator` ne peut figurer dans aucun rôle client, ni prédéfini ni personnalisé ;
- une permission client ne peut pas figurer dans un rôle exploitant ;
- un test de la CI vérifie les deux sens.

Le personnel n'a **aucun droit** sur les ressources d'un client. Agir chez un client passe toujours par l'accès d'assistance (ADR 0017).

### 2. La hiérarchie de l'exploitant

```
platform
├── platform/regions/{code}                       région publique (code du catalogue, ADR 0018)
│   └── platform/clusters/{clusterID}             un cluster (parent : sa région)
└── platform/privateClouds/{id}                   cloud privé ou souverain
    └── platform/privateClouds/{id}/regions/{code}
        └── platform/clusters/{clusterID}         un cluster du cloud privé
```

- **Noms stables.** Une région est nommée par son code définitif du catalogue (ADR 0018). Un cluster est nommé `platform/clusters/{clusterID}` (identifiant logique, celui du watcher), **quelle que soit sa région** : son parent est lu au moment de la décision, comme l'organisation d'un projet. Changer la région d'un cluster ne renomme donc ni ses liaisons ni son journal. Un cluster sans région, ou inconnu, se rattache à `platform`.
- **Grammaire fermée.** Seules ces cinq formes sont valides ; tout autre nom sous `platform/` est refusé.

- **L'héritage descend.** Un rôle posé sur `platform` vaut partout. Posé sur `platform/regions/dkr`, il ne vaut que pour Dakar et ses clusters. Une équipe d'astreinte peut donc être cantonnée à une région.
- **Le service n'est pas un niveau de la hiérarchie : il est porté par le rôle.** Un rôle `roles/llm.operator` ne contient que des permissions `llm.*`. Une équipe « LLM à Dakar » reçoit donc `roles/llm.operator` sur `platform/regions/dkr`. On évite ainsi de croiser régions et services en arborescence, ce qui exploserait.
- **Frontière des clouds privés.** L'héritage depuis `platform` **s'arrête** à `platform/privateClouds/{id}`. Le personnel Bisorun n'y a aucun droit par défaut. Seuls y agissent :
  - les personnes qui y ont reçu une liaison explicite ;
  - et, selon le contrat, avec l'accord du propriétaire du cloud privé, par le même mécanisme que l'accès d'assistance.

  Un cloud privé peut aussi avoir ses **propres opérateurs** (personnel du client ou d'un partenaire), qui n'ont rien hors de ce cloud.
- Les ressources de l'exploitant (cluster, offre, file de tickets d'une région…) se rattachent à leur nœud. Une ressource sans région se rattache à `platform`.

**Mise en œuvre (lot 2).**
- `internal/iam/operator_names.go` : noms et grammaire ; `Engine.Ancestry` calcule l'ascendance de l'exploitant. Le parent d'un cluster vient du store (`ClusterParent` : la colonne `clusters.region`), en cache pour la durée des décisions (5 s). Un parent illisible ou une panne fait **refuser** : on ne retombe jamais sur `platform`, ce qui ouvrirait la frontière d'un cloud privé.
- Un rôle de l'exploitant n'agit que sur une ressource de l'exploitant, un rôle client que sur une ressource client ; un rôle sur mesure de client ne se pose pas sous `platform`. Les politiques de refus des clients ne s'appliquent pas au plan exploitant, et l'API des policies ne l'expose pas (le lot 3 l'ouvre au personnel).
- Chaque route vise la ressource la plus précise :

| Route | Ressource vérifiée |
|---|---|
| `GET/PATCH/DELETE /admin/clusters/{id}`, kubeconfig, bootstrap, check, nodes, agent, IP de sortie | `platform/clusters/{id}` |
| `PATCH /admin/clusters/{id}` qui change la région | `platform` : déplacer un cluster change qui le gouverne |
| `POST /admin/clusters` | `platform/regions/{region du corps}`, `platform` sans région |
| `PUT /admin/regions/{code}` | `platform/regions/{code}` |
| Listes, cluster par défaut, création et retrait d'une région, pays → région, clés d'agent | `platform` |

  Toutes les liaisons actuelles étant sur `platform`, rien ne change pour l'équipe. Les listes filtrées par portée (une personne cantonnée à Dakar ne voit que Dakar) viennent avec le lot 3, quand on peut poser une liaison sous `platform`.

### 3. Chaque service déclare son IAM : le manifeste

Un service n'ajoute pas ses permissions à la main dans un fichier central : il **déclare un manifeste IAM**, que le catalogue agrège au démarrage. Un manifeste contient :

- **ses permissions**, clientes et exploitant, chacune avec ses attributs (§4) ;
- **ses rôles prédéfinis** : au minimum `roles/<svc>.viewer`, `roles/<svc>.editor`, `roles/<svc>.admin` côté client, et `roles/<svc>.operatorViewer`, `roles/<svc>.operator`, `roles/<svc>.operatorAdmin` côté exploitant ;
- **la décision Copilot/Opérateur** de chacune de ses routes (`TestCopilotFeatureMap`).

La CI refuse un service si :

- une route n'a pas de permission, ou une permission n'appartient à aucun manifeste ;
- une permission n'a pas tous ses attributs ;
- une permission `operator` n'est couverte par aucun rôle exploitant, ou une permission client par aucun rôle client ;
- un rôle mélange les deux plans, ou une famille `<service>.<ressource>` existe dans les deux plans ;
- une route `/admin` demande une permission client, une route client une permission exploitant, ou une route utilise un nom déprécié ;
- une permission publiée a été renommée ou retirée au lieu d'être dépréciée.

**Emplacement.** Le manifeste vit dans le paquet `internal/iam`, un fichier par service (`internal/iam/<svc>_permissions.go`), et non dans le module du service : le catalogue reste compilé en un seul endroit, sans dépendance du paquet `iam` vers les modules. Au lot 1, les permissions exploitant sont réunies dans `internal/iam/operator_permissions.go` ; elles en sortent service par service quand chacun reçoit ses rôles (lot 2). Les tests sont `internal/iam/operator_permissions_test.go` et `internal/infrastructure/router/iam_planes_test.go`.

Ajouter Mail, LLM ou n'importe quel service revient donc à écrire son manifeste. Le reste suit automatiquement : catalogue, documentation, écrans d'attribution, tests, refus à la revue.

### 4. Les attributs d'une permission

| Attribut | Valeurs | Effet |
|---|---|---|
| `Service` | `compute`, `billing`, `mail`, `llm`… | Propriétaire, regroupement dans l'UI |
| `Plane` | `customer`, `operator` | Étanchéité (§1) |
| `Sensitive` | oui / non | MFA de moins de 10 min (step-up, existant) |
| `Guard` | `none`, `elevation`, `approval`, `approvalAbove(seuil)` | Élévation temporaire, validation à deux (§7) |
| `DataAccess` | `none`, `metadata`, `content` | `content` = lit ou modifie des **données d'un client** (message, fichier, invite LLM, corps d'e-mail, base) |
| `Reversible` | oui / non | Affiché avant le geste ; un geste irréversible est au moins `Sensitive` |
| `CustomRoles` | oui / non | Autorisée dans un rôle sur mesure |

**Règle de données.** Une permission exploitant `DataAccess: content` exige **toujours** :
- un motif ;
- une entrée dans le journal **du client** (`Access.Staff`, existant) ;
- au moins `Guard: elevation`.

L'attribut l'impose. Ce n'est plus le câblage de chaque route qui doit y penser. Pour la plateforme LLM, lire l'invite d'un client sera donc impossible sans motif, sans élévation et sans trace chez lui, quel que soit le développeur qui écrit la route.

### 5. Les permissions de l'exploitant, renommées par service

Les permissions `platform.*` sont renommées dans le service qui les possède. L'ancien nom est resté un alias pendant la migration ; les alias sont retirés depuis le 2026-12-02 (§11, étape 5). Le tableau ci-dessous garde la correspondance pour l'historique.

Colonnes : **S** sensible ; **G** garde-fou (`É` élévation, `2` validation à deux, `2>` au-delà d'un seuil) ; **D** accès aux données (`c` contenu).

**Clusters, régions, réseau**

| Permission | Ancien nom | S | G | D |
|---|---|---|---|---|
| `clusters.clusters.list`, `.get`, `.check` (relevé de santé) | `platform.clusters.list` | | | |
| `clusters.clusters.create`, `.update`, `.delete` | `platform.clusters.manage` | oui | É | |
| `clusters.clusters.setCredentials` (kubeconfig) | `platform.clusters.manage` | oui | É 2 | |
| `clusters.agentKeys.list` | `platform.clusterKeys.list` | | | |
| `clusters.agentKeys.create`, `.rotate`, `.revoke` | `platform.clusterKeys.*` | oui | É | |
| `locations.regions.update` (catalogue, pays → région) | `platform.clusters.manage` | | | |
| `network.clusterEgress.update` | `platform.clusters.manage` | oui | É | |

**Compute (VPS)**

| Permission | Ancien nom | S | G | D |
|---|---|---|---|---|
| `compute.fleet.get` | `platform.compute.get` | | | |
| `compute.fleet.reconcile` (rapprochement, boîte, ping) | `platform.compute.manage` | | | |
| `compute.providerMails.update` | `platform.compute.manage` | | | |
| `compute.customerVps.suspend`, `.resume` (abus) | `platform.compute.manage` | oui | | |
| `compute.customerVps.setSmtp`, `.unblockSpam` | `platform.compute.manage` | oui | | |
| `compute.customerVps.attach` | `platform.compute.manage` | oui | É | |
| `compute.customerVps.terminate` | `platform.compute.manage` | oui | É 2 | |
| `compute.quotas.update` (globales, par organisation) | `platform.compute.manage` | oui | | |

**Quotas des clients**

| Permission | Ancien nom | S | G | D |
|---|---|---|---|---|
| `resourcemanager.projectQuotas.update` | `platform.projects.setLimits` | oui | | |
| `resourcemanager.projectAddons.update` | `platform.projects.setLimits` | oui | | |
| `resourcemanager.organizationQuotas.update` | `platform.projects.setLimits` | oui | | |

**Facturation et tarifs** (qui fixe les prix ne crédite pas)

| Permission | Ancien nom | S | G | D |
|---|---|---|---|---|
| `billing.customerAccounts.get` | `platform.billingAccounts.get` | | | |
| `billing.customerPayments.record` | `platform.billingAccounts.update` | oui | | |
| `billing.credits.grant` | `platform.billingAccounts.update` | oui | 2> | |
| `billing.adjustments.create` | `platform.billingAccounts.update` | oui | 2> | |
| `billing.paymentTerms.update` (postpayé, facturation active) | `platform.billingAccounts.update` | oui | 2 | |
| `billing.customerPlans.update` | `platform.billingAccounts.update` | oui | | |
| `billing.priceCatalogs.get` | `platform.billingCatalogs.get` | | | |
| `billing.priceCatalogs.update` (grilles, plans, offres VPS) | `platform.billingCatalogs.update` | oui | 2 | |

**Support et accès aux clients**

| Permission | Ancien nom | S | G | D |
|---|---|---|---|---|
| `support.queue.get` | `platform.support.get` | | | c |
| `support.queue.manage` (répondre, noter, assigner) | `platform.support.manage` | | | c |
| `support.macros.update` | `platform.support.manage` | | | |
| `support.assistance.request` | `platform.assistance.request` | | | |
| `support.assistance.breakglass` | `platform.assistance.breakglass` | oui | É 2 | c |

Lire un ticket est un accès au contenu, mais la règle de données (§4) s'y applique **à la demande** : le ticket a été ouvert par le client pour être lu par le support. L'exception est déclarée dans le manifeste, nommée et testée. Les pièces jointes restent soumises au motif.

**Statut, juridique, e-mails, agent**

| Permission | Ancien nom | S | G | D |
|---|---|---|---|---|
| `status.incidents.get`, `.manage` | `platform.status.*` | | | |
| `legal.documents.update` | `platform.legal.manage` | oui | | |
| `mail.suppressions.update` | `platform.mailSuppressions.manage` | | | |
| `operator.agent.use` | `platform.operator.use` | | | |

**Personnel, rôles, audit** (nouvelles, service `iam`)

| Permission | Usage | S | G |
|---|---|---|---|
| `iam.staff.list`, `.get` | Annuaire et accès de chacun | | |
| `iam.staff.invite` | Inviter, avec des rôles | oui | 2 si un rôle invité est soumis à validation |
| `iam.staff.suspend` | Suspendre (jamais un propriétaire) | oui | |
| `iam.staff.setIamPolicy` | Liaisons d'une personne ou d'une équipe sur `platform/…` | oui | 2 si un rôle ajouté est soumis à validation |
| `iam.operatorRoles.list`, `.create`, `.update`, `.delete` | Rôles sur mesure de l'exploitant | oui (écriture) | 2 (écriture) |
| `iam.elevations.request` | Demander une élévation pour soi | | |
| `iam.approvals.approve` | Approuver la demande d'une autre personne | oui | |
| `iam.accessReviews.manage` | Revues périodiques | oui | |
| `logging.platformAuditLogs.read` | Journal de toute la plateforme | | |

**Exemples de services à venir.** Ils ne sont pas à coder maintenant ; ils montrent que le modèle tient :

| Service | Permissions exploitant typiques | Garde-fous |
|---|---|---|
| Mail | `mail.ipPools.update`, `mail.senderReputation.update`, `mail.abuseCases.manage`, `mail.customerMessages.read` | lecture d'un message : `D: c`, É, motif |
| LLM | `llm.models.publish`, `llm.capacity.update`, `llm.safetyFilters.update`, `llm.customerPrompts.read` | publier un modèle : 2 ; lire une invite : `D: c`, É, 2 |
| Cloud privé | `privatecloud.instances.provision`, `.upgrade`, `.decommission`, `privatecloud.operators.manage` | décommission : É 2 ; seulement dans la frontière (§2) |

### 6. Les rôles

**Par service** : chaque manifeste fournit les trois rôles exploitant standard (§3). Ils sont la brique de base.

**Par métier** : des rôles composés de rôles de service, pour les postes de l'équipe :

| Rôle | Pour qui | Composition |
|---|---|---|
| `roles/platform.owner` | Socle, en configuration seulement | Tout, y compris l'IAM de l'exploitant ; éligible à tous les gestes `É` |
| `roles/platform.securityAdmin` | Responsable des accès | `iam.staff.*`, `iam.operatorRoles.*`, revues, approbations, audit ; **aucune** opération |
| `roles/platform.sre` | Exploitation N2 | `operator` de clusters, compute, network, locations, status ; éligible aux gestes `É` de ces services |
| `roles/platform.oncall` | Astreinte N1 | `operatorViewer` partout ; contrôle de santé, rapprochement, suspension et reprise pour abus, incidents |
| `roles/platform.support` | Support N1 | `support.queue.*`, demande d'assistance, lecture des comptes de facturation, statut |
| `roles/platform.supportLead` | Support N2 | Support N1, plus les réponses types et les quotas des clients |
| `roles/platform.billing` | Facturation | Paiements, crédits, ajustements, conditions, plans ; tarifs en lecture |
| `roles/platform.pricing` | Tarifs | Grilles de prix ; **ne crédite pas** |
| `roles/platform.legal` | Juridique | Documents légaux, désinscriptions d'e-mails |
| `roles/platform.auditor` | Contrôle | Lecture seule de tout, dont l'audit ; aucune élévation |
| `roles/platform.clusterAgent` | Système | Inchangé : compte système d'un cluster |

À l'arrivée d'un service, ses rôles exploitant **ne s'ajoutent pas tout seuls** aux rôles métier. La CI signale le service tant qu'aucun rôle métier ne le couvre, ou qu'il n'est pas déclaré « propriétaire seulement ». Une personne ne gagne jamais un droit sans que quelqu'un l'ait décidé.

**Rôles sur mesure** (`platform/roles/<id>`) : ils se composent permission par permission, avec les mêmes règles que les rôles personnalisés des clients, plus quatre :
- uniquement des permissions `operator` ;
- une permission `É` y entre comme éligible, jamais comme permanente ;
- jamais `iam.staff.*`, `iam.operatorRoles.*` ni `iam.approvals.approve` ;
- leur création et leur modification demandent une validation à deux. Le journal garde l'avant et l'après, et une modification s'applique à tous les titulaires.

*Rôles sur mesure, fait le 2026-12-02 (lot 8)* :
- **Données** : `iam_custom_roles`, comme ceux des clients, avec le parent `platform` ; nom `platform/roles/{id}` (3 à 63 caractères). Le moteur les résout comme un rôle personnalisé, dans le **plan exploitant** seulement ; un rôle sur mesure de client reste refusé sur une ressource de l'exploitant, et inversement. Les routes des rôles personnalisés des clients ne voient pas ces noms.
- **Contenu** : uniquement des permissions `PlatformOnly`, jamais `iam.staff.*`, `iam.operatorRoles.*`, `iam.approvals.approve` ni `iam.accessReviews.manage` (**écart** : cette dernière s'ajoute à la liste, un rôle sur mesure ne gère aucun accès). Qui crée ou modifie détient chaque permission **ajoutée** sur `platform`. Une permission `É` ou `2` y garde son garde-fou : le middleware l'exige comme pour un rôle prédéfini.
- **Gestes** : `iam.operatorRoles.create`, `.update`, `.delete` (sensibles, validation à deux), donnés au Responsable des accès avec les approbations. Modifier exige l'etag lu ; supprimer retire le rôle à toutes les personnes et équipes. Journal : `iam.operatorRoles.create|update|delete`, avec l'avant et l'après.
- **Attribution** : un rôle sur mesure existant se donne à une personne ou à une équipe, sur `platform`, une région ou un cluster, comme un rôle métier ; la revue des accès (§7.4) le couvre.

### 7. Les garde-fous

#### 7.1 Élévation temporaire

Une permission `É` n'est jamais détenue en continu : la personne y est **éligible**.

- **Activer** : on choisit une durée (15 min, 1 h ou 4 h ; 1 h par défaut) et on saisit un motif de 10 à 300 caractères, avec le lien d'un ticket ou d'un incident. Le MFA doit dater de moins de 10 min.
- **Mise en œuvre** : l'élévation devient une liaison avec condition d'expiration. Le moteur la supporte déjà.
- Une élévation qui couvre une permission `2` attend une approbation avant de prendre effet.
- **Fin** : la personne peut rendre l'élévation avant son terme. Une suspension la retire aussitôt.
- **Trace** : le journal garde le motif, la durée et l'approbateur, et le canal d'alertes de l'équipe est prévenu.
- **L'agent IA ne demande jamais d'élévation.** Il peut utiliser celle que la personne a déjà activée, sauf pour un geste `2`, qu'il ne propose jamais.

*Fait le 2026-12-02 (lot 5)* :
- **Données** (migration 000088) : `platform_elevations`. Une élévation porte une ressource de l'exploitant, les permissions déverrouillées (figées à l'activation), le motif, le ticket, l'échéance et la fin éventuelle (`released`, `replaced`, `suspended`).
- **Mise en œuvre** : plutôt qu'une liaison à expiration, un contrôle de plus dans le middleware, après la décision IAM et le MFA. Une permission `É` (`Guard: GuardElevation`) exige une élévation en cours de la personne qui la couvre, sur la ressource visée ou l'un de ses parents. L'élévation **ne donne aucun droit** : elle déverrouille ce que les rôles accordent déjà. Retirer un rôle coupe donc l'accès sans attendre la fin de l'élévation.
- **Activer** (`POST /admin/elevations`) : seulement sur une ressource où la personne a un rôle ; 15, 60 ou 240 min (60 par défaut) ; motif de 10 à 300 caractères ; lien du ticket facultatif (http ou https). Une nouvelle élévation sur la même ressource remplace l'ancienne (prolonger). Second facteur de moins de 10 min.
- **Mon accès** (`GET /admin/elevations`) : permissions activables par ressource, élévations en cours, 20 dernières. **Rendre** : `POST /admin/elevations/{id}/release`.
- **Trace** : audit `iam.elevations.activate` / `.release` ; e-mail aux propriétaires (sauf la personne) à chaque activation, faute de canal d'équipe dans l'API.
- **Mode** : `iam.operator_elevation` (`OPERATOR_ELEVATION` en compose), `warn` puis `enforce`. En `warn`, l'audit note `elevation_warning: elevation_missing`. En `enforce`, 403 `ELEVATION_REQUIRED` (permission et ressource dans le corps).
- **Automates** : un compte de service ou une clé n'a jamais d'élévation ; en `enforce`, une permission `É` lui est refusée. La semaine en `warn` révèle un éventuel usage.
- **Agent** : les trois routes sont hors Opérateur (`opOut`), et refusent les jetons délégués.
- Les gestes `2` (validation à deux) rejoignent l'élévation au lot 6, avec l'approbation.

#### 7.2 Validation à deux

Un geste `2` crée une **demande** (`platform_approvals`) qui fige le geste exact : route, paramètres, ressource et motif, avec une empreinte.

- **Qui approuve** : une autre personne, qui détient `iam.approvals.approve` **et** la permission du geste **sur la même ressource**, approuve en MFA récent. Personne ne s'approuve soi-même.
- **Exécution** : le serveur exécute le geste approuvé tel quel, une seule fois, au nom de la demandeuse. Si l'état a changé entre-temps, la demande échoue proprement.
- **Expiration** : 24 h par défaut, 15 min pour l'accès de secours.
- **Au moins deux personnes** doivent pouvoir approuver chaque geste `2` ; sinon le back-office l'indique, et le geste est bloqué.
- **Mode solo** : un propriétaire seul ne peut exécuter l'accès de secours que si `iam.staff.allow_solo_breakglass` est vrai (faux par défaut). Le geste est alors marqué « sans validation » chez le client et dans les alertes.
- **Seuils** des gestes `2>` : `iam.staff.approval_thresholds`, par monnaie. Proposition : 50 000 XAF et 50 000 XOF.

*Fait le 2026-12-02 (lot 6)* :
- **Permissions** : `iam.approvals.list` et `iam.approvals.approve` (sensible). Données par les rôles qui portent des gestes `2` : SRE, Facturation, Tarifs (et les propriétaires).
- **Données** (migration 000089) : `platform_approvals`. Le corps de la requête **n'est jamais gardé** : il peut porter un kubeconfig. La demande garde l'empreinte du geste (méthode, adresse, corps JSON canonique), un résumé où les champs secrets sont masqués, le montant et la monnaie d'un geste `2>`, le motif, l'état, l'auteur de la décision et sa note.
- **Déroulé** (contrôle du middleware, après la décision IAM, le MFA et l'élévation) :
  1. Le geste sans demande répond 428 `APPROVAL_REQUIRED`. La console demande un motif et renvoie le même geste avec l'en-tête `X-Approval-Reason`.
  2. La demande est créée : 202 `APPROVAL_PENDING`. Le geste n'est pas exécuté. Les personnes qui peuvent approuver reçoivent un e-mail.
  3. Une autre personne approuve ou refuse (`POST /admin/approvals/{id}/approve|reject`), en MFA récent. Elle doit détenir `iam.approvals.approve` sur `platform` **et** le geste sur la même ressource. Personne ne s'approuve soi-même. La personne qui a demandé reçoit la décision par e-mail.
  4. La personne refait **le même geste**. Il passe une seule fois, avec tous les contrôles habituels. La demande est alors close : `executed`, ou `failed` si le geste échoue (l'état a changé). Un autre corps, même proche, demande une nouvelle validation.
- **Écart avec la décision** : le serveur n'exécute pas le geste lui-même ; la personne le refait. Il faudrait sinon garder le corps, donc parfois un secret. Quand rien n'est masqué, la console rejoue le geste depuis la page Demandes.
- **Échéance** : 24 h ; 15 min pour l'accès de secours. **Approbateurs** : il en faut au moins un autre que la personne (409 `APPROVAL_NO_APPROVER` sinon) ; le seuil de deux de la décision ferait bloquer l'équipe actuelle. Le back-office signale une demande que personne ne peut traiter.
- **Mode solo** : `iam.allow_solo_breakglass` (faux par défaut).
- **Seuils** : 50 000 XAF et 50 000 XOF, dans le code. Monnaie du compte de l'organisation ; montant illisible ou monnaie inconnue : validation exigée.
- **Mode** : `iam.operator_approval` (`OPERATOR_APPROVAL`), `warn` puis `enforce`. En `warn`, rien n'est créé : l'audit note `approval_warning: approval_missing`. Automates : jamais de validation, donc refus en `enforce`.
- **Gestes `2`** : dépôt du kubeconfig d'un cluster et démarrage de son agent, résiliation d'un VPS, conditions de paiement et activation de la facturation, grilles de prix, plans et offres, accès de secours ; au-delà du seuil, crédit et ajustement. Ils ne demandent pas d'élévation en plus : la validation, geste par geste, est plus stricte.
- **Agent** : lit les demandes (`list_approvals`), n'approuve, ne refuse ni ne retire jamais.
- **Application mobile** : les routes sont prêtes ; l'écran viendra avec l'application (maquettes d'abord).

#### 7.3 MFA obligatoire

- Toute action d'une personne sur le plan exploitant exige une session MFA. Sans MFA, la personne voit seulement la page d'enregistrement d'un second facteur.
- Le step-up de 10 min reste exigé pour les permissions sensibles.
- La connexion par mot de passe seul (`POST /identity/login`) est refusée au plan exploitant.
- L'API de production refuse de démarrer si l'annuaire compte une personne active alors que `iam.mfa_acr_values` est vide (configuration du realm : iam.md §9.1).

*Fait le 2026-12-02 (lot 4)* :
- `iam.operator_mfa` (`warn` par défaut, ou `enforce`) ; en compose : `OPERATOR_MFA`. Toute permission réservée à l'exploitant (`PlatformOnly`) demandée par une personne (session `bearer`, délégations comprises) sans session MFA est refusée en `enforce` : 401 `STEP_UP_REQUIRED`, corps `requirement: "operator"`, sans `max_age` (la fraîcheur reste l'affaire des permissions sensibles). En `warn`, l'action passe ; le journal d'audit porte `mfa_warning: operator_mfa_missing`.
- La connexion par mot de passe seul donne une session `silver` : elle est refusée par la même règle, sans traitement à part.
- En production, l'annuaire n'est jamais vide (il y a toujours des propriétaires) : `iam.mfa_acr_values` est donc simplement obligatoire, et `iam.operator_mfa` doit valoir `warn` ou `enforce`.
- `GET /identity/mfa` indique `staff_requirement` (mode, pour un membre actif de l'équipe) et `session_mfa` : la console montre l'enregistrement d'un second facteur à qui n'en a pas, et un bandeau en `warn`.
- Comptes de service, clés API et jetons STS ne sont pas concernés.

#### 7.4 Revue périodique

- **Échéance** : chaque liaison d'exploitant (personne ou équipe) doit être confirmée tous les 90 jours.
- **Préparation** : 14 jours avant l'échéance, les responsables de la revue reçoivent la liste. Pour chaque permission, elle donne la dernière utilisation et les élévations des 90 derniers jours.
- **Décision** : *Confirmer* repousse l'échéance ; *Retirer* enlève l'accès aussitôt. Sans décision à l'échéance, la liaison expire et l'équipe est prévenue.
- **Indépendance** : personne ne confirme ses propres accès.
- **Accès dormants** : une permission inutilisée depuis 90 jours est proposée au retrait.

*Fait le 2026-12-02 (lot 7)* :
- **Permissions** : `iam.accessReviews.list` (lecture, donc aussi le Contrôle) et `iam.accessReviews.manage` (sensible), données au Responsable des accès (et aux propriétaires).
- **Champ** : chaque liaison d'exploitant **donnée depuis le back-office**, à une personne ou à une équipe, avec un rôle attribuable. Les liaisons de la configuration, propriétaires compris, n'y sont pas soumises : la configuration est leur revue.
- **Données** (migration 000090) : `platform_access_reviews`, une ligne par liaison (début de la période, dernière confirmation et sa note, rappel envoyé, échéance signalée) ; elle disparaît avec la liaison. Les liaisons déjà en place au déploiement commencent une première période ce jour-là : aucune n'échoit d'un coup.
- **Passage** toutes les heures, dans le processus API :
  - 14 jours avant l'échéance, une fois par période : e-mail à chaque responsable de la revue (`iam.accessReviews.manage` sur `platform`), sans ses propres accès ;
  - à l'échéance sans décision : en `enforce`, la liaison est retirée (auteur `system:access-review`, audit `iam.accessReviews.expire`) ; en `warn`, elle est signalée une fois (audit `iam.accessReviews.lapse`) et gardée. Les responsables et les personnes concernées reçoivent un e-mail.
- **Décision** (`POST /admin/access-reviews/{bindingID}/confirm|revoke`, MFA récent) : la personne détient `iam.accessReviews.manage` sur la ressource de la liaison. Elle ne revoit ni ses propres accès ni ceux d'une équipe dont elle est membre. Confirmer ouvre 90 jours ; retirer enlève l'accès aussitôt et prévient les personnes concernées.
- **Usage** : pour chaque liaison, les permissions du rôle utilisées depuis 90 jours d'après le journal d'audit (décisions `ALLOW` des personnes concernées, toutes ressources confondues), leur dernière date et les élévations sur la ressource. Une liaison de plus de 90 jours sans aucune utilisation est marquée **dormante**. **Écart** : l'usage se lit par liaison (rôle), pas permission par permission dans le rappel ; le détail par permission est dans la page Revues.
- **Mode** : `iam.operator_access_review` (`OPERATOR_ACCESS_REVIEW`), `warn` puis `enforce`, comme les autres garde-fous.

### 8. Les personnes, les équipes, les automates

**Annuaire** (`platform_staff`). Une ligne par personne :
- `user_id`, un compte Bisorun ordinaire ;
- `state` : `invited`, `active` ou `suspended` ;
- `source` : `config` ou `backoffice` ;
- qui a invité ou suspendu, quand et pourquoi.

Chaque personne porte aussi des **attributs** : `location` (pays de résidence) et `clearances` (habilitations, par exemple « ressortissant sénégalais » pour un cloud souverain). Seul `iam.staff.setIamPolicy` les modifie, et le journal en garde la trace.

*Attributs, fait le 2026-12-02 (lot 8)* : migration 000091, colonnes `location` (code ISO à deux lettres, ou vide) et `clearances` (20 au plus, minuscules, chiffres, `.`, `_`, `-`) de `platform_staff`. `PUT /admin/staff/{id}/attributes` (`iam.staff.setIamPolicy`) ; jamais les siens ; journal `iam.staff.setAttributes` avec l'avant et l'après. **Écart** : les habilitations sont gardées pour les clouds privés à venir ; rien ne les lit encore.

**Invitation et suspension** :
- **Invitation** : un e-mail du backend porte un lien valable 72 h. Les liaisons ne sont posées qu'après la connexion de la personne et l'enregistrement de son second facteur.
- **Suspension** : elle retire immédiatement toutes les liaisons, ferme les accès d'assistance en cours et révoque les sessions et les jetons délégués (agent IA, application mobile). Le compte client de la personne n'est pas touché.

**Équipes.** À grande échelle, on n'attribue plus de rôles à des personnes mais à des **équipes** : des groupes d'exploitant, qui réutilisent `iam.groups`. Par exemple : « SRE Dakar » reçoit `roles/platform.sre` sur `platform/regions/dkr`. Entrer dans une équipe ou en sortir est un changement d'accès, soumis aux mêmes règles : audit, validation si l'équipe porte un rôle `2`, revue.

*Équipes, fait le 2026-12-02 (lot 7)* :
- **Données** (migration 000090) : `platform_teams` et `platform_team_members`. Les groupes des clients (`iam_groups`) dépendent d'une organisation ; une équipe de l'exploitant a ses propres tables mais **le même principal** `group:{id}` et la même résolution par le moteur (`GroupsOf`) : ses rôles sont des liaisons ordinaires sous `platform`, valables pour chaque membre. Une politique de client ne peut pas nommer une équipe (groupe hors de son organisation).
- **Règles** (`iam.TeamService`) :
  - membres : des personnes **actives** de l'annuaire, 200 au plus ; la suspension les retire de toutes leurs équipes ;
  - changer les membres exige `iam.staff.setIamPolicy` sur chaque ressource où l'équipe a un rôle ; changer ses rôles, sur chaque ressource d'un rôle donné ou retiré ; mêmes rôles attribuables qu'à une personne ;
  - personne ne s'ajoute ni ne se retire, ni ne change les rôles ou ne supprime une équipe dont il est membre ;
  - supprimer une équipe retire ses rôles, puis ses membres.
- **Effets** : la fiche d'une personne montre ses équipes et les rôles qu'elles lui apportent ; Mon accès propose aussi les élévations permises par les rôles de ses équipes ; les approbateurs d'une demande comptent les rôles d'équipe.
- **Journal** : `iam.teams.create`, `.update`, `.setMembers`, `.setIamPolicy`, `.delete`.
- *Validation des changements d'accès, fait le 2026-12-02 (lot 8)* : `iam.staff.invite` et `iam.staff.setIamPolicy` portent le garde-fou `2?` (`approval_if`) : la validation à deux n'est exigée que si la requête **donne** un rôle qui porte lui-même un geste `2` ou `2>` (invitation ; rôles ajoutés à une personne ou à une équipe ; membre ajouté à une équipe qui porte un tel rôle). Retirer un rôle ou un membre, changer les attributs, renommer une équipe : jamais.

**Automates.** Les tâches internes (rapprochements, facturation, robots d'exploitation) ont des **comptes de service d'exploitant**, avec des rôles exploitant ordinaires. Ils n'ont jamais d'élévation, jamais d'approbation, jamais de permission `D: c`.

**Socle.** `iam.platform_owners` (nouveau nom de `iam.platform_admins` ; l'ancien reste lu) déclare les propriétaires, réconciliés comme aujourd'hui. Le back-office ne peut ni les suspendre ni changer leurs rôles.

**Mise en œuvre (lot 3).**
- **Données** (migration 000086) : `platform_staff` (une ligne par personne : état `active` ou `suspended`, source `config` ou `backoffice`, qui a invité, qui a suspendu et pourquoi) et `platform_staff_invitations`. L'état « invité » vit dans la table des invitations, car la personne n'a parfois pas encore de compte. Les accès restent des liaisons IAM ordinaires sous `platform`.
- **Invitation** : l'adresse et les rôles proposés ; le lien vaut 72 h et son jeton, dont seule l'empreinte est gardée, voyage dans le fragment de l'adresse (`/admin/staff/accept#…`). Une nouvelle invitation pour la même adresse remplace l'ancienne. L'acceptation exige :
  - le compte de cette adresse, adresse vérifiée ;
  - un second facteur de moins de 10 min (`RequireRecentMFA`) ;
  - que l'auteur détienne **toujours** les droits proposés. Une invitation dont l'auteur a été suspendu ne vaut plus rien.
- **Règles d'attribution** (`iam.StaffService`) :
  - on ne donne que des rôles de l'exploitant attribuables : ni propriétaire, ni agent de cluster, ni l'ancien administrateur ;
  - qui donne **ou retire** un rôle sur une ressource détient `iam.staff.setIamPolicy` **sur cette ressource**. Un responsable des accès cantonné à Dakar ne touche donc qu'à Dakar ;
  - personne ne change ses propres accès ni ne se suspend ;
  - les propriétaires, et toute liaison posée par la configuration, ne se gèrent que par la configuration.
- **Suspension** : un motif de 10 à 500 caractères. Tous les rôles de l'exploitant sont retirés dans la même transaction. Ensuite, les accès d'assistance ouverts ou demandés sont clos et toutes les sessions sont révoquées, ce qui coupe aussi les jetons délégués qui en dérivent (Opérateur, application mobile). Pour revenir, la personne est réinvitée ; ses anciens rôles ne reviennent pas d'eux-mêmes.
- **Configuration** : la réconciliation ne pose et ne retire plus que **ses** liaisons (`created_by = system:config`) ; un rôle donné depuis le back-office n'est jamais touché. Une personne retirée de la configuration est suspendue dans l'annuaire. L'ancien `roles/platform.admin` posé par la configuration est retiré une fois `roles/platform.owner` en place.
- **Journal** : chaque invitation, acceptation, retrait d'invitation, changement de rôles et suspension est inscrit au journal (`iam.staff.*`, ressource `platform`), avec l'auteur et le détail. `GET /admin/auditLogs` (`logging.platformAuditLogs.read`) lit ce journal ou celui d'une ressource d'un client.
- **Support** : `roles/platform.support` suit désormais la définition du N1 (§6). Il gagne la lecture des comptes de facturation. Il perd les réponses types (passées au N2), la lecture des clés d'agent et le relevé de santé à la demande (passés à l'astreinte).

### 9. Ce que le client contrôle

Le client garde la main sur ce que l'exploitant fait chez lui :

- **Transparence** (existant) : chaque accès du personnel à ses données figure dans son journal, avec le nom, le motif et la permission.
- **Approbation** (existant, ADR 0017) : pour agir chez lui, l'équipe lui demande un accès d'assistance.
- **Politique d'organisation `constraints/operatorLocations`** (nouvelle) : le client limite les pays de résidence des personnes qui peuvent accéder à ses données (attribut `location`, §8). Les personnes hors liste ne peuvent pas agir chez lui, même par accès de secours.
- **Clouds privés** : la frontière de §2, plus les habilitations exigées par le contrat (`clearances`).

*`constraints/operatorLocations`, fait le 2026-12-02 (lot 8)* :
- **Politique** : liste de pays (codes ISO, 50 au plus) dans `PUT /organizations/{id}/securityPolicy` (`operator_locations`) ; liste vide : aucune restriction.
- **Effet** : une personne dont le pays n'est pas dans la liste, ou n'est pas renseigné, ne peut ni demander un accès d'assistance, ni ouvrir un accès de secours, ni recevoir un accès par ticket ; le client ne peut pas non plus accepter sa demande (`ASSISTANCE_LOCATION_NOT_ALLOWED`). Le balayage de l'assistance ferme les demandes et accès ouverts qui ne respectent plus la liste (pays changé, ou contrainte posée après coup), au nom de `system:assistance`.
- **Écart** : la contrainte s'applique aux accès d'assistance, seule voie du personnel vers les données d'un client ; elle ne passe pas par des conditions `principal.location` (§10), qui restent à faire au besoin.

### 10. Conditions

Le format des conditions reste celui de Google (expressions CEL). Le moteur ne gère aujourd'hui que l'expiration. On ajoute, dans cet ordre et seulement au besoin :

1. `request.time` : expiration (existant ; élévations, revues) ;
2. `principal.location`, `principal.clearances` : souveraineté (§9) ;
3. `resource.region` : pour une ressource exploitant sans nœud propre.

Une condition illisible fait toujours **refuser** (échec fermé, comme aujourd'hui).

### 11. Migration

1. **Catalogue et manifestes.** Les attributs (§4) sont ajoutés aux permissions existantes. Les permissions exploitant sont renommées par service ; les anciens noms deviennent des alias. Les routes passent sur les permissions découpées. `roles/platform.admin` reçoit toutes les nouvelles permissions : aucun droit ne change.
2. **Hiérarchie.** Les régions et les clusters ont leur nom sous `platform/` ; les routes vérifient le cluster ou la région visés. Les liaisons existantes restent sur `platform`.
3. **Annuaire.** `iam.platform_admins` devient la liste des propriétaires ; `iam.platform_support` est repris dans l'annuaire avec `roles/platform.support`.
4. **Garde-fous**, dans l'ordre : MFA, puis élévation, puis validation à deux. Chacun passe d'abord une semaine en mode « avertir seulement » : le journal note ce qui aurait été refusé.
   - *MFA livré le 2026-12-02 en `warn`* ; passage à `OPERATOR_MFA=enforce` après une semaine sans `operator_mfa_missing` dans le journal.
   - *Élévation livrée le 2026-12-02 en `warn`* ; passage à `OPERATOR_ELEVATION=enforce` après une semaine sans `elevation_missing`.
   - *Validation à deux livrée le 2026-12-02 en `warn`* ; passage à `OPERATOR_APPROVAL=enforce` après une semaine sans `approval_missing`.
   - *Revue périodique livrée le 2026-12-02 en `warn`* ; les premières échéances tombent 90 jours après le déploiement : passer `OPERATOR_ACCESS_REVIEW=enforce` avant.
5. **Nettoyage.** Les alias `platform.*` et `roles/platform.admin` disparaissent. Les noms de §5 sont alors **figés**.
   - *Fait le 2026-12-02 pour les alias* : la console n'utilise plus que les noms par service, un geste par permission ; la migration 000087 réécrit les clés restreintes à un ancien nom (chaque ancien nom → toutes ses remplaçantes, les droits ne changent pas). `roles/platform.admin` reste jusqu'à ce que l'annuaire n'en ait plus besoin.

### 12. Interfaces

**Back-office** :
- **Personnel** : annuaire, invitation, suspension, attributs.
- **Équipes**.
- **Rôles** : catalogue par service et par métier ; pour chaque rôle, ce qu'il permet, en clair.
- **Mon accès** : éligibilités, bouton Activer.
- **Demandes** : à approuver, et les miennes.
- **Revues**.

Une action impossible est **grisée avec sa raison** (`testIamPermissions`).

**Application mobile** (ADR 0020) : approuver ou refuser une demande depuis une notification. Le reste se fait dans le back-office web en V1.

**API** :
- `GET/POST /admin/staff`, `GET /admin/staff/{id}`, `PUT /admin/staff/{id}/bindings` (remplace les rôles donnés depuis le back-office), `POST /admin/staff/{id}/suspend`, `DELETE /admin/staff/invitations/{id}`, `POST /admin/staff/invitations/accept` (lot 3) ;
- `GET /admin/operator-roles` (catalogue en clair, garde-fous compris) et `GET /admin/auditLogs` (lot 3) ;
- `GET/POST /admin/teams`, `GET/PATCH/DELETE /admin/teams/{id}`, `PUT /admin/teams/{id}/members`, `PUT /admin/teams/{id}/bindings` (lot 7) ;
- `POST /admin/operator-roles`, `PATCH|DELETE /admin/operator-roles/{roleID}` (rôles sur mesure ; le catalogue `GET` les inclut, genre `custom`, avec les permissions permises) et `PUT /admin/staff/{id}/attributes` (lot 8) ;
- `GET/POST /admin/elevations`, `POST /admin/elevations/{id}/release` (lot 5) ;
- `GET /admin/approvals`, `GET /admin/approvals/mine`, `POST /admin/approvals/{id}/approve|reject|cancel` (lot 6) ;
- `GET /admin/access-reviews`, `POST /admin/access-reviews/{bindingID}/confirm|revoke` (lot 7).

**Agent IA** : il lit l'annuaire, les équipes, les demandes et la revue des accès. Il n'invite pas, ne change pas de rôle, d'équipe, d'attribut ni de rôle sur mesure, n'élève pas, n'approuve pas et ne décide d'aucune revue (`opOut`).

### 13. Lots

| Lot | Contenu | Visible |
|---|---|---|
| 1 | Attributs des permissions, manifestes, tests d'étanchéité et de couverture, renommage par service avec alias, permissions découpées sur les routes | Rien ne change pour l'équipe |
| 2 | Hiérarchie de l'exploitant (régions, clusters, frontière des clouds privés) | Rien encore |
| 3 | Annuaire, invitation, suspension, rôles métier, pages Personnel et Rôles, audit | Créer et retirer du personnel |
| 4 | MFA obligatoire pour l'exploitant | Second facteur exigé |
| 5 | Élévation temporaire, page Mon accès | Les gestes `É` passent par Activer |
| 6 | Validation à deux, page Demandes, approbation mobile | Les gestes `2` attendent un second |
| 7 | Équipes et revues périodiques | Attribution par équipe, rappels |
| 8 | Rôles sur mesure, attributs des personnes, `constraints/operatorLocations` | Souveraineté |

Chaque lot teste, rôle par rôle, la liste exacte de ce qui est permis **et** de ce qui est refusé. Le lot 1 est le plus important : tout service ajouté ensuite entre par son manifeste.

### 14. Audit des lots 1 à 8 (2026-12-02)

Audit de sécurité et de performance, corrections livrées avec le lot 8 :
- **Validation conditionnelle `2?`, en échec fermé** : chaque route ne lit que son champ, décodé comme le handler ; un corps illisible (champ mal typé, seconde valeur JSON) exige la validation, comme un rôle inconnu. Les rôles sont normalisés comme par le service (espaces). Changer le **pays de résidence** d'une personne exige désormais la validation à deux (décision du 2026-12-02) ; les habilitations seules, non.
- **Empreinte d'un geste** : un corps aux clés qui ne diffèrent que par la casse n'est plus remis en ordre (encoding/json garde la dernière) ; l'empreinte porte alors sur les octets.
- **Qui approuve** : ni la personne visée par le geste (`/admin/staff/{id}/…`), ni un membre ajouté à l'équipe. Une exécution sans fin connue est close en échec après 10 min.
- **Retrait de la configuration** : suspension complète, comme depuis le back-office (tous les rôles de l'exploitant, équipes, élévations, accès d'assistance, sessions), inscrite au journal.
- **Ancienne clé API personnelle** : refusée sur toute permission de l'exploitant en `enforce` (pas de second facteur) ; signalée en `warn`.
- **Rôle sur mesure** : ajouter une permission exige de la détenir sur chaque ressource où le rôle est donné (frontière des clouds privés) ; les accès qui le portent sont à revoir sous 14 jours.
- **Invitations** : retirer ou remplacer une invitation exige les droits sur ses rôles ; une personne réactivée atteste de nouveau son pays et ses habilitations.
- **Assistance** : le balayage des pays ne retient que les accès hors liste, et une erreur n'arrête plus le passage. Migration 000091 « down » : schéma seulement, les choix des clients sont gardés.
- **Performance** : revue des accès lue en une requête par sorte de donnée (journal d'audit groupé) ; annuaire en quatre requêtes ; groupes et équipes en un aller-retour ; purge des caches du moteur chaque minute ; index (migrations 000092 à 000094, `CONCURRENTLY`) sur l'usage du journal, `iam_bindings.role` et les liaisons de l'exploitant. La règle de fraîcheur (§ moteur) est gardée telle quelle : un droit accordé reste effectif immédiatement.

## Conséquences

- **Un nouveau service** apporte son manifeste. Il hérite alors du catalogue, des garde-fous, de l'étanchéité, de la transparence envers les clients et des tests, sans toucher au moteur.
- **Chaque geste du personnel** est rattaché à une permission précise, une personne ou une équipe nommée, une portée (région, cluster, cloud privé) et, s'il est sensible, un motif.
- **Gestes graves** : un geste irréversible ou un accès au contenu d'un client demande toujours une activation limitée dans le temps, et souvent deux personnes.
- **Clouds privés** : ils sont étanches par construction ; le personnel Bisorun n'y entre pas par héritage.
- **Coût** : deux personnes au moins doivent pouvoir approuver ; le lot 1 touche toutes les routes `/admin` ; les noms de permissions de l'exploitant sont figés après la migration.

## Questions ouvertes

1. ~~Combien de propriétaires en configuration ?~~ **Décidé le 2026-12-02 : deux.** La validation à deux fonctionne dès le lot 6, sans mode solo.
2. Les seuils des crédits et ajustements : 50 000 XAF/XOF proposés.
3. Les durées d'élévation (15 min, 1 h, 4 h) et la revue tous les 90 jours.
4. Le changement de plan d'une organisation doit-il demander une validation à deux ?
5. ~~Les codes de région de la hiérarchie ?~~ **Décidé au lot 2 : ceux du catalogue des régions (ADR 0018)**, définitifs par construction.