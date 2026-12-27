package effectiveness

import (
	"bufio"
	"cmp"
	"context"
	"io"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	// Window é por quanto tempo os registros ficam disponíveis.
	Window = 24 * time.Hour

	superviseEvery = 10 * time.Second
	retryMin       = 5 * time.Second
	retryMax       = time.Minute
	podsMaxAge     = time.Minute
	// Um reinício do container do OVN repete o fim do log antigo.
	repeatedAfter = time.Minute

	maxFlows     = 20000
	maxFlowsByNS = 2000
	maxLine      = 16 << 10
	// MaxRows limita as linhas enviadas à tela.
	MaxRows = 200
)

// LogSource lê o log de ACLs de cada nó.
type LogSource interface {
	// Nodes devolve os pods do OVN-Kubernetes que têm o log, um por nó.
	Nodes(ctx context.Context) ([]string, error)
	// Follow acompanha o log de um deles desde um instante. Cada linha começa com a data em
	// que o kubelet a recebeu.
	Follow(ctx context.Context, pod string, since time.Time) (io.ReadCloser, error)
}

const (
	ovnNamespace = "openshift-ovn-kubernetes"
	ovnSelector  = "app=ovnkube-node"
	ovnContainer = "ovn-acl-logging"
)

// OVNLogs lê o log pela API do Kubernetes. O container ovn-acl-logging copia para a própria
// saída o arquivo /var/log/ovn/acl-audit-log.log do nó, então o operador não precisa de acesso
// ao nó: basta ler os logs dos pods de um só namespace.
type OVNLogs struct{ Client kubernetes.Interface }

// Nodes lista os pods do OVN-Kubernetes.
func (o OVNLogs) Nodes(ctx context.Context) ([]string, error) {
	list, err := o.Client.CoreV1().Pods(ovnNamespace).List(ctx, metav1.ListOptions{LabelSelector: ovnSelector})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range list.Items {
		if slices.ContainsFunc(p.Spec.Containers, func(c corev1.Container) bool { return c.Name == ovnContainer }) {
			out = append(out, p.Name)
		}
	}
	return out, nil
}

// Follow abre o log de um pod.
func (o OVNLogs) Follow(ctx context.Context, pod string, since time.Time) (io.ReadCloser, error) {
	at := metav1.NewTime(since)
	return o.Client.CoreV1().Pods(ovnNamespace).GetLogs(pod, &corev1.PodLogOptions{
		Container: ovnContainer, Follow: true, Timestamps: true, SinceTime: &at}).Stream(ctx)
}

type flowKey struct {
	policy    string
	firewall  bool
	direction Direction
	allowed   bool
	protocol  string
	local     netip.Addr
	peer      netip.Addr
	port      int32
}

type flow struct {
	first, last time.Time
	// hours conta os registros por hora, para o que passou da janela sair da soma.
	hours       map[int64]int
	local, peer Peer
	resolved    bool
}

type tally struct{ blocked, allowed int }

type namespaceLog struct {
	created time.Time
	flows   map[flowKey]*flow
	hours   map[int64]*tally
	// skipped conta os registros sem detalhe, porque o limite de conexões foi atingido.
	skipped int
}

// position marca até onde um log foi lido. O CRI-O dá a mesma data às linhas que recebe juntas,
// então a data não basta: seen conta as linhas já lidas com ela.
type position struct {
	at   time.Time
	seen int
}

// Source é a situação da leitura do log.
type Source struct {
	// Active é falso quando nenhum namespace é monitorado e, por isso, nada é lido.
	Active bool `json:"active"`
	Nodes  int  `json:"nodes"`
	// Reading conta os nós com leitura em andamento.
	Reading int `json:"reading"`
	// Error é a última falha, sem detalhes internos.
	Error string `json:"error,omitempty"`
}

