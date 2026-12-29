package controller

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

// Uma falha passageira ao desfazer uma mudança não pode fazer o operador desistir dela.
func TestRestoreAfterConflict(t *testing.T) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(v1alpha1.AddToScheme(scheme.Scheme))
	p := &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: "base", UID: "1", Generation: 1},
		Spec: v1alpha1.NetworkPolicyProfileSpec{Namespaces: []string{"loja"}, Policies: []v1alpha1.PolicyTemplate{{Name: "bloqueio",
			Spec: networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}}}}}}
	conflict := false
	cl := fake.NewClientBuilder().WithScheme(scheme.Scheme).WithStatusSubresource(p).
		WithObjects(p, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "loja"}}).
		WithInterceptorFuncs(interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*networkingv1.NetworkPolicy); ok && conflict {
				return apierrors.NewConflict(networkingv1.Resource("networkpolicies"), obj.GetName(), errors.New("simulado"))
			}
			return c.Update(ctx, obj, opts...)
		}}).Build()
	r := &NetworkPolicyProfileReconciler{Client: cl, Reader: cl, Scheme: scheme.Scheme}
	reconcile := func() error {
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(p)})
		return err
	}
	state := func() v1alpha1.NamespaceState {
		t.Helper()
		var got v1alpha1.NetworkPolicyProfile
		must(cl.Get(ctx, client.ObjectKeyFromObject(p), &got))
		return got.Status.Namespaces[0].State
	}
	must(reconcile())

	np := &networkingv1.NetworkPolicy{}
	key := client.ObjectKey{Namespace: "loja", Name: "base.bloqueio"}
	must(cl.Get(ctx, key, np))
	np.Labels, np.OwnerReferences = nil, nil
	np.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{}}
	must(cl.Update(ctx, np))
	conflict = true
	if err := reconcile(); err == nil || state() != v1alpha1.StateError {
		t.Fatalf("a falha simulada não apareceu: %v", err)
	}
	conflict = false
	must(reconcile())
	must(cl.Get(ctx, key, np))
	if len(np.Spec.Ingress) != 0 || len(np.OwnerReferences) != 1 || state() != v1alpha1.StateApplied {
		t.Errorf("a policy continuou adulterada (%s): %+v", state(), np)
	}

	// Apagada pelo próprio operador, a policy deixa de ser dele: uma nova com o mesmo nome é de outro.
	must(cl.Get(ctx, client.ObjectKeyFromObject(p), p))
	p.Spec.Namespaces, p.Generation = nil, 2
	must(cl.Update(ctx, p))
	must(reconcile())
	must(cl.Create(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "base.bloqueio"}}))
	must(cl.Get(ctx, client.ObjectKeyFromObject(p), p))
	p.Spec.Namespaces, p.Generation = []string{"loja"}, 3
	must(cl.Update(ctx, p))
	must(reconcile())
	if state() != v1alpha1.StateConflict {
		t.Errorf("tomou para si a policy de outra pessoa: %s", state())
	}
}
