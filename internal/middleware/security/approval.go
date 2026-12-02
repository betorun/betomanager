package security

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/iam"
)

// Validation à deux de l'équipe (ADR 0021 §7.2). Un geste « 2 » d'une
// personne crée une demande au lieu de s'exécuter ; une fois approuvée par
// une autre personne, le même geste refait à l'identique passe une fois.

// ApprovalReasonHeader : motif de la demande (encodé comme une valeur
// d'URL), envoyé par la console après la réponse APPROVAL_REQUIRED.
const ApprovalReasonHeader = "X-Approval-Reason"

// approvalBodyMax : corps lu pour l'empreinte (1 Mio).
const approvalBodyMax = 1 << 20

const ctxApprovalExecuting = "approvalExecuting"

// ApprovalGate : service des demandes (iam.ApprovalService).
type ApprovalGate interface {
	Gate(ctx context.Context, g iam.Gesture, reason string) (iam.GateOutcome, iam.Approval, error)
	Finish(ctx context.Context, id uuid.UUID, status int) error
}

// ApprovalConfig : service, mode et seuils.
type ApprovalConfig struct {
	Gate ApprovalGate
	// Mode : OperatorMFAWarn (journal seulement) ou OperatorMFAEnforce.
	Mode string
	// Amount : montant (valeur absolue) et monnaie d'un geste à seuil ;
	// ok faux si inconnus (la validation est alors exigée).
	Amount func(c *gin.Context, perm iam.Permission, body []byte) (amount int64, currency string, ok bool)
	// Thresholds : seuil par monnaie des gestes « 2> » ; monnaie absente :
	// validation exigée.
	Thresholds map[string]int64
	// APIPrefix : préfixe retiré de l'adresse gardée (ex. /kmanager/v1).
	APIPrefix string
	// Conditional : pour un geste « 2? » (GuardApprovalIf), dit si cette
	// requête précise exige la validation (ex. elle donne un rôle sensible).
	// Absent : validation toujours exigée.
	Conditional func(c *gin.Context, perm iam.Permission, body []byte) (bool, error)
}

// SetApproval active le contrôle ; sans service, rien n'est exigé.
func (m *MiddlewareManager) SetApproval(cfg ApprovalConfig) {
	if cfg.Gate == nil {
		m.approval = nil
		return
	}
	m.approval = &cfg
}

func approvalDeny(c *gin.Context, status int, code, msg string, extra gin.H) {
	c.Set(ctxIAMDecision, audit.DecisionDeny)
	audit.Annotate(c.Request.Context(), "reason", strings.ToLower(code))
	body := gin.H{"code": code, "error": msg, "message": msg}
	for k, v := range extra {
		body[k] = v
	}
	c.AbortWithStatusJSON(status, body)
}

