package effectiveness

import (
	"context"
	"net/netip"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Peer é quem está em uma ponta da conexão.
type Peer struct {
	// Kind é o tipo do dono do pod, como Deployment, ou Node. Vazio quando só se sabe o IP.
	Kind      string `json:"kind,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	// Public indica um endereço da internet.
	Public bool `json:"public,omitempty"`
}

// pod é o que interessa de um pod. O resto, como as variáveis de ambiente, não é guardado.
type pod struct {
	namespace string
	labels    map[string]string
	ips       []netip.Addr
	owner     Peer
	created   time.Time
}

// inventory é uma lista de pods com prazo de validade. Ela fica fora do cache do operador, que
// guardaria todos os pods do cluster em memória o tempo todo.
type inventory struct {
	reader client.Reader

	mu   sync.Mutex
	at   time.Time
	pods []pod
}

const (
	// podPage é pequeno porque cada pod vem inteiro da API e pode passar de 1 MB.
	podPage = 100
	// maxLabels limita, em bytes, os labels guardados. Acima disso, o pod conta como sem labels.
	maxLabels = 4 << 10
)

// list devolve os pods em execução que têm rede própria: os de host network não obedecem a
// NetworkPolicies.
func (i *inventory) list(ctx context.Context, maxAge time.Duration) ([]pod, time.Time, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if !i.at.IsZero() && time.Since(i.at) < maxAge {
		return i.pods, i.at, nil
	}
	var out []pod
	at := time.Now()
	next := ""
	for {
		var page corev1.PodList
		if err := i.reader.List(ctx, &page, client.Limit(podPage), client.Continue(next)); err != nil {
			return nil, at, err
		}
		for k := range page.Items {
			p := &page.Items[k]
			if p.Spec.HostNetwork || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
				continue
			}
			entry := pod{namespace: p.Namespace, labels: p.Labels, owner: ownerOf(p), created: p.CreationTimestamp.Time}
			if labelBytes(p.Labels) > maxLabels {
				entry.labels = nil
			}
			for _, ip := range p.Status.PodIPs {
				if a, err := netip.ParseAddr(ip.IP); err == nil {
					entry.ips = append(entry.ips, a)
				}
			}
			out = append(out, entry)
		}
		if next = page.Continue; next == "" {
			break
		}
	}
	i.at, i.pods = at, out
	return out, at, nil
}

func labelBytes(labels map[string]string) int {
	n := 0
	for k, v := range labels {
		n += len(k) + len(v)
	}
	return n
}

// ownerOf junta as réplicas em um nome só.
func ownerOf(p *corev1.Pod) Peer {
	out := Peer{Kind: "Pod", Namespace: p.Namespace, Name: p.Name}
	if ref := metav1.GetControllerOf(p); ref != nil {
		out.Kind, out.Name = ref.Kind, ref.Name
		if hash := p.Labels["pod-template-hash"]; ref.Kind == "ReplicaSet" && hash != "" {
			if name, ok := strings.CutSuffix(ref.Name, "-"+hash); ok {
				out.Kind, out.Name = "Deployment", name
			}
		}
	}
	return out
}
