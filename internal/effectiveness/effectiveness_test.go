package effectiveness

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// Linhas da documentação do OpenShift e variações.
const (
	denied = `2023-11-02T16:28:54.139Z|00004|acl_log(ovn_pinctrl0)|INFO|name="NP:verify-audit-logging:Ingress", verdict=drop, severity=alert, direction=to-lport: tcp,vlan_tci=0x0000,dl_src=0a:58:0a:81:02:01,dl_dst=0a:58:0a:81:02:23,nw_src=10.131.0.39,nw_dst=10.129.2.35,nw_tos=0,nw_ecn=0,nw_ttl=62,nw_frag=no,tp_src=58496,tp_dst=8080,tcp_flags=syn`
	passed = `2023-11-02T16:49:57.909Z|00028|acl_log(ovn_pinctrl0)|INFO|name="NP:verify-audit-logging:allow-from-same-namespace:Egress:0", verdict=allow, severity=alert, direction=from-lport: icmp,vlan_tci=0x0000,dl_src=0a:58:0a:81:02:22,dl_dst=0a:58:0a:81:02:23,nw_src=10.129.2.34,nw_dst=10.129.2.35,nw_tos=0,nw_ecn=0,nw_ttl=64,nw_frag=no,icmp_type=8,icmp_code=0`
)

func TestParseRecord(t *testing.T) {
	at := time.Date(2023, 11, 2, 16, 28, 54, 139e6, time.UTC)
	ip := netip.MustParseAddr
	long := strings.Repeat("a", 60)
	for name, tc := range map[string]struct {
		line string
		want Record
		ok   bool
	}{
		"bloqueio padrão": {denied, Record{Time: at, Namespace: "verify-audit-logging", Direction: Ingress, Protocol: "TCP",
			Src: ip("10.131.0.39"), Dst: ip("10.129.2.35"), Port: 8080}, true},
		"liberação": {passed, Record{Time: time.Date(2023, 11, 2, 16, 49, 57, 909e6, time.UTC), Namespace: "verify-audit-logging",
			Policy: "allow-from-same-namespace", Direction: Egress, Allowed: true, Protocol: "ICMP",
			Src: ip("10.129.2.34"), Dst: ip("10.129.2.35")}, true},
		"policy de perfil, com ponto no nome": {strings.Replace(denied, "logging:Ingress", "logging:base.dns:Ingress:0", 1), Record{Time: at,
			Namespace: "verify-audit-logging", Policy: "base.dns", Direction: Ingress, Protocol: "TCP",
			Src: ip("10.131.0.39"), Dst: ip("10.129.2.35"), Port: 8080}, true},
		"EgressFirewall": {strings.Replace(denied, "NP:verify-audit-logging:Ingress", "EF:loja:10", 1), Record{Time: at, Namespace: "loja",
			Firewall: true, Direction: Ingress, Protocol: "TCP", Src: ip("10.131.0.39"), Dst: ip("10.129.2.35"), Port: 8080}, true},
		"namespace cortado": {strings.Replace(denied, "verify-audit-logging:Ingress", long, 1), Record{Time: at, Namespace: long, Cropped: true,
			Direction: Ingress, Protocol: "TCP", Src: ip("10.131.0.39"), Dst: ip("10.129.2.35"), Port: 8080}, true},
		"sentido cortado": {strings.Replace(denied, "verify-audit-logging:Ingress", long[:55]+":Ingr", 1), Record{Time: at, Namespace: long[:55],
			Direction: Ingress, Protocol: "TCP", Src: ip("10.131.0.39"), Dst: ip("10.129.2.35"), Port: 8080}, true},
		"IPv6": {strings.NewReplacer("tcp,", "tcp6,", "nw_src=10.131.0.39", "ipv6_src=fd01::5", "nw_dst=10.129.2.35", "ipv6_dst=fd01::6").Replace(denied),
			Record{Time: at, Namespace: "verify-audit-logging", Direction: Ingress, Protocol: "TCP", Src: ip("fd01::5"), Dst: ip("fd01::6"), Port: 8080}, true},
		"AdminNetworkPolicy não é de um namespace": {strings.Replace(denied, "NP:verify", "ANP:verify", 1), Record{}, false},
		"nome incompleto sem ter sido cortado":     {strings.Replace(denied, "verify-audit-logging:Ingress", "loja", 1), Record{}, false},
		"veredito desconhecido":                    {strings.Replace(denied, "verdict=drop", "verdict=pass", 1), Record{}, false},
		"porta inválida":                           {strings.Replace(denied, "tp_dst=8080", "tp_dst=99999", 1), Record{}, false},
		"sem IPs":                                  {strings.Replace(denied, "nw_src=10.131.0.39", "nw_src=x", 1), Record{}, false},
		"outra mensagem do container":              {"Rotating OVN ACL Log File", Record{}, false},
		"vazia":                                    {"", Record{}, false},
	} {
		got, ok := parseRecord(tc.line)
		if ok != tc.ok || ok && got != tc.want {
			t.Errorf("%s: %v\n obteve %+v\nesperava %+v", name, ok, got, tc.want)
		}
	}
}

