package discovery

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/luizfao/netpol-operator/internal/cluster"
)

const (
	// maxPending limita as consultas à API à espera; o que não couber volta no próximo fluxo.
	maxPending     = 1000
	lookupsByRound = 50
	namesByRound   = 100

	lookupEvery = 2 * time.Second
	saveEvery   = 30 * time.Second
	namesCheck  = 5 * time.Second
	namesEvery  = time.Minute
	factsEvery  = 5 * time.Minute
	// targetsEvery é a idade máxima dos labels de um workload que continua em uso: uma coleta pode
	// durar 30 dias, e uma atualização da aplicação pode trocá-los no meio.
	targetsEvery = 5 * time.Minute
)

// lookup é um workload cujos labels não são conhecidos ou precisam ser relidos e um objeto que o representa.
type lookup struct {
	collection string
	workload   Workload
	object     client.ObjectKey
}

// want pede os labels de um workload. Pods somem rápido, então a leitura é feita durante a
// coleta, e não na exportação.
func (m *Manager) want(c *Collection, w Workload, e *Endpoint) {
	if (e.Kind != kindPod && e.Kind != kindService) || m.clock().Before(c.read[w.key()].Add(targetsEvery)) || len(m.pending) >= maxPending {
		return
	}
	if m.pending == nil {
		m.pending = map[string]lookup{}
	}
	// Guarda o pod mais recente: o anterior pode já ter sido removido.
	m.pending[c.Namespace+"|"+w.key()] = lookup{c.Namespace, w, client.ObjectKey{Namespace: e.Namespace, Name: e.Name}}
}

// NeedLeaderElection acompanha a interface, que atende em todas as réplicas.
func (*Manager) NeedLeaderElection() bool { return false }

