// Package bisonet : routes du réseau maillé Bisonet côté Bisocloud. Le jeton
// d'inscription permet à la CLI Bisonet d'inscrire la machine de la personne
// dans le réseau d'une organisation (ADR 0002 de Bisonet).
package bisonet

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"

	"github.com/thekrauss/kubemanager/internal/iam/sts"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
)

// Minter : émission du jeton d'inscription (sts.Service).
type Minter interface {
	MintBisonetEnrollment(e sts.BisonetEnrollment) (string, time.Time, error)
}

// OrgNames : nom affiché d'une organisation, porté par le jeton
// d'inscription pour l'affichage dans Bisonet.
type OrgNames interface {
	OrganizationName(ctx context.Context, org uuid.UUID) (string, error)
}

// orgName : nom de l'organisation, ou "" s'il ne peut être lu (le jeton
// n'en dépend pas : Bisonet garde alors le nom connu).
func orgName(ctx context.Context, names OrgNames, org uuid.UUID) string {
	if names == nil {
		return ""
	}
	name, err := names.OrganizationName(ctx, org)
	if err != nil {
		return ""
	}
	return name
}

// Controller : routes /organizations/:id/bisonet.
type Controller struct {
	STS   Minter
	Names OrgNames
}

// OrganizationPath : organisation visée.
type OrganizationPath struct {
	OrganizationID string `path:"id" description:"Identifiant de l'organisation"`
}

// EnrollTokenResponse : jeton à présenter à Bisonet (EnrollRequest.oidc_access_token).
type EnrollTokenResponse struct {
	Token          string    `json:"token"`
	ExpiresAt      time.Time `json:"expires_at"`
	Audience       string    `json:"audience"`
	OrganizationID uuid.UUID `json:"organization_id"`
}

// EnrollToken : jeton d'inscription Bisonet pour l'organisation. La
// permission bisonet.nodes.enroll sur l'organisation est vérifiée par la
// route ; ici : une personne connectée seulement (ni compte de service, ni
// clé API, ni jeton délégué), car c'est sa machine qu'elle inscrit.
func (h *Controller) EnrollToken(c *gin.Context, in *OrganizationPath) (*EnrollTokenResponse, error) {
	org, err := uuid.Parse(in.OrganizationID)
	if err != nil {
		return nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
	}
	user, okUser := security.InternalUserID(c)
	session, acr, okSession := security.PersonSession(c)
	if !okUser || !okSession {
		return nil, betoerrors.New(betoerrors.CodeForbidden, "only a signed-in person can enroll a machine in Bisonet")
	}
	token, exp, err := h.STS.MintBisonetEnrollment(sts.BisonetEnrollment{
		UserID: user, SessionID: session, ACR: acr, Organization: org,
		OrganizationName: orgName(c.Request.Context(), h.Names, org),
	})
	if err != nil {
		return nil, betoerrors.Wrap(err, betoerrors.CodeInternal, "the Bisonet enrollment token could not be issued")
	}
	return &EnrollTokenResponse{Token: token, ExpiresAt: exp, Audience: sts.BisonetAudience, OrganizationID: org}, nil
}
