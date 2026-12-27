package cluster

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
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

// O IP público da API pode não aparecer de dentro do cluster. A porta dela fica fechada em
// qualquer IP, e o resto continua liberado.
func TestExternalNetworksBlocksAPIPort(t *testing.T) {
	internal := dns{"api.lab.example": "10.10.10.100", "api-int.lab.example": "10.10.10.100", "netpol-operator.apps.lab.example": "10.10.10.101"}
	f, err := mno(internal).Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	open := func(f *Facts, proto corev1.Protocol, port int32) bool {
		rule, err := f.EgressRule(v1alpha1.ClusterEgress{Type: v1alpha1.EgressExternalNetworks})
		if err != nil {
			t.Fatal(err)
		}
		return len(rule.Ports) == 0 || slices.ContainsFunc(rule.Ports, func(p networkingv1.NetworkPolicyPort) bool {
			return *p.Protocol == proto && (p.Port == nil || p.Port.IntVal == port || p.EndPort != nil && p.Port.IntVal <= port && port <= *p.EndPort)
		})
	}
	for port, want := range map[int32]bool{1: true, 443: true, 6442: true, 6443: false, 6444: true, 65535: true} {
		if got := open(f, corev1.ProtocolTCP, port); got != want {
			t.Errorf("TCP %d liberada: %v", port, got)
		}
	}
	if !open(f, corev1.ProtocolUDP, 6443) || !open(f, corev1.ProtocolSCTP, 6443) {
		t.Error("só TCP é da API")
	}

	// Um balanceador pode publicar a API em outra porta.
	f = &Facts{PodNetworks: []string{"10.232.0.0/14"}}
	for _, p := range []int32{8443, 6443, 6443, 65535, 1, 443} {
		f.blockAPIPort(p)
	}
	for port, want := range map[int32]bool{1: false, 2: true, 443: true, 6443: false, 8442: true, 8443: false, 65534: true, 65535: false} {
		if got := open(f, corev1.ProtocolTCP, port); got != want {
			t.Errorf("com várias portas, TCP %d liberada: %v", port, got)
		}
	}
	if len(f.Warnings) != 1 {
		t.Errorf("a API na 443 precisa de um aviso: %v", f.Warnings)
	}
}

// Pelo IP público de um nó, um pod isolado alcançaria o SSH e os NodePorts de outros namespaces.
func TestNodePublicIPIsBlocked(t *testing.T) {
	n := node("worker-nuvem", "10.10.10.40").(*corev1.Node)
	n.Status.Addresses = append(n.Status.Addresses, corev1.NodeAddress{Type: corev1.NodeExternalIP, Address: "203.0.113.40"})
	f, err := mno(labDNS, n).Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, match := range []v1alpha1.NodeMatch{"MachineNetwork", v1alpha1.NodeMatchIndividual} {
		if got := egress(t, f, v1alpha1.ClusterEgress{Type: v1alpha1.EgressExternalNetworks, NodeMatch: match}); !slices.Contains(got, "203.0.113.40/32") {
			t.Errorf("%s: o IP público do nó ficou liberado: %v", match, got)
		}
	}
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
