package bisonetlogs

import (
	"errors"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"

	"github.com/thekrauss/kubemanager/internal/middleware/security"
)

// Controller : routes /organizations/:id/bisonet/log-streams.
type Controller struct {
	Service *Service
}

// OrgPath : organisation visée.
type OrgPath struct {
	OrganizationID string `path:"id" binding:"required" description:"ID de l'organisation"`
}

// StreamPath : destination visée.
type StreamPath struct {
	OrganizationID string `path:"id" binding:"required" description:"ID de l'organisation"`
	StreamID       string `path:"streamID" binding:"required" description:"ID de la destination"`
}

// CreateInput : organisation et destination.
type CreateInput struct {
	OrgPath
	CreateRequest
}

// UpdateInput : destination et changements.
type UpdateInput struct {
	StreamPath
	UpdateRequest
}

func ids(org, stream string) (uuid.UUID, uuid.UUID, error) {
	o, err := uuid.Parse(org)
	if err != nil {
		return uuid.Nil, uuid.Nil, betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
	}
	if stream == "" {
		return o, uuid.Nil, nil
	}
	s, err := uuid.Parse(stream)
	if err != nil {
		return uuid.Nil, uuid.Nil, betoerrors.New(betoerrors.CodeNotFound, ErrNotFound.Error())
	}
	return o, s, nil
}

// apiError : 400 réglages, 404, 409 journal réseau, 422 plafond.
func apiError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrName), errors.Is(err, ErrKind), errors.Is(err, ErrDestination), errors.Is(err, ErrWebhook),
		errors.Is(err, ErrS3Endpoint), errors.Is(err, ErrS3Bucket), errors.Is(err, ErrS3Prefix), errors.Is(err, ErrS3Region),
		errors.Is(err, ErrS3Keys), errors.Is(err, ErrSplunkURL), errors.Is(err, ErrSplunkIndex), errors.Is(err, ErrDatadogSite),
		errors.Is(err, ErrAxiomRegion), errors.Is(err, ErrAxiomData), errors.Is(err, ErrElasticURL), errors.Is(err, ErrElasticIdx),
		errors.Is(err, ErrToken):
		return betoerrors.New(betoerrors.CodeInvalidInput, err.Error())
	case errors.Is(err, ErrNetwork):
		return betoerrors.New(betoerrors.CodeConflict, err.Error())
	case errors.Is(err, ErrLimit):
		return betoerrors.New(betoerrors.CodeUnprocessable, err.Error())
	case errors.Is(err, ErrNotFound):
		return betoerrors.New(betoerrors.CodeNotFound, err.Error())
	}
	return err
}

// List : GET /organizations/:id/bisonet/log-streams.
func (c *Controller) List(ctx *gin.Context, in *OrgPath) (*StreamList, error) {
	o, _, err := ids(in.OrganizationID, "")
	if err != nil {
		return nil, err
	}
	out, err := c.Service.List(ctx.Request.Context(), o)
	return out, apiError(err)
}

// Create : POST /organizations/:id/bisonet/log-streams.
func (c *Controller) Create(ctx *gin.Context, in *CreateInput) (*Created, error) {
	o, _, err := ids(in.OrganizationID, "")
	if err != nil {
		return nil, err
	}
	by := ""
	if id, ok := security.InternalUserID(ctx); ok {
		by = "user:" + id.String()
	}
	out, err := c.Service.Create(ctx.Request.Context(), o, by, in.CreateRequest)
	return out, apiError(err)
}

// Update : PATCH /organizations/:id/bisonet/log-streams/:streamID.
func (c *Controller) Update(ctx *gin.Context, in *UpdateInput) (*Stream, error) {
	o, s, err := ids(in.OrganizationID, in.StreamID)
	if err != nil {
		return nil, err
	}
	out, err := c.Service.Update(ctx.Request.Context(), o, s, in.UpdateRequest)
	return out, apiError(err)
}

// Delete : DELETE /organizations/:id/bisonet/log-streams/:streamID.
func (c *Controller) Delete(ctx *gin.Context, in *StreamPath) error {
	o, s, err := ids(in.OrganizationID, in.StreamID)
	if err != nil {
		return err
	}
	return apiError(c.Service.Delete(ctx.Request.Context(), o, s))
}

// Test : POST /organizations/:id/bisonet/log-streams/:streamID/test.
func (c *Controller) Test(ctx *gin.Context, in *StreamPath) (*TestResult, error) {
	o, s, err := ids(in.OrganizationID, in.StreamID)
	if err != nil {
		return nil, err
	}
	out, err := c.Service.Test(ctx.Request.Context(), o, s)
	return out, apiError(err)
}

// Deliveries : GET /organizations/:id/bisonet/log-streams/:streamID/deliveries.
func (c *Controller) Deliveries(ctx *gin.Context, in *StreamPath) (*DeliveryList, error) {
	o, s, err := ids(in.OrganizationID, in.StreamID)
	if err != nil {
		return nil, err
	}
	out, err := c.Service.Deliveries(ctx.Request.Context(), o, s)
	return out, apiError(err)
}
