# ADR 0022 — Facturation côté client : payer, comprendre, justifier

Statut : accepté. Date : 2026-12-02. Lot A codé le 2026-12-03 (migration 000096) ; lot B codé le 2026-12-03 (migration 000097) ; lot C codé le 2026-12-03 (migration 000098) ; lot D codé le 2026-12-03 (migration 000099) sur l'API de XYKPay, à essayer sur son bac à sable avant d'ouvrir les paiements.
Complète l'[ADR 0012](0012-facturation.md) (facturation prépayée), qui reste la
référence pour la mesure, les prix, le grand livre et la suspension.

## Contexte

Le socle de l'ADR 0012 est codé : wallet par organisation, grand livre en
partie double, recharge XYKPay, factures et reçus PDF, budgets par projet,
plans, postpayé, suspension et reprise. Il manque ce qui fait qu'un client
paie sans friction, comprend ce qu'il paie et peut le justifier à un
comptable.

Deux décisions restent ouvertes et bloquent l'encaissement réel :
l'**entité légale** (pays, TVA, mentions des factures) et l'**agrégateur de
paiement** (XYKPay ou un autre, opérateurs et pays couverts). Ce document ne
les tranche pas : tout ce qu'il décrit se règle ensuite dans
l'administration, sans code.

Aucun montant n'est fixé ici : montants des codes, seuils et durées vivent
dans la grille (`billing_catalogs`) ou sont saisis par l'équipe.

## Décisions

### 1. Crédit de bienvenue par codes d'invitation

Le crédit d'essai de l'ADR 0012 n'est accordé qu'à la première recharge
réussie (une fois par numéro Mobile Money). Sans agrégateur, personne ne le
reçoit. On ajoute des **codes d'invitation**, qui marchent dès maintenant.

- **Création par l'équipe** (back-office) : montant, monnaie, durée de
  validité du crédit (jours), date de fin du code, nombre maximal
  d'utilisations, libellé de campagne (« pilote », « partenaire X »…).
  Permission nouvelle `billing.promoCodes.manage`, double authentification
  récente.
- **Format** : `BISO-XXXX-XXXX`, alphabet sans caractères ambigus (pas de
  0/O, 1/I), saisi sans tenir compte de la casse. Le code est stocké sous
  forme d'empreinte : la table ne permet pas de les relire.
- **Utilisation par le client** : champ « J'ai un code » dans la page
  Facturation. Permission `billing.accounts.update`, avec la double
  authentification récente qu'elle exige comme toute modification de la
  facturation (la console la demande puis rejoue la requête).
- **Effet** : un crédit offert (`CreditGrant`, motif `promo:<id du code>`),
  écrit au grand livre comme les autres crédits offerts, consommé avant
  l'argent payé, qui expire à la fin de sa validité.
- **Anti-abus** :
  - un code donné ne sert qu'une fois par organisation ;
  - **une seule campagne de bienvenue par personne** : une propriétaire de
    plusieurs organisations n'en profite qu'une fois ;
  - essais limités (5 par heure et par organisation, plus une limite
    globale) : on ne devine pas un code par force brute ;
  - utilisation inscrite au journal de l'organisation.
- **Seulement pour une organisation dont la facturation est active.** Sinon,
  le crédit expirerait sans servir. Avant l'agrégateur, l'équipe n'active la
  facturation que pour des pilotes qu'elle accompagne. Quand leur crédit est
  épuisé, l'organisation retombe sur l'offre gratuite ou est suspendue selon
  les règles de l'ADR 0012.
- Le crédit à la première recharge reste en place. Les deux se cumulent.

### 2. Lien de paiement partageable

En Afrique, celui qui utilise la plateforme n'est souvent pas celui qui
paie (patron, client d'une agence, parent). Le client crée un **lien de
paiement** qu'il envoie par WhatsApp ou par e-mail. La personne qui paie
recharge le wallet depuis son propre téléphone, sans compte Bisorun.

- **Création** : permission `billing.payments.create` (comme une recharge),
  double authentification récente. Montant fixe, ou libre entre les bornes
  de recharge de la grille. Expiration réglable de 1 à 30 jours (7 par
  défaut, fixé dans le code). Usage unique. Révocable à tout moment. Au
  plus 10 liens ouverts et 30 créations par jour par organisation.
- **Jeton** : 32 octets aléatoires dans l'URL
  (`console.bisocloud.com/payer/<jeton>`), stocké sous forme d'empreinte.
- **Ce que voit la personne qui paie** : le nom de facturation de
  l'organisation, le montant et le choix de l'opérateur. **Jamais** le solde,
  les projets, les ressources ni les membres.
- **Paiement** : même parcours qu'une recharge (intention idempotente,
  demande poussée, webhook signé), avec les mêmes limites de débit. Une
  seule demande en attente par lien, et 5 demandes au plus : un lien ne
  sert pas à pousser des demandes vers des numéros pris au hasard.
- **Crédit d'essai** : une recharge par lien ne réclame pas le crédit de
  première recharge. Le numéro est celui de la personne qui paie, pas celui
  du client.
- **Reçu** : envoyé aux contacts de facturation de l'organisation. La
  personne qui paie voit une page de confirmation. Son numéro est masqué
  dans la console (`+237 6•• ••• •42`).

