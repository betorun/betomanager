package staffapi

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Validation à deux (ADR 0021 §7.2, lot 6) : demandes de l'équipe.

type ApprovalList struct {
	Approvals []iam.Approval `json:"approvals"`
}

type ApprovalListQuery struct {
	Open bool `query:"open" description:"Seulement les demandes ouvertes (en attente ou approuvées, non échues)"`
}

// ListApprovals : demandes de toute l'équipe.
func (ctrl *Controller) ListApprovals(c *gin.Context, in *ApprovalListQuery) (*ApprovalList, error) {
	id, err := me(c)
	if err != nil {
		return nil, err
	}
	out, err := ctrl.Approvals.List(c.Request.Context(), id, iam.ApprovalFilter{Open: in.Open})
	return &ApprovalList{Approvals: out}, err
}

// MyApprovals : demandes de la personne connectée.
func (ctrl *Controller) MyApprovals(c *gin.Context) (*ApprovalList, error) {
	id, err := me(c)
	if err != nil {
		return nil, err
	}
	out, err := ctrl.Approvals.List(c.Request.Context(), id, iam.ApprovalFilter{Requester: id})
	return &ApprovalList{Approvals: out}, err
}

type ApprovalPath struct {
	ApprovalID string `path:"approvalID" validate:"uuid"`
}

type DecideApprovalInput struct {
	ApprovalID string `path:"approvalID" validate:"uuid"`
	Note       string `json:"note" description:"Note pour la personne qui a demandé (500 caractères au plus)"`
}

func (ctrl *Controller) ApproveApproval(c *gin.Context, in *DecideApprovalInput) (*iam.Approval, error) {
	return ctrl.decide(c, in, true)
}

func (ctrl *Controller) RejectApproval(c *gin.Context, in *DecideApprovalInput) (*iam.Approval, error) {
	return ctrl.decide(c, in, false)
}

func (ctrl *Controller) decide(c *gin.Context, in *DecideApprovalInput, approve bool) (*iam.Approval, error) {
	id, err := me(c)
	if err != nil {
		return nil, err
	}
	a, err := ctrl.Approvals.Decide(c.Request.Context(), id, uuid.MustParse(in.ApprovalID), approve, in.Note)
	return &a, err
}

// CancelApproval : la personne retire sa demande.
func (ctrl *Controller) CancelApproval(c *gin.Context, in *ApprovalPath) (*iam.Approval, error) {
	id, err := me(c)
	if err != nil {
		return nil, err
	}
	a, err := ctrl.Approvals.Cancel(c.Request.Context(), id, uuid.MustParse(in.ApprovalID))
	return &a, err
}
