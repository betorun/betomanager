package service

import (
	"context"
	"encoding/json"
	"strings"
	"time"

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
	BisonetRoutesPending(ctx context.Context, org, node uuid.UUID, hostname string, routes []string, exitNode bool)
	BisonetKeyExpiring(ctx context.Context, org, node uuid.UUID, hostname string, expires time.Time)
	BisonetKeyExpired(ctx context.Context, org, node uuid.UUID, hostname string, expires time.Time)
	BisonetNodeOffline(ctx context.Context, org, node uuid.UUID, name string, since time.Time)
	BisonetNodeOnline(ctx context.Context, org, node uuid.UUID, name string, offline time.Duration)
	BisonetRelayUnreachable(ctx context.Context, org, node uuid.UUID, hostname, endpoint, reason, reasonFR string)
	BisonetRelayReachable(ctx context.Context, org, node uuid.UUID, hostname, endpoint string)
	BisonetRouteFailover(ctx context.Context, org, node uuid.UUID, prefix, from, to string, fromOnline bool)
	BisonetRelayPending(ctx context.Context, org, node uuid.UUID, hostname, endpoint string)
	BisonetPublicCertExpiring(ctx context.Context, org, node uuid.UUID, hostname, publicName string, notAfter time.Time, daysLeft int, certError string)
}

// Types d'événements publiés par Bisonet (eventbus de Bisonet).
const (
	EventNodeEnrolled        = "NodeEnrolled"
	EventNodePendingApproval = "NodePendingApproval"
	EventACLPolicyUpdated    = "ACLPolicyUpdated"
	// EventRoutesAdvertised : l'ensemble des routes annoncées par un appareil
	// a changé (ADR 0009 de Bisonet), pas à chaque reconnexion.
	EventRoutesAdvertised = "RoutesAdvertised"
	// EventNodeKeyExpiring / EventNodeKeyExpired : échéance de la clé d'un
	// appareil approuvé, une fois chacun par échéance (ADR 0007 de Bisonet).
	EventNodeKeyExpiring = "NodeKeyExpiring"
	EventNodeKeyExpired  = "NodeKeyExpired"
	// EventNodeOffline / EventNodeOnline : un appareil surveillé (étiquettes
	// choisies par l'organisation) est muet depuis le délai, puis revenu ;
	// une fois chacun par passage (ADR 0029 de Bisonet).
	EventNodeOffline = "NodeOffline"
	EventNodeOnline  = "NodeOnline"
	// EventNodeRelayUnreachable / EventNodeRelayReachable : le relais tenu
	// par un appareil n'est plus joignable depuis Internet (deux échecs de
	// suite de la vérification du control), puis l'est de nouveau ; une fois
	// par panne (ADR 0015 de Bisonet, complément).
	EventNodeRelayUnreachable = "NodeRelayUnreachable"
	EventNodeRelayReachable   = "NodeRelayReachable"
	// EventRouteFailover : une route de sous-réseau a changé de routeur
	// (ADR 0009 de Bisonet, complément) ; NodeID : le nouveau routeur.
	EventRouteFailover = "RouteFailover"
	// EventNodeRelayAdvertised : l'annonce de relais d'un appareil a changé
	// (ADR 0015 de Bisonet) ; pending : annoncé, pas encore approuvé.
	EventNodeRelayAdvertised = "NodeRelayAdvertised"
	// EventPublicCertificateExpiring : le certificat HTTPS d'une adresse
	// publique finit dans moins de 14 jours, son renouvellement échoue
	// (ADR 0021 de Bisonet, complément du 2026-12-17) ; une fois par
	// certificat.
	EventPublicCertificateExpiring = "PublicCertificateExpiring"
)

// publicCertPayload : PublicCertificateExpiring. cert_error : dernier
// échec de renouvellement, en anglais, peut être vide.
type publicCertPayload struct {
	Hostname   string    `json:"hostname"`
	PublicName string    `json:"public_name"`
	NotAfter   time.Time `json:"not_after"`
	DaysLeft   int       `json:"days_left"`
	CertError  string    `json:"cert_error"`
}

// failoverPayload : RouteFailover. from_online : le routeur précédent
// répondait encore.
type failoverPayload struct {
	Prefix       string `json:"prefix"`
	FromHostname string `json:"from_hostname"`
	ToHostname   string `json:"to_hostname"`
	FromOnline   bool   `json:"from_online"`
}

// relayAdvertisedPayload : NodeRelayAdvertised.
type relayAdvertisedPayload struct {
	Hostname       string `json:"hostname"`
	Advertised     bool   `json:"advertised"`
	PublicEndpoint string `json:"public_endpoint"`
	Pending        bool   `json:"pending"`
}

