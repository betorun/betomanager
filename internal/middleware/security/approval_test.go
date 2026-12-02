package security

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/thekrauss/kubemanager/internal/audit"
	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/iam"
)

type fakeGate struct {
	outcome  iam.GateOutcome
	calls    int
	reason   string
	finished []int
	gesture  iam.Gesture
}

func (f *fakeGate) Gate(_ context.Context, g iam.Gesture, reason string) (iam.GateOutcome, iam.Approval, error) {
	f.calls++
	f.reason = reason
	f.gesture = g
	return f.outcome, iam.Approval{ID: uuid.New()}, nil
}

func (f *fakeGate) Finish(_ context.Context, _ uuid.UUID, status int) error {
	f.finished = append(f.finished, status)
	return nil
}

type nopAudit struct{}

func (nopAudit) Write(context.Context, *audit.Entry) error { return nil }

func TestCheckApproval(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const person = "user:11111111-1111-1111-1111-111111111111"
	cases := []struct {
		name      string
		mode      string
		principal string
		method    string
		perm      iam.Permission
		body      string
		header    string
		outcome   iam.GateOutcome
		handler   int
		want      int
		wantCalls int
		finished  []int
	}{
		{"avertir : passe sans demande", OperatorMFAWarn, person, "bearer", iam.ClustersSetCredentials, `{}`, "", 0, 200, 200, 0, nil},
		{"geste ordinaire : non concerné", OperatorMFAEnforce, person, "bearer", iam.ClustersUpdate, `{}`, "", 0, 200, 200, 0, nil},
		{"automate : refusé", OperatorMFAEnforce, "serviceAccount:22222222-2222-2222-2222-222222222222", "apikey_v2", iam.ClustersSetCredentials, `{}`, "", 0, 200, 403, 0, nil},
		{"sans motif : 428", OperatorMFAEnforce, person, "bearer", iam.ClustersSetCredentials, `{}`, "", iam.GateNeedReason, 200, 428, 1, nil},
		{"demande créée : 202", OperatorMFAEnforce, person, "bearer", iam.ClustersSetCredentials, `{}`, "incident%20r%C3%A9seau", iam.GateCreated, 200, 202, 1, nil},
		{"approuvée : exécutée puis close", OperatorMFAEnforce, person, "bearer", iam.ClustersSetCredentials, `{}`, "", iam.GateExecute, 200, 200, 1, []int{200}},
		{"approuvée, le geste échoue : close en échec", OperatorMFAEnforce, person, "bearer", iam.ClustersSetCredentials, `{}`, "", iam.GateExecute, 409, 409, 1, []int{409}},
		{"crédit sous le seuil : passe", OperatorMFAEnforce, person, "bearer", iam.BillingCreditsGrant, `{"amount":1000}`, "", iam.GateNeedReason, 200, 200, 0, nil},
		{"crédit au seuil : validation", OperatorMFAEnforce, person, "bearer", iam.BillingCreditsGrant, `{"amount":-50000}`, "", iam.GateNeedReason, 200, 428, 1, nil},
		{"montant illisible : validation", OperatorMFAEnforce, person, "bearer", iam.BillingCreditsGrant, `{}`, "", iam.GateNeedReason, 200, 428, 1, nil},
		{"rôle ordinaire donné : passe", OperatorMFAEnforce, person, "bearer", iam.IAMStaffSetIamPolicy, `{"bindings":[]}`, "", iam.GateNeedReason, 200, 200, 0, nil},
		{"rôle à validation donné : validation", OperatorMFAEnforce, person, "bearer", iam.IAMStaffSetIamPolicy, `{"sensitive":true}`, "", iam.GateNeedReason, 200, 428, 1, nil},
		{"condition en panne : 503", OperatorMFAEnforce, person, "bearer", iam.IAMStaffInvite, `{"fail":true}`, "", iam.GateNeedReason, 200, 503, 0, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewMiddlewareManager(&configs.GlobalConfig{}, nil, zap.NewNop().Sugar(), nil, nil, nil, nil, nil, nil)
			m.SetAuthorizer(allowAll{})
			m.SetMFA(MFAConfig{ACRValues: []string{"gold"}, MaxAge: 10 * time.Minute, Policy: orgRequires(false), OperatorMode: OperatorMFAEnforce})
			g := &fakeGate{outcome: tc.outcome}
			m.SetApproval(ApprovalConfig{Gate: g, Mode: tc.mode, APIPrefix: "/kmanager/v1",
				Thresholds: map[string]int64{"XAF": 50_000},
				Amount: func(_ *gin.Context, _ iam.Permission, body []byte) (int64, string, bool) {
					switch {
					case strings.Contains(string(body), "-50000"):
						return 50_000, "XAF", true
					case strings.Contains(string(body), "1000"):
						return 1000, "XAF", true
					}
					return 0, "", false
				},
				Conditional: func(_ *gin.Context, perm iam.Permission, body []byte) (bool, error) {
					if !iam.NeedsApprovalIf(perm) {
						t.Errorf("condition demandée pour %s", perm)
					}
					if strings.Contains(string(body), "fail") {
						return false, errors.New("panne")
					}
					return strings.Contains(string(body), "sensitive"), nil
				}})
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set(ctxPrincipal, tc.principal)
				c.Set("authMethod", tc.method)
				c.Set(ctxAuthAcr, "gold")
				c.Set(ctxAuthTime, time.Now().Unix())
			}, m.AuditMiddleware(nopAudit{}))
			r.POST("/kmanager/v1/x", m.Require(tc.perm, PlatformResource), func(c *gin.Context) {
				b, _ := c.GetRawData()
				if string(b) != tc.body {
					t.Errorf("corps rendu au handler : %q", b)
				}
				c.Status(tc.handler)
			})
			req := httptest.NewRequest("POST", "/kmanager/v1/x?a=1", strings.NewReader(tc.body))
			if tc.header != "" {
				req.Header.Set(ApprovalReasonHeader, tc.header)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.want || g.calls != tc.wantCalls {
				t.Fatalf("status %d (attendu %d), appels %d (attendu %d) : %s", rec.Code, tc.want, g.calls, tc.wantCalls, rec.Body.String())
			}
			if len(g.finished) != len(tc.finished) || (len(tc.finished) > 0 && g.finished[0] != tc.finished[0]) {
				t.Fatalf("clôture : %v, attendu %v", g.finished, tc.finished)
			}
			if tc.header != "" && g.reason != "incident réseau" {
				t.Fatalf("motif décodé : %q", g.reason)
			}
			if g.calls > 0 && g.gesture.Path != "/x?a=1" {
				t.Fatalf("adresse gardée : %q", g.gesture.Path)
			}
		})
	}
}
