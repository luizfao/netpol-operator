package nettest

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/cluster"
)

type fakeDNS map[string]string

func (f fakeDNS) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	switch ip := f[host]; ip {
	case "":
		return nil, &net.DNSError{Err: "não existe", Name: host, IsNotFound: true}
	case "falha":
		return nil, errors.New("resolvedor fora do ar")
	default:
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}
}

func planPod(ns, name, ip string, l map[string]string, ports ...corev1.ContainerPort) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: l},
		Spec:   corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Ports: ports}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip}}
}

func planService(ns, name, ip string, port int32, proto corev1.Protocol) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Spec: corev1.ServiceSpec{
		ClusterIP: ip, Ports: []corev1.ServicePort{{Name: "p", Port: port, Protocol: proto}}}}
}

func planSlice(ns, svc string, port int32, eps ...discoveryv1.Endpoint) *discoveryv1.EndpointSlice {
	name := "p"
	return &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: svc + "-1", Labels: map[string]string{discoveryv1.LabelServiceName: svc}},
		Endpoints: eps, Ports: []discoveryv1.EndpointPort{{Name: &name, Port: &port}}}
}

func planEndpoint(ip, ns, pod string) discoveryv1.Endpoint {
	ep := discoveryv1.Endpoint{Addresses: []string{ip}}
	if pod != "" {
		ep.TargetRef = &corev1.ObjectReference{Kind: "Pod", Namespace: ns, Name: pod}
	}
	return ep
}

// O namespace testado só pode sair para os pods de cache com o label tier=quente, e só aceita
// entrada do próprio namespace.
func newPlan(t *testing.T) (Planner, *corev1.Pod, *corev1.Pod) {
	t.Helper()
	np := policy(t, "loja", `{podSelector: {}, policyTypes: [Ingress, Egress], ingress: [{from: [{podSelector: {}}]}],
		egress: [{to: [{namespaceSelector: {matchLabels: {nome: cache}}, podSelector: {matchLabels: {tier: quente}}}]}]}`)
	hot, cold := map[string]string{"tier": "quente"}, map[string]string{"tier": "frio"}
	http := corev1.ContainerPort{ContainerPort: 8080}
	web := func(name, ip, hash string) *corev1.Pod {
		return planPod("loja", name, ip, map[string]string{"app": "web", "pod-template-hash": hash},
			http, corev1.ContainerPort{ContainerPort: 5353, Protocol: corev1.ProtocolUDP},
			corev1.ContainerPort{ContainerPort: 8443, Protocol: corev1.ProtocolTCP}, corev1.ContainerPort{ContainerPort: 9090})
	}
	host := planPod("loja", "agente", "192.168.1.10", map[string]string{"app": "agente"}, http)
	host.Spec.HostNetwork = true
	off := false
	notReady := planEndpoint("10.0.2.9", "", "")
	notReady.Conditions.Ready = &off
	test := planPod("loja", "servidor", "10.0.0.1", map[string]string{LabelTest: "t"})
	control := planPod("operador", "servidor", "10.0.1.1", map[string]string{LabelTest: "t"})
	objs := []client.Object{&np, test, control, host, web("web-1", "10.0.0.2", "a"), web("web-2", "10.0.0.3", "b"),
		planPod("cache", "quente", "10.0.2.1", hot), planPod("cache", "frio", "10.0.2.2", cold),
		planService("openshift-dns", "dns-default", "172.30.0.10", 53, corev1.ProtocolUDP),
		planService("default", "kubernetes", "172.30.0.1", 443, ""),
		planSlice("default", "kubernetes", 6443, planEndpoint("192.168.1.5", "", "")),
		planService("cache", "quente", "172.30.0.20", 6379, ""),
		planSlice("cache", "quente", 6379, planEndpoint("10.0.2.1", "cache", "quente"), notReady, planEndpoint("10.0.2.8", "cache", "apagado")),
		planService("cache", "misto", "172.30.0.21", 6379, ""),
		planSlice("cache", "misto", 6379, planEndpoint("10.0.2.1", "cache", "quente"), planEndpoint("10.0.2.2", "cache", "frio")),
		planService("cache", "vazio", "172.30.0.22", 6379, "")}
	for _, ns := range []string{"loja", "operador", "cache"} {
		objs = append(objs, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{"nome": ns}}})
	}
	c := fake.NewClientBuilder().WithObjects(objs...).
		WithIndex(&corev1.Pod{}, "status.phase", func(o client.Object) []string { return []string{string(o.(*corev1.Pod).Status.Phase)} }).
		WithIndex(&corev1.Pod{}, "status.podIP", func(o client.Object) []string { return []string{o.(*corev1.Pod).Status.PodIP} }).Build()
	return Planner{Reader: c, Resolver: fakeDNS{"api.exemplo.com": "203.0.113.5", "quebrado.exemplo.com": "falha"},
		Discover: func(context.Context) (*cluster.Facts, error) {
			return &cluster.Facts{APIPort: 6443, APIVIPs: []string{"192.168.1.5"}, APIEndpoints: []string{"192.168.1.5", "fd00::5"}, IngressVIPs: []string{"192.168.1.6"},
				Nodes: []cluster.Node{{Name: "n1", IPs: []string{"fd00::10", "192.168.1.10"}}, {Name: "só-ipv6", IPs: []string{"fd00::11"}}}}, nil
		}}, test, control
}

