# ADR 0027 — Ports publics TCP et UDP des conteneurs

Statut : accepté (2026-12-05). Lots 1 à 4 faits : en prod depuis le 2026-12-05, TCP et UDP prouvés depuis l'extérieur.

## Contexte

Un conteneur n'est joignable depuis Internet qu'en HTTP(S) : le conteneur
`web` reçoit `https://<nom>-<projet>.apps.<domaine>` (Traefik, port 443).
Les autres ports sont internes au projet (`extra_ports`, sorte `service`).

Le propriétaire veut **publier des ports TCP et UDP** : serveur de jeu, MQTT,
SIP/RTP, serveur SMTP entrant de test, base exposée à un outil externe,
WireGuard, gRPC sans proxy HTTP, etc.

### Ce qui existe (2026-12-05)

- **Cluster** : k3s, Traefik intégré, Cilium en remplacement de kube-proxy
  (`kubeProxyReplacement=true`, migration du 2026-11-23). Un nœud par
  cluster en prod.
- **Précédent** : la passerelle du réseau privé des VPS (ADR 0019) publie
  déjà un port UDP par un Service `NodePort` (port alloué par le cluster,
  `externalTrafficPolicy: Local` pour que la NetworkPolicy filtre sur l'IP
  source). Le README de déploiement demande d'ouvrir 30000-32767/UDP vers le
  serveur 2 avant de l'activer. Les VPS sont coupés en prod : ce port n'est
  pas encore ouvert.
- **Pare-feu du serveur 2** : ufw n'ouvre que 80/443 et le port SSH
  (`deploy/terrain/k3s.sh`).
- **NetworkPolicy** du chart `standard-app` : entrée refusée par défaut,
  admise depuis le contrôleur d'entrée (port principal d'un `web`) et depuis
  les conteneurs du même projet.
- **DNS** : `*.apps.<domaine>` pointe sur l'IP publique du nœud d'entrée.

## Décision

### 1. Produit

- Un conteneur `web`, `worker` ou `service` (jamais un `cron`) peut publier
  **jusqu'à 5 ports**, chacun en **TCP ou UDP**.
- Le client choisit le **port du conteneur** (1 à 65535) et le protocole ;
  la plateforme attribue le **port public** dans sa plage. Le client ne
  choisit pas le port public en V1 : l'IP d'entrée est partagée entre tous
  les clients du cluster. Un port public choisi (25565, 1883…) viendra avec
  une IP dédiée (équilibreur de charge, ADR 0025 § 4).
- **Adresse** donnée au client : `ports.apps.<domaine>:<port public>`
  (couverte par le joker DNS, suit l'IP du nœud si elle change). Pas de TLS
  ajouté : le trafic arrive tel quel au conteneur.
- Le port public **ne change jamais** tant que la publication existe :
  redéploiement, mise à jour, arrêt et redémarrage le gardent. Il est rendu
  à la suppression de la publication ou du conteneur ; un port rendu n'est
  pas réattribué pendant 7 jours (un ancien client ne tombe pas sur un
  autre service).
- Le **port principal d'un `web`** ne peut pas être publié en TCP : il a
  déjà son adresse https. Le même numéro reste publiable en UDP (HTTP/3,
  QUIC maison).
- Un port publié est aussi joignable par les conteneurs du projet, comme un
  port interne.
- **Plafond par projet** : 10 ports publiés par défaut, réglable par
  l'équipe au back-office (comme `max_addons`).

### 2. Mise en œuvre

- **Allocation par l'API, pas par le cluster.** Table `public_ports`
  (projet, conteneur, protocole, port du conteneur, port public, cluster,
  rendu le). Unicité du port public par cluster, tous protocoles (le
  numéro n'est réutilisé qu'après les 7 jours). Plage réservée aux clients :
  **31000-32767** ; 30000-30999 reste au cluster (passerelles du réseau
  privé, futurs besoins de la plateforme). L'API tire un port libre au
  hasard dans la plage ; si le cluster le refuse (pris hors de la base), elle
  en tire un autre.
  Raison : un `nodePort` laissé au cluster peut changer quand Helm recrée le
  Service ; un port écrit dans le chart est stable.
- **Chart `standard-app`** : un Service `<nom>-public` de type `NodePort`
  avec les `nodePort` écrits, `externalTrafficPolicy: Local` (l'application
  voit la vraie IP du client : bannissements, limites, journaux), et une
  règle d'entrée de la NetworkPolicy : depuis Internet (`0.0.0.0/0`, sans
  les plages privées) vers ces seuls ports du conteneur et protocoles. Les
  ports deviennent des `containerPort` du pod (TCP ou UDP).
