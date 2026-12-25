package discovery

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Todas as coletas dividem a memória do pod e o volume da auditoria.
func TestTotalLimit(t *testing.T) {
	m, now := manager(t)
	must(t, m.Begin("outro", "ana", time.Hour, false))
	for i := range maxEntries - 1 {
		m.items["outro"].Names[fmt.Sprintf("n%d.example", i)] = *now
	}
	must(t, m.Begin("loja", "ana", time.Hour, false))
	m.Ingest(both(web(40000), end("203.0.113.5", 443, "", "", "", "")))
	m.Ingest(both(web(40001), end("203.0.113.6", 443, "", "", "", "")))
	c, _, err := m.Snapshot("loja", -1)
	must(t, err)
	if len(c.Connections) != 1 || !c.Truncated {
		t.Errorf("limite total: %d conexões, truncada=%v", len(c.Connections), c.Truncated)
	}
}

func TestHugeLabels(t *testing.T) {
	m, _ := manager(t)
	labels := map[string]string{}
	for i := range 1000 {
		labels[fmt.Sprintf("l%d", i)] = strings.Repeat("x", 60)
	}
	must(t, m.Pods.(client.Client).Create(context.Background(), pod("banco", "gordo", labels)))
	must(t, m.Begin("loja", "ana", time.Hour, false))
	m.Ingest(both(web(40000), end("10.128.0.20", 80, "Pod", "banco", "gordo", "")))
	must(t, m.lookupTargets(context.Background()))
	if n := len(m.items["loja"].Targets["Pod/banco/gordo"].Labels); n != 0 {
		t.Errorf("guardou %d labels", n)
	}
	if r := rows(t, m)["egress gordo"]; r.Problem == "" || r.Suggested {
		t.Errorf("a conexão não pode ser exportada sem labels: %+v", r)
	}
}

// Quem administra um Service sem seletor escolhe os IPs dos endpoints; a exportação avisa.
func TestServiceWithoutPodsIsNoted(t *testing.T) {
	m, _ := manager(t)
	ctx, c, port, name, tcp := context.Background(), m.Reader.(client.Client), int32(443), "", corev1.ProtocolTCP
	must(t, c.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "banco", Name: "fora"},
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 443, Protocol: tcp}}}}))
	must(t, c.Create(ctx, &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{Namespace: "banco", Name: "fora-x", Labels: map[string]string{discoveryv1.LabelServiceName: "fora"}},
		Endpoints:  []discoveryv1.Endpoint{{Addresses: []string{"198.51.100.9"}}},
		Ports:      []discoveryv1.EndpointPort{{Name: &name, Port: &port, Protocol: &tcp}}}))
	must(t, m.Begin("loja", "ana", time.Hour, false))
	m.Ingest(both(web(40000), end("172.30.1.9", 443, "Service", "banco", "fora", "")))
	must(t, m.lookupTargets(ctx))
	snap, _, err := m.Snapshot("loja", -1)
	must(t, err)
	_, notes, err := snap.Profile(facts, []string{rows(t, m)["egress fora"].ID})
	must(t, err)
	if len(notes) != 1 || !strings.Contains(notes[0], "198.51.100.9") {
		t.Errorf("faltou o aviso com os IPs: %q", notes)
	}
}
