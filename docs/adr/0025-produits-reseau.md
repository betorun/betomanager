# ADR 0025 — Produits réseau : groupes de sécurité, IP fixes, IPv6, équilibreurs de charge, sous-réseaux, DNS et CDN

Statut : proposé (2026-12-04). Aucun lot réalisé. Reprend le pare-feu des
VPS (ADR 0019 § 6, lot 4) et la ligne « Après » de l'ADR 0019 (IP flottante,
équilibreur de charge).

## Contexte

Le propriétaire veut le socle réseau d'un fournisseur cloud complet :

| Produit | Ce que le client obtient |
| --- | --- |
| Réseau privé (VPC) | Ses serveurs, conteneurs et bases se joignent sans passer par Internet. |
| Sous-réseaux et routage | Des zones dans le réseau privé (publique pour le web, privée pour la base) et des règles entre zones. |
| Groupes de sécurité | Le pare-feu de ses ressources : « 443 ouvert à tous, 5432 seulement à mon appli ». |
| Équilibreur de charge | Le trafic réparti entre plusieurs serveurs, une cible en panne écartée. |
| IP fixe | Une adresse publique gardée quand on change de serveur, basculée vers un serveur de secours. |
| IPv6 | Des adresses IPv6 à côté de l'IPv4. |
| DNS | Ses zones hébergées sur un réseau rapide et redondant. |
| CDN | Ses fichiers statiques servis depuis le point le plus proche du visiteur. |

### Ce qui existe (2026-12-04)

- **Réseau privé** : chaque projet a un réseau (module network, règles
  `PolicyRules` posées par des politiques réseau du cluster) ; les VPS s'y
  rattachent (ADR 0019, lots 1 et 2 : modèle, passerelle par projet,
  inscription). Restent le lot 3 (noms `.internal`, VPS ↔ VPS, sens
  conteneurs → VPS, page Réseau) et le lot 4 (pare-feu).
- **Pare-feu des VPS** : modèle et validation seulement
  (`vpc/domain/firewall.go`, `FirewallProvider`, mise en œuvre de test).
- **IP de sortie dédiée** (ADR 0014) : réserve d'adresses par cluster tenue
  par l'équipe, agent réseau qui les monte sur le nœud passerelle, compteur
  et prix `egress_ip_monthly`. L'achat des IP depuis le back-office (lot 2b)
  attend les clés du fournisseur.
- **IPv6** : le module compute connaît déjà l'IPv6 que le fournisseur donne
  à chaque VPS (colonne `ipv6`) ; rien d'autre n'est en IPv6.
- **Domaines** : vérification des domaines des conteneurs et des sites,
  revente préparée (module domainsales, non exposée). Pas d'hébergement de
  zones.
- **Stockage objet** (ADR 0015) : buckets privés ou publics, servis par
  `s3.<domaine>` sur le serveur 1.
- Les VPS sont **coupés en prod** (`COMPUTE_ENABLED=false`) en attendant la
  facturation active.

### Limites du fournisseur actuel des VPS (ADR 0019, vérifié le 2026-11-26)

- Pas de réseau privé natif sur VPS (d'où la passerelle de l'ADR 0019).
- Pare-feu de bord par IP : **sans état**, 20 règles, **IPv4 seulement**.
- IP additionnelles déplaçables d'un serveur à l'autre (/32, 16 par VPS).
  L'adresse doit aussi être configurée dans le système du VPS.
