package nettest

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

func policy(t *testing.T, ns, spec string) networkingv1.NetworkPolicy {
	t.Helper()
	np := networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "p"}}
	if err := yaml.UnmarshalStrict([]byte(spec), &np.Spec); err != nil {
		t.Fatal(err)
	}
	return np
}

func TestEvaluate(t *testing.T) {
	pod := func(ns, ip string, port int32, l map[string]string, specs ...string) Endpoint {
		p := &Pod{Namespace: ns, NamespaceLabels: map[string]string{"nome": ns}, Labels: l,
			Ports: []corev1.ContainerPort{{Name: "web", ContainerPort: 8080}}}
		for _, s := range specs {
			p.Policies = append(p.Policies, policy(t, ns, s))
		}
		return Endpoint{IP: netip.MustParseAddr(ip), Port: port, Pod: p}
	}
	outside := func(ip string, port int32) Endpoint { return Endpoint{IP: netip.MustParseAddr(ip), Port: port} }
	app := map[string]string{"app": "web"}
	const denyAll = `{podSelector: {}, policyTypes: [Ingress, Egress]}`

	for _, c := range []struct {
		name     string
		from, to Endpoint
		proto    corev1.Protocol
		want     bool
	}{
		{"sem policy, passa", pod("a", "10.0.0.1", 0, nil), pod("b", "10.0.0.2", 8080, nil), "TCP", true},
		{"negar tudo bloqueia a saída", pod("a", "10.0.0.1", 0, nil, denyAll), outside("192.0.2.1", 443), "TCP", false},
		{"negar tudo no destino bloqueia a entrada", pod("a", "10.0.0.1", 0, nil), pod("b", "10.0.0.2", 8080, nil, denyAll), "TCP", false},
		{"policy de outros pods não vale", pod("a", "10.0.0.1", 0, nil, `{podSelector: {matchLabels: {app: web}}, policyTypes: [Egress]}`), outside("192.0.2.1", 443), "TCP", true},
		{"sem policyTypes, só Ingress vale", pod("a", "10.0.0.1", 0, nil, `{podSelector: {}}`), outside("192.0.2.1", 443), "TCP", true},
		{"policies se somam", pod("a", "10.0.0.1", 0, nil, denyAll, `{podSelector: {}, policyTypes: [Egress], egress: [{}]}`), outside("192.0.2.1", 443), "TCP", true},
		{"ipBlock com exceção: fora", pod("a", "10.0.0.1", 0, nil, `{podSelector: {}, policyTypes: [Egress], egress: [{to: [{ipBlock: {cidr: 0.0.0.0/0, except: [10.0.0.0/8]}}]}]}`), outside("192.0.2.1", 443), "TCP", true},
		{"ipBlock com exceção: dentro", pod("a", "10.0.0.1", 0, nil, `{podSelector: {}, policyTypes: [Egress], egress: [{to: [{ipBlock: {cidr: 0.0.0.0/0, except: [10.0.0.0/8]}}]}]}`), outside("10.1.1.1", 443), "TCP", false},
		{"podSelector vale só no mesmo namespace", pod("a", "10.0.0.1", 0, nil), pod("b", "10.0.0.2", 8080, nil, `{podSelector: {}, ingress: [{from: [{podSelector: {}}]}]}`), "TCP", false},
		{"podSelector no mesmo namespace", pod("b", "10.0.0.1", 0, nil), pod("b", "10.0.0.2", 8080, nil, `{podSelector: {}, ingress: [{from: [{podSelector: {}}]}]}`), "TCP", true},
		{"seletor não alcança a rede do nó", pod("a", "10.0.0.1", 0, nil, `{podSelector: {}, policyTypes: [Egress], egress: [{to: [{namespaceSelector: {}}]}]}`), outside("192.0.2.9", 6443), "TCP", false},
		{"namespace e pod juntos", pod("a", "10.0.0.1", 0, app), pod("b", "10.0.0.2", 8080, nil, `{podSelector: {}, ingress: [{from: [{namespaceSelector: {matchLabels: {nome: a}}, podSelector: {matchLabels: {app: outro}}}]}]}`), "TCP", false},
		{"porta por nome", pod("a", "10.0.0.1", 0, nil), pod("b", "10.0.0.2", 8080, nil, `{podSelector: {}, ingress: [{ports: [{port: web}]}]}`), "TCP", true},
		{"porta por nome é a do destino", pod("a", "10.0.0.1", 0, nil), pod("b", "10.0.0.2", 9090, nil, `{podSelector: {}, ingress: [{ports: [{port: web}]}]}`), "TCP", false},
		{"faixa de portas", pod("a", "10.0.0.1", 0, nil, `{podSelector: {}, policyTypes: [Egress], egress: [{ports: [{port: 400, endPort: 500}]}]}`), outside("192.0.2.1", 443), "TCP", true},
		{"protocolo padrão é TCP", pod("a", "10.0.0.1", 0, nil, `{podSelector: {}, policyTypes: [Egress], egress: [{ports: [{port: 53}]}]}`), outside("192.0.2.1", 53), "UDP", false},
	} {
		if got, why := Evaluate(c.from, c.to, c.proto); got != c.want || why == "" {
			t.Errorf("%s: %v (%s)", c.name, got, why)
		}
	}
}

func TestJudge(t *testing.T) {
	for _, c := range []struct {
		name            string
		expected        v1alpha1.Access
		direct, control byte
		want            v1alpha1.TestResult
	}{
		{"liberado e passou", v1alpha1.AccessAllowed, answered, answered, v1alpha1.ResultPass},
		{"bloqueado e parou", v1alpha1.AccessBlocked, silent, answered, v1alpha1.ResultPass},
		{"bloqueado e passou", v1alpha1.AccessBlocked, answered, answered, v1alpha1.ResultFail},
		{"recusa prova que o tráfego chegou", v1alpha1.AccessBlocked, refused, refused, v1alpha1.ResultFail},
		{"liberado e parou", v1alpha1.AccessAllowed, silent, answered, v1alpha1.ResultFail},
		{"destino mudo não prova bloqueio", v1alpha1.AccessBlocked, silent, silent, v1alpha1.ResultInconclusive},
		{"destino mudo não prova falha", v1alpha1.AccessAllowed, silent, silent, v1alpha1.ResultInconclusive},
		{"entrada bloqueada, sem controle", v1alpha1.AccessBlocked, silent, 0, v1alpha1.ResultPass},
		{"sem expectativa", "", answered, answered, v1alpha1.ResultInconclusive},
	} {
		check := v1alpha1.TestCheck{Expected: c.expected}
		Judge(&check, c.direct, c.control)
		if check.Result != c.want {
			t.Errorf("%s: %s", c.name, check.Result)
		}
	}
}

func TestProbe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	defer func() { _ = ln.Close() }()
	if got := Probe([]string{"TCP/" + ln.Addr().String(), "TCP/" + closed.Addr().String()}); got != "CR" {
		t.Fatalf("Probe = %q", got)
	}
}

// O pod de teste grava um caractere por destino, na ordem pedida.
func TestMainWritesResult(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	out := filepath.Join(t.TempDir(), "resultado")
	if err := Main([]string{"--targets", "TCP/" + ln.Addr().String(), "--out", out}); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(out); err != nil || string(raw) != "C" {
		t.Fatalf("resultado: %q %v", raw, err)
	}
	if err := Main([]string{"--opcao-que-nao-existe"}); err == nil {
		t.Error("aceitou uma opção desconhecida")
	}
}
