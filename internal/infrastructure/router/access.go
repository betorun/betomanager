package router

import (
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/thekrauss/kubemanager/internal/iam"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
)

type accessKind int

const (
	accessPublic accessKind = iota + 1
	accessAuthenticated
	accessPermission
	accessClusterAgent
)

// Access : qui peut appeler une route. Argument obligatoire de AddRoute :
// une route ne peut pas être déclarée sans contrôle d'accès explicite, et une
// valeur vide fait échouer le démarrage (registerGroup).
type Access struct {
	kind accessKind
	// delegable : route Authenticated() ouverte aux jetons délégués
	// (sts.MethodDelegated). Faux par défaut : RefuseDelegated s'applique.
	delegable  bool
	permission iam.Permission
	guard      gin.HandlerFunc
	summary    string
}

// Public : sans authentification (login, callbacks OAuth…). Les routes
// publiques sont transmises à l'AuthMiddleware, plus de liste à tenir à jour.
func Public() Access {
	return Access{kind: accessPublic, summary: "publique"}
}

// Authenticated : tout principal authentifié ; le handler ne touche qu'aux
// données de l'appelant (son profil, ses sessions, son organisation personnelle).
func Authenticated() Access {
	return Access{kind: accessAuthenticated, guard: security.RefuseDelegated,
		summary: "tout utilisateur authentifié (données de l'appelant uniquement)"}
}

// AuthenticatedDelegable : comme Authenticated, mais aussi pour un agent de
// betorun (Copilot) agissant au nom de la personne. À réserver aux lectures
// dont le résultat est déjà filtré par les droits de l'appelant (ex. GET
// /projects) : la route ne doit rien modifier du compte.
func AuthenticatedDelegable() Access {
	return Access{kind: accessAuthenticated, delegable: true,
		summary: "tout utilisateur authentifié, ou le Copilot en son nom (données de l'appelant uniquement)"}
}

// guards : fabrique les accès qui ont besoin du middleware de sécurité.
type guards struct {
	mw *security.MiddlewareManager
}

func newGuards(app *App) guards {
	return guards{mw: app.Security.Middleware}
}

// Perm : permission IAM sur la ressource donnée par resolve.
func (g guards) Perm(p iam.Permission, resolve security.ResourceResolver) Access {
	return Access{kind: accessPermission, permission: p, guard: g.mw.Require(p, resolve),
		summary: "permission IAM `" + p.String() + "`"}
}

// PermAll : toutes ces permissions sur la même ressource (ex. dupliquer :
// créer dans le projet et modifier les variables de la source).
func (g guards) PermAll(resolve security.ResourceResolver, perms ...iam.Permission) Access {
	checks := make([]gin.HandlerFunc, 0, len(perms))
	names := make([]string, 0, len(perms))
	for _, p := range perms {
		checks = append(checks, g.mw.Require(p, resolve))
		names = append(names, p.String())
	}
	summary := "permissions IAM `" + strings.Join(names, "`, `") + "`"
	return Access{kind: accessPermission, permission: perms[0], summary: summary, guard: func(c *gin.Context) {
		for _, check := range checks {
			if check(c); c.IsAborted() {
				return
			}
		}
	}}
}

// PermFor : la permission dépend de la ressource (ex. getIamPolicy d'une
// organisation ou d'un projet).
func (g guards) PermFor(permFor func(iam.ResourceName) (iam.Permission, error), resolve security.ResourceResolver) Access {
	return Access{kind: accessPermission, guard: g.mw.RequireFor(permFor, resolve),
		summary: "permission IAM `*.getIamPolicy` / `*.setIamPolicy` selon le type de ressource"}
}

// PersonPerm : permission IAM, et l'appelant doit être la personne elle-même
// (jamais un jeton délégué) : ex. un jeton remis à la CLI de la personne.
func (g guards) PersonPerm(p iam.Permission, resolve security.ResourceResolver) Access {
	a := g.Perm(p, resolve)
	check := a.guard
	a.summary = "permission IAM `" + p.String() + "` ; la personne elle-même, jamais un agent en son nom"
	a.guard = func(c *gin.Context) {
		if security.RefuseDelegated(c); c.IsAborted() {
			return
		}
		check(c)
	}
	return a
}

