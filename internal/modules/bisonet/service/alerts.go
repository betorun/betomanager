package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/modules/bisonet/domain"
)

// Alertes : événements de Bisonet qui donnent un e-mail (module alerts).
// Les envois sont faits en arrière-plan et dédoublonnés par sujet : un
// événement rejoué ne renvoie rien.
type Alerts interface {
	BisonetNodePending(ctx context.Context, org, node uuid.UUID, hostname string)
	BisonetNodeEnrolled(ctx context.Context, org, node uuid.UUID, hostname string, by uuid.UUID)
	BisonetPolicyUpdated(ctx context.Context, org uuid.UUID, version int64, by uuid.UUID)
}

// Types d'événements publiés par Bisonet (eventbus de Bisonet).
const (
	EventNodeEnrolled        = "NodeEnrolled"
	EventNodePendingApproval = "NodePendingApproval"
	EventACLPolicyUpdated    = "ACLPolicyUpdated"
)

type nodePayload struct {
	Hostname   string `json:"hostname"`
	Status     string `json:"status"`
	EnrolledBy string `json:"enrolled_by"`
}

type policyPayload struct {
	Version   int64  `json:"version"`
	UpdatedBy string `json:"updated_by"`
}

// personOf : « user:<uuid> » (personne Bisocloud) ; uuid.Nil sinon (clé,
// service, appareil).
func personOf(actor string) uuid.UUID {
	id, ok := strings.CutPrefix(actor, "user:")
	if !ok {
		return uuid.Nil
	}
	u, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil
	}
	return u
}

// AlertHandlers : traitements des événements qui donnent une alerte. Un
// événement illisible ou d'une organisation inconnue est ignoré (rien à
// réessayer).
func AlertHandlers(a Alerts) map[string]Handler {
	return map[string]Handler{
		EventNodePendingApproval: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p nodePayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil {
				return nil
			}
			a.BisonetNodePending(ctx, org, node, p.Hostname)
			return nil
		}),
		EventNodeEnrolled: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p nodePayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil {
				return nil
			}
			// Avis de sécurité seulement pour un appareil déjà approuvé et
			// connecté par une personne ; en attente : NodePendingApproval ;
			// par clé : prévu par qui a créé la clé.
			by := personOf(p.EnrolledBy)
			if p.Status != "approved" || by == uuid.Nil {
				return nil
			}
			a.BisonetNodeEnrolled(ctx, org, node, p.Hostname, by)
			return nil
		}),
		EventACLPolicyUpdated: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p policyPayload
			org := ev.Organization()
			if org == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil {
				return nil
			}
			a.BisonetPolicyUpdated(ctx, org, p.Version, personOf(p.UpdatedBy))
			return nil
		}),
	}
}

func parseID(s string) uuid.UUID {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil
	}
	return id
}
