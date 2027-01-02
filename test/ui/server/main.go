// Servidor dos testes da interface: as páginas e a API de verdade, com um cluster fictício em memória.
// Só atende na própria máquina e sem login. Não faz parte do operador.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/cluster"
	"github.com/luizfao/netpol-operator/internal/discovery"
	"github.com/luizfao/netpol-operator/internal/effectiveness"
	"github.com/luizfao/netpol-operator/internal/profile"
	"github.com/luizfao/netpol-operator/internal/ui"
	"github.com/luizfao/netpol-operator/internal/version"
)

func main() {
	addr := "127.0.0.1:8099"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}
	version.Version = "9.9.9"
	// Cada teste começa chamando /test/reset, que recria o cluster: ?cluster=novo é o de logo após a instalação.
	var current atomic.Pointer[http.Handler]
	reset := func(name string) error {
		h, err := handler(name)
		if err == nil {
			current.Store(&h)
		}
		return err
	}
	if err := reset(""); err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /test/reset", func(w http.ResponseWriter, r *http.Request) {
		if err := reset(r.URL.Query().Get("cluster")); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { (*current.Load()).ServeHTTP(w, r) })
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func handler(name string) (http.Handler, error) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, err
	}
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		return nil, err
	}
	objects, err := newCluster()
	if err != nil {
		return nil, err
	}
	if name != "novo" {
		objects = append(objects, inUse()...)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).
		WithStatusSubresource(
			&v1alpha1.NetworkPolicyProfile{}, &v1alpha1.NetworkPolicyTest{}).Build()
	store, err := audit.Open("", nil, 0)
	if err != nil {
		return nil, err
	}
	discover := func(context.Context) (*cluster.Facts, error) { return facts(), nil }
	s := &ui.Server{Client: c, Auth: ui.NoAuth{}, OperatorNamespace: "netpol-operator-system",
		Discover: discover, Audit: store,
		PolicyTests: true, Traffic: &discovery.Manager{Pods: c, Reader: c, Discover: discover},
		Effect: &effectiveness.Monitor{Client: c, Pods: c, OperatorNamespace: "netpol-operator-system"}}
	return s.Handler(), nil
}

// facts usa só as faixas de IP reservadas para documentação e redes privadas de exemplo.
func facts() *cluster.Facts {
	return &cluster.Facts{OpenShift: true, NetworkType: "OVNKubernetes", PodNetworks: []string{"10.128.0.0/14"},
		ServiceNetworks: []string{"172.30.0.0/16"}, MachineNetworks: []string{"192.0.2.0/24"},
		Nodes:   []cluster.Node{{Name: "no-1", IPs: []string{"192.0.2.11"}, Roles: []string{"worker"}}},
		APIVIPs: []string{"192.0.2.2"}, IngressVIPs: []string{"192.0.2.3"},
		APIEndpoints: []string{"192.0.2.10"}, APIPort: 6443,
		APIBlockedPorts: []int32{6443}, APIResolved: []string{"192.0.2.2"}, AppsResolved: []string{"192.0.2.3"},
		AppsDomain: "apps.exemplo.test", Warnings: []string{}}
}

// newCluster tem as aplicações, a plataforma e o perfil que a instalação cria.
func newCluster() ([]client.Object, error) {
	def, err := profile.Default()
	if err != nil {
		return nil, err
	}
	def.Generation, def.Status.ObservedGeneration = 1, 1
	out := []client.Object{def}
	for _, name := range []string{"financeiro", "loja-banco", "loja-fila", "loja-web", "rh-portal",
		"default", "kube-system", "netpol-operator-system", "openshift-dns", "openshift-ingress", "openshift-monitoring"} {
		out = append(out, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: name, Labels: map[string]string{corev1.LabelMetadataName: name}}})
	}
	return out, nil
}

// inUse acrescenta um perfil aplicado, com um caso de cada situação, e um teste com divergência.
func inUse() []client.Object {
	spec := networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		Ingress: []networkingv1.NetworkPolicyIngressRule{
			{From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{}}}},
			{From: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{cluster.LabelIngressGroup: ""}}}}},
		}}
	out := []client.Object{&v1alpha1.NetworkPolicyProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "isolamento-loja", Generation: 3},
		Spec: v1alpha1.NetworkPolicyProfileSpec{
			Description: "Entrada só da própria loja e do router.", Mode: v1alpha1.ModeEnforce,
			Namespaces: []string{"loja-*", "loja-nova", "openshift-ingress"},
			Policies:   []v1alpha1.PolicyTemplate{{Name: "entrada", Spec: spec}}},
		Status: v1alpha1.NetworkPolicyProfileStatus{ObservedGeneration: 3, MatchedNamespaces: 4, AppliedNamespaces: 2,
			Namespaces: []v1alpha1.NamespaceStatus{
				{Name: "loja-banco", State: v1alpha1.StateApplied},
				{Name: "loja-fila", State: v1alpha1.StateApplied},
				{Name: "loja-nova", State: v1alpha1.StateNotFound},
				{Name: "loja-web", State: v1alpha1.StateConflict,
					Message: `já existe a NetworkPolicy "entrada", que não foi criada pelo operador; nada foi alterado`},
				{Name: "openshift-ingress", State: v1alpha1.StateBlocked,
					Message: "namespace de sistema: inclua-o em spec.allowedSystemNamespaces para liberar"},
			}},
	}}
	managed := map[string]string{profile.LabelManagedBy: profile.ManagerName, profile.LabelProfile: "isolamento-loja"}
	for ns, labels := range map[string]map[string]string{"loja-banco": managed, "loja-fila": managed, "loja-web": nil} {
		out = append(out, &networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "entrada", Labels: labels}, Spec: spec},
			&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "app-1", Labels: map[string]string{"app": "app"}},
				Spec: corev1.PodSpec{NodeName: "no-1"}, Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.128.0.7"}})
	}
	out = append(out, &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: "openshift-dns", Name: "plataforma"}, Spec: spec})
	done := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
	return append(out, &v1alpha1.NetworkPolicyTest{
		ObjectMeta: metav1.ObjectMeta{Namespace: "loja-banco", Name: "teste-1", CreationTimestamp: done},
		Status: v1alpha1.NetworkPolicyTestStatus{Phase: v1alpha1.TestCompleted,
			StartTime: &done, CompletionTime: &done, Passed: 1, Failed: 1,
			Checks: []v1alpha1.TestCheck{
				{Direction: "Egress", Source: "loja-banco", Description: "DNS do cluster",
					Protocol: "UDP", Address: "10.128.0.9:5353",
					Expected: v1alpha1.AccessAllowed, Actual: v1alpha1.AccessAllowed,
					Control: v1alpha1.AccessAllowed, Result: v1alpha1.ResultPass},
				{Direction: "Ingress", Source: "controle", Description: "pod app-1", Protocol: "TCP", Address: "10.128.0.7:8080",
					Expected: v1alpha1.AccessBlocked, Actual: v1alpha1.AccessAllowed, Result: v1alpha1.ResultFail},
			}},
	})
}
