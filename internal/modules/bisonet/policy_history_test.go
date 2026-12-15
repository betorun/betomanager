package bisonet

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/thekrauss/kubemanager/internal/core/apierr"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// fakePolicy : PolicyEngineService du control (ADR 0030 de Bisonet).
type fakePolicy struct {
	bisonetv2.PolicyEngineServiceClient
	list     *bisonetv2.ListPolicyVersionsRequest
	rollback *bisonetv2.PolicyRollbackRequest
	eval     *bisonetv2.AccessDecisionRequest
	sim      *bisonetv2.PolicySimulationRequest
	preview  *bisonetv2.PreviewAccessRequest
	err      error
}

func (f *fakePolicy) ListPolicyVersions(_ context.Context, in *bisonetv2.ListPolicyVersionsRequest, _ ...grpc.CallOption) (*bisonetv2.ListPolicyVersionsResponse, error) {
	f.list = in
	return &bisonetv2.ListPolicyVersionsResponse{NextPageToken: "1", Versions: []*bisonetv2.PolicyVersionSummary{{
		Version: 3, CreatedAt: timestamppb.New(time.Unix(300, 0)), CreatedBy: "user:2b1c0d6e-1111-4c2d-9e3f-000000000001 via bisocloud",
		Reason: "trop ouvert", SourceVersion: 1, RuleCount: 2, SizeBytes: 410, Current: true,
	}}}, nil
}

func (f *fakePolicy) GetPolicyVersion(_ context.Context, in *bisonetv2.GetPolicyVersionRequest, _ ...grpc.CallOption) (*bisonetv2.ACLPolicy, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &bisonetv2.ACLPolicy{Version: in.GetVersion(), PolicyJson: `{"rules":[]}`, UpdatedBy: "user:2b1c0d6e-1111-4c2d-9e3f-000000000001 via bisocloud"}, nil
}

func (f *fakePolicy) RollbackPolicy(_ context.Context, in *bisonetv2.PolicyRollbackRequest, _ ...grpc.CallOption) (*bisonetv2.ACLPolicy, error) {
	f.rollback = in
	if f.err != nil {
		return nil, f.err
	}
	return &bisonetv2.ACLPolicy{Version: 4}, nil
}

func (f *fakePolicy) EvaluateAccess(_ context.Context, in *bisonetv2.AccessDecisionRequest, _ ...grpc.CallOption) (*bisonetv2.AccessDecision, error) {
	f.eval = in
	return &bisonetv2.AccessDecision{Action: bisonetv2.PolicyAction_POLICY_ACTION_ALLOW, MatchedRuleId: "api-db", ReasonCode: "matched_rule", PolicyVersion: 3}, nil
}

func (f *fakePolicy) SimulatePolicy(_ context.Context, in *bisonetv2.PolicySimulationRequest, _ ...grpc.CallOption) (*bisonetv2.PolicySimulationResult, error) {
	f.sim = in
	if f.err != nil {
		return nil, f.err
	}
	return &bisonetv2.PolicySimulationResult{Results: []*bisonetv2.AccessDecision{{Action: bisonetv2.PolicyAction_POLICY_ACTION_DENY, ReasonCode: "no_rule"}}}, nil
}

func (f *fakePolicy) PreviewAccess(_ context.Context, in *bisonetv2.PreviewAccessRequest, _ ...grpc.CallOption) (*bisonetv2.PreviewAccessResponse, error) {
	f.preview = in
	return &bisonetv2.PreviewAccessResponse{Subject: in.GetSubject(), PolicyVersion: 3, Outbound: []*bisonetv2.PreviewEntry{{
		RuleId: "api-db", Selectors: []string{"tag:db"}, Protocol: "tcp", Ports: []string{"5432"}, DevicesTotal: 1,
		Devices: []*bisonetv2.PreviewDevice{{NodeId: "n2", Name: "db-1", Addresses: []string{"100.64.0.2"}}},
	}}}, nil
}

func TestPolicyHistory(t *testing.T) {
	pol := &fakePolicy{}
	h := &AdminController{Policy: pol, IAM: &fakeIAM{}}
	org := OrganizationPath{uuid.NewString()}

	l, err := h.ListPolicyVersions(ctx(person(uuid.New())), &PolicyVersionsInput{OrganizationPath: org, PageSize: 5, PageToken: "4"})
	require.NoError(t, err)
	assert.Equal(t, org.OrganizationID, pol.list.GetTenantId())
	assert.Equal(t, int32(5), pol.list.GetPageSize())
	assert.Equal(t, "4", pol.list.GetPageToken())
	assert.Equal(t, "1", l.NextPageToken)
	require.Len(t, l.Versions, 1)
	v := l.Versions[0]
	assert.Equal(t, "user:2b1c0d6e-1111-4c2d-9e3f-000000000001", v.CreatedBy, "sans le service")
	assert.True(t, v.Current)
	assert.Equal(t, uint64(1), v.SourceVersion)
	assert.Equal(t, int32(2), v.RuleCount)
	require.NotNil(t, v.CreatedAt)

	p, err := h.GetPolicyVersion(ctx(person(uuid.New())), &PolicyVersionPath{OrganizationPath: org, Version: 2})
	require.NoError(t, err)
	assert.Equal(t, uint64(2), p.Version)
	assert.Equal(t, "user:2b1c0d6e-1111-4c2d-9e3f-000000000001", p.UpdatedBy)

	pol.err = status.Error(codes.NotFound, "Version des règles d'accès introuvable")
	_, err = h.GetPolicyVersion(ctx(person(uuid.New())), &PolicyVersionPath{OrganizationPath: org, Version: 9})
	assert.True(t, betoerrors.Is(err, betoerrors.CodeNotFound))
}