func TestLogging(t *testing.T) {
	for raw, want := range map[string]Logging{
		"":                                 {},
		`{}`:                               {},
		`{"deny":"alert"}`:                 {Enabled: true},
		`{"deny":"info","allow":"notice"}`: {Enabled: true, Allowed: true},
		`{"allow":"notice"}`:               {Allowed: true},
		`{"deny":"tudo"}`:                  {Invalid: true},
		`sim`:                              {Invalid: true},
	} {
		if got := LoggingOf(map[string]string{Annotation: raw}); got != want {
			t.Errorf("%q: %+v", raw, got)
		}
	}
	for _, l := range []Logging{{Enabled: true}, {Enabled: true, Allowed: true}} {
		if got := LoggingOf(map[string]string{Annotation: l.Value()}); got != l {
			t.Errorf("%+v virou %s", l, l.Value())
		}
	}
}

func policy(spec networkingv1.NetworkPolicySpec) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "p"}, Spec: spec}
}

func TestCover(t *testing.T) {
	pods := []pod{{labels: map[string]string{"app": "web"}}, {labels: map[string]string{"app": "db"}}}
	web := metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}
	in, out := networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress
	denyIn := policy(networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{in}})
	for name, tc := range map[string]struct {
		policies []*networkingv1.NetworkPolicy
		want     Coverage
	}{
		"sem policy":           {nil, Coverage{Pods: 2}},
		"entrada fechada":      {[]*networkingv1.NetworkPolicy{denyIn}, Coverage{Pods: 2, Ingress: 2}},
		"policyTypes omitido":  {[]*networkingv1.NetworkPolicy{policy(networkingv1.NetworkPolicySpec{})}, Coverage{Pods: 2, Ingress: 2}},
		"só um pod, na saída":  {[]*networkingv1.NetworkPolicy{policy(networkingv1.NetworkPolicySpec{PodSelector: web, PolicyTypes: []networkingv1.PolicyType{out}})}, Coverage{Pods: 2, Egress: 1}},
		"uma libera tudo":      {[]*networkingv1.NetworkPolicy{denyIn, policy(networkingv1.NetworkPolicySpec{PodSelector: web, Ingress: []networkingv1.NetworkPolicyIngressRule{{}}})}, Coverage{Pods: 2, Ingress: 1}},
		"libera toda a saída":  {[]*networkingv1.NetworkPolicy{policy(networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{out}, Egress: []networkingv1.NetworkPolicyEgressRule{{}}})}, Coverage{Pods: 2}},
		"libera só uma origem": {[]*networkingv1.NetworkPolicy{policy(networkingv1.NetworkPolicySpec{Ingress: []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{{PodSelector: &web}}}}})}, Coverage{Pods: 2, Ingress: 2}},
	} {
		if got := cover(pods, tc.policies); got != tc.want {
			t.Errorf("%s: %+v, esperava %+v", name, got, tc.want)
		}
	}
}

// fakeLogs entrega o log de cada pod e o mantém aberto até o fim do contexto.
type fakeLogs map[string]string

func (f fakeLogs) Nodes(context.Context) ([]string, error) {
	var out []string
	for n := range f {
		out = append(out, n)
	}
	return out, nil
}

func (f fakeLogs) Follow(_ context.Context, pod string, _ time.Time) (io.ReadCloser, error) {
	if f[pod] == "" {
		return nil, errors.New("kubelet fora do ar")
	}
	return io.NopCloser(strings.NewReader(f[pod])), nil
}

func line(kubelet, ovn time.Time, name, verdict, src, dst string) string {
	return kubelet.Format(time.RFC3339Nano) + " " + ovn.Format("2006-01-02T15:04:05.000Z") +
		`|00001|acl_log(ovn_pinctrl0)|INFO|name="` + name + `", verdict=` + verdict + `, severity=alert, direction=to-lport: tcp,nw_src=` +
		src + `,nw_dst=` + dst + `,tp_src=4000,tp_dst=8080,tcp_flags=syn` + "\n"
}

func namespace(name, logging string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: map[string]string{Annotation: logging}}}
}

func runningPod(ns, name, ip string, labels map[string]string, owner *metav1.OwnerReference) *corev1.Pod {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIPs: []corev1.PodIP{{IP: ip}}}}
	if owner != nil {
		p.OwnerReferences = []metav1.OwnerReference{*owner}
	}
	return p
}