- **Plusieurs nœuds** (plus tard) : avec `Local`, seul le nœud qui porte le
  conteneur répond. Au deuxième nœud de cluster, choix à faire entre un nœud
  d'entrée unique (conteneurs à ports publics placés dessus) et
  l'équilibreur de l'ADR 0025. Noté avec le champ domaine par cluster.
- **Interrupteur** `PUBLIC_PORTS_ENABLED` (faux par défaut) : la route
  répond `PUBLIC_PORTS_UNAVAILABLE` tant que la plage n'est pas ouverte sur
  le serveur du cluster. La console cache la section.

### 3. Pare-feu du serveur du cluster (gestes du propriétaire)

- ufw : `allow 31000:32767/tcp` et `allow 31000:32767/udp`.
- Pare-feu de bord de l'hébergeur, s'il est actif : mêmes plages.
- **À vérifier** : avec Cilium en remplacement de kube-proxy, le trafic
  NodePort est traité avant iptables, donc avant ufw. Si c'est le cas,
  30000-31000 serait déjà joignable sans règle ufw (passerelle VPC
  comprise) : relevé depuis l'extérieur avant l'activation (nc/curl), et,
  si besoin, pare-feu d'hôte de Cilium ou règle de bord pour fermer ce qui
  doit l'être.
- Rien d'autre ne s'ouvre : ni le 22, ni 6443, ni les ports des services de
  la plateforme. La plage 31000-32767 ne contient aucun port système.

### 4. API

- `GET /projects/{id}/workloads/{wid}/public-ports` : liste (protocole,
  port du conteneur, port public, adresse, état).
- `PUT /projects/{id}/workloads/{wid}/public-ports` : remplace la liste
  (comme `extra_ports`) ; les ports déjà publiés gardent leur port public.
- Création d'un conteneur : pas de champ en V1 ; on publie une fois le
  conteneur créé (la console enchaîne les deux).
- Un conteneur porteur d'un service ou d'une application (page Services) ne
  publie rien en V1.
- Permissions : `workloads.ports.list` et `workloads.ports.update`
  (rôles prédéfinis : lecteur liste, éditeur et propriétaire modifient).
  Publier un port ouvre le conteneur à Internet : action notée au journal
  d'organisation (qui, quel port, quand).
- Erreurs : `PUBLIC_PORTS_UNAVAILABLE`, `PUBLIC_PORTS_LIMIT` (plafond du
  projet), `PUBLIC_PORT_INVALID` (détail : cron, port principal en TCP,
  doublon, numéro), `PUBLIC_PORTS_EXHAUSTED` (plage pleine : alerte équipe).
- Back-office : liste des ports publiés par cluster, **coupure** d'un port
  par l'équipe (abus, attaque) avec motif, plafond par projet.
- Copilot : décision pour chaque nouvelle route, question dans
  `TestCopilotFeatureMap`, dans le même lot.

### 5. Console, CLI, MCP