// PersonOrServiceAccount : une personne avec personPerm (comme PersonPerm),
// ou un compte de service avec saPerm (opérateur Kubernetes Bisonet,
// ADR 0028). Pour un compte de service, seule saPerm compte : personPerm ne
// lui ouvre rien ; pour une personne, saPerm ne lui ouvre rien. Un jeton
// délégué reste refusé. La permission est vérifiée avant le handler, qui ne
// tourne pas après un refus.
func (g guards) PersonOrServiceAccount(personPerm, saPerm iam.Permission, resolve security.ResourceResolver) Access {
	person := g.PersonPerm(personPerm, resolve)
	sa := g.mw.Require(saPerm, resolve)
	person.summary = "permission IAM `" + personPerm.String() +
		"` pour la personne elle-même, jamais un agent en son nom, ou `" + saPerm.String() + "` pour un compte de service"
	check := person.guard
	person.guard = func(c *gin.Context) {
		if security.RefuseDelegated(c); c.IsAborted() {
			return
		}
		if p, ok := security.PrincipalFromContext(c); ok {
			if kind, _, err := p.Parse(); err == nil && kind == iam.KindServiceAccount {
				sa(c)
				return
			}
		}
		check(c)
	}
	return person
}

// PersonWithRecentMFA : une personne (jeton de session, ni clé ni jeton
// délégué) avec un second facteur récent, sans permission : accepter une
// invitation dans l'équipe (ADR 0021 §8).
func (g guards) PersonWithRecentMFA() Access {
	mfa := g.mw.RequireRecentMFA()
	return Access{kind: accessAuthenticated, summary: "la personne elle-même, avec un second facteur récent",
		guard: func(c *gin.Context) {
			if security.RefuseDelegated(c); c.IsAborted() {
				return
			}
			mfa(c)
		}}
}

// RecentAuthentication : la garde a, puis une authentification de la
// personne (connexion ou confirmation d'identité) de moins de maxAge ;
// sinon STEP_UP_REQUIRED (accord d'une connexion SSH, ADR 0017 de Bisonet).
func (g guards) RecentAuthentication(a Access, maxAge time.Duration) Access {
	return a.then(g.mw.RequireRecentAuthentication(maxAge),
		fmt.Sprintf(" ; authentification de moins de %d minutes (connexion ou confirmation d'identité)", int(maxAge.Minutes())))
}

// ClusterAgent : watcher d'un cluster : compte de service système du cluster
// visé par la requête, avec clusters.clusters.report (iam.md §7.4).
func (g guards) ClusterAgent(ref security.ClusterRef) Access {
	return Access{kind: accessClusterAgent, permission: iam.ClustersReport,
		guard:   g.mw.RequireClusterAgent(ref),
		summary: "agent du cluster visé (compte de service système), permission IAM `clusters.clusters.report`"}
}

// then : la garde, puis check (exécuté seulement si la garde laisse passer).
func (a Access) then(check gin.HandlerFunc, note string) Access {
	guard := a.guard
	a.guard = func(c *gin.Context) {
		if guard != nil {
			if guard(c); c.IsAborted() {
				return
			}
		}
		check(c)
	}
	a.summary += note
	return a
}

// DataRead : la route lit des données du client (logs, variables). Si
// l'organisation l'a demandé, chaque lecture entre au journal d'audit.
func (a Access) DataRead() Access {
	return a.then(security.MarkDataAccess, " ; lecture inscrite au journal d'accès aux données si l'organisation l'active")
}

// Staff : route du staff qui touche aux données d'un client : motif exigé
// (en-tête X-Betorun-Justification), accès inscrit au journal du client.
func (a Access) Staff(target security.StaffTarget) Access {
	return a.then(security.StaffAccess(target), " ; motif exigé (en-tête `X-Betorun-Justification`), accès visible dans le journal d'audit du client")
}