- Équilibreur de charge et IP flottante natifs : seulement sur un autre
  produit du fournisseur (écarté par l'ADR 0019).

## Décision

### 1. Principes communs à tous les produits

1. **Marque blanche.** Le produit parle de groupes de sécurité, d'IP
   fixes, d'équilibreurs, de sous-réseaux, de zones DNS et de CDN. L'API,
   la CLI, la console, les codes d'erreur et le journal ne nomment jamais
   l'outil, l'hébergeur ou le partenaire : ni OVH, Proxmox, Kubernetes,
   Cilium, WireGuard, ni le nom d'un partenaire DNS ou CDN.
2. **Une interface par produit, une suite de contrat, des capacités.**
   Comme `VPCBackend` et `FirewallProvider` : chaque mise en œuvre passe la
   même suite de tests et publie ses capacités (nombre de règles, avec ou
   sans état, IPv6, haute disponibilité). La console et l'API lisent ces
   capacités ; une limite d'un hébergeur n'est jamais une règle du produit.
   Le nom de la mise en œuvre est gardé en base, jamais rendu par l'API.
3. **La base est la source de vérité.** L'API écrit l'état voulu ; une
   réconciliation périodique applique et corrige l'écart (même modèle que
   le VPC). Les boucles passent par l'exécuteur de l'ADR 0024 dès qu'il
   existe.
4. **Ressources du projet, dans sa région.** Chaque ressource appartient à
   un projet et à la région de son cluster. Une limite par projet, réglable
   au back-office (`project_limits`), borne chaque sorte de ressource.
5. **IAM.** Permissions `network.<collection>.<verbe>`, `dns.…` et
   `cdn.…` (§ 9), rôles prédéfinis, actions sensibles avec double
   authentification. Chaque nouvelle route a sa décision Copilot et sa
   question dans `TestCopilotFeatureMap`, dans le même lot.
6. **Journal d'organisation** : chaque création, changement, rattachement,
   suppression et refus.
7. **Facturation.** Chaque produit payant a son compteur et sa clé de prix
   dans la grille, jamais de prix dans le code. **Les prix sont une
   décision du propriétaire** : ce texte n'en propose aucun. Un produit dont
   le coût suit le trafic (CDN, § 8) n'ouvre pas sans prix fixé.
8. **Délai de grâce et purge** comme les autres ressources : pendant le
   délai, rien n'est facturé et l'accès public est coupé (IP fixe
   détachée mais gardée, équilibreur arrêté, endpoint CDN désactivé, zone
   DNS gardée) ; la purge libère tout.

### 2. Groupes de sécurité

**Modèle.** Un groupe de sécurité (`security_groups`) appartient à un
projet : nom unique dans le projet, description, **règles d'entrée**.
Chaque règle : protocole (TCP, UDP, ICMP, tous), port ou plage, source.
Une source est un bloc IPv4 ou IPv6, `internet` (tout), ou **un autre
groupe du projet** (« 5432 seulement depuis le groupe `app` »).

- Les règles **autorisent** seulement, sans ordre : ce qui n'est autorisé
  par aucun groupe est refusé. Le modèle est **avec état** : les réponses
  d'une connexion permise passent toujours.
- Une ressource porte **jusqu'à 5 groupes** ; ses droits sont l'union de
  leurs règles. Un groupe s'attache à des VPS, des conteneurs, des bases et
  des équilibreurs du projet.
- **Groupe `default`** créé avec chaque projet : il reproduit exactement la
  politique actuelle (`PolicyRules`). Une ressource sans groupe choisi
  porte `default` : rien ne change pour les clients existants.
- **Règles réservées à betorun**, ajoutées par la mise en œuvre et jamais
  modifiables : santé et entrée de la plateforme (routeur web, passerelle du
  réseau privé, sondes), port 25 sortant fermé, isolement entre projets.
- **Sortant** : V1 garde la règle actuelle (`EgressPorts`, jamais le 25).
  Des règles sortantes par groupe viendront plus tard.
- Modèle proposé à la création d'un VPS : « SSH seulement ».

**Mise en œuvre** (`SecurityGroupEnforcer`, une par sorte de membre) :

| Membre | Trafic venant d'Internet | Trafic venant du réseau privé |
| --- | --- | --- |
| Conteneur, base | Routeur web de la plateforme (80/443 seulement, comme aujourd'hui) | Politique réseau du cluster, par étiquette de groupe (source « groupe » = étiquette, source « bloc » = règle d'adresses) |
| VPS (fournisseur actuel) | Pare-feu de bord du fournisseur (`FirewallProvider`) : règles compilées en règles sans état | Passerelle du projet : elle filtre avant de relayer vers le VPS |
| VPS (Proxmox) | Pare-feu Proxmox, avec état | Même pare-feu |
| Équilibreur | Le proxy de l'équilibreur | Politique réseau du cluster |

