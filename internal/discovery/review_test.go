package discovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/luizfao/netpol-operator/internal/cluster"
)

func flags(names ...string) *commonpb.AnyValue {
	list := &commonpb.ArrayValue{}
	for _, n := range names {
		list.Values = append(list.Values, str(n))
	}
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: list}}
}

// Uma recusa não conta como resposta, no formato atual e no numérico.
func TestRefusedFlow(t *testing.T) {
	for name, tc := range map[string]struct {
		flags       *commonpb.AnyValue
		ok          bool
		syn, synAck bool
	}{
		"porta fechada":             {flags("RST_ACK"), false, false, false},
		"só RST":                    {flags("RST"), false, false, false},
		"porta fechada, em número":  {num(0x400), false, false, false},
		"conexão que terminou mal":  {flags("SYN_ACK", "ACK", "RST_ACK"), true, false, true},
		"meio de conexão, com RST":  {flags("PSH", "RST"), true, false, false},
		"abertura":                  {flags("SYN"), true, true, false},
		"abertura, em número":       {num(0x02), true, true, false},
		"resposta, em número":       {num(0x110), true, false, true},
		"sem flags, como em UDP":    {nil, true, false, false},
		"flag que não se reconhece": {flags("NOVA"), true, false, false},
	} {
		var attrs []*commonpb.KeyValue
		for k, v := range map[string]*commonpb.AnyValue{"protocol": num(6), "source.address": str("10.128.0.9"), "source.port": num(22),
			"destination.address": str("10.128.0.5"), "destination.port": num(40000), "tcp.flags": tc.flags} {
			attrs = append(attrs, &commonpb.KeyValue{Key: k, Value: v})
		}
		f, ok := flowOf(attrs)
		if ok != tc.ok || ok && (f.Syn != tc.syn || f.SynAck != tc.synAck) {
			t.Errorf("%s: %v %+v", name, ok, f)
		}
	}
}

// A chamada pelo Service e a chegada no pod são uma conexão só: basta uma delas ter resposta.
func TestAnsweredThroughService(t *testing.T) {
	m, _ := manager(t)
	ctx := context.Background()
	must(t, m.Begin("loja", "ana", time.Hour, false))
	pg := end("10.128.0.9", 8443, "Pod", "banco", "pg-0", "pg")
	m.Ingest(append(both(web(40000), end("172.30.1.1", 443, "Service", "banco", "pg", "")),
		Flow{Src: web(40000), Dst: pg, Protocol: corev1.ProtocolTCP, Syn: true}))
	must(t, m.lookupTargets(ctx))
	got := rows(t, m)
	if r := got["egress pg"]; len(got) != 1 || r.Service != "pg" || !r.Answered || !r.Suggested {
		t.Errorf("%d linhas, %+v", len(got), r)
	}
}

// Depois de um reinício não há coleta ativa, e a tela precisa dos dados do cluster mesmo assim.
func TestFactsWithoutActiveCollection(t *testing.T) {
	m, now := manager(t)
	m.Dir = t.TempDir()
	ctx := context.Background()
	must(t, m.Begin("loja", "ana", time.Hour, false))
	m.Ingest(both(web(40000), end("10.129.9.9", 9000, "", "", "", "")))
	must(t, m.Stop("loja"))

	next, _ := manager(t)
	next.now = func() time.Time { return *now }
	next.Dir = m.Dir
	must(t, next.Load(ctx))
	calls, fail := 0, true
	current := facts
	next.Discover = func(context.Context) (*cluster.Facts, error) {
		calls++
		if fail {
			return nil, errors.New("falha simulada")
		}
		return current, nil
	}
	first, second := next.Facts(ctx), next.Facts(ctx)
	if first != nil || second != nil || calls != 1 {
		t.Errorf("uma falha não pode se repetir a cada pedido: %d leituras", calls)
	}
	fail = false
	*now = now.Add(factsEvery)
	_, before, err := next.Snapshot("loja", -1)
	must(t, err)
	f := next.Facts(ctx)
	c, after, err := next.Snapshot("loja", before)
	must(t, err)
	if c == nil || after == before {
		t.Fatal("a tela não saberia que a classificação mudou")
	}
	if v := c.View(f); v.Rows[0].Class != ClassUnknown || v.Rows[0].Suggested {
		t.Errorf("IP interno: %+v", v.Rows[0])
	}
	same := *facts
	current = &same
	*now = now.Add(factsEvery)
	next.Facts(ctx)
	if c, _, _ := next.Snapshot("loja", after); c != nil || calls != 3 {
		t.Errorf("sem mudança, nada a reenviar (%d leituras)", calls)
	}
}