// Monitor lê o log do OVN enquanto houver um namespace monitorado e guarda as últimas 24 horas
// em memória. O log continua no nó: depois de um reinício, ele é lido de novo.
type Monitor struct {
	// Client lê do cache; Pods lê direto da API.
	Client client.Client
	Pods   client.Reader
	Logs   LogSource
	// OperatorNamespace é tratado como namespace de sistema.
	OperatorNamespace string
	// Dir guarda a primeira medição da cobertura. Vazio a deixa em memória.
	Dir string

	now func() time.Time

	mu         sync.Mutex
	namespaces map[string]*namespaceLog
	// known guarda a criação de cada namespace. Um nome recriado é outro namespace, talvez de
	// outro time, e não pode mostrar os registros do anterior.
	known      map[string]time.Time
	source     Source
	total      int
	unresolved bool
	// positions é até onde o log de cada pod foi lido, para não somar nada duas vezes.
	positions map[string]position
	baseline  *Baseline

	podsOnce sync.Once
	pods     *inventory
}

func (m *Monitor) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func (m *Monitor) inventory() *inventory {
	m.podsOnce.Do(func() { m.pods = &inventory{reader: m.Pods} })
	return m.pods
}

// NeedLeaderElection deixa os dados disponíveis em todas as réplicas, como a interface.
func (*Monitor) NeedLeaderElection() bool { return false }

// Start acompanha o log até o contexto terminar.
func (m *Monitor) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("effectiveness")
	go m.keepBaseline(ctx)

	readers := map[string]context.CancelFunc{}
	var wg sync.WaitGroup
	defer wg.Wait()
	stop := func(name string) { readers[name](); delete(readers, name) }
	tick := time.NewTicker(superviseEvery)
	defer tick.Stop()
	for {
		nodes, active, err := m.targets(ctx)
		if err != nil && ctx.Err() == nil {
			log.Error(err, "falha ao preparar a leitura do log do OVN")
		}
		if err == nil {
			for name := range readers {
				if !slices.Contains(nodes, name) {
					stop(name)
				}
			}
			if active {
				m.dropPositions(nodes)
			}
			for _, name := range nodes {
				if readers[name] != nil {
					continue
				}
				rctx, cancel := context.WithCancel(ctx)
				readers[name] = cancel
				wg.Go(func() { m.follow(rctx, name) })
			}
		}
		m.mu.Lock()
		m.source.Active, m.source.Nodes = active, len(nodes)
		switch {
		case err != nil:
			m.source.Error = "não foi possível listar os pods do OVN-Kubernetes; o motivo está no log do operador"
		case active && len(nodes) == 0:
			m.source.Error = "nenhum pod do OVN-Kubernetes foi encontrado em " + ovnNamespace
		case m.source.Reading == len(nodes):
			m.source.Error = ""
		}
		m.prune()
		m.mu.Unlock()
		if active {
			if err := m.resolve(ctx); err != nil && ctx.Err() == nil {
				log.Error(err, "falha ao identificar os pods do log do OVN")
			}
		}
		select {
		case <-ctx.Done():
			for name := range readers {
				stop(name)
			}
			return nil
		case <-tick.C:
		}
	}
}

// targets devolve os nós a acompanhar. Sem namespace monitorado, nenhum.
func (m *Monitor) targets(ctx context.Context) (nodes []string, active bool, err error) {
	var list corev1.NamespaceList
	if err := m.Client.List(ctx, &list); err != nil {
		return nil, false, err
	}
	known := make(map[string]time.Time, len(list.Items))
	for i := range list.Items {
		known[list.Items[i].Name] = list.Items[i].CreationTimestamp.Time
		l := LoggingOf(list.Items[i].Annotations)
		active = active || l.Enabled || l.Allowed
	}
	m.mu.Lock()
	m.known = known
	m.mu.Unlock()
	if !active {
		return nil, false, nil
	}
	nodes, err = m.Logs.Nodes(ctx)
	return nodes, true, err
}

