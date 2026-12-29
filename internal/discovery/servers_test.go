package discovery

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func grpcPod(name string, port int32) Endpoint {
	ip := map[string]string{"checkout": "10.128.0.20", "payment": "10.128.0.21"}[name]
	return end(ip, port, "Pod", "loja", name+"-1", name)
}

// open são os dois sentidos de uma conexão já aberta, sem SYN.
func open(a, b Endpoint) []Flow {
	return []Flow{{Src: a, Dst: b, Protocol: corev1.ProtocolTCP}, {Src: b, Dst: a, Protocol: corev1.ProtocolTCP}}
}

func grpcManager(t *testing.T, sliceNS string) (*Manager, *time.Time) {
	t.Helper()
	m, now := manager(t)
	port := int32(50051)
	c := fake.NewClientBuilder().WithObjects(
		pod("loja", "checkout-1", map[string]string{"app": "checkout"}), pod("loja", "payment-1", map[string]string{"app": "payment"}),
		&discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: sliceNS, Name: "payment-x"},
			Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"10.128.0.21"}, TargetRef: &corev1.ObjectReference{Kind: "Pod"}}},
			Ports:     []discoveryv1.EndpointPort{{Port: &port}}}).Build()
	m.Pods, m.Reader = c, c
	must(t, m.Begin("loja", "ana", time.Hour, false))
	return m, now
}

func grpcRows(t *testing.T, m *Manager) []Row {
	t.Helper()
	must(t, m.lookupTargets(context.Background()))
	c, _, err := m.Snapshot("loja", -1)
	must(t, err)
	return c.View(facts).Rows
}

// checkGRPC confere as duas linhas certas: checkout sai para payment na 50051, que a recebe.
func checkGRPC(t *testing.T, got []Row) {
	t.Helper()
	if len(got) != 2 {
		t.Fatalf("esperava saída e entrada: %+v", got)
	}
	for _, r := range got {
		local := map[Direction]string{Egress: "checkout", Ingress: "payment"}[r.Direction]
		if r.Port != 50051 || r.Local.Name != local || r.Guess != nil || !r.Answered || !r.Suggested {
			t.Errorf("linha errada: %+v", r)
		}
	}
}

// Uma conexão gRPC aberta antes da coleta, com a porta do cliente abaixo da do servidor.
func TestOpenConnectionUsesService(t *testing.T) {
	ctx := context.Background()
	for name, readFirst := range map[string]bool{"endpoints lidos antes": true, "endpoints lidos depois": false} {
		t.Run(name, func(t *testing.T) {
			m, _ := grpcManager(t, "loja")
			if readFirst {
				must(t, m.refreshServers(ctx))
			}
			m.Ingest(open(grpcPod("checkout", 47786), grpcPod("payment", 50051)))
			// Outra conexão, esta com a porta do cliente acima: cai na mesma linha.
			m.Ingest(open(grpcPod("checkout", 55000), grpcPod("payment", 50051)))
			must(t, m.refreshServers(ctx))
			checkGRPC(t, grpcRows(t, m))
		})
	}
}

// Sem Service, a linha fica desmarcada até uma conexão nova provar quem é o servidor.
func TestOpenConnectionWithoutService(t *testing.T) {
	ctx := context.Background()
	m, _ := grpcManager(t, "outro") // o EndpointSlice de outro namespace não conta
	m.Ingest(open(grpcPod("checkout", 47786), grpcPod("payment", 50051)))
	must(t, m.refreshServers(ctx))
	got := grpcRows(t, m)
	if len(got) != 2 {
		t.Fatalf("linhas: %+v", got)
	}
	for _, r := range got {
		if r.Guess == nil || r.Suggested {
			t.Errorf("deveria vir desmarcada: %+v", r)
		}
	}
	c, _, err := m.Snapshot("loja", -1)
	must(t, err)
	if _, notes, err := c.Profile(facts, nil); err != nil || !strings.Contains(strings.Join(notes, " "), "quem iniciou 2 ") {
		t.Errorf("faltou o aviso: %v %v", notes, err)
	}

	// Um SYN sem resposta não prova nada sobre a porta: qualquer um pode enviá-lo.
	m.Ingest([]Flow{{Src: grpcPod("payment", 40000), Dst: grpcPod("checkout", 47786), Protocol: corev1.ProtocolTCP, Syn: true}})
	if len(m.accepted) != 0 {
		t.Errorf("aprendeu com um SYN: %v", m.accepted)
	}
	must(t, m.Begin("loja", "ana", time.Hour, true))
	m.Ingest(open(grpcPod("checkout", 47786), grpcPod("payment", 50051)))
	m.Ingest(both(grpcPod("checkout", 40100), grpcPod("payment", 50051)))
	must(t, m.refreshServers(ctx))
	checkGRPC(t, grpcRows(t, m))
}