- **Pare-feu sans état** : la compilation ajoute les règles réservées de
  retour (TCP `established`, réponses UDP DNS et NTP). Si les règles du VPS
  dépassent la capacité (16 règles du client aujourd'hui), l'API refuse
  avec `SECURITY_GROUP_TOO_MANY_RULES` et le nombre permis ; rien n'est
  appliqué à moitié.
- Un pare-feu posé par le client dans son VPS reste possible, mais il n'est
  pas une garantie de la plateforme (le client est root) : le produit ne
  s'appuie que sur ce que betorun contrôle.
- Le module network affiche les groupes à la place des règles fixes ; les
  règles de `PolicyRules` deviennent celles du groupe `default`.

### 3. IP fixes

**Modèle.** Une IP fixe (`static_ips`) est réservée par un projet dans une
région. Elle est **libre** ou **rattachée** à un VPS ou à un équilibreur
du projet. La basculer vers un autre VPS (secours) se fait en un appel
(`POST /projects/:id/static-ips/:ip/attach`), sans la rendre. Elle est
facturée même libre, pour qu'une adresse ne soit pas gardée sans usage. DNS
inverse : comme pour les VPS (`compute.vps.network` aujourd'hui).

**Réserve commune.** La réserve de l'ADR 0014 devient la **réserve des
adresses publiques d'une région** : chaque adresse a un usage (`egress`,
`static`, `load_balancer`) et un porteur. L'équipe l'alimente au
back-office ; l'achat chez le fournisseur depuis le back-office est le
lot 2b de l'ADR 0014. Les `egress_addresses` existantes y sont migrées
sans changer le produit « IP de sortie ».

**Mise en œuvre** (`StaticIPProvider`) :

- **Fournisseur actuel** : IP additionnelle déplacée vers le VPS par l'API du
  fournisseur. L'adresse doit aussi être configurée dans le système du VPS :
  par le script de premier démarrage pour un VPS neuf, par une commande à
  lancer en root pour un VPS existant (même principe que le rattachement au
  réseau privé). La console montre l'état vu par le réseau (l'adresse répond
  ou non). Capacité : 16 IP par VPS.
- **Proxmox** : bloc routé vers les machines betorun, déplacement natif.
- **Équilibreur** : l'adresse est montée sur un nœud d'entrée par l'agent
  réseau du cluster (ADR 0014, lot 2), qui sait déjà le faire.

**Facturation** : compteur horaire `static_ip`, plafonné au mois ; prix
`static_ip_monthly`.

### 4. IPv6

1. **Entrée des conteneurs et des sites en IPv6.** Le routeur web écoute
   aussi en IPv6 et la plateforme publie des enregistrements AAAA pour les
   adresses automatiques (`*.apps.<domaine>`, sites). Le cluster reste en
   IPv4 à l'intérieur : le visiteur arrive en IPv6, le conteneur ne change
   pas. C'est la partie la plus utile pour le moins de risque.
2. **VPS** : l'IPv6 donnée par le fournisseur est affichée (console, CLI,
   API). Un groupe de sécurité accepte des sources IPv6. **Sur un hébergeur
   dont le pare-feu ne couvre pas l'IPv6** (`Capabilities().IPv6 = false`,
   le cas actuel), l'IPv6 publique du VPS n'est pas filtrée par ses groupes :
   elle reste **désactivée par défaut** à l'installation (script de premier
   démarrage), et le client l'active en connaissance de cause, avec un
   avertissement dans la console. Le lot 0 vérifie que la limite existe
   toujours.
3. **Plus tard** : réseau privé et cluster en IPv4 et IPv6.

### 5. Équilibreurs de charge

**Modèle.** Un équilibreur (`load_balancers`) appartient à un projet et à
une région :