- Fiche du conteneur, onglet Réseau : section **Ports publics** (ajouter :
  protocole + port du conteneur ; adresse copiable ; retirer). Texte clair :
  « ouvert à tout Internet, protégez le service (mot de passe, liste
  d'accès) ». Masquée tant que l'interrupteur est coupé.
- CLI : `betorun workloads ports list|publish|unpublish <conteneur> [tcp|udp:]<port>…`
  (rangé avec `workloads domains`) et `--publish udp:27015` (répétable) à
  `workloads deploy`. MCP : `list_public_ports`, `publish_ports`,
  `unpublish_ports`.
- Guide de la doc : usages, limites (port public attribué, pas de TLS,
  vraie IP du client visible), exemples (serveur de jeu, MQTT).

### 6. Sécurité et abus

Décidé par le propriétaire (2026-12-05) :

- **Activation par organisation, sur demande.** Une organisation ne publie
  rien tant que l'équipe ne l'a pas autorisée (`organizations.public_ports_enabled`,
  faux par défaut ; geste du back-office avec motif, noté au journal). Sans
  autorisation, la route répond `PUBLIC_PORTS_NOT_ENABLED` et la console
  propose de faire la demande au support. Retirer l'autorisation coupe
  toutes les publications de l'organisation (ports gardés 7 jours).
- **Préalables du compte** au moment de publier (`PUBLIC_PORTS_REQUIREMENTS`) :
  compte non suspendu ; en facturation réelle prépayée, solde positif (payé
  et crédits). En avant-première (rien n'est débité) et en postpayé, pas de
  condition de solde. L'e-mail vérifié est déjà garanti : la connexion le
  refuse sinon (`EMAIL_NOT_VERIFIED`).
- **Avertissement** dans la console et la CLI : le port est ouvert à tout
  Internet, protéger le service (mot de passe, liste d'accès).
- **Plus tard** : alerte de l'équipe sur un trafic anormal d'un port
  (débit, paquets), avec le relevé du trafic des ports.

Et en plus :

- Pas de choix du port public, plage fixe, plafond par conteneur et par
  projet.
- Coupure par l'équipe en un geste ; une organisation suspendue perd ses
  publications (Service supprimé, ports gardés 7 jours).
- Les attaques volumétriques visent l'IP partagée : protection de
  l'hébergeur en amont ; l'IP dédiée (ADR 0025) isolera les clients exposés.
- Le trafic entrant des ports publics passe par l'IP du nœud : la sortie par
  IP dédiée (ADR 0014) ne change rien aux réponses (même connexion).

### 7. Facturation

**Décidé par le propriétaire (2026-12-05)** : inclus en V1, sans compteur ;
le trafic sera compté avec la bande passante sortante quand elle sera
facturée. Décidés le même jour : port public attribué (pas choisi) en V1,
plafonds 5 par conteneur et 10 par projet.

## Lots

| Lot | Contenu |
| --- | --- |
| 1 | API : migration `public_ports`, allocation, validation, chart (Service NodePort, NetworkPolicy, containerPort), routes et permissions, interrupteur, journal, Copilot, tests du chart et du service. Essai k3d : TCP et UDP joints depuis l'hôte, IP source vue par le conteneur, port gardé après redéploiement, refus après retrait. |
| 2 | Console (section Ports publics), CLI, MCP, guide. |
| 3 | Back-office : liste, coupure, plafond. Alerte « plage presque pleine ». |
| 4 | Prod : relevé du pare-feu depuis l'extérieur (§ 3), ouverture de la plage par le propriétaire, interrupteur, preuve TCP et UDP depuis l'extérieur. Fait (2026-12-05). |

## Lot 1 — réalisé (2026-12-05)

- Migration 000104 : table `public_ports` (index uniques partiels : port
  public actif par cluster, port du conteneur actif par conteneur),
  déclencheur qui rend le port quand le conteneur ou le projet est
  supprimé, `organizations.public_ports_enabled`,
  `projects.max_public_ports` (10).
- Service et NetworkPolicy `<conteneur>-public` posés par l'API ; retirés
  par l'activité de désinstallation avant `helm uninstall`.
- Garde du compte : refus si le compte est suspendu ; solde positif exigé
  seulement en facturation réelle prépayée (avant-première et postpayé : pas
  de condition).
- Essai k3d (conteneur busybox, worker) :
  - refus avant autorisation (`PUBLIC_PORTS_NOT_ENABLED`) ; route de l'équipe
    protégée par double authentification (`STEP_UP_REQUIRED`) ;
  - publication TCP 9000 et UDP 9001 → ports 31881 et 32547, réponses reçues
    depuis l'hôte en TCP et en UDP ;
  - IP source préservée (conntrack : le conteneur voit l'IP de l'hôte) ;
  - ports inchangés après un redéploiement (variable modifiée) ;
  - retrait de l'UDP : Service mis à jour, port fermé en quelques secondes
    (synchronisation du cluster) ;
  - suppression du conteneur : Service et politique retirés, ports rendus en
    base.
- Pas encore essayé de bout en bout : le retrait de l'autorisation d'une
  organisation (coupure de toutes ses publications), faute de double
  authentification dans l'essai.

## Lot 2 — réalisé (2026-12-05)

- Console (kweb #144) : onglet **Ports publics** de la fiche du conteneur
  (caché pour un cron, un conteneur géré, ou fonction coupée) ; état « sur
  demande » avec lien vers le support ; avertissement ; adresse copiable ;
  ajout et retrait avec confirmation ; compteurs du conteneur et du projet.
- CLI : `betorun workloads ports list|publish|unpublish` et `deploy
  --publish`. Port écrit `9000` (TCP), `tcp:1883`, `udp:27015` ou
  `27015/udp`. Un refus de publication au déploiement laisse le conteneur
  créé et fait finir la commande en erreur, avec la commande à relancer.
- MCP : `list_public_ports` (lecture), `publish_ports`, `unpublish_ports`.
- Essai sur k3d (organisation d'essai autorisée) : publication TCP et UDP
  depuis la console, la CLI et le MCP ; réponses reçues depuis l'hôte ;
  retrait effectif ; nouveau numéro à la republication ; port rendu à la
  suppression du conteneur ; refus pour un cron.
- Limite connue : la CLI et le MCP lisent la liste puis la remplacent
  (`PUT`). Deux publications simultanées sur le même conteneur peuvent
  s'écraser ; le résultat affiché montre alors la liste réelle. À revoir si
  besoin (opérations d'ajout et de retrait côté API).
- Guide de la documentation (kweb #145) : « Ports publics TCP et UDP »,
  groupe Réseau, après les domaines.

## Lot 3 — back-office (2026-12-05)

- Permissions de l'équipe : `network.publicPorts.list` (lecture,
  métadonnées) et `network.publicPorts.cut` (sensible, sans élévation, comme
  la suspension d'un VPS pour abus). Exploitation (N2) : les deux ;
  astreinte (N1) : les deux ; support (N2) : la lecture (il traite les
  demandes d'activation).
- Routes (back-office seulement) :
  - `GET /admin/public-ports?cluster=&organization_id=` : ports publiés de
    tous les clients (organisation, projet, conteneur, auteur) et occupation
    de la plage de chaque cluster (actifs, quarantaine, libres) ;
  - `POST /admin/public-ports/:id/cut` (motif obligatoire, noté au
    journal) : coupe un port ; les autres ports du conteneur restent ; le
    numéro est gardé 7 jours ;
  - `GET /admin/organizations/:id/public-ports` : autorisation de
    l'organisation et ses ports (accès de l'équipe visible dans le journal
    du client).
- Alerte « plage presque pleine » : à 90 % de la plage d'un cluster (actifs
  et quarantaine), avertissement dans les journaux de l'API à chaque
  publication, et bandeau dans le back-office. Pas de notification poussée :
  l'équipe n'a pas encore de canal d'alerte.
- Option « Port public dédié » (Exposition, formulaire Nouveau conteneur) :
  examinée et retirée (betomanager #198, kweb #146). `service_type`
  LoadBalancer ou NodePort, choisi par le client, ouvrait un port du nœud
  hors de ce cadre (ni autorisation, ni plafond, ni pare-feu) ; l'API
  n'accepte plus que ClusterIP.
- Opérateur : `list_platform_public_ports`, `get_organization_public_ports`
  (lectures), `cut_public_port` (carte sensible).

## Lot 4 — prod (2026-12-05)

- Migration 104 appliquée (sauvegarde `daily/20261205T165120Z` juste avant,
  restore-verify réussi sur elle). Interrupteur `PUBLIC_PORTS_ENABLED=true`
  dans le coffre, lu par l'API, le back-office et le worker
  (betorun-prod-bundle #20, compose #201).
- **Pare-feu (§ 3), relevé tranché** : avec Cilium en remplacement de
  kube-proxy, le trafic NodePort est traité avant iptables, donc **avant
  ufw**. Le TCP 31000-32767 répond depuis Internet sans aucune règle ufw
  (seul `30000:32767/udp` y figure). Aucune règle ajoutée. Conséquence :
  ufw ne protège aucun NodePort du serveur du cluster ; tout Service
  NodePort ou LoadBalancer y est joignable d'Internet. Garde-fous : l'API
  n'accepte plus que ClusterIP côté client (lot 3), les ports publics
  passent par l'autorisation, le plafond et la NetworkPolicy. À faire :
  relevé périodique des Services NodePort/LoadBalancer du cluster, et pare-feu
  d'hôte de Cilium ou règle de bord si un port hors plage doit être fermé.
- **Preuve depuis l'extérieur** (organisation de test, projet
  `essai-ports`, conteneur `worker` busybox, depuis un poste hors du
  serveur) :
  - TCP `ports.apps.bisocloud.com:32124` → `tcp-ok` ;
    UDP `ports.apps.bisocloud.com:32180` → `udp-ok` ;
  - coupure du TCP depuis le back-office (motif) : le port ne répond plus,
    l'UDP du même conteneur reste ; occupation « 1 publié, 1 en
    quarantaine » ;
  - redémarrage du conteneur : port UDP 32180 inchangé et joignable, TCP
    coupé non revenu.
- Remarque : en prod, la coupure n'a pas demandé de code MFA, les modes
  d'IAM de l'exploitant étant en avertissement (`operator_mfa_missing`
  noté au journal) jusqu'au passage en mode bloquant.
- Note pour les essais : le `nc -u -l` de busybox reste attaché au premier
  client UDP ; un second client ne reçoit rien tant que le conteneur n'a
  pas redémarré (limite de l'outil, pas de la plateforme).
