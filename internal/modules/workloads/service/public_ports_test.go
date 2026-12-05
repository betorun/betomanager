package service

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"

	"github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
)

func TestPublicPortObjects(t *testing.T) {
	w := &domain.Workload{ID: uuid.New(), Name: "jeu", Namespace: "km-abc"}
	svc, pol := publicPortObjects(w, []domain.PublicPort{
		{Protocol: domain.ProtocolUDP, ContainerPort: 27015, NodePort: 31842},
		{Protocol: domain.ProtocolTCP, ContainerPort: 27015, NodePort: 32001},
	})
	assert.Equal(t, "jeu-public", svc.Name)
	assert.Equal(t, corev1.ServiceTypeNodePort, svc.Spec.Type)
	assert.Equal(t, corev1.ServiceExternalTrafficPolicyLocal, svc.Spec.ExternalTrafficPolicy, "vraie IP du client")
	assert.Equal(t, map[string]string{"app": "jeu"}, svc.Spec.Selector)
	if assert.Len(t, svc.Spec.Ports, 2) {
		assert.Equal(t, corev1.ProtocolUDP, svc.Spec.Ports[0].Protocol)
		assert.EqualValues(t, 31842, svc.Spec.Ports[0].NodePort, "port public écrit : stable")
		assert.EqualValues(t, 27015, svc.Spec.Ports[0].TargetPort.IntValue())
		assert.Equal(t, "udp-27015", svc.Spec.Ports[0].Name)
		assert.Equal(t, "tcp-27015", svc.Spec.Ports[1].Name)
	}
	// Politique : entrée depuis Internet sur ces seuls ports du conteneur.
	assert.Equal(t, map[string]string{"app": "jeu"}, pol.Spec.PodSelector.MatchLabels)
	if assert.Len(t, pol.Spec.Ingress, 1) {
		r := pol.Spec.Ingress[0]
		assert.Len(t, r.Ports, 2)
		assert.Equal(t, corev1.ProtocolUDP, *r.Ports[0].Protocol)
		assert.Equal(t, 27015, r.Ports[0].Port.IntValue())
		assert.Equal(t, "0.0.0.0/0", r.From[0].IPBlock.CIDR)
	}
	assert.Empty(t, pol.Spec.Egress, "la politique n'ouvre aucune sortie")
}

func TestAddsDetectsNewPorts(t *testing.T) {
	cur := []domain.PublicPort{{Protocol: "tcp", ContainerPort: 25565}}
	assert.False(t, adds(cur, nil), "retirer n'ajoute rien")
	assert.False(t, adds(cur, []domain.PublicPortSpec{{Protocol: "tcp", Port: 25565}}))
	assert.True(t, adds(cur, []domain.PublicPortSpec{{Protocol: "udp", Port: 25565}}))
}