// checkApproval : true si la requête peut continuer ; sinon la réponse est écrite.
func (m *MiddlewareManager) checkApproval(c *gin.Context, p iam.Principal, perm iam.Permission, r iam.ResourceName) bool {
	if m.approval == nil {
		return true
	}
	always, above := iam.NeedsApproval(perm)
	cond := iam.NeedsApprovalIf(perm)
	if !always && !above && !cond {
		return true
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, approvalBodyMax+1))
	if err != nil {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "unreadable request body"})
		return false
	}
	if len(body) > approvalBodyMax {
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
		return false
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))

	if cond && m.approval.Conditional != nil {
		needed, err := m.approval.Conditional(c, perm, body)
		if err != nil {
			m.logger.Errorw("approval condition failed", "principal", p, "permission", perm, "error", err)
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "authorization unavailable"})
			return false
		}
		if !needed {
			return true
		}
	}

	var amount *int64
	var currency string
	if above {
		if m.approval.Amount != nil {
			if a, cur, ok := m.approval.Amount(c, perm, body); ok {
				if limit, known := m.approval.Thresholds[cur]; known && a < limit {
					return true
				}
				amount, currency = &a, cur
			}
		}
	}
	extra := gin.H{"permission": perm.String(), "resource": r.String(), "title": iam.PermissionTitle(perm)}
	if amount != nil {
		extra["amount"], extra["currency"] = *amount, currency
	}

	kind, userID, perr := p.Parse()
	person := perr == nil && kind == iam.KindUser && c.GetString("authMethod") == "bearer"
	if m.approval.Mode != OperatorMFAEnforce {
		audit.Annotate(c.Request.Context(), "approval_warning", "approval_missing")
		m.logger.Infow("operator action without two-person approval (warn mode)", "principal", p, "permission", perm, "resource", r)
		return true
	}
	if !person {
		// Automates : jamais de validation à deux, donc jamais ces gestes.
		approvalDeny(c, http.StatusForbidden, "APPROVAL_REQUIRES_PERSON",
			"this action needs a two-person approval: a person of the team must request it", extra)
		return false
	}

	reason, _ := url.QueryUnescape(c.GetHeader(ApprovalReasonHeader))
	path := strings.TrimPrefix(c.Request.URL.RequestURI(), m.approval.APIPrefix)
	// Personne visée (ex. /admin/staff/:userID/…) : elle n'approuvera pas.
	var target string
	if id, err := uuid.Parse(c.Param("userID")); err == nil {
		target = iam.UserPrincipal(id).String()
	}
	outcome, a, err := m.approval.Gate.Gate(c.Request.Context(), iam.Gesture{Requester: userID, Permission: perm, Target: target,
		Resource: r, Method: c.Request.Method, Path: path, Body: body, Amount: amount, Currency: currency}, reason)
	switch {
	case errors.Is(err, iam.ErrApprovalReason):
		approvalDeny(c, http.StatusBadRequest, "INVALID_INPUT", err.Error(), extra)
		return false
	case errors.Is(err, iam.ErrApprovalNoApprover):
		approvalDeny(c, http.StatusConflict, "APPROVAL_NO_APPROVER", err.Error(), extra)
		return false
	case errors.Is(err, iam.ErrApprovalInProgress):
		approvalDeny(c, http.StatusConflict, "APPROVAL_IN_PROGRESS", err.Error(), extra)
		return false
	case err != nil:
		m.logger.Errorw("approval gate failed", "principal", p, "permission", perm, "error", err)
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "authorization unavailable"})
		return false
	}
	switch outcome {
	case iam.GateExecute:
		c.Set(ctxApprovalExecuting, a.ID.String())
		audit.Annotate(c.Request.Context(), "approval", a.ID.String())
		if a.DecidedByID != nil {
			audit.Annotate(c.Request.Context(), "approved_by", iam.UserPrincipal(*a.DecidedByID).String())
		}
		return true
	case iam.GateSolo:
		audit.Annotate(c.Request.Context(), "approval", "solo")
		return true
	case iam.GateNeedReason:
		approvalDeny(c, http.StatusPreconditionRequired, "APPROVAL_REQUIRED",
			"this action needs a two-person approval: give a reason to send the request", extra)
		return false
	default: // GatePending, GateCreated
		msg := "approval request sent: another person of the team must approve it, then do the same action again"
		c.Set(ctxIAMDecision, audit.DecisionDeny)
		audit.Annotate(c.Request.Context(), "approval", a.ID.String())
		audit.Annotate(c.Request.Context(), "reason", "approval_pending")
		c.AbortWithStatusJSON(http.StatusAccepted, gin.H{"code": "APPROVAL_PENDING", "error": msg, "message": msg,
			"approval": a, "permission": perm.String(), "resource": r.String()})
		return false
	}
}

// finishApproval : après le handler d'un geste approuvé, la demande est
// close (exécutée, ou échouée selon le statut). Appelé par AuditMiddleware.
func (m *MiddlewareManager) finishApproval(c *gin.Context) {
	raw := c.GetString(ctxApprovalExecuting)
	if raw == "" || m.approval == nil {
		return
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return
	}
	// Contexte détaché : la requête peut être annulée, la demande doit être close.
	if err := m.approval.Gate.Finish(context.WithoutCancel(c.Request.Context()), id, c.Writer.Status()); err != nil {
		m.logger.Errorw("approval finish failed", "approval", id, "error", err)
	}
}
