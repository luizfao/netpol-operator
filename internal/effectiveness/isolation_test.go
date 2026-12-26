package effectiveness

import (
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// Outro time pode recriar um namespace com o mesmo nome. O log dos nós ainda tem os registros do
// anterior, que voltam a ser lidos quando o operador reinicia.
func TestRecreatedNamespaceStartsEmpty(t *testing.T) {
	now := time.Now()
	old, recreated := now.Add(-time.Hour), now.Add(-10*time.Minute)
	m := newMonitor(nil)
	blocked := func(at time.Time) {
		m.add(&Record{Time: at, Namespace: "loja", Direction: Ingress, Protocol: "TCP", Port: 80,
			Src: netip.MustParseAddr("10.0.0.9"), Dst: netip.MustParseAddr("10.0.0.1")})
	}
	m.known = map[string]time.Time{"loja": old}
	blocked(now.Add(-30 * time.Minute))
	if v := m.View("loja"); v.Blocked != 1 {
		t.Fatalf("antes de recriar: %d", v.Blocked)
	}

	m.known = map[string]time.Time{"loja": recreated}
	m.prune()
	blocked(now.Add(-30 * time.Minute)) // releitura do log
	if v := m.View("loja"); v.Blocked != 0 || m.total != 0 {
		t.Errorf("o namespace recriado mostra %d registros do anterior", v.Blocked)
	}
	blocked(now.Add(-time.Minute))
	if v := m.View("loja"); v.Blocked != 1 || m.total != 1 {
		t.Errorf("registro novo: %d, total %d", v.Blocked, m.total)
	}
}

func TestInventoryDropsHugeLabels(t *testing.T) {
	labels := map[string]string{}
	for i := range 200 {
		labels[fmt.Sprintf("l%d", i)] = strings.Repeat("x", 60)
	}
	m := newMonitor(nil, runningPod("loja", "gordo", "10.0.0.1", labels, nil),
		runningPod("loja", "web", "10.0.0.2", map[string]string{"app": "web"}, nil))
	pods, _, err := m.inventory().list(t.Context(), 0)
	if err != nil || len(pods) != 2 {
		t.Fatalf("%d pods: %v", len(pods), err)
	}
	for _, p := range pods {
		if want := map[string]int{"gordo": 0, "web": 1}[p.owner.Name]; len(p.labels) != want {
			t.Errorf("%s guardou %d labels", p.owner.Name, len(p.labels))
		}
	}
}