func newMonitor(logs LogSource, objs ...client.Object) *Monitor {
	c := fake.NewClientBuilder().WithObjects(objs...).Build()
	return &Monitor{Client: c, Pods: c, Logs: logs}
}

func TestMonitor(t *testing.T) {
	now := time.Now().UTC()
	at := now.Add(-time.Minute)
	yes := true
	rs := &metav1.OwnerReference{Kind: "ReplicaSet", Name: "web-abc", Controller: &yes}
	hash := map[string]string{"pod-template-hash": "abc"}
	const prefix = "time-de-pagamentos-e-conciliacao-bancaria-internacional-prod" // 60 caracteres
	log := line(at, at, "NP:loja:Ingress", "drop", "10.0.0.9", "10.0.0.1") +
		line(at.Add(1), at, "NP:loja:Ingress", "drop", "10.0.0.9", "10.0.0.2") + // outra réplica do mesmo Deployment
		line(at.Add(2), at, "NP:loja:base.web:Ingress:0", "allow", "10.0.0.5", "10.0.0.1") +
		line(at.Add(3), at, "NP:loja:Ingress", "drop", "203.0.113.7", "10.0.0.1") +
		line(at.Add(4), at.Add(-time.Hour), "NP:loja:Ingress", "drop", "10.0.0.9", "10.0.0.1") + // fim do log antigo
		line(at.Add(5), at, "NP:sumiu:Ingress", "drop", "10.0.0.9", "10.0.0.1") +
		line(at.Add(6), at, "NP:"+prefix, "drop", "10.0.0.9", "10.0.0.1") + // serve a dois namespaces
		"lixo\n" + strings.Repeat("x", 3*maxLine) + "\n" +
		line(at.Add(7), at, "NP:loja:Ingress", "drop", "192.168.1.10", "10.0.0.1")
	m := newMonitor(fakeLogs{"ovnkube-node-a": log}, namespace("loja", `{"deny":"alert"}`), namespace("banco", ""),
		namespace(prefix+"-a", ""), namespace(prefix+"-b", ""),
		runningPod("loja", "web-abc-1", "10.0.0.1", hash, rs), runningPod("loja", "web-abc-2", "10.0.0.2", hash, rs),
		runningPod("testes", "scanner", "10.0.0.9", nil, nil),
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-1"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Address: "192.168.1.10"}}}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nodes, active, err := m.targets(ctx)
	if err != nil || !active || len(nodes) != 1 {
		t.Fatalf("alvos: %v %v %v", nodes, active, err)
	}
	last, err := m.consume(strings.NewReader(log), position{at: now.Add(-Window)})
	if err != nil || !last.at.Equal(at.Add(7)) {
		t.Fatalf("parou em %v (%v)", last, err)
	}
	// Retomar do mesmo ponto não soma de novo.
	if _, err := m.consume(strings.NewReader(log), last); err != nil {
		t.Fatal(err)
	}
	if err := m.resolve(ctx); err != nil {
		t.Fatal(err)
	}
	v := m.View("loja")
	if v.Blocked != 4 || v.Allowed != 1 || len(v.Rows) != 4 || len(v.Hours) != 24 {
		t.Fatalf("resumo: %+v", v)
	}
	top := v.Rows[0]
	if top.Count != 2 || top.Local != (Peer{Kind: "Deployment", Namespace: "loja", Name: "web"}) || top.Peer != (Peer{Kind: "Pod", Namespace: "testes", Name: "scanner"}) {
		t.Errorf("as réplicas não foram somadas: %+v", top)
	}
	if last := v.Rows[3]; !last.Allowed || last.Policy != "base.web" {
		t.Errorf("a liberação deveria vir por último: %+v", last)
	}
	peers := map[Peer]bool{}
	for _, r := range v.Rows {
		peers[r.Peer] = true
	}
	if !peers[Peer{Name: "203.0.113.7", Public: true}] || !peers[Peer{Kind: "Node", Name: "worker-1"}] {
		t.Errorf("origens: %+v", peers)
	}
	for _, ns := range []string{prefix + "-a", prefix + "-b", "sumiu", "banco"} {
		if v := m.View(ns); v.Blocked != 0 {
			t.Errorf("%s recebeu um registro que pode ser de outro namespace: %+v", ns, v)
		}
	}

	m.now = func() time.Time { return now.Add(Window + time.Hour) }
	m.prune()
	if v := m.View("loja"); v.Blocked != 0 || len(v.Rows) != 0 || m.total != 0 {
		t.Errorf("registros fora da janela: %+v, %d", v, m.total)
	}
}

func TestMonitorLimitsFlows(t *testing.T) {
	m := newMonitor(nil)
	m.known = map[string]time.Time{"loja": {}}
	for i := range maxFlowsByNS + 10 {
		m.add(&Record{Time: time.Now(), Namespace: "loja", Direction: Ingress, Protocol: "TCP", Dst: netip.MustParseAddr("10.0.0.1"),
			Src: netip.AddrFrom4([4]byte{198, 51, byte(i >> 8), byte(i)}), Port: 80})
	}
	v := m.View("loja")
	if v.Blocked != maxFlowsByNS+10 || v.Skipped != 10 || len(v.Rows) != MaxRows || v.Hidden != maxFlowsByNS-MaxRows {
		t.Errorf("limite: %d bloqueios, %d sem detalhe, %d linhas, %d ocultas", v.Blocked, v.Skipped, len(v.Rows), v.Hidden)
	}
}

// Ninguém monitorado quer dizer nenhum log lido; desligar e ligar não soma duas vezes.
func TestMonitorFollowsOnlyWhenNeeded(t *testing.T) {
	at := time.Now().UTC().Add(-time.Minute)
	m := newMonitor(fakeLogs{"n1": line(at, at, "NP:loja:Ingress", "drop", "10.0.0.9", "10.0.0.1"), "n2": ""}, namespace("loja", ""))
	if nodes, active, err := m.targets(context.Background()); err != nil || active || nodes != nil {
		t.Fatalf("leria %v sem namespace monitorado (%v)", nodes, err)
	}
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		m.follow(ctx, "n1")
		m.follow(ctx, "n2")
		cancel()
	}
	if v := m.View("loja"); v.Blocked != 1 {
		t.Errorf("contou %d vezes", v.Blocked)
	}
	if m.dropPositions([]string{"n2"}); len(m.positions) != 0 {
		t.Errorf("posições de pods apagados: %v", m.positions)
	}
}