### 3. Recharge : opérateur, pays, montants suggérés

- Choix du pays et de l'opérateur, limité à ceux que l'agrégateur couvre.
  La liste vient de l'agrégateur, pas du code (`/public/network` de
  XYKPay, gardée 10 minutes). Le numéro doit être du pays de l'opérateur.
- **Montants suggérés** calculés sur la consommation réelle : « 1 mois au
  rythme actuel », « 3 mois ». Un champ libre reste disponible, dans les
  bornes. Arrondis aux 500 supérieurs, ramenés dans les bornes.

### 4. Comprendre et anticiper

- **Jours restants** au rythme moyen des 7 derniers jours, en haut de la
  page Facturation et dans la barre de la console quand il en reste moins de
  7.
- **Consommation jour par jour** sur 30 jours, par projet et par type de
  ressource, tirée des lignes d'usage existantes.
- **Crédits offerts séparés de l'argent payé**, chacun avec sa date
  d'expiration.
- **Alertes réglables** par organisation : seuil en jours ou en montant, en
  plus des alertes fixes de l'ADR 0012 (7 jours, 2 jours, zéro), qui restent.
  Une alerte au franchissement, réarmée quand le solde remonte ; pas de
  doublon si une alerte fixe part au même moment.
- **Contacts de facturation** : les propriétaires et les administrateurs
  facturation (`roles/billing.admin`) de l'organisation, plus jusqu'à 3
  adresses externes (comptable), confirmées par un lien valable 7 jours
  avant de recevoir quoi que ce soit. Chaque e-mail envoyé à une adresse
  externe porte un lien d'arrêt signé (et l'arrêt en un clic des
  messageries). Ils reçoivent les alertes de solde, les relances de facture
  et les avis avant suppression des données.

### 5. Justifier auprès d'un comptable

- **Avoirs.** Une facture est immuable. On corrige une erreur ou on rend de
  l'argent par un avoir :
  - séquence propre et sans trou (`AV-AAAA-NNNNNN`) ;
  - lié à une facture, montant au plus égal à ce qui reste de cette facture ;
  - TVA inversée selon les règles de la facture d'origine ;
  - écriture inverse au grand livre, l'argent revient **au wallet** (le
    remboursement vers Mobile Money n'est pas couvert ici) ;
  - émis par l'équipe, permission nouvelle `billing.creditNotes.create`
    (sensible : double authentification récente ; validation à deux
    au-delà du seuil des ajustements), motif obligatoire ;
  - PDF archivé.
- **Relevé mensuel** en PDF, produit le 1er du mois pour le mois écoulé :
  solde d'ouverture, recharges, crédits offerts, consommation par projet,
  solde de clôture.
- **Export CSV** des mouvements sur une période choisie (colonnes fixes,
  montants en unités de la monnaie, dates en UTC).
- **Identifiant fiscal** : le champ existe déjà dans les informations de
  facturation (`tax_id`). Il prend un libellé selon le pays (NIU, NINEA,
  IFU…) et reste facultatif.
- **Pro forma** pour les entreprises qui paient par virement : PDF d'un
  montant, numéroté à part (`PF-`), qui n'est pas une facture (ni TVA, ni
  écriture), valable 30 jours, 20 par jour au plus. Le virement reçu est
  saisi par l'équipe (route existante d'enregistrement d'un paiement), qui
  crédite le solde ; les reçus restent ceux des recharges mobile money.

### 6. Règles communes

- Toute route nouvelle a sa décision Copilot (guide, carte ou hors Copilot)
  et sa question dans `TestCopilotFeatureMap`, dans le même lot.
- Montants entiers en millièmes de la monnaie, arrondis à l'affichage
  seulement (ADR 0012, décision 8).
- XAF et XOF, jamais « FCFA » dans l'interface.

## Lots

| Lot | Contenu | Dépend de |
|---|---|---|
| A | Codes d'invitation (back-office et console), jours restants, consommation jour par jour, crédits offerts détaillés | rien |
| B | Avoirs, relevé mensuel, export CSV, libellé de l'identifiant fiscal, pro forma | rien (mentions légales à compléter avec l'entité) |
| C | Alertes réglables, contacts de facturation | rien |
| D | Lien de paiement, choix de l'opérateur, montants suggérés | agrégateur |

Les lots A à C peuvent être livrés avant l'agrégateur. Le lot D se code sur
le bac à sable de l'agrégateur retenu.

## Points ouverts

1. Entité légale et pays : TVA, mentions des factures, avoirs et relevés.
2. Agrégateur de paiement : opérateurs, pays, frais, délai de règlement.
3. Montants : crédit des codes de bienvenue, bornes de recharge, seuils. À
   fixer par le propriétaire dans l'administration.

## Alternatives écartées

- **Crédit automatique à l'inscription** : sans vérification de numéro (pas
  encore de SMS), des e-mails jetables suffisent à créer des comptes en
  série.
- **Remboursement des avoirs vers Mobile Money** : dépend de l'agrégateur et
  ouvre une voie de fraude (recharge puis remboursement vers un autre
  numéro). Le wallet suffit pour commencer.
- **Lien de paiement réutilisable** : un lien qui circule encaisse plusieurs
  fois sans que le client le sache. On préfère un lien à usage unique, à
  recréer.
