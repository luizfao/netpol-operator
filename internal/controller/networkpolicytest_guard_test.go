package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

// Um teste que esperava desde antes da trava de acesso não pode rodar quando os testes são ligados.
func TestOlderThanGuard(t *testing.T) {
	if err := v1alpha1.AddToScheme(scheme.Scheme); err != nil {
		t.Fatal(err)
	}
	created := time.Now().Add(-time.Hour).Truncate(time.Second)
	at := func(d time.Duration) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: accessGuard, CreationTimestamp: metav1.NewTime(created.Add(d))}
	}
	policy := func(d time.Duration) client.Object {
		return &admissionv1.ValidatingAdmissionPolicy{ObjectMeta: at(d)}
	}
	binding := func(d time.Duration) client.Object {
		return &admissionv1.ValidatingAdmissionPolicyBinding{ObjectMeta: at(d)}
	}
	for name, c := range map[string]struct {
		guards  []client.Object
		refused bool
	}{
		"sem a trava, na instalação por manifestos": {nil, false},
		"trava mais antiga":                         {[]client.Object{policy(-time.Minute), binding(-time.Minute)}, false},
		"trava mais nova":                           {[]client.Object{policy(time.Minute), binding(time.Minute)}, true},
		"trava ainda sem efeito":                    {[]client.Object{policy(-time.Second), binding(-time.Second)}, true},
		"só a associação foi recriada":              {[]client.Object{policy(-time.Minute), binding(time.Minute)}, true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			test := &v1alpha1.NetworkPolicyTest{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "t", UID: "1", CreationTimestamp: metav1.NewTime(created)}}
			cl := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithStatusSubresource(test).WithObjects(append(c.guards, test)...).Build()
			r := &NetworkPolicyTestReconciler{Client: cl, Reader: cl, Scheme: scheme.Scheme, OperatorNamespace: testOperatorNS, Image: "x"}
			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(test)}); err != nil {
				t.Fatal(err)
			}
			if err := cl.Get(ctx, client.ObjectKeyFromObject(test), test); err != nil {
				t.Fatal(err)
			}
			var pods corev1.PodList
			if err := cl.List(ctx, &pods); err != nil {
				t.Fatal(err)
			}
			refused := test.Status.Phase == v1alpha1.TestError && strings.Contains(test.Status.Message, "antes da trava")
			if refused != c.refused || refused == (len(pods.Items) > 0) {
				t.Errorf("recusado %v, com %d pods: %+v", refused, len(pods.Items), test.Status)
			}
		})
	}
}
