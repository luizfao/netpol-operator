package cluster

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

type dns map[string]string

func (d dns) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	ip, ok := d[host]
	if !ok {
		return nil, &net.DNSError{Name: host, IsNotFound: true}
	}
	if ip == "falha" {
		return nil, &net.DNSError{Name: host, IsTimeout: true}
	}
	return []netip.Addr{netip.MustParseAddr(ip)}, nil
}

func config(kind string, content map[string]any) client.Object {
	content["apiVersion"], content["kind"] = "config.openshift.io/v1", kind
	content["metadata"] = map[string]any{"name": "cluster"}
	return &unstructured.Unstructured{Object: content}
}

func node(name, ip string) client.Object {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: ip}}}}
}

// mno repete o cluster de laboratório de yaml/mno/np-isolate-namespace-egress.yaml,
// com faixas de documentação no lugar do IP público.
func mno(resolver Resolver, extra ...client.Object) Discoverer {
	port := int32(6443)
	objs := append([]client.Object{
		config("Network", map[string]any{"status": map[string]any{
			"networkType":    "OVNKubernetes",
			"clusterNetwork": []any{map[string]any{"cidr": "10.232.0.0/14", "hostPrefix": int64(23)}},
			"serviceNetwork": []any{"172.231.0.0/16"},
		}}),
		config("Infrastructure", map[string]any{"status": map[string]any{
			"apiServerURL": "https://api.lab.example:6443", "apiServerInternalURI": "https://api-int.lab.example:6443",
			"platformStatus": map[string]any{"type": "BareMetal", "baremetal": map[string]any{
				"apiServerInternalIPs": []any{"10.10.10.100"}, "ingressIPs": []any{"10.10.10.101"},
			}},
		}}),
		config("Ingress", map[string]any{"spec": map[string]any{"domain": "apps.lab.example"}}),
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cluster-config-v1"},
			Data: map[string]string{"install-config": "networking:\n  clusterNetwork:\n  - cidr: 10.232.0.0/14\n  machineNetwork:\n  - cidr: 10.10.10.0/24\n"}},
		node("master-0", "10.10.10.10"), node("worker-0", "10.10.10.30"),
		&discoveryv1.EndpointSlice{
			ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "kubernetes", Labels: map[string]string{discoveryv1.LabelServiceName: "kubernetes"}},
			Endpoints:  []discoveryv1.Endpoint{{Addresses: []string{"10.10.10.10"}}},
			Ports:      []discoveryv1.EndpointPort{{Port: &port}},
		},
	}, extra...)
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	return Discoverer{Reader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build(), Resolver: resolver}
}

var labDNS = dns{
	"api.lab.example": "198.51.100.7", "api-int.lab.example": "10.10.10.100",
	"netpol-operator.apps.lab.example": "10.10.10.101",
}

func egress(t *testing.T, f *Facts, e v1alpha1.ClusterEgress) (list []string) {
	t.Helper()
	rule, err := f.EgressRule(e)
	if err != nil {
		t.Fatal(err)
	}
	if len(rule.To) == 0 {
		t.Fatal("regra sem destino libera tudo")
	}
	for _, p := range rule.To {
		if p.IPBlock != nil {
			list = append(list, p.IPBlock.CIDR)
			if p.IPBlock.Except != nil {
				return p.IPBlock.Except
			}
		}
	}
	return list
}

func equal(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("obtido %v, esperado %v", got, want)
	}
}

func TestExternalNetworksMatchesHandWrittenPolicy(t *testing.T) {
	f, err := mno(labDNS).Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Nós e VIPs já estão na machineNetwork e não se repetem; o IP público da API entra à parte.
	got := egress(t, f, v1alpha1.ClusterEgress{Type: v1alpha1.EgressExternalNetworks})
	equal(t, got, "10.232.0.0/14", "172.231.0.0/16", "10.10.10.0/24", "198.51.100.7/32", "169.254.0.0/16")

	got = egress(t, f, v1alpha1.ClusterEgress{Type: v1alpha1.EgressExternalNetworks, NodeMatch: v1alpha1.NodeMatchIndividual})
	equal(t, got, "10.232.0.0/14", "172.231.0.0/16", "10.10.10.10/32", "10.10.10.30/32",
		"10.10.10.100/32", "10.10.10.101/32", "198.51.100.7/32", "169.254.0.0/16")

	got = egress(t, f, v1alpha1.ClusterEgress{Type: v1alpha1.EgressRoutes, AdditionalCIDRs: []string{"203.0.113.9"}})
	equal(t, got, "10.10.10.101/32", "203.0.113.9/32")

	got = egress(t, f, v1alpha1.ClusterEgress{Type: v1alpha1.EgressAPIServer})
	equal(t, got, "10.10.10.10/32", "10.10.10.100/32")
}

func TestNodeOutsideMachineNetworkIsBlocked(t *testing.T) {
	f, err := mno(labDNS, node("worker-extra", "10.99.0.5")).Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := egress(t, f, v1alpha1.ClusterEgress{Type: v1alpha1.EgressExternalNetworks})
	if !slices.Contains(got, "10.99.0.5/32") {
		t.Fatalf("nó fora da machineNetwork ficou liberado: %v", got)
	}
}

func TestDNSFailureIsNotSilent(t *testing.T) {
	if _, err := mno(dns{"api.lab.example": "falha"}).Discover(context.Background()); err == nil {
		t.Fatal("falha de DNS precisa interromper a descoberta")
	}
	f, err := mno(dns{}).Discover(context.Background())
	if err != nil || len(f.Warnings) != 3 {
		t.Fatalf("nome inexistente vira aviso: %v %v", err, f)
	}
}

func TestExternalNetworksRequiresPodNetwork(t *testing.T) {
	if _, err := (&Facts{}).EgressRule(v1alpha1.ClusterEgress{Type: v1alpha1.EgressExternalNetworks}); err == nil {
		t.Fatal("sem a rede de pods a regra liberaria outros namespaces")
	}
	if _, err := (&Facts{}).EgressRule(v1alpha1.ClusterEgress{Type: v1alpha1.EgressAPIServer}); err == nil {
		t.Fatal("sem endpoints a regra teria destino vazio")
	}
	if _, err := (&Facts{}).EgressRule(v1alpha1.ClusterEgress{Type: v1alpha1.EgressRoutes, AdditionalCIDRs: []string{"abc"}}); err == nil {
		t.Fatal("CIDR inválido aceito")
	}
}