func (m *Monitor) follow(ctx context.Context, name string) {
	log := logf.FromContext(ctx).WithName("effectiveness")
	m.mu.Lock()
	pos, ok := m.positions[name]
	m.mu.Unlock()
	if !ok {
		pos.at = m.clock().Add(-Window)
	}
	wait := retryMin
	for ctx.Err() == nil {
		stream, err := m.Logs.Follow(ctx, name, pos.at)
		if err == nil {
			m.reading(1)
			began := time.Now()
			pos, err = m.consume(stream, pos)
			_ = stream.Close()
			m.mu.Lock()
			if m.positions == nil {
				m.positions = map[string]position{}
			}
			m.positions[name] = pos
			m.mu.Unlock()
			m.reading(-1)
			if time.Since(began) > retryMax {
				wait = retryMin
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Error(err, "a leitura do log do OVN parou e será retomada", "pod", name)
			m.mu.Lock()
			m.source.Error = "a leitura do log de um ou mais nós falhou e será retomada; o motivo está no log do operador"
			m.mu.Unlock()
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, retryMax)
	}
}

// dropPositions esquece os pods que não existem mais.
func (m *Monitor) dropPositions(nodes []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.DeleteFunc(m.positions, func(name string, _ position) bool { return !slices.Contains(nodes, name) })
}

func (m *Monitor) reading(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.source.Reading += n
}

// consume lê até o fim do log e devolve a nova posição. sinceTime só tem precisão de segundos,
// então as linhas já vistas voltam na retomada, na mesma ordem, e são puladas.
func (m *Monitor) consume(r io.Reader, pos position) (position, error) {
	repeated, skip := pos.at, pos.seen
	in := bufio.NewReaderSize(r, maxLine)
	for {
		raw, long, err := in.ReadLine()
		if err == io.EOF {
			return pos, nil
		}
		if err != nil {
			return pos, err
		}
		line := string(raw)
		for long && err == nil { // uma linha gigante não é do OVN; descarta o resto
			_, long, err = in.ReadLine()
		}
		stamp, text, _ := strings.Cut(line, " ")
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || at.Before(pos.at) {
			continue
		}
		if skip > 0 && at.Equal(repeated) {
			skip--
			continue
		}
		if at.After(pos.at) {
			pos = position{at: at}
		}
		pos.seen++
		if rec, ok := parseRecord(text); ok && at.Sub(rec.Time) < repeatedAfter {
			m.add(&rec)
		}
	}
}

func (m *Monitor) add(r *Record) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	if now.Sub(r.Time) > Window || r.Time.Sub(now) > repeatedAfter {
		return
	}
	ns, ok := m.namespace(r)
	if !ok || r.Time.Before(m.known[ns]) {
		return
	}
	if m.namespaces == nil {
		m.namespaces = map[string]*namespaceLog{}
	}
	nl := m.namespaces[ns]
	if nl != nil && !nl.created.Equal(m.known[ns]) {
		m.drop(ns)
		nl = nil
	}
	if nl == nil {
		nl = &namespaceLog{created: m.known[ns], flows: map[flowKey]*flow{}, hours: map[int64]*tally{}}
		m.namespaces[ns] = nl
	}
	hour := r.Time.Truncate(time.Hour).Unix()
	t := nl.hours[hour]
	if t == nil {
		t = &tally{}
		nl.hours[hour] = t
	}
	if r.Allowed {
		t.allowed++
	} else {
		t.blocked++
	}

	local, peer := r.ends()
	key := flowKey{r.Policy, r.Firewall, r.Direction, r.Allowed, r.Protocol, local, peer, r.Port}
	f := nl.flows[key]
	if f == nil {
		if len(nl.flows) >= maxFlowsByNS || m.total >= maxFlows {
			nl.skipped++
			return
		}
		f = &flow{first: r.Time, hours: map[int64]int{}}
		nl.flows[key] = f
		m.total++
		m.unresolved = true
	}
	f.hours[hour]++
	if r.Time.Before(f.first) {
		f.first = r.Time
	}
	if r.Time.After(f.last) {
		f.last = r.Time
	}
}