// Em uma coleta longa, a aplicação pode trocar de labels.
func TestTargetsAreReadAgain(t *testing.T) {
	m, now := manager(t)
	ctx := context.Background()
	must(t, m.Begin("loja", "ana", 24*time.Hour, false))
	flow := both(web(40000), end("203.0.113.5", 443, "", "", "", ""))
	label := func() string {
		c, _, err := m.Snapshot("loja", -1)
		must(t, err)
		return c.labels(Workload{"Deployment", "loja", "web"})["app"]
	}
	m.Ingest(flow)
	must(t, m.lookupTargets(ctx))
	m.Pods = fake.NewClientBuilder().WithObjects(pod("loja", "web-1", map[string]string{"app": "web-novo"})).Build()
	m.Ingest(flow)
	must(t, m.lookupTargets(ctx))
	if label() != "web" {
		t.Error("os labels foram relidos cedo demais")
	}
	*now = now.Add(targetsEvery)
	m.Ingest(flow)
	must(t, m.lookupTargets(ctx))
	if label() != "web-novo" {
		t.Errorf("labels antigos: %q", label())
	}
	// Sem pod para ler, vale o último que se soube.
	m.Pods = fake.NewClientBuilder().Build()
	*now = now.Add(targetsEvery)
	m.Ingest(flow)
	must(t, m.lookupTargets(ctx))
	if label() != "web-novo" {
		t.Errorf("perdeu os labels: %q", label())
	}
}

// Um destino na rede dos nós com mais IPs do que a coleta guarda.
func TestManyNodeIPs(t *testing.T) {
	for _, n := range []int{maxIPs, maxIPs + 5} {
		m, _ := manager(t)
		ctx := context.Background()
		agent := pod("infra", "agente-0", map[string]string{"app": "agente"})
		agent.Spec.HostNetwork = true
		m.Pods = fake.NewClientBuilder().WithObjects(agent, pod("loja", "web-1", map[string]string{"app": "web"})).Build()
		lab := *facts
		lab.Nodes = nil
		must(t, m.Begin("loja", "ana", time.Hour, false))
		for i := range n {
			ip := fmt.Sprintf("192.0.2.%d", 50+i)
			lab.Nodes = append(lab.Nodes, cluster.Node{Name: ip, IPs: []string{ip}})
			m.Ingest(both(web(40000), end(ip, 9100, "Pod", "infra", "agente-0", "agente")))
		}
		must(t, m.lookupTargets(ctx))
		c, _, err := m.Snapshot("loja", -1)
		must(t, err)
		row := c.View(&lab).Rows[0]
		p, notes, err := c.Profile(&lab, []string{row.ID})
		must(t, err)
		if got := len(p.Spec.Policies[1].Spec.Egress[0].To); got != n {
			t.Errorf("%d nós: %d liberados", n, got)
		}
		if warned := strings.Contains(strings.Join(notes, " "), "todos os nós"); warned != (n > maxIPs) {
			t.Errorf("%d nós: avisos %q", n, notes)
		}
	}
}

func TestDiscardOfRecreatedNamespace(t *testing.T) {
	m, now := manager(t)
	m.Dir = t.TempDir()
	must(t, m.Begin("loja", "ana", time.Hour, false))
	for _, tc := range []struct {
		ns      string
		created time.Time
		want    bool
	}{{"loja", now.Add(-time.Hour), false}, {"loja", *now, false}, {"outro", now.Add(time.Hour), false}, {"loja", now.Add(time.Minute), true}} {
		if got, err := m.Discard(tc.ns, tc.created); err != nil || got != tc.want {
			t.Errorf("%s, criado em %s: %v %v", tc.ns, tc.created, got, err)
		}
	}
	next, _ := manager(t)
	next.Dir = m.Dir
	must(t, next.Load(context.Background()))
	if len(m.List())+len(next.List()) != 0 {
		t.Error("a coleta continuou guardada")
	}
}

// O laço completo: lê os alvos sozinho, grava ao parar e respeita o contexto.
func TestStart(t *testing.T) {
	m, _ := manager(t)
	m.Dir = t.TempDir()
	must(t, m.Begin("loja", "ana", time.Hour, false))
	m.Ingest(both(web(40000), end("203.0.113.5", 443, "", "", "", "")))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- m.Start(ctx) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		c, _, err := m.Snapshot("loja", -1)
		must(t, err)
		if len(c.Targets) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("os labels não foram lidos")
		}
	}
	cancel()
	must(t, <-done)
	next, _ := manager(t)
	next.Dir = m.Dir
	must(t, next.Load(context.Background()))
	if c, _, err := next.Snapshot("loja", -1); err != nil || len(c.Targets) != 1 || len(c.Connections) != 1 {
		t.Errorf("a parada perdeu dados: %+v %v", c, err)
	}
}

func TestNames(t *testing.T) {
	long := strings.Repeat("a", 60)
	if a, b := profileName(long+"-a"), profileName(long+"-b"); a == b || len(a) > 63 || profileName("loja") != "descoberta-loja" {
		t.Errorf("perfil: %q %q", a, b)
	}
	used := map[string]bool{"bloqueio": true}
	seen := map[string]bool{}
	for _, w := range []string{"web", "web", "Web.1", "---", "bloqueio", long, long, long + "b"} {
		n := templateName(w, used)
		if seen[n] || n == "bloqueio" || n == "" || len(n) > 63 {
			t.Errorf("%q virou %q", w, n)
		}
		seen[n] = true
	}
}