func TestPlan(t *testing.T) {
	p, server, control := newPlan(t)
	checks, err := p.Plan(context.Background(), &v1alpha1.NetworkPolicyTest{Spec: v1alpha1.NetworkPolicyTestSpec{Destinations: []v1alpha1.TestDestination{
		{Host: "172.30.0.20", Port: 6379}, {Host: "172.30.0.21", Port: 6379}, {Host: "172.30.0.22", Port: 6379},
		{Host: "10.0.2.1", Port: 6379}, {Host: "10.0.2.2", Port: 6379}, {Host: "fd00::1", Port: 443},
		{Host: "api.exemplo.com", Port: 443}, {Host: "sumiu.exemplo.com", Port: 443}}}}, server, control)
	if err != nil {
		t.Fatal(err)
	}
	const allowed, blocked = v1alpha1.AccessAllowed, v1alpha1.AccessBlocked
	got := map[string]v1alpha1.Access{}
	for _, c := range checks {
		key := c.Protocol + "/" + c.Address + " " + c.Description
		if _, dup := got[key]; dup && !strings.HasPrefix(c.Description, "Pod de teste") {
			t.Errorf("conexão repetida: %s", key)
		}
		got[key] = c.Expected
	}
	want := map[string]v1alpha1.Access{
		"UDP/172.30.0.10:53 DNS do cluster":              "", // o Service existe, sem endpoints
		"TCP/172.30.0.10:53 DNS do cluster":              blocked,
		"TCP/172.30.0.1:443 API pelo Service kubernetes": blocked,
		"TCP/192.168.1.5:6443 API do cluster":            blocked,
		"TCP/192.168.1.6:443 Rotas do cluster":           blocked,
		"TCP/192.168.1.10:22 SSH do nó n1":               blocked,
		"TCP/192.168.1.10:10250 Kubelet do nó n1":        blocked,
		"TCP/10.0.1.1:8080 Outro namespace (operador)":   blocked,
		// A aplicação real entra uma vez só, sem o hash, sem UDP e com no máximo duas portas.
		"TCP/10.0.0.1:8080 Pod de teste, vindo de outro namespace": blocked,
		"TCP/10.0.0.1:8080 Pod de teste, vindo do mesmo namespace": blocked, // a saída também precisa liberar
		"TCP/10.0.0.2:8080 Pod web-1, vindo de outro namespace":    blocked,
		"TCP/10.0.0.2:8080 Pod web-1, vindo do mesmo namespace":    blocked,
		"TCP/10.0.0.2:8443 Pod web-1, vindo de outro namespace":    blocked,
		"TCP/10.0.0.2:8443 Pod web-1, vindo do mesmo namespace":    blocked,
		"TCP/172.30.0.20:6379 Destino escolhido":                   allowed, // vale o pod atrás do Service
		"TCP/172.30.0.21:6379 Destino escolhido":                   "",      // só um dos dois pods é liberado
		"TCP/172.30.0.22:6379 Destino escolhido":                   "",
		"TCP/10.0.2.1:6379 Destino escolhido":                      allowed,
		"TCP/10.0.2.2:6379 Destino escolhido":                      blocked,
		"TCP/203.0.113.5:443 api.exemplo.com:443":                  blocked,
		"TCP/ sumiu.exemplo.com:443":                               "",
	}
	for key, access := range want {
		if have, ok := got[key]; !ok || have != access {
			t.Errorf("%s: %q (existe: %v), esperava %q", key, have, ok, access)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("conexão a mais: %s", key)
		}
	}
	if targets := strings.Split(Targets(checks), ","); len(targets) != len(checks) || targets[0] != "UDP/172.30.0.10:53" {
		t.Errorf("alvos: %v", targets)
	}
}

// Sem saber o que esperar, o teste para: um resultado calculado pela metade enganaria.
func TestPlanFailures(t *testing.T) {
	ctx := context.Background()
	request := &v1alpha1.NetworkPolicyTest{Spec: v1alpha1.NetworkPolicyTestSpec{Destinations: []v1alpha1.TestDestination{{Host: "quebrado.exemplo.com", Port: 443}}}}
	p, server, control := newPlan(t)
	if _, err := p.Plan(ctx, request, server, control); err == nil {
		t.Error("o resolvedor falhou e o teste continuou")
	}
	noIP := server.DeepCopy()
	noIP.Status.PodIP = ""
	if _, err := p.Plan(ctx, &v1alpha1.NetworkPolicyTest{}, noIP, control); err == nil {
		t.Error("aceitou um pod sem IP")
	}
	p.Discover = func(context.Context) (*cluster.Facts, error) { return nil, errors.New("fora do ar") }
	if _, err := p.Plan(ctx, &v1alpha1.NetworkPolicyTest{}, server, control); err == nil {
		t.Error("o cluster não foi descoberto e o teste continuou")
	}
}
