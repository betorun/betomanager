package sts

import (
	"errors"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Jeton d'inscription Bisonet (réseau maillé, dépôt bisonet, ADR 0002 de
// Bisonet).
//
// Une personne connectée, qui a la permission bisonet.nodes.enroll sur une
// organisation, obtient un jeton COURT pour inscrire une machine dans le
// réseau de cette organisation :
//   - audience « bisonet » : refusé par l'API Bisocloud (Verify n'accepte
//     que Audience), et un jeton de l'API est refusé par Bisonet ;
//   - btr_org : l'organisation, vérifiée ici par l'IAM puis signée ; Bisonet
//     en tire le tenant_id, jamais d'un champ envoyé par le client ;
//   - btr_org_name : nom affiché de l'organisation, que Bisonet garde à
//     chaque inscription (affichage dans l'application, jamais un accès) ;
//     absent s'il n'a pas pu être lu ;
//   - 5 minutes : Bisonet le vérifie sans appeler Bisocloud (il ne voit pas
//     une session révoquée) ; il ne sert qu'à l'inscription, après quoi la
//     machine a sa propre identité.
//
// Ni auth_time ni amr : il n'ouvre aucune action sensible.
const (
	// BisonetAudience : audience des jetons destinés au plan de contrôle Bisonet.
	BisonetAudience = "bisonet"
	// MethodBisonetEnroll : jeton d'inscription d'une machine dans Bisonet.
	MethodBisonetEnroll = "bisonet-enroll"
	// BisonetEnrollTTL : durée de vie du jeton.
	BisonetEnrollTTL = 5 * time.Minute
)

// BisonetEnrollment : demande de jeton d'inscription. L'appelant garantit que
// la session est celle de la requête en cours et que la permission sur
// l'organisation a été vérifiée.
type BisonetEnrollment struct {
	UserID       uuid.UUID
	SessionID    uuid.UUID
	ACR          string
	Organization uuid.UUID
	// OrganizationName : nom affiché (facultatif).
	OrganizationName string
}

// maxBisonetOrgName : limite de Bisonet (tenants.display_name).
const maxBisonetOrgName = 200

// MintBisonetEnrollment : jeton d'inscription Bisonet (BisonetEnrollTTL).
func (s *Service) MintBisonetEnrollment(e BisonetEnrollment) (string, time.Time, error) {
	if e.UserID == uuid.Nil || e.SessionID == uuid.Nil || e.Organization == uuid.Nil {
		return "", time.Time{}, errors.New("sts: jeton Bisonet sans personne, session ou organisation")
	}
	return s.mintFor(Claims{
		RegisteredClaims: jwt.RegisteredClaims{Subject: string(iam.UserPrincipal(e.UserID))},
		Method:           MethodBisonetEnroll,
		SessionID:        e.SessionID.String(),
		ACR:              e.ACR,
		Org:              e.Organization.String(),
		OrgName:          bisonetOrgName(e.OrganizationName),
	}, BisonetEnrollTTL, BisonetAudience)
}

// bisonetOrgName : nom sans espaces de bord, coupé à maxBisonetOrgName
// caractères (au-delà, Bisonet l'ignorerait).
func bisonetOrgName(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxBisonetOrgName {
		s = strings.TrimSpace(string(r[:maxBisonetOrgName]))
	}
	return s
}
