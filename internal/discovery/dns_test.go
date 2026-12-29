package discovery

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/luizfao/netpol-operator/internal/cluster"
)

// Quem só apareceu usando conexões já abertas precisa do DNS ao reiniciar.
func TestDNSIsAddedToWhoConnects(t *testing.T) {
	ctx := context.Background()
	dnsLabels := map[string]string{"dns.operator.openshift.io/daemonset-dns": "default"}
	m, _ := manager(t)
	m.Pods = fake.NewClientBuilder().WithObjects(
		pod("loja", "cart-1", map[string]string{"app": "cart"}), pod("loja", "front-1", map[string]string{"app": "front"}),
		pod("loja", "redis-1", map[string]string{"app": "redis"}), pod("loja", "jobs-1", map[string]string{"app": "jobs"}),
		pod("openshift-dns", "dns-1", dnsLabels)).Build()
	must(t, m.Begin("loja", "ana", time.Hour, false))
	at := func(name, ip string, port int32) Endpoint { return end(ip, port, "Pod", "loja", name+"-1", name) }
	dnsPod := end("10.128.0.99", 5353, "Pod", "openshift-dns", "dns-1", "dns-default")
	m.Ingest(both(at("cart", "10.128.0.11", 40000), at("redis", "10.128.0.13", 6379)))
	m.Ingest(both(at("front", "10.128.0.12", 40000), at("cart", "10.128.0.11", 7070)))
	m.Ingest(both(at("jobs", "10.128.0.14", 40000), end("172.30.0.1", 443, "Service", "default", "kubernetes", "")))
	m.Ingest([]Flow{{Src: at("front", "10.128.0.12", 40001), Dst: dnsPod, Protocol: corev1.ProtocolUDP}})
	must(t, m.lookupTargets(ctx))
	c, _, err := m.Snapshot("loja", -1)
	must(t, err)

	var all, withoutDNS []string
	for _, r := range c.View(facts).Rows {
		if r.Problem != "" {
			t.Fatalf("linha não exportável: %+v", r)
		}
		all = append(all, r.ID)
		if r.Peer.Namespace != "openshift-dns" {
			withoutDNS = append(withoutDNS, r.ID)
		}
	}
	// dnsRules conta as regras de DNS de cada workload e confere que todas são a mesma.
	dnsRules := func(f *cluster.Facts, ids []string) (map[string]int, string) {
		p, notes, err := c.Profile(f, ids)
		must(t, err)
		want := dnsRule(f)
		got := map[string]int{}
		for _, tpl := range p.Spec.Policies {
			for _, e := range tpl.Spec.Egress {
				if len(e.To) == 1 && same(e.To, want.To) {
					got[tpl.Name]++
					if len(e.Ports) != 2 || *e.Ports[0].Port != *want.Ports[0].Port || *e.Ports[0].Protocol != "UDP" || *e.Ports[1].Protocol != "TCP" {
						t.Errorf("%s: portas %+v", tpl.Name, e.Ports)
					}
				}
			}
		}
		return got, strings.Join(notes, "\n")
	}

	got, notes := dnsRules(facts, all)
	// redis só recebe conexões, e front já tinha a regra vista na coleta.
	if len(got) != 3 || got["cart"] != 1 || got["jobs"] != 1 || got["front"] != 1 {
		t.Errorf("regras de DNS: %v", got)
	}
	if !strings.Contains(notes, "sem ter sido visto na coleta") || !strings.Contains(notes, "inicia: cart, jobs.") {
		t.Errorf("aviso: %s", notes)
	}
	if got, _ := dnsRules(facts, withoutDNS); got["front"] != 0 || got["cart"] != 1 {
		t.Errorf("a pessoa desmarcou o DNS do front: %v", got)
	}
	plain := *facts
	plain.OpenShift = false
	if got, _ := dnsRules(&plain, withoutDNS); got["cart"] != 1 {
		t.Errorf("fora do OpenShift: %v", got)
	}
}
