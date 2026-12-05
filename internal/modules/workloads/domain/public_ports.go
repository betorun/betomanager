package domain

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// Ports publics TCP et UDP (ADR 0027) : un port du conteneur ouvert à
// Internet sur un port public attribué par la plateforme (NodePort du
// cluster), à l'adresse ports.<domaine des applications>:<port public>.

const (
	// MaxPublicPortsPerWorkload : ports publiés au plus par conteneur.
	MaxPublicPortsPerWorkload = 5
	// DefaultMaxPublicPorts : plafond par défaut d'un projet (colonne
	// projects.max_public_ports, réglable par l'équipe).
	DefaultMaxPublicPorts = 10
	// PublicPortMin, PublicPortMax : plage des ports publics des clients ;
	// 30000-30999 reste à la plateforme (passerelles du réseau privé).
	PublicPortMin = 31000
	PublicPortMax = 32767
	// PublicPortQuarantine : délai avant qu'un port rendu soit réattribué.
	PublicPortQuarantine = 7 * 24 * time.Hour

	ProtocolTCP = "tcp"
	ProtocolUDP = "udp"
)

// PublicPort : port publié (table public_ports).
type PublicPort struct {
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey" json:"id"`
	ClusterKey    string     `gorm:"type:varchar(64);not null" json:"-"`
	NodePort      int        `gorm:"not null" json:"public_port"`
	Protocol      string     `gorm:"type:varchar(3);not null" json:"protocol"`
	ContainerPort int        `gorm:"not null" json:"container_port"`
	ProjectID     *uuid.UUID `gorm:"type:uuid" json:"-"`
	WorkloadID    *uuid.UUID `gorm:"type:uuid" json:"-"`
	CreatedBy     string     `gorm:"type:varchar(255);not null;default:''" json:"-"`
	CreatedAt     time.Time  `json:"created_at"`
	ReleasedAt    *time.Time `json:"-"`
}

// TableName : table des ports publiés.
func (PublicPort) TableName() string { return "public_ports" }

// PublicPortSpec : port demandé (protocole et port du conteneur).
type PublicPortSpec struct {
	Protocol string `json:"protocol" description:"tcp ou udp"`
	Port     int    `json:"port" description:"Port d'écoute du conteneur (1 à 65535)"`
}

// SetPublicPortsRequest : liste complète des ports publiés d'un conteneur.
type SetPublicPortsRequest struct {
	Ports []PublicPortSpec `json:"ports" binding:"max=5" description:"Ports publiés (5 au plus) ; liste vide : tout retirer. Un port déjà publié garde son port public."`
}

// PublicPortView : port publié tel que l'API le rend.
type PublicPortView struct {
	Protocol      string `json:"protocol"`
	ContainerPort int    `json:"container_port"`
	PublicPort    int    `json:"public_port"`
	// Address : hôte:port à donner aux clients du service.
	Address   string    `json:"address"`
	CreatedAt time.Time `json:"created_at"`
}

// PublicPortsResponse : ports publiés d'un conteneur et cadre d'usage.
type PublicPortsResponse struct {
	Ports []PublicPortView `json:"ports"`
	// Host : hôte des adresses (ports.<domaine>).
	Host string `json:"host"`
	// Enabled : l'organisation est autorisée par l'équipe (sinon : sur demande).
	Enabled bool `json:"enabled"`
	// MaxPerWorkload, ProjectMax, ProjectUsed : plafonds et usage du projet.
	MaxPerWorkload int `json:"max_per_workload"`
	ProjectMax     int `json:"project_max"`
	ProjectUsed    int `json:"project_used"`
}

var (
	// ErrPublicPortsUnavailable : fonction coupée sur la plateforme.
	ErrPublicPortsUnavailable = errors.New("public ports are not available on this platform yet")
	// ErrPublicPortsNotEnabled : organisation pas encore autorisée.
	ErrPublicPortsNotEnabled = errors.New("public ports are enabled on request: contact support to enable them for your organization")
	// ErrPublicPortsRequirements : préalables du compte non remplis.
	ErrPublicPortsRequirements = errors.New("publishing a port requires a positive balance: top up first")
	// ErrPublicPortsLimit : plafond du projet atteint.
	ErrPublicPortsLimit = errors.New("the project has reached its limit of public ports")
	// ErrPublicPortInvalid : liste refusée (le détail suit).
	ErrPublicPortInvalid = errors.New("invalid public port")
	// ErrPublicPortsExhausted : plus aucun port libre sur le cluster.
	ErrPublicPortsExhausted = errors.New("no public port is available right now: try again later")
)

// NormalizePublicPorts : protocoles en minuscules, contrôles du conteneur de
// la sorte kind dont le port principal est targetPort.
func NormalizePublicPorts(kind string, targetPort int, in []PublicPortSpec) ([]PublicPortSpec, error) {
	if len(in) == 0 {
		return []PublicPortSpec{}, nil
	}
	if kind == KindCron {
		return nil, fmt.Errorf("%w: a cron container has no network address, it cannot publish a port", ErrPublicPortInvalid)
	}
	if len(in) > MaxPublicPortsPerWorkload {
		return nil, fmt.Errorf("%w: at most %d ports per container", ErrPublicPortInvalid, MaxPublicPortsPerWorkload)
	}
	out := make([]PublicPortSpec, 0, len(in))
	seen := map[string]bool{}
	for _, p := range in {
		proto := p.Protocol
		switch proto {
		case "tcp", "TCP", "":
			proto = ProtocolTCP
		case "udp", "UDP":
			proto = ProtocolUDP
		default:
			return nil, fmt.Errorf("%w: protocol %q must be tcp or udp", ErrPublicPortInvalid, p.Protocol)
		}
		if p.Port < 1 || p.Port > maxPortNumber {
			return nil, fmt.Errorf("%w: port %d must be between 1 and 65535", ErrPublicPortInvalid, p.Port)
		}
		if (kind == KindWeb || kind == "") && proto == ProtocolTCP && p.Port == targetPort {
			return nil, fmt.Errorf("%w: port %d is the web port, already published over https", ErrPublicPortInvalid, p.Port)
		}
		key := proto + "/" + strconv.Itoa(p.Port)
		if seen[key] {
			return nil, fmt.Errorf("%w: %s is listed twice", ErrPublicPortInvalid, key)
		}
		seen[key] = true
		out = append(out, PublicPortSpec{Protocol: proto, Port: p.Port})
	}
	return out, nil
}

// PublicPortAddress : adresse hôte:port d'un port public.
func PublicPortAddress(host string, nodePort int) string {
	if host == "" {
		return ""
	}
	return host + ":" + strconv.Itoa(nodePort)
}
