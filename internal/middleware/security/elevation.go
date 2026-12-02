package security

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/iam"
)

// Élévation temporaire de l'équipe (ADR 0021 §7.1). Une permission marquée
// élévation n'est utilisable que pendant une élévation en cours de la
// personne, en plus de la décision IAM. L'élévation ne donne aucun droit.

// ElevationChecker : élévation en cours qui couvre perm sur r ou un parent.
type ElevationChecker interface {
	Covers(ctx context.Context, p iam.Principal, perm iam.Permission, r iam.ResourceName) (bool, error)
}

// ElevationConfig : vérificateur et mode (OperatorMFAWarn ou OperatorMFAEnforce).
type ElevationConfig struct {
	Checker ElevationChecker
	Mode    string
}

// SetElevation active le contrôle ; sans vérificateur, rien n'est exigé.
func (m *MiddlewareManager) SetElevation(cfg ElevationConfig) {
	if cfg.Checker == nil {
		m.elevation = nil
		return
	}
	m.elevation = &cfg
}

// checkElevation : true si la requête peut continuer ; sinon la réponse
// est écrite. Les automates (comptes de service, clés) n'ont jamais
// d'élévation : en enforce, ils sont refusés eux aussi.
func (m *MiddlewareManager) checkElevation(c *gin.Context, p iam.Principal, perm iam.Permission, r iam.ResourceName) bool {
	if m.elevation == nil || !iam.NeedsElevation(perm) {
		return true
	}
	ok, err := m.elevation.Checker.Covers(c.Request.Context(), p, perm, r)
	if err != nil {
		m.logger.Errorw("elevation check failed", "principal", p, "permission", perm, "resource", r, "error", err)
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "authorization unavailable"})
		return false
	}
	if ok {
		audit.Annotate(c.Request.Context(), "elevation", "active")
		return true
	}
	if m.elevation.Mode != OperatorMFAEnforce {
		audit.Annotate(c.Request.Context(), "elevation_warning", "elevation_missing")
		m.logger.Infow("operator action without elevation (warn mode)", "principal", p, "permission", perm, "resource", r)
		return true
	}
	c.Set(ctxIAMDecision, audit.DecisionDeny)
	audit.Annotate(c.Request.Context(), "reason", "elevation_required")
	msg := "this action needs an elevation: activate it on the My access page, with a reason"
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"code": "ELEVATION_REQUIRED", "error": msg, "message": msg,
		"permission": perm.String(), "resource": r.String(),
	})
	return false
}