func TestBaseline(t *testing.T) {
	ctx := context.Background()
	m := newMonitor(nil, namespace("loja", ""), namespace("kube-system", ""), runningPod("kube-system", "dns", "10.0.0.3", nil, nil))
	m.Dir = t.TempDir()
	if err := m.measureBaseline(ctx); err != nil || m.Baseline() != nil {
		t.Fatalf("mediu sem pods de aplicação: %+v %v", m.Baseline(), err)
	}
	host := runningPod("loja", "agente", "192.168.1.10", nil, nil)
	host.Spec.HostNetwork = true
	done := runningPod("loja", "job", "10.0.0.8", nil, nil)
	done.Status.Phase = corev1.PodSucceeded
	for _, o := range []client.Object{host, done, runningPod("loja", "web", "10.0.0.1", nil, nil)} {
		if err := m.Client.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	m.pods = &inventory{reader: m.Pods} // sem o cache da medição anterior
	if err := m.measureBaseline(ctx); err != nil || m.Baseline().Pods != 1 || m.Baseline().Ingress != 0 {
		t.Fatalf("primeira medição: %+v %v", m.Baseline(), err)
	}
	other := &Monitor{Dir: m.Dir}
	if err := other.Load(ctx); err != nil || *other.Baseline() != *m.Baseline() {
		t.Errorf("a primeira medição não voltou do volume: %+v %v", other.Baseline(), err)
	}
}

// O CRI-O dá a mesma data às linhas que recebe juntas. Todas contam, e só uma vez, mesmo que a
// leitura pare no meio delas.
func TestConsumeSameTimestamp(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	at := now.Add(-time.Minute)
	var lines []string
	for _, dst := range []string{"10.0.0.1", "10.0.0.2", "10.0.0.3", "10.0.0.4"} {
		lines = append(lines, line(at, at, "NP:loja:Ingress", "drop", "10.0.0.9", dst))
	}
	lines = append(lines, line(at.Add(time.Second), at, "NP:loja:Ingress", "drop", "10.0.0.9", "10.0.0.1"))
	for stop := range len(lines) + 1 {
		m := &Monitor{now: func() time.Time { return now }, known: map[string]time.Time{"loja": {}}}
		pos := position{at: now.Add(-Window)}
		var err error
		for _, log := range []string{strings.Join(lines[:stop], ""), strings.Join(lines, ""), strings.Join(lines, "")} {
			if pos, err = m.consume(strings.NewReader(log), pos); err != nil {
				t.Fatal(err)
			}
		}
		if v := m.View("loja"); v.Blocked != 5 || len(v.Rows) != 4 {
			t.Errorf("parada na linha %d: %d bloqueios em %d conexões, esperava 5 em 4", stop, v.Blocked, len(v.Rows))
		}
	}
}