// namespace confere o nome do log com os do cluster. O OVN corta o nome da regra em 63
// caracteres, e um namespace de nome longo chega incompleto: ele só é aceito se um único
// namespace começa assim, para um registro nunca aparecer a quem cuida de outro.
func (m *Monitor) namespace(r *Record) (string, bool) {
	if !r.Cropped {
		_, ok := m.known[r.Namespace]
		return r.Namespace, ok
	}
	found := ""
	for n := range m.known {
		if strings.HasPrefix(n, r.Namespace) {
			if found != "" {
				return "", false
			}
			found = n
		}
	}
	return found, found != ""
}

func (m *Monitor) drop(ns string) {
	m.total -= len(m.namespaces[ns].flows)
	delete(m.namespaces, ns)
}

// prune descarta o que saiu da janela e os namespaces excluídos: outro time pode recriar o nome.
func (m *Monitor) prune() {
	limit := m.clock().Add(-Window).Truncate(time.Hour).Unix()
	for ns, nl := range m.namespaces {
		if created, ok := m.known[ns]; !ok || !created.Equal(nl.created) {
			m.drop(ns)
			continue
		}
		for h := range nl.hours {
			if h <= limit {
				delete(nl.hours, h)
			}
		}
		for k, f := range nl.flows {
			for h := range f.hours {
				if h <= limit {
					delete(f.hours, h)
				}
			}
			if len(f.hours) == 0 {
				delete(nl.flows, k)
				m.total--
			}
		}
		if len(nl.hours) == 0 {
			delete(m.namespaces, ns)
		}
	}
}

// resolve troca os IPs dos registros novos por nomes. Isso é feito logo, porque o IP de um pod
// apagado passa para outro.
func (m *Monitor) resolve(ctx context.Context) error {
	m.mu.Lock()
	needed := m.unresolved
	m.unresolved = false
	m.mu.Unlock()
	if !needed {
		return nil
	}
	pods, at, err := m.inventory().list(ctx, podsMaxAge/2)
	if err == nil {
		var nodes corev1.NodeList
		if err = m.Client.List(ctx, &nodes); err == nil {
			m.name(pods, at, nodes.Items)
			return nil
		}
	}
	m.mu.Lock()
	m.unresolved = true
	m.mu.Unlock()
	return err
}