// Start cuida das coletas até o contexto terminar. Load deve ter sido chamado antes.
func (m *Manager) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("discovery")
	every := func(d time.Duration, fn func(context.Context) error) {
		t := time.NewTicker(d)
		defer t.Stop()
		for {
			if m.anyActive() || d == saveEvery {
				if err := fn(ctx); err != nil && ctx.Err() == nil {
					log.Error(err, "falha na descoberta de tráfego")
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}
	go every(lookupEvery, m.lookupTargets)
	go every(namesCheck, m.resolveNames)
	go every(lookupEvery, m.refreshFacts)
	go every(lookupEvery, m.refreshServers)
	every(saveEvery, func(context.Context) error { return m.expireAndSave() })
	return m.expireAndSave()
}

func (m *Manager) anyActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.items {
		if c.Active {
			return true
		}
	}
	return false
}

func (m *Manager) refreshFacts(ctx context.Context) error {
	m.mu.Lock()
	fresh := m.clock().Before(m.factsAt.Add(factsEvery))
	if !fresh {
		m.factsAt = m.clock() // também depois de uma falha, para não insistir a cada ciclo
	}
	m.mu.Unlock()
	if fresh {
		return nil
	}
	f, err := m.Discover(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !reflect.DeepEqual(m.facts, f) {
		m.facts = f
		for _, c := range m.items { // a classificação das conexões pode ter mudado
			c.revision++
		}
	}
	return nil
}

// Facts devolve os dados do cluster, lidos de novo quando estão velhos: sem coleta ativa, ninguém
// mais os atualiza. É nil enquanto nenhuma leitura funcionou.
func (m *Manager) Facts(ctx context.Context) *cluster.Facts {
	if err := m.refreshFacts(ctx); err != nil && ctx.Err() == nil {
		logf.FromContext(ctx).WithName("discovery").Error(err, "falha ao descobrir os IPs do cluster")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.facts
}

func (m *Manager) expireAndSave() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	var first error
	for _, c := range m.items {
		if !now.Before(c.EndsAt) {
			m.stop(c)
		}
		if err := m.save(c); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (m *Manager) lookupTargets(ctx context.Context) error {
	m.mu.Lock()
	var round []lookup
	for k, l := range m.pending {
		if len(round) == lookupsByRound {
			break
		}
		round = append(round, l)
		delete(m.pending, k)
	}
	m.mu.Unlock()
	for _, l := range round {
		read := m.podTarget
		if l.workload.Kind == kindService {
			read = m.serviceTarget
		}
		t, err := read(ctx, l.object)
		if apierrors.IsNotFound(err) {
			continue // o próximo fluxo traz outro pod do mesmo dono
		}
		if err != nil {
			return err
		}
		if labelBytes(t.Labels) > maxLabels {
			t.Labels = nil // a conexão aparece como não exportável
		}
		m.mu.Lock()
		if c := m.items[l.collection]; c != nil {
			key := l.workload.key()
			if !reflect.DeepEqual(c.Targets[key], t) {
				c.Targets[key] = t
				c.revision++
			}
			if c.read == nil {
				c.read = map[string]time.Time{}
			}
			c.read[key] = m.clock()
		}
		m.mu.Unlock()
	}
	return nil
}

func labelBytes(labels map[string]string) int {
	n := 0
	for k, v := range labels {
		n += len(k) + len(v)
	}
	return n
}

func (m *Manager) podTarget(ctx context.Context, key client.ObjectKey) (*Target, error) {
	var p corev1.Pod
	if err := m.Pods.Get(ctx, key, &p); err != nil {
		return nil, err
	}
	return &Target{Labels: stableLabels(p.Labels), HostNetwork: p.Spec.HostNetwork}, nil
}

// stableLabels retira os labels que mudam a cada pod, versão ou execução. Uma policy que os
// usasse deixaria de valer na próxima atualização da aplicação.
func stableLabels(in map[string]string) map[string]string {
	out := maps.Clone(in)
	maps.DeleteFunc(out, func(k, _ string) bool {
		if strings.HasPrefix(k, "batch.kubernetes.io/") || strings.HasPrefix(k, "statefulset.kubernetes.io/") {
			return true
		}
		return slices.Contains([]string{
			"pod-template-hash", "controller-revision-hash", "pod-template-generation", "rollouts-pod-template-hash",
			"apps.kubernetes.io/pod-index", "controller-uid", "job-name", "deployment", "deploymentconfig-hash",
			"app.kubernetes.io/version", "helm.sh/chart", "version", "security.istio.io/tlsMode",
			"service.istio.io/canonical-revision",
			"rht.comp_ver", "rht.prod_ver", "app.openshift.io/runtime-version", // produtos da Red Hat
		}, k)
	})
	// O console do OpenShift identifica a aplicação por "deployment", mas em um DeploymentConfig
	// o mesmo label leva o número da versão.
	if v, ok := in["deployment"]; ok && in["deploymentconfig"] == "" {
		out["deployment"] = v
	}
	return out
}

// serviceTarget traduz o Service para os pods e portas de destino: a NetworkPolicy é avaliada
// depois da troca do ClusterIP pelo IP do pod.
func (m *Manager) serviceTarget(ctx context.Context, key client.ObjectKey) (*Target, error) {
	var svc corev1.Service
	if err := m.Reader.Get(ctx, key, &svc); err != nil {
		return nil, err
	}
	var eps discoveryv1.EndpointSliceList
	if err := m.Reader.List(ctx, &eps, client.InNamespace(key.Namespace),
		client.MatchingLabels{discoveryv1.LabelServiceName: key.Name}); err != nil {
		return nil, err
	}
	t := &Target{Labels: svc.Spec.Selector, Ports: map[string]int32{}}
	pods := false
	for _, s := range eps.Items {
		for _, ep := range s.Endpoints {
			pods = pods || ep.TargetRef != nil && ep.TargetRef.Kind == kindPod
			for _, a := range ep.Addresses {
				t.Addrs, _ = addCapped(t.Addrs, a, 100)
			}
		}
		for _, want := range svc.Spec.Ports {
			for _, p := range s.Ports {
				if p.Port != nil && p.Name != nil && *p.Name == want.Name {
					t.Ports[fmt.Sprintf("%d/%s", want.Port, want.Protocol)] = *p.Port
				}
			}
		}
	}
	if len(t.Labels) > 0 && pods && !m.onNodes(t.Addrs) {
		t.Addrs = nil // os labels bastam, e os IPs mudam
	}
	return t, nil
}

func (m *Manager) onNodes(addrs []string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.facts != nil && slices.ContainsFunc(m.facts.Nodes, func(n cluster.Node) bool {
		return slices.ContainsFunc(n.IPs, func(ip string) bool { return slices.Contains(addrs, ip) })
	})
}

// resolveNames liga os nomes consultados aos IPs externos vistos. A fonte informa a pergunta
// de DNS, mas não a resposta, então o operador repete a consulta: logo para um nome novo e a
// cada namesEvery para os demais, começando pelos que esperam há mais tempo.
func (m *Manager) resolveNames(ctx context.Context) error {
	m.mu.Lock()
	round, seen := map[string][]string{}, map[string]time.Time{}
	for ns, c := range m.items {
		if !c.Active {
			continue
		}
		var names []string
		for name := range c.Names {
			if !strings.Contains(name, ".") {
				continue // cortado pela fonte: não há o que resolver
			}
			if seen[name] = m.looked[name]; !m.clock().Before(seen[name].Add(namesEvery)) {
				names = append(names, name)
			}
		}
		slices.SortFunc(names, func(a, b string) int {
			return cmp.Or(seen[a].Compare(seen[b]), c.Names[b].Compare(c.Names[a]))
		})
		round[ns] = names[:min(len(names), namesByRound)]
	}
	for _, names := range round {
		for _, name := range names {
			seen[name] = m.clock()
		}
	}
	m.looked = seen // só nomes de coletas ativas, então não cresce além do limite delas
	m.mu.Unlock()
	for ns, names := range round {
		for _, name := range names {
			lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			// O ponto final evita os sufixos de busca do cluster.
			addrs, err := m.Resolver.LookupNetIP(lookupCtx, "ip", name+".")
			cancel()
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				continue // nome inexistente, cortado pela fonte ou DNS lento: o IP continua na lista
			}
			// Quem controla o domínio escolhe quantos IPs devolver; o conjunto evita comparar cada
			// um com cada conexão enquanto a trava está presa.
			resolved := make(map[string]bool, len(addrs))
			for _, a := range addrs {
				resolved[a.Unmap().String()] = true
			}
			m.mu.Lock()
			if c := m.items[ns]; c != nil {
				for _, conn := range c.Connections {
					if conn.Direction != Egress || conn.Peer.Kind != "" || !resolved[conn.Peer.Name] {
						continue
					}
					var added bool
					if conn.Names, added = addCapped(conn.Names, name, maxNamesByConn); added {
						c.revision++
					}
				}
			}
			m.mu.Unlock()
		}
	}
	return nil
}