// Uma conexão aberta durante a coleta: só o primeiro registro de cada lado traz as flags de abertura.
// Os seguintes não podem criar linhas invertidas, haja ou não um Service.
func TestLaterRecordsKeepDirection(t *testing.T) {
	for name, sliceNS := range map[string]string{"com Service": "loja", "sem Service": "outro"} {
		t.Run(name, func(t *testing.T) {
			m, _ := grpcManager(t, sliceNS)
			cl, srv := grpcPod("checkout", 43746), grpcPod("payment", 50051)
			m.Ingest(both(cl, srv))
			for range 3 {
				m.Ingest(open(cl, srv))
			}
			checkGRPC(t, grpcRows(t, m))
		})
	}
	t.Run("destino externo em porta alta", func(t *testing.T) {
		m, _ := grpcManager(t, "outro")
		cl, srv := grpcPod("checkout", 43746), end("203.0.113.9", 50051, "", "", "", "")
		m.Ingest(both(cl, srv))
		m.Ingest(open(cl, srv))
		if got := grpcRows(t, m); len(got) != 1 || got[0].Direction != Egress || got[0].Port != 50051 || got[0].Guess != nil {
			t.Errorf("linhas: %+v", got)
		}
	})
}

// A correção também vale quando o outro lado só tem IP, e para uma coleta relida do disco.
func TestSettleAfterRestart(t *testing.T) {
	ctx := context.Background()
	m, _ := grpcManager(t, "loja")
	m.Dir = t.TempDir()
	node := end("192.0.2.10", 40000, "Node", "", "n1", "")
	m.Ingest(open(node, grpcPod("payment", 50051)))
	m.Ingest(open(end("198.51.100.7", 47000, "", "", "", ""), grpcPod("payment", 50051)))
	must(t, m.expireAndSave())
	next, _ := grpcManager(t, "loja")
	next.Dir, next.items = m.Dir, nil
	must(t, next.Load(ctx))
	must(t, next.refreshServers(ctx))
	got := grpcRows(t, next)
	if len(got) != 2 {
		t.Fatalf("linhas: %+v", got)
	}
	for _, r := range got {
		want := map[string]string{"Node": "nós do cluster", "": "198.51.100.7"}[r.Peer.Kind]
		if r.Direction != Ingress || r.Port != 50051 || r.Peer.Name != want || r.Guess != nil || !r.Answered || len(r.IPs) != 1 {
			t.Errorf("linha errada: %+v", r)
		}
	}
}

func TestLearnIsBounded(t *testing.T) {
	m := &Manager{}
	for i := range maxServers + 10 {
		srv := end("10.128.0.21", int32(i%60000+1), "Pod", "loja", "p", "p")
		m.learn(&Endpoint{Port: 40000}, &srv, corev1.ProtocolTCP)
	}
	if len(m.accepted) > maxServers {
		t.Errorf("guardou %d portas", len(m.accepted))
	}
	m = &Manager{}
	web := end("203.0.113.5", 443, "", "", "", "")
	m.learn(&Endpoint{Port: 40000}, &web, corev1.ProtocolTCP)
	if len(m.accepted) != 0 {
		t.Errorf("guardou um servidor externo que as portas já revelam: %v", m.accepted)
	}
}