- une **IP publique** prise dans la réserve (§ 3), gardée tant qu'il existe,
  et son IPv6 ;
- des **écouteurs** : TCP (port d'entrée → port des cibles) ou HTTP/HTTPS
  (terminaison TLS avec certificat automatique pour un domaine vérifié,
  redirection HTTP → HTTPS) ;
- des **cibles** : VPS du projet rattachés au réseau privé (adresse privée
  et port). Les conteneurs n'en ont pas besoin : leurs copies sont déjà
  réparties par la plateforme, et la doc le dit ;
- un **contrôle de santé** par écouteur (TCP ou chemin HTTP, intervalle,
  seuils d'entrée et de sortie) ; une cible en échec ne reçoit plus rien et
  revient seule ;
- un **algorithme** : tour à tour (défaut) ou moins de connexions ;
- des groupes de sécurité (§ 2) pour filtrer l'entrée.

**Mise en œuvre** (`LoadBalancerBackend`) : un proxy géré par betorun dans
l'espace du projet, comme la passerelle du réseau privé (image figée, sans
droits élargis, ressources réservées hors de la limite du client). L'IP
publique est montée sur un nœud d'entrée par l'agent réseau ; le proxy
joint les VPS par leurs adresses privées (sens conteneurs → VPS : ADR 0019,
lot 3, préalable). Sur Proxmox ou chez un fournisseur qui en offre un,
l'équilibreur natif sera une autre mise en œuvre.

- **Haute disponibilité** : V1 = un proxy redémarré par le cluster ; deux
  copies sur deux nœuds avec bascule de l'IP ensuite (capacité `HA`,
  affichée).
- État par cible (saine, en échec, depuis quand) dans la console et l'API.

**Facturation** : compteur horaire `load_balancer`, prix
`load_balancer_monthly`. Le trafic est mesuré par équilibreur, non facturé
en V1, pour décider plus tard.

### 6. Sous-réseaux et routage

Les conteneurs du projet ont les adresses du cluster, pas celles du
réseau privé : un découpage en plages ne les concerne pas. Le produit est
donc **logique** :

- un **sous-réseau** (`subnets`) est une zone du réseau privé d'un projet,
  **publique** ou **privée**. Chaque membre (VPS, conteneur, base,
  équilibreur) est dans une zone ; défaut : publique pour un conteneur web
  et un équilibreur, privée pour une base, un service, un worker et un VPS ;
- une zone privée n'a **jamais d'entrée depuis Internet** : la plateforme
  refuse d'y mettre une IP fixe, un domaine ou un équilibreur, et pose une
  règle réservée qui ferme l'entrée publique du VPS ;
- la **table de routage** du projet dit quelle zone joint quelle autre
  (ports compris). Elle est compilée dans les mêmes mises en œuvre que les
  groupes de sécurité (§ 2), dont elle dépend ;
- un VPS reçoit son adresse privée dans la sous-plage de sa zone (le /24 du
  VPC est découpé en /26), pour que l'adresse se lise.

Routes vers l'extérieur (passerelle NAT dédiée, VPN vers les locaux du
client) : plus tard, avec Proxmox.

### 7. DNS

**Modèle.** Une zone DNS (`dns_zones`) appartient à un projet : un domaine
du client, ses enregistrements (A, AAAA, CNAME, MX, TXT, SRV, CAA) et des
**alias vers les ressources** (site, conteneur web, équilibreur, IP fixe),
tenus à jour par la plateforme quand l'adresse change. Les serveurs de noms
portent un nom à betorun (`ns1.<domaine-dns>` …), jamais celui du
partenaire. La console vérifie la délégation et dit au client quoi changer
chez son registraire. Un domaine acheté chez betorun (domainsales) reçoit
sa zone à l'achat. Héberger la zone vérifie aussi le domaine pour les
conteneurs et les sites, sans enregistrement à copier.

**Mise en œuvre** (`DNSProvider` : `CreateZone`, `ApplyRecords`
(remplace tout), `DeleteZone`, `Nameservers`, `Delegation`). L'Anycast
demande un réseau de points de présence et un numéro d'opérateur : betorun
**revend en marque blanche** le DNS d'un partenaire. Choix du partenaire :
**décision du propriétaire**, sur ces critères :

