package security

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/iam"
)

// Double authentification des personnes (iam.md §9), vérifiée sur les jetons
// Keycloak : claim acr (niveau atteint) et auth_time (fraîcheur).
//
//   - action sensible (iam.PermissionInfo.Sensitive) : MFA de moins de
//     StepUpMaxAge exigé (step-up) ;
//   - organisation avec iam.requireMfa : MFA exigé pour toute action ;
//   - plan exploitant (permission PlatformOnly) : MFA exigé de l'équipe
//     pour toute action (ADR 0021 §7.3), selon OperatorMode.
//
// Refus au format RFC 9470 (OAuth 2.0 Step Up Authentication Challenge) :
// 401, WWW-Authenticate: Bearer error="insufficient_user_authentication",
// acr_values, max_age ; corps JSON code STEP_UP_REQUIRED. La console relance
// alors la connexion avec step_up=true. Les comptes de service ne sont pas
// concernés : leur preuve est leur clé.

const (
	ctxAuthAcr  = "authAcr"
	ctxAuthTime = "authTime"

	// DefaultStepUpMaxAge : fraîcheur par défaut d'un step-up.
	DefaultStepUpMaxAge = 10 * time.Minute
)

// MFAPolicy : contraintes d'organisation (implémenté par *iam.OrgPolicyService).
type MFAPolicy interface {
	RequiresMFA(ctx context.Context, r iam.ResourceName) (bool, error)
}

// Modes du second facteur de l'équipe (MFAConfig.OperatorMode).
const (
	// OperatorMFAWarn : la requête passe ; le journal note qu'elle aurait été
	// refusée (une semaine avant d'appliquer, ADR 0021 §11).
	OperatorMFAWarn = "warn"
	// OperatorMFAEnforce : sans session MFA, refus.
	OperatorMFAEnforce = "enforce"
)

// MFAConfig : niveaux Keycloak qui attestent une double authentification.
type MFAConfig struct {
	ACRValues []string
	MaxAge    time.Duration
	Policy    MFAPolicy
	// OperatorMode : warn (défaut) ou enforce.
	OperatorMode string
}

// Exigences signalées à la console (champ requirement du refus).
const (
	mfaRecent       = "recent"
	mfaOrganization = "organization"
	mfaOperator     = "operator"
)

// SetMFA active la vérification ; sans ACRValues, rien n'est exigé (MFA non
// configuré sur la plateforme).
func (m *MiddlewareManager) SetMFA(cfg MFAConfig) {
	if cfg.MaxAge <= 0 {
		cfg.MaxAge = DefaultStepUpMaxAge
	}
	m.mfa = &cfg
}

// checkMFA : true si la requête peut continuer ; sinon la réponse est écrite.
func (m *MiddlewareManager) checkMFA(c *gin.Context, perm iam.Permission, r iam.ResourceName) bool {
	if m.mfa == nil || len(m.mfa.ACRValues) == 0 {
		return true
	}
	info, _ := iam.Info(perm)
	if c.GetString("authMethod") != "bearer" {
		// Une ancienne clé API rattachée à une personne ne porte aucun second
		// facteur : le plan exploitant exige la session de la personne. Les
		// comptes de service (automates) ne sont pas concernés.
		kind, _, err := iam.Principal(c.GetString(ctxPrincipal)).Parse()
		if err == nil && kind == iam.KindUser && info.PlatformOnly && c.GetString("authMethod") == "apikey" {
			if m.mfa.OperatorMode == OperatorMFAEnforce {
				c.Set(ctxIAMDecision, audit.DecisionDeny)
				audit.Annotate(c.Request.Context(), "reason", "operator_requires_session")
				msg := "the Bisorun team acts through a person's session with two-factor authentication, never with a personal API key"
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "PERMISSION_DENIED", "error": msg, "message": msg})
				return false
			}
			audit.Annotate(c.Request.Context(), "mfa_warning", "operator_api_key")
		}
		return true
	}
	mfa := slices.Contains(m.mfa.ACRValues, c.GetString(ctxAuthAcr))
	authTime := time.Unix(c.GetInt64(ctxAuthTime), 0)

	if info.Sensitive && (!mfa || time.Since(authTime) > m.mfa.MaxAge) {
		m.stepUpChallenge(c, perm, "recent two-factor authentication required for this action", mfaRecent)
		return false
	}
	// Plan exploitant : la session de la personne (ou le jeton délégué qui
	// en dérive) doit attester un second facteur, quelle que soit l'action.
	if info.PlatformOnly && !mfa {
		if m.mfa.OperatorMode == OperatorMFAEnforce {
			m.stepUpChallenge(c, perm, "the Bisorun team requires two-factor authentication", mfaOperator)
			return false
		}
		audit.Annotate(c.Request.Context(), "mfa_warning", "operator_mfa_missing")
		m.logger.Infow("operator action without two-factor authentication (warn mode)",
			"principal", c.GetString(ctxPrincipal), "permission", perm)
	}
	if !mfa && m.mfa.Policy != nil {
		required, err := m.mfa.Policy.RequiresMFA(c.Request.Context(), r)
		if err != nil {
			m.logger.Errorw("org policy check failed", "resource", r, "error", err)
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "authorization unavailable"})
			return false
		}
		if required {
			m.stepUpChallenge(c, perm, "your organization requires two-factor authentication", mfaOrganization)
			return false
		}
	}
	return true
}