// relayCheckPayload : NodeRelayUnreachable et NodeRelayReachable. error :
// raison en anglais, vide au retour ; error_fr : la même en français
// (Bisonet 8e2ebbc, absente avant).
type relayCheckPayload struct {
	Hostname       string `json:"hostname"`
	PublicEndpoint string `json:"public_endpoint"`
	Error          string `json:"error"`
	ErrorFR        string `json:"error_fr"`
}

type nodePayload struct {
	Hostname   string `json:"hostname"`
	Status     string `json:"status"`
	EnrolledBy string `json:"enrolled_by"`
}

// routesPayload : routes annoncées (sans 0.0.0.0/0 ni ::/0) et ce qui
// attend encore une approbation ; listes vides, jamais null.
type routesPayload struct {
	Hostname        string   `json:"hostname"`
	Routes          []string `json:"routes"`
	ExitNode        bool     `json:"exit_node"`
	PendingRoutes   []string `json:"pending_routes"`
	ExitNodePending bool     `json:"exit_node_pending"`
}

type keyPayload struct {
	Hostname  string    `json:"hostname"`
	ExpiresAt time.Time `json:"expires_at"`
}

// keyHandler : avis d'échéance de clé ; sans date lisible, rien.
func keyHandler(send func(ctx context.Context, org, node uuid.UUID, hostname string, expires time.Time)) Handler {
	return HandlerFunc(func(ctx context.Context, ev domain.Event) error {
		var p keyPayload
		org, node := ev.Organization(), parseID(ev.NodeID)
		if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil || p.ExpiresAt.IsZero() {
			return nil
		}
		send(ctx, org, node, p.Hostname, p.ExpiresAt)
		return nil
	})
}

// presencePayload : NodeOffline et NodeOnline. name : nom donné dans
// Bisonet ("" : nom de machine).
type presencePayload struct {
	Hostname       string    `json:"hostname"`
	Name           string    `json:"name"`
	OfflineSince   time.Time `json:"offline_since"`
	OfflineSeconds int64     `json:"offline_seconds"`
}

func (p presencePayload) label() string {
	if p.Name != "" {
		return p.Name
	}
	return p.Hostname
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
		EventRoutesAdvertised: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p routesPayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil {
				return nil
			}
			// Seulement ce qui attend une approbation : des routes déjà
			// approuvées ou retirées ne demandent rien à personne.
			if len(p.PendingRoutes) == 0 && !p.ExitNodePending {
				return nil
			}
			a.BisonetRoutesPending(ctx, org, node, p.Hostname, p.PendingRoutes, p.ExitNodePending)
			return nil
		}),
		EventNodeKeyExpiring: keyHandler(a.BisonetKeyExpiring),
		EventNodeKeyExpired:  keyHandler(a.BisonetKeyExpired),
		EventNodeOffline: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p presencePayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil || p.OfflineSince.IsZero() {
				return nil
			}
			a.BisonetNodeOffline(ctx, org, node, p.label(), p.OfflineSince)
			return nil
		}),
		EventNodeOnline: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p presencePayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil || p.OfflineSeconds < 0 {
				return nil
			}
			a.BisonetNodeOnline(ctx, org, node, p.label(), time.Duration(p.OfflineSeconds)*time.Second)
			return nil
		}),
		EventNodeRelayUnreachable: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p relayCheckPayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil {
				return nil
			}
			a.BisonetRelayUnreachable(ctx, org, node, p.Hostname, p.PublicEndpoint, p.Error, p.ErrorFR)
			return nil
		}),
		EventPublicCertificateExpiring: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p publicCertPayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil || p.PublicName == "" || p.NotAfter.IsZero() {
				return nil
			}
			a.BisonetPublicCertExpiring(ctx, org, node, p.Hostname, p.PublicName, p.NotAfter, p.DaysLeft, p.CertError)
			return nil
		}),
		EventNodeRelayReachable: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p relayCheckPayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil {
				return nil
			}
			a.BisonetRelayReachable(ctx, org, node, p.Hostname, p.PublicEndpoint)
			return nil
		}),
		EventRouteFailover: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p failoverPayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil || p.Prefix == "" {
				return nil
			}
			a.BisonetRouteFailover(ctx, org, node, p.Prefix, p.FromHostname, p.ToHostname, p.FromOnline)
			return nil
		}),
		EventNodeRelayAdvertised: HandlerFunc(func(ctx context.Context, ev domain.Event) error {
			var p relayAdvertisedPayload
			org, node := ev.Organization(), parseID(ev.NodeID)
			if org == uuid.Nil || node == uuid.Nil || json.Unmarshal(ev.Payload, &p) != nil {
				return nil
			}
			// Seulement ce qui attend une approbation : un relais approuvé
			// d'office (autoApprovers) ou retiré ne demande rien à personne.
			if !p.Advertised || !p.Pending {
				return nil
			}
			a.BisonetRelayPending(ctx, org, node, p.Hostname, p.PublicEndpoint)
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
