package identity

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/auth"
	identitysvc "github.com/thekrauss/kubemanager/internal/modules/identity/service"
)

type fakeMFAService struct {
	identitysvc.Service
}

func (fakeMFAService) MFAStatus(context.Context, uuid.UUID) (*auth.FactorStatus, error) {
	return &auth.FactorStatus{TOTP: true}, nil
}

func mfaCtx(acr string) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/identity/mfa", nil)
	c.Set("internalUserID", uuid.NewString())
	c.Set("sessionID", uuid.NewString())
	c.Set("authMethod", "bearer")
	c.Set("authAcr", acr)
	return c
}

func TestMFAStatus_StaffRequirement(t *testing.T) {
	staff := func(mode string, err error) func(context.Context, uuid.UUID) (string, error) {
		return func(context.Context, uuid.UUID) (string, error) { return mode, err }
	}
	cases := []struct {
		name     string
		acr      string
		hook     func(context.Context, uuid.UUID) (string, error)
		wantMode string
		wantMFA  bool
	}{
		{"équipe en enforce, session gold", "gold", staff("enforce", nil), "enforce", true},
		{"équipe en warn, session silver", "silver", staff("warn", nil), "warn", false},
		{"client", "silver", staff("", nil), "", false},
		{"erreur du crochet ignorée", "gold", staff("", errors.New("db")), "", true},
		{"sans crochet", "gold", nil, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &AuthController{service: fakeMFAService{}, StaffMFA: tc.hook, MFAACRValues: []string{"gold"}}
			st, err := a.MFAStatus(mfaCtx(tc.acr))
			if err != nil {
				t.Fatal(err)
			}
			if st.StaffRequirement != tc.wantMode || st.SessionMFA != tc.wantMFA || !st.TOTP {
				t.Fatalf("got %+v", st)
			}
		})
	}
}
