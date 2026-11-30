package service

import (
	"context"
	"errors"
	"testing"

	autoscalingv1 "k8s.io/api/autoscaling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
)

// Le contrôleur des deployments modifie l'objet entre la lecture et
// l'écriture de l'échelle : scaleTo doit relire et réessayer, pas échouer.
func TestScaleToRetriesOnConflict(t *testing.T) {
	kube := fake.NewSimpleClientset()
	current := int32(0)
	kube.PrependReactor("get", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "scale" {
			return false, nil, nil
		}
		return true, &autoscalingv1.Scale{
			ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "km-x"},
			Spec:       autoscalingv1.ScaleSpec{Replicas: current},
		}, nil
	})
	updates := 0
	kube.PrependReactor("update", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetSubresource() != "scale" {
			return false, nil, nil
		}
		updates++
		if updates == 1 {
			return true, nil, apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, "api",
				errors.New("the object has been modified"))
		}
		s := a.(k8stesting.UpdateAction).GetObject().(*autoscalingv1.Scale)
		current = s.Spec.Replicas
		return true, s, nil
	})

	w := &domain.Workload{Name: "api", Namespace: "km-x"}
	if err := scaleTo(context.Background(), kube, w, 2); err != nil {
		t.Fatalf("scaleTo : %v", err)
	}
	if updates != 2 || current != 2 {
		t.Fatalf("attendu 2 écritures et 2 réplicas, obtenu %d écritures, %d réplicas", updates, current)
	}
}
