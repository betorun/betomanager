package staffapi

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Revue périodique des accès (ADR 0021 §7.4, lot 7).

type AccessReviewList struct {
	Reviews []iam.AccessReview `json:"reviews"`
	// Mode : warn (un accès échu est signalé) ou enforce (il est retiré).
	Mode       string `json:"mode"`
	PeriodDays int    `json:"period_days"`
	NoticeDays int    `json:"notice_days"`
}

func (ctrl *Controller) ListAccessReviews(c *gin.Context) (*AccessReviewList, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	out, err := ctrl.Reviews.List(c.Request.Context(), p)
	mode := "warn"
	if ctrl.Reviews.Enforce {
		mode = "enforce"
	}
	return &AccessReviewList{Reviews: out, Mode: mode, PeriodDays: int(iam.AccessReviewPeriod.Hours() / 24),
		NoticeDays: int(iam.AccessReviewNotice.Hours() / 24)}, err
}

type ReviewDecisionInput struct {
	BindingID string `path:"bindingID" validate:"uuid"`
	Note      string `json:"note" description:"Note gardée au journal (500 caractères au plus)"`
}

func (ctrl *Controller) ConfirmAccess(c *gin.Context, in *ReviewDecisionInput) (*iam.AccessReview, error) {
	p, err := caller(c)
	if err != nil {
		return nil, err
	}
	v, err := ctrl.Reviews.Confirm(c.Request.Context(), p, uuid.MustParse(in.BindingID), in.Note)
	return &v, err
}

func (ctrl *Controller) RevokeAccess(c *gin.Context, in *ReviewDecisionInput) error {
	p, err := caller(c)
	if err != nil {
		return err
	}
	return ctrl.Reviews.Revoke(c.Request.Context(), p, uuid.MustParse(in.BindingID), in.Note)
}
