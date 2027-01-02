package discovery

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// bare é a mesma ponta sem a identidade do pod, como a fonte a envia quando ele já não existe.
func bare(e Endpoint) Endpoint { return Endpoint{IP: e.IP, Port: e.Port} }

func udp(a, b Endpoint) []Flow {
	return []Flow{{Src: a, Dst: b, Protocol: corev1.ProtocolUDP}, {Src: b, Dst: a, Protocol: corev1.ProtocolUDP}}
}

// Um pod apagado no meio da coleta: o resto do tráfego dele chega só com o IP.
func TestPodRemovedDuringCollection(t *testing.T) {
	checkout, payment := grpcPod("checkout", 38264), grpcPod("payment", 50051)
	other := end("10.128.0.99", 50051, "", "", "", "")
	cases := map[string]struct {
		before, after []Flow
		repeated      []string // "sentido workload IP" das linhas repetidas
		unknown       int      // linhas sem dono que continuam na lista
	}{
		"servidor apagado, sentido trocado": {
			before: both(checkout, payment), after: open(checkout, bare(payment)),
			repeated: []string{"ingress checkout 10.128.0.21"},
		},
		"cliente apagado": {
			before: both(checkout, payment), after: open(bare(checkout), payment),
			repeated: []string{"ingress payment 10.128.0.20"},
		},
		"porta comum": {
			before: both(grpcPod("checkout", 40000), grpcPod("payment", 8080)),
			after:  open(grpcPod("checkout", 40000), bare(grpcPod("payment", 8080))), repeated: []string{"egress checkout 10.128.0.21"},
		},
		"IP antes do nome": {
			before: open(grpcPod("checkout", 40000), bare(grpcPod("payment", 8080))),
			after:  both(grpcPod("checkout", 40001), grpcPod("payment", 8080)), repeated: []string{"egress checkout 10.128.0.21"},
		},
		"outra porta do mesmo IP": {
			before: both(checkout, payment), after: open(grpcPod("checkout", 40000), bare(grpcPod("payment", 9999))), unknown: 1,
		},
		"outro protocolo": {
			before: both(grpcPod("checkout", 40000), grpcPod("payment", 8080)),
			after:  udp(grpcPod("checkout", 40000), bare(grpcPod("payment", 8080))), unknown: 1,
		},
		"IP nunca identificado": {
			before: both(checkout, payment), after: open(checkout, other), unknown: 1,
		},
		"acesso com nome ainda sem resposta": {
			before: both(grpcPod("checkout", 40000), grpcPod("payment", 8080))[:1],
			after:  open(grpcPod("checkout", 40000), bare(grpcPod("payment", 8080))), unknown: 1,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m, now := grpcManager(t, "loja")
			m.Ingest(tc.before)
			*now = now.Add(20 * time.Minute)
			m.Ingest(tc.after)
			got := grpcRows(t, m)
			byID := map[string]Row{}
			var ids, repeated []string
			unknown := 0
			for _, r := range got {
				byID[r.ID] = r
				if r.Suggested {
					ids = append(ids, r.ID)
				}
			}
			for _, r := range got {
				switch {
				case r.Repeats != "":
					repeated = append(repeated, string(r.Direction)+" "+r.Local.Name+" "+r.Peer.Name)
					same, ok := byID[r.Repeats]
					if !ok || same.Class != ClassPod || !same.Suggested || same.Local != r.Local {
						t.Errorf("%+v repete uma linha errada: %+v", r, same)
					}
					if r.Suggested || r.Problem == "" {
						t.Errorf("uma linha repetida não pode virar regra: %+v", r)
					}
				case r.Class == ClassUnknown:
					unknown++
				}
			}
			if !slices.Equal(repeated, tc.repeated) || unknown != tc.unknown {
				t.Errorf("repetidas %v e sem dono %d; esperava %v e %d: %+v", repeated, unknown, tc.repeated, tc.unknown, got)
			}
			c, _, err := m.Snapshot("loja", -1)
			must(t, err)
			_, notes, err := c.Profile(facts, ids)
			must(t, err)
			if strings.Contains(strings.Join(notes, " "), "quem iniciou") {
				t.Errorf("aviso de sentido incerto sobre linhas que não podem ser marcadas: %v", notes)
			}
			for _, r := range got {
				if r.Repeats == "" {
					continue
				}
				if _, _, err := c.Profile(facts, []string{r.ID}); err == nil {
					t.Error("exportou uma linha repetida")
				}
			}
		})
	}
}

// O cluster deu o IP do pod apagado a outro. O novo não pode herdar o acesso do antigo.
func TestReusedIPInheritsNothing(t *testing.T) {
	m, now := grpcManager(t, "loja")
	checkout, payment := grpcPod("checkout", 40000), grpcPod("payment", 8080)
	m.Ingest(both(checkout, payment))
	before := profileYAML(t, m)
	*now = now.Add(time.Minute)
	m.Ingest(open(checkout, bare(payment)))                // o resto do antigo, ou o começo do novo
	m.Ingest(open(checkout, bare(grpcPod("payment", 22)))) // um acesso que o antigo não tinha
	if after := profileYAML(t, m); after != before {
		t.Errorf("o perfil mudou:\n%s\n%s", before, after)
	}
	visible := 0
	for _, r := range grpcRows(t, m) {
		if r.Port == 22 && r.Repeats == "" && r.Class == ClassUnknown {
			visible++
		}
	}
	if visible != 1 {
		t.Error("o acesso novo sumiu da lista")
	}
}

// profileYAML é o perfil gerado com as linhas que vêm marcadas.
func profileYAML(t *testing.T, m *Manager) string {
	t.Helper()
	var ids []string
	for _, r := range grpcRows(t, m) {
		if r.Suggested {
			ids = append(ids, r.ID)
		}
	}
	c, _, err := m.Snapshot("loja", -1)
	must(t, err)
	p, _, err := c.Profile(facts, ids)
	must(t, err)
	out, err := json.Marshal(p)
	must(t, err)
	return string(out)
}

// O aviso vale só para as linhas que a pessoa ainda pode esclarecer, e não diz o que não se sabe.
func TestUnsureNote(t *testing.T) {
	m, _ := grpcManager(t, "outro") // sem o Service, nada prova quem é o servidor
	m.Ingest(open(grpcPod("checkout", 38264), grpcPod("payment", 50051)))
	grpcRows(t, m)
	c, _, err := m.Snapshot("loja", -1)
	must(t, err)
	_, notes, err := c.Profile(facts, nil)
	must(t, err)
	if all := strings.Join(notes, " "); !strings.Contains(all, "não viu o início") || strings.Contains(all, "já estavam abertas") {
		t.Errorf("avisos: %v", notes)
	}
}