// stepUpChallenge : refus RFC 9470 ; requirement dit à la console pourquoi
// (recent : MFA de moins de MaxAge ; organization, operator : une session
// MFA, sans fraîcheur).
func (m *MiddlewareManager) stepUpChallenge(c *gin.Context, perm iam.Permission, msg, requirement string) {
	header := fmt.Sprintf(`Bearer error="insufficient_user_authentication", error_description=%q, acr_values=%q`,
		msg, m.mfa.ACRValues[0])
	body := gin.H{"code": "STEP_UP_REQUIRED", "error": msg, "message": msg, "permission": perm.String(),
		"acr_values": m.mfa.ACRValues[0], "requirement": requirement}
	if requirement == mfaRecent {
		maxAge := strconv.Itoa(int(m.mfa.MaxAge.Seconds()))
		header += ", max_age=" + maxAge
		body["max_age"] = int(m.mfa.MaxAge.Seconds())
	}
	c.Header("WWW-Authenticate", header)
	c.Set(ctxIAMDecision, audit.DecisionDeny)
	audit.Annotate(c.Request.Context(), "reason", "step_up_required")
	c.AbortWithStatusJSON(http.StatusUnauthorized, body)
}

// RequireRecentMFA : la personne elle-même (jeton de session), avec un second
// facteur de moins de StepUpMaxAge, quelle que soit la permission (accepter
// une invitation dans l'équipe, ADR 0021 §8). Sans MFA configuré sur la
// plateforme (développement), seule la session est exigée.
func (m *MiddlewareManager) RequireRecentMFA() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetString("authMethod") != "bearer" {
			c.Set(ctxIAMDecision, audit.DecisionDeny)
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "PERMISSION_DENIED",
				"error": "a person's session is required", "message": "a person's session is required"})
			return
		}
		if m.mfa == nil || len(m.mfa.ACRValues) == 0 {
			return
		}
		mfa := slices.Contains(m.mfa.ACRValues, c.GetString(ctxAuthAcr))
		authTime := time.Unix(c.GetInt64(ctxAuthTime), 0)
		if !mfa || time.Since(authTime) > m.mfa.MaxAge {
			m.stepUpChallenge(c, "", "recent two-factor authentication required for this action", mfaRecent)
		}
	}
}

// AuthTime : instant de la dernière authentification de la personne
// (connexion ou confirmation d'identité) ; zéro hors session de personne.
func AuthTime(c *gin.Context) time.Time {
	if c.GetString("authMethod") != "bearer" {
		return time.Time{}
	}
	s := c.GetInt64(ctxAuthTime)
	if s <= 0 {
		return time.Time{}
	}
	return time.Unix(s, 0)
}

// RequireRecentAuthentication : la personne elle-même (jeton de session)
// s'est authentifiée il y a moins de maxAge, par une connexion ou une
// confirmation d'identité, second facteur ou non (accord d'une connexion
// SSH, ADR 0017 de Bisonet). Sinon refus STEP_UP_REQUIRED : la console
// demande la confirmation, puis rejoue la requête.
func (m *MiddlewareManager) RequireRecentAuthentication(maxAge time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetString("authMethod") != "bearer" {
			c.Set(ctxIAMDecision, audit.DecisionDeny)
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "PERMISSION_DENIED",
				"error": "a person's session is required", "message": "a person's session is required"})
			return
		}
		at := AuthTime(c)
		if !at.IsZero() && time.Since(at) <= maxAge {
			return
		}
		msg := "confirm your identity again for this action"
		age := strconv.Itoa(int(maxAge.Seconds()))
		header := fmt.Sprintf(`Bearer error="insufficient_user_authentication", error_description=%q, max_age=%s`, msg, age)
		if m.mfa != nil && len(m.mfa.ACRValues) > 0 {
			header += fmt.Sprintf(", acr_values=%q", m.mfa.ACRValues[0])
		}
		c.Header("WWW-Authenticate", header)
		c.Set(ctxIAMDecision, audit.DecisionDeny)
		audit.Annotate(c.Request.Context(), "reason", "recent_authentication_required")
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "STEP_UP_REQUIRED", "error": msg, "message": msg,
			"requirement": mfaRecent, "max_age": int(maxAge.Seconds())})
	}
}