// name usa uma lista de pods obtida em at. O que não estiver nela e for mais novo espera a próxima.
func (m *Monitor) name(pods []pod, at time.Time, nodes []corev1.Node) {
	byIP := map[netip.Addr]*pod{}
	for i := range pods {
		for _, ip := range pods[i].ips {
			byIP[ip] = &pods[i]
		}
	}
	nodeOf := map[netip.Addr]string{}
	for i := range nodes {
		for _, a := range nodes[i].Status.Addresses {
			if ip, err := netip.ParseAddr(a.Address); err == nil {
				nodeOf[ip] = nodes[i].Name
			}
		}
	}
	peer := func(ip netip.Addr, seen time.Time) Peer {
		if p := byIP[ip]; p != nil && !p.created.After(seen) {
			return p.owner
		}
		if n := nodeOf[ip]; n != "" {
			return Peer{Kind: "Node", Name: n}
		}
		return Peer{Name: ip.String(), Public: ip.IsGlobalUnicast() && !ip.IsPrivate()}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, nl := range m.namespaces {
		for k, f := range nl.flows {
			if f.resolved {
				continue
			}
			f.local, f.peer = peer(k.local, f.last), peer(k.peer, f.last)
			f.resolved = f.first.Before(at) || f.local.Kind != "" && f.peer.Kind != ""
			m.unresolved = m.unresolved || !f.resolved
		}
	}
}

// Row junta as conexões iguais das réplicas de uma mesma aplicação.
type Row struct {
	Direction Direction `json:"direction"`
	Allowed   bool      `json:"allowed"`
	// Policy é a que liberou; vazia quando a conexão caiu no bloqueio padrão.
	Policy   string    `json:"policy,omitempty"`
	Firewall bool      `json:"firewall,omitempty"`
	Local    Peer      `json:"local"`
	Peer     Peer      `json:"peer"`
	Protocol string    `json:"protocol"`
	Port     int32     `json:"port,omitempty"`
	Count    int       `json:"count"`
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`
}

// Hour é uma barra do gráfico.
type Hour struct {
	Time    time.Time `json:"time"`
	Blocked int       `json:"blocked"`
	Allowed int       `json:"allowed"`
}

// View é o que a tela mostra de um namespace.
type View struct {
	Blocked int    `json:"blocked"`
	Allowed int    `json:"allowed"`
	Hours   []Hour `json:"hours"`
	Rows    []Row  `json:"rows"`
	// Hidden conta as linhas que não couberam na resposta.
	Hidden int `json:"hidden,omitempty"`
	// Skipped conta os registros somados sem detalhe.
	Skipped int `json:"skipped,omitempty"`
}

// View resume os registros de um namespace, com os bloqueios mais frequentes primeiro.
func (m *Monitor) View(ns string) View {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := View{Rows: []Row{}, Hours: make([]Hour, 0, 24)}
	nl := m.namespaces[ns]
	if nl == nil {
		nl = &namespaceLog{}
	}
	out.Skipped = nl.skipped
	last := m.clock().Truncate(time.Hour)
	for h := last.Add(-23 * time.Hour); !h.After(last); h = h.Add(time.Hour) {
		bar := Hour{Time: h}
		if t := nl.hours[h.Unix()]; t != nil {
			bar.Blocked, bar.Allowed = t.blocked, t.allowed
		}
		out.Blocked += bar.Blocked
		out.Allowed += bar.Allowed
		out.Hours = append(out.Hours, bar)
	}

	type rowKey struct {
		direction         Direction
		allowed, firewall bool
		policy, protocol  string
		local, peer       Peer
		port              int32
	}
	rows := map[rowKey]*Row{}
	oldest := last.Add(-23 * time.Hour).Unix()
	for k, f := range nl.flows {
		n := 0
		for h, c := range f.hours {
			if h >= oldest {
				n += c
			}
		}
		if n == 0 {
			continue
		}
		local, peer := f.local, f.peer
		if local.Name == "" {
			local, peer = Peer{Name: k.local.String()}, Peer{Name: k.peer.String()}
		}
		key := rowKey{k.direction, k.allowed, k.firewall, k.policy, k.protocol, local, peer, k.port}
		r := rows[key]
		if r == nil {
			r = &Row{Direction: k.direction, Allowed: k.allowed, Policy: k.policy, Firewall: k.firewall, Local: local,
				Peer: peer, Protocol: k.protocol, Port: k.port, First: f.first, Last: f.last}
			rows[key] = r
		}
		r.Count += n
		if f.first.Before(r.First) {
			r.First = f.first
		}
		if f.last.After(r.Last) {
			r.Last = f.last
		}
	}
	for _, r := range rows {
		out.Rows = append(out.Rows, *r)
	}
	slices.SortFunc(out.Rows, func(a, b Row) int {
		if a.Allowed != b.Allowed {
			if a.Allowed {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(b.Count, a.Count), b.Last.Compare(a.Last), cmp.Compare(a.Peer.Name, b.Peer.Name))
	})
	if len(out.Rows) > MaxRows {
		out.Hidden = len(out.Rows) - MaxRows
		out.Rows = out.Rows[:MaxRows]
	}
	return out
}

// Source devolve a situação da leitura.
func (m *Monitor) Source() Source {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.source
}