- API complète, serveurs de noms à notre nom, DNSSEC ;
- points de présence **en Afrique** (Ouest, Centre, Est, Sud), mesurés
  depuis les pays visés ;
- prix par zone et par requête, facturation en compte unique ;
- export des zones (format BIND), pour pouvoir changer de partenaire.

Secours prévu par l'interface : serveurs de noms propres sur deux régions
(sans Anycast).

**Facturation** : compteur `dns_zone` (zone hébergée, par mois), prix
`dns_zone_monthly`. Les requêtes sont mesurées, non facturées en V1.

### 8. CDN

**Modèle.** Un point de diffusion (`cdn_endpoints`) appartient à un
projet. Origine : un **bucket public** (ADR 0015), un **site statique** ou
un **conteneur web** du projet. Adresse automatique
`<id>.cdn.<domaine>` et domaine personnalisé vérifié (certificat
automatique). Réglages : durée de cache (ou celle de l'origine),
compression, HTTPS forcé. Actions : **purger** tout ou un chemin,
activer en un clic depuis la carte d'un bucket public ou d'un site.
Statistiques : trafic, taux de cache.

**Mise en œuvre** (`CDNProvider`) : réseau d'un partenaire en marque
blanche, mêmes critères que le DNS (points de présence en Afrique, API,
domaines à notre nom). Un bucket privé n'est pas une origine en V1.

**Facturation** : le coût suit le trafic. Compteur `cdn_traffic` en Go,
prix `cdn_traffic_gb` ; le produit n'ouvre pas tant que ce prix n'est
pas fixé. Plafond mensuel par projet (réglable par le client) : atteint,
le point de diffusion renvoie vers l'origine au lieu de facturer
davantage, et une alerte part aux propriétaires et éditeurs.

### 9. IAM

| Collection | Lecteur | Éditeur | Propriétaire (sensible) |
| --- | --- | --- | --- |
| `network.securityGroups` | `list`, `get` | `create`, `update`, `attach` | `delete` |
| `network.staticIps` | `list`, `get` | `create`, `attach` | `delete` (l'adresse peut aller à un autre client) |
| `network.loadBalancers` | `list`, `get` | `create`, `update` | `delete` |
| `network.subnets` | `list`, `get` | `create`, `update` | `delete` |
| `dns.zones`, `dns.records` | `list`, `get` | `dns.records.update` | `dns.zones.create`, `dns.zones.delete` |
| `cdn.endpoints` | `list`, `get` | `create`, `update`, `purge` | `delete` |

Rôles prédéfinis : `roles/network.admin`, `roles/network.viewer`,
`roles/dns.admin`, `roles/cdn.admin`. Traductions des permissions dans le
même lot.

### 10. Copilot et Opérateur

- **Lecture** (outils) : groupes, IP fixes, équilibreurs et état des
  cibles, zones et enregistrements, points de diffusion et leurs
  statistiques.
- **Écriture à risque moyen** : créer ou modifier un groupe, réserver une
  IP fixe, créer un équilibreur ou un point de diffusion, purger un cache,
  modifier des enregistrements. Le prix vient de `get_price_catalog` avant
  toute proposition d'un produit payant.
- **Actions fortes** (`asStrong`) : supprimer un groupe attaché, rendre ou
  détacher une IP fixe, supprimer un équilibreur, une zone DNS ou un point
  de diffusion.
- **Opérateur** : lecture de l'état et des écarts de réconciliation ; aucune
  action sur les ressources des clients.

### 11. Console et CLI

Groupe **Réseau** de la barre latérale : Réseau privé (avec les
sous-réseaux), Groupes de sécurité, IP fixes, Équilibreurs de charge,
Zones DNS, CDN, Domaines (revente). Une entrée n'apparaît qu'une fois son
produit ouvert (interrupteur par produit, comme `domainStoreOpen`). CLI :
`betorun network sg|ip|lb|subnet …`, `betorun dns …`, `betorun cdn …`.

## Découpage

| Lot | Contenu |
| --- | --- |
| 0 | Vérifications, sans code : pare-feu de bord du fournisseur (IPv6, nombre de règles, réponses UDP), configuration d'une IP additionnelle dans le système d'un VPS, entrée IPv6 du routeur web sur les nœuds actuels. Liste de partenaires DNS et CDN mesurés depuis l'Afrique, pour le choix du propriétaire. |
| 1 | Groupes de sécurité : modèle, groupe `default`, API, conteneurs et bases par la politique réseau du cluster, VPS par le pare-feu du fournisseur (remplace le lot 4 de l'ADR 0019), page, CLI, IAM, Copilot, doc. |
| 2 | Réserve commune des adresses publiques (migration de `egress_addresses`), IP fixes (VPS), IPv6 : entrée des conteneurs et des sites, affichage et activation sur les VPS. |
| 3 | Équilibreurs de charge. Préalable : ADR 0019 lot 3 (sens conteneurs → VPS). |
| 4 | DNS, après le choix du partenaire. |
| 5 | CDN, après le choix du partenaire et la fixation du prix au Go. |
| 6 | Sous-réseaux et table de routage, sur les mises en œuvre du lot 1. |
| Proxmox | Mises en œuvre natives (pare-feu avec état, IP routées, équilibreur), sans changement de produit. |

Les lots qui touchent les VPS n'ouvrent en prod qu'avec les VPS
(`COMPUTE_ENABLED`, facturation active). Chaque lot a ses essais de bout
en bout et sa suite de contrat.

## Options écartées

- **Produits natifs du Public Cloud du fournisseur** (équilibreur, IP
  flottante, réseau privé) : autre produit, autres prix, et dépendance à un
  fournisseur que Proxmox doit remplacer (déjà écarté par l'ADR 0019).
- **IP Load Balancing du fournisseur** : n'accepte pas les VPS.
- **Anycast propre** (numéro d'opérateur, annonces BGP) : il faut des points
  de présence sur plusieurs continents ; hors de portée aujourd'hui.
- **CDN maison dans les clusters** : une seule région aujourd'hui, donc
  aucun gain de proximité. Il pourra compléter le partenaire quand des
  clusters existeront dans plusieurs pays d'Afrique (mise en œuvre de plus).
- **Groupes de sécurité appliqués seulement dans le VPS du client** : le
  client est root et peut les retirer ; la plateforme ne garantirait rien.
- **Règles ordonnées avec refus** (modèle du pare-feu de l'ADR 0019) :
  plus difficile à composer entre plusieurs groupes et à relire. Autoriser
  seulement, avec état, est le modèle que les développeurs connaissent ; le
  refus explicite reste possible plus tard sur une liste d'accès à part.
- **Vrais sous-réseaux de couche 3 tout de suite** : les conteneurs ont les
  adresses du cluster, la passerelle relaie déjà ; beaucoup de complexité
  pour un résultat que les zones logiques donnent.
- **Cluster en double pile IPv4/IPv6 dès maintenant** : migration lourde du
  réseau des clusters, alors que l'entrée IPv6 couvre le besoin des
  visiteurs.

## Conséquences

- Six nouveaux produits facturables : leurs prix sont à fixer par le
  propriétaire avant ouverture. Rien n'est proposé ici.
- DNS et CDN dépendent d'un partenaire : l'interface et l'export des zones
  gardent la porte ouverte, et son nom n'apparaît nulle part côté client.
- L'équilibreur et l'IP de sortie partagent les nœuds d'entrée et leur
  bande passante : à mesurer avant de monter en charge.
- Un VPS du fournisseur actuel garde des limites (16 règles, pas d'IPv6
  filtrée, IP à configurer dans le système) : les capacités les affichent
  et Proxmox les lève.
- Le groupe `default` garde le comportement actuel : aucun client existant
  ne voit de changement tant qu'il ne crée pas de groupe.