func TestPolicyRollback(t *testing.T) {
	pol := &fakePolicy{}
	h := &AdminController{Policy: pol, IAM: &fakeIAM{grant: true}}
	org := OrganizationPath{uuid.NewString()}
	p, err := h.RollbackPolicy(ctx(person(uuid.New())), &RollbackInput{OrganizationPath: org, Version: 1, ExpectedVersion: 3, Reason: "trop ouvert"})
	require.NoError(t, err)
	assert.Equal(t, uint64(4), p.Version)
	assert.Equal(t, uint64(1), pol.rollback.GetTargetVersion())
	assert.Equal(t, uint64(3), pol.rollback.GetExpectedVersion())
	assert.Equal(t, "trop ouvert", pol.rollback.GetReason())

	// Changées entre-temps : conflit.
	pol.err = status.Error(codes.Aborted, "Les règles d'accès ont changé depuis cette version : rechargez-les")
	_, err = h.RollbackPolicy(ctx(person(uuid.New())), &RollbackInput{OrganizationPath: org, Version: 1, ExpectedVersion: 2})
	assert.True(t, betoerrors.Is(err, betoerrors.CodeConflict))

	// Ancienne version refusée aujourd'hui : causes situées dans « issues ».
	st, _ := status.New(codes.InvalidArgument, "Règles d'accès refusées").WithDetails(&bisonetv2.PolicyValidationResult{
		Issues: []*bisonetv2.PolicyIssue{{Severity: "error", Message: "tag:web n'est pas déclarée", Line: 2, Column: 3, Path: "tagOwners"}}})
	pol.err = st.Err()
	_, err = h.RollbackPolicy(ctx(person(uuid.New())), &RollbackInput{OrganizationPath: org, Version: 1, ExpectedVersion: 4})
	require.True(t, betoerrors.Is(err, betoerrors.CodeInvalidInput), "%v", err)
	is, ok := apierr.Issues(err).([]PolicyIssue)
	require.True(t, ok, "issues jointes au refus")
	assert.Equal(t, []PolicyIssue{{Severity: "error", Message: "tag:web n'est pas déclarée", Line: 2, Column: 3, Path: "tagOwners"}}, is)
}

func TestEvaluateAndPreview(t *testing.T) {
	pol := &fakePolicy{}
	h := &AdminController{Policy: pol, IAM: &fakeIAM{}}
	org := OrganizationPath{uuid.NewString()}

	// Sélecteurs de chaque côté, règles en vigueur.
	d, err := h.EvaluateCurrent(ctx(person(uuid.New())), &EvaluateQuery{OrganizationPath: org, Src: "tag:api", Dst: "tag:db", Protocol: "tcp", Port: 5432})
	require.NoError(t, err)
	assert.Equal(t, &AccessDecision{Allowed: true, RuleID: "api-db", Reason: "matched_rule", PolicyVersion: 3}, d)
	assert.Equal(t, "tag:api", pol.eval.GetSourceSelector())
	assert.Equal(t, "tag:db", pol.eval.GetDestinationSelector())
	assert.Empty(t, pol.eval.GetSourceNodeId())

	// Appareil en source, adresse IPv6 en destination : pas des sélecteurs.
	_, err = h.EvaluateAccess(ctx(person(uuid.New())), &EvaluateInput{OrganizationPath: org, Src: "n1", Dst: "fd07::1", Port: 22})
	require.NoError(t, err)
	assert.Equal(t, "n1", pol.eval.GetSourceNodeId())
	assert.Equal(t, "fd07::1", pol.eval.GetDestinationTarget())
	assert.Empty(t, pol.eval.GetDestinationSelector())

	// Brouillon : simulation, sans toucher aux règles en vigueur.
	d, err = h.EvaluateAccess(ctx(person(uuid.New())), &EvaluateInput{OrganizationPath: org, Src: "group:dev", Dst: "tag:db", Port: 5432, Policy: `{"rules":[]}`})
	require.NoError(t, err)
	assert.False(t, d.Allowed)
	assert.Equal(t, `{"rules":[]}`, pol.sim.GetCandidatePolicy().GetPolicyJson())
	assert.Equal(t, "group:dev", pol.sim.GetTestCases()[0].GetSourceSelector())

	pv, err := h.PreviewCurrent(ctx(person(uuid.New())), &PreviewQuery{OrganizationPath: org, Subject: "tag:api"})
	require.NoError(t, err)
	assert.Nil(t, pol.preview.GetCandidatePolicy(), "règles en vigueur")
	require.Len(t, pv.Outbound, 1)
	assert.Equal(t, []PreviewDevice{{ID: "n2", Name: "db-1", Addresses: []string{"100.64.0.2"}}}, pv.Outbound[0].Devices)
	assert.Equal(t, []PreviewEntry{}, pv.Inbound, "liste vide plutôt que null")

	_, err = h.PreviewAccess(ctx(person(uuid.New())), &PreviewInput{OrganizationPath: org, Subject: "tag:api", Policy: `{"rules":[]}`})
	require.NoError(t, err)
	assert.Equal(t, `{"rules":[]}`, pol.preview.GetCandidatePolicy().GetPolicyJson())
}
