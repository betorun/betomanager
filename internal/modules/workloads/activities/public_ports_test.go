package activities

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// La désinstallation retire le Service et la politique des ports publics :
// un futur conteneur du même nom n'hérite jamais d'un port ouvert.
func TestDeletePublicPorts(t *testing.T) {
	ctx := context.Background()
	kube := fake.NewSimpleClientset(
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "jeu-public", Namespace: "km-a"}},
		&networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: "jeu-public", Namespace: "km-a"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "jeu", Namespace: "km-a"}},
	)
	require.NoError(t, deletePublicPorts(ctx, kube, "km-a", "jeu"))
	_, err := kube.CoreV1().Services("km-a").Get(ctx, "jeu-public", metav1.GetOptions{})
	assert.Error(t, err)
	_, err = kube.NetworkingV1().NetworkPolicies("km-a").Get(ctx, "jeu-public", metav1.GetOptions{})
	assert.Error(t, err)
	_, err = kube.CoreV1().Services("km-a").Get(ctx, "jeu", metav1.GetOptions{})
	assert.NoError(t, err, "le Service du chart reste à Helm")
	// Rien à retirer : sans erreur.
	require.NoError(t, deletePublicPorts(ctx, kube, "km-a", "autre"))
}
