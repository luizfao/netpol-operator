package cluster

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"
)

func TestSlim(t *testing.T) {
	meta := metav1.ObjectMeta{Namespace: "loja", Name: "api", UID: "1", ResourceVersion: "7",
		Labels:        map[string]string{discoveryv1.LabelServiceName: "api", "app": "x"},
		Annotations:   map[string]string{"grande": "x"},
		ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "x"}}}
	svc := &corev1.Service{ObjectMeta: *meta.DeepCopy(), Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "x"}}}
	slice := &discoveryv1.EndpointSlice{ObjectMeta: *meta.DeepCopy(), Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"10.0.0.1"}}}}
	for _, obj := range []metav1.Object{svc, slice} {
		if _, err := slim(obj); err != nil {
			t.Fatal(err)
		}
		if len(obj.GetAnnotations()) > 0 || len(obj.GetManagedFields()) > 0 || len(obj.GetLabels()) != 1 ||
			obj.GetLabels()[discoveryv1.LabelServiceName] != "api" || obj.GetName() != "api" || obj.GetResourceVersion() != "7" {
			t.Errorf("%T: %+v", obj, obj)
		}
	}
	if svc.Spec.Selector["app"] != "x" || len(slice.Endpoints) != 1 {
		t.Error("o spec não pode mudar")
	}
	gone := cache.DeletedFinalStateUnknown{Key: "loja/api"}
	if out, err := slim(gone); err != nil || out != gone {
		t.Errorf("%v %v", out, err)
	}
}
