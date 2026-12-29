package discovery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/luizfao/netpol-operator/internal/cluster"
)

// Limites por namespace. Sem eles, uma varredura de portas esgotaria a memória do operador.
const (
	maxConnections = 5000
	maxNames       = 2000
	maxIPs         = 10
	maxNamesByConn = 10
	maxCollections = 200
	// maxEntries limita conexões e nomes de todas as coletas juntas, para que caibam na memória
	// do pod e no volume, que é também o da auditoria.
	maxEntries = 100_000
	// maxLabels limita, em bytes, os labels guardados de um workload: um pod aceita centenas de KB.
	maxLabels = 4 << 10

	// MinDuration e MaxDuration limitam o tempo de uma coleta.
	MinDuration = 5 * time.Minute
	MaxDuration = 30 * 24 * time.Hour
)

var (
	// ErrNotFound: o namespace nunca teve uma coleta.
	ErrNotFound = errors.New("não há coleta neste namespace")
	// ErrInvalid acompanha pedidos que o usuário precisa corrigir.
	ErrInvalid = errors.New("pedido inválido")
)

// Direction é o sentido da conexão, visto do namespace observado.
type Direction string

// Sentidos possíveis.
const (
	Ingress Direction = "ingress"
	Egress  Direction = "egress"
)

// Workload é quem está em uma ponta: o dono do pod, um Service, um nó ou um IP.
type Workload struct {
	Kind      string `json:"kind,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

func (w Workload) key() string { return w.Kind + "/" + w.Namespace + "/" + w.Name }

// Connection é uma conversa observada. Conexões repetidas, de qualquer réplica, somam na mesma.
type Connection struct {
	Direction Direction       `json:"direction"`
	Local     Workload        `json:"local"`
	Peer      Workload        `json:"peer"`
	Protocol  corev1.Protocol `json:"protocol"`
	Port      int32           `json:"port"`
	// IPs do outro lado; só os primeiros, quando são muitos.
	IPs []string `json:"ips"`
	// MoreIPs diz que houve outros IPs além destes.
	MoreIPs bool `json:"moreIPs,omitempty"`
	// Names são os nomes DNS consultados pelo namespace que resolvem para esses IPs.
	Names     []string  `json:"names,omitempty"`
	Flows     int64     `json:"flows"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	// Answered: o servidor respondeu. Uma conexão TCP sem resposta foi recusada ou bloqueada.
	Answered bool `json:"answered"`
	// Guess existe enquanto não há prova de quem é o servidor.
	Guess *Guess `json:"guess,omitempty"`
}

func (c *Connection) id() string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%s|%s|%d", c.Direction, c.Local.key(), c.Peer.key(), c.Protocol, c.Port))
	return hex.EncodeToString(sum[:10])
}

// Target é o que se sabe de um workload para selecioná-lo em uma NetworkPolicy.
type Target struct {
	Labels map[string]string `json:"labels,omitempty"`
	// HostNetwork: usa a rede do nó, e podSelector não o alcança.
	HostNetwork bool `json:"hostNetwork,omitempty"`
	// Só para Services: porta do Service ("443/TCP") para a porta do pod, e os IPs dos
	// endpoints quando eles não são pods selecionáveis.
	Ports map[string]int32 `json:"ports,omitempty"`
	Addrs []string         `json:"addrs,omitempty"`
}

// Collection é a coleta de um namespace. É também o formato gravado em disco.
type Collection struct {
	Namespace string    `json:"namespace"`
	Active    bool      `json:"active"`
	StartedAt time.Time `json:"startedAt"`
	StartedBy string    `json:"startedBy"`
	EndsAt    time.Time `json:"endsAt"`
	StoppedAt time.Time `json:"stoppedAt,omitzero"`
	// Truncated: um limite foi atingido e parte do tráfego ficou de fora.
	Truncated   bool                   `json:"truncated,omitempty"`
	Connections map[string]*Connection `json:"connections"`
	Targets     map[string]*Target     `json:"targets"`
	// Names são os nomes DNS consultados e a última vez de cada um.
	Names map[string]time.Time `json:"names"`

	revision int64
	saved    int64
	// read é quando cada alvo foi lido. Não vai para o disco: os guardados de antes podem ter mudado.
	read map[string]time.Time
}

// Resolver é a parte de net.Resolver usada aqui.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Manager guarda as coletas. É um Runnable do manager do operador.
type Manager struct {
	// Dir é onde as coletas são gravadas; vazio mantém tudo só em memória.
	Dir string
	// Pods lê pods sem cache, um por vez; Reader lê Services e endpoints.
	Pods     client.Reader
	Reader   client.Reader
	Resolver Resolver
	Discover func(context.Context) (*cluster.Facts, error)

	now func() time.Time // trocado nos testes

	mu       sync.Mutex
	items    map[string]*Collection
	pending  map[string]lookup
	looked   map[string]time.Time // última consulta de cada nome DNS
	facts    *cluster.Facts
	factsAt  time.Time
	lastFlow time.Time
	// accepted e endpoints são as portas que se sabe serem de servidores (servers.go).
	accepted    map[string]bool
	endpoints   map[string]bool
	endpointsAt time.Time
}

func (m *Manager) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now().UTC().Truncate(time.Second)
}

// Persistent diz se as coletas sobrevivem ao reinício do operador.
func (m *Manager) Persistent() bool { return m.Dir != "" }

// LastFlow é quando a fonte entregou dados pela última vez, de qualquer namespace.
func (m *Manager) LastFlow() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastFlow
}

// Begin liga a coleta. Com reset, descarta o que havia; sem, continua de onde parou.
func (m *Manager) Begin(ns, user string, d time.Duration, reset bool) error {
	if len(validation.IsDNS1123Label(ns)) > 0 {
		return fmt.Errorf("%w: nome de namespace inválido", ErrInvalid)
	}
	if d < MinDuration || d > MaxDuration {
		return fmt.Errorf("%w: a coleta deve durar de 5 minutos a 30 dias", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.items[ns]
	if c == nil && len(m.items) >= maxCollections {
		return fmt.Errorf("%w: já há %d coletas guardadas; apague alguma antes", ErrInvalid, maxCollections)
	}
	now := m.clock()
	if c == nil || reset {
		rev := now.UnixNano()
		if c != nil {
			rev = max(rev, c.revision+1)
		}
		c = &Collection{Namespace: ns, revision: rev,
			Connections: map[string]*Connection{}, Targets: map[string]*Target{}, Names: map[string]time.Time{}}
		if m.items == nil {
			m.items = map[string]*Collection{}
		}
		m.items[ns] = c
	}
	c.Active, c.StartedAt, c.StartedBy, c.EndsAt, c.StoppedAt = true, now, user, now.Add(d), time.Time{}
	c.read = nil
	c.revision++
	return m.save(c)
}

// Stop encerra a coleta e mantém os dados.
func (m *Manager) Stop(ns string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.items[ns]
	if c == nil {
		return ErrNotFound
	}
	m.stop(c)
	return m.save(c)
}

func (m *Manager) stop(c *Collection) {
	if c.Active {
		c.Active, c.StoppedAt = false, m.clock()
		c.revision++
	}
}

// Delete apaga a coleta, da memória e do disco.
func (m *Manager) Delete(ns string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items[ns] == nil {
		return ErrNotFound
	}
	return m.remove(ns)
}

func (m *Manager) remove(ns string) error {
	if m.Dir != "" {
		if err := os.Remove(m.file(ns)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	delete(m.items, ns)
	return nil
}

// Discard apaga a coleta que começou antes de created, a criação do namespace: ela é de outro, que
// tinha o mesmo nome e talvez outros donos. Devolve se havia uma.
func (m *Manager) Discard(ns string, created time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.items[ns]; c == nil || !c.StartedAt.Before(created) {
		return false, nil
	}
	return true, m.remove(ns)
}

// Ingest recebe fluxos da fonte. Namespaces sem coleta ativa são descartados na hora.
func (m *Manager) Ingest(flows []Flow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	m.lastFlow = now
	for i := range flows {
		f := &flows[i]
		if f.DNSName != "" {
			// A resposta vai do servidor de DNS para quem perguntou.
			m.addName(f.Dst.Namespace, f.DNSName, now)
		}
		cl, srv, reply, sure := f.orient(func(e *Endpoint) bool { return m.serves(e.workload(), e.addr(), f.Protocol) })
		if srv.Port <= 0 {
			continue
		}
		from, to := m.active(cl, now), m.active(srv, now)
		if f.SynAck && !f.Syn && (from != nil || to != nil) {
			m.learn(cl, srv, f.Protocol)
		}
		if from != nil {
			m.record(from, Egress, cl, srv, f.Protocol, reply, sure, now)
		}
		if to != nil {
			m.record(to, Ingress, srv, cl, f.Protocol, reply, sure, now)
		}
	}
}

// active devolve a coleta em andamento do namespace do pod. Services não contam: o mesmo
// tráfego aparece de novo com o pod que o atendeu.
func (m *Manager) active(e *Endpoint, now time.Time) *Collection {
	if e.Kind != kindPod {
		return nil
	}
	if c := m.items[e.Namespace]; c != nil && c.Active && now.Before(c.EndsAt) {
		return c
	}
	return nil
}

// entries conta conexões e nomes de todas as coletas.
func (m *Manager) entries() int {
	n := 0
	for _, c := range m.items {
		n += len(c.Connections) + len(c.Names)
	}
	return n
}

func (m *Manager) addName(ns, name string, now time.Time) {
	c := m.items[ns]
	if c == nil || !c.Active || !now.Before(c.EndsAt) {
		return
	}
	name, ok := usableName(name)
	if !ok {
		return
	}
	if _, seen := c.Names[name]; !seen {
		if len(c.Names) >= maxNames || m.entries() >= maxEntries {
			c.Truncated = true
			return
		}
		c.revision++
	}
	c.Names[name] = now
}

func (m *Manager) record(c *Collection, dir Direction, local, peer *Endpoint, proto corev1.Protocol,
	reply, sure bool, now time.Time) {
	port := local.Port // a do servidor
	if dir == Egress {
		port = peer.Port
	}
	conn := &Connection{Direction: dir, Local: local.workload(), Peer: peer.workload(), Protocol: proto, Port: port,
		FirstSeen: now}
	if conn.Peer.byIP() {
		conn.Peer = peerByIP(peer.Kind, dir, peer.IP)
	}
	if !sure {
		conn.Guess = &Guess{}
	}
	id := conn.id()
	if have := c.Connections[id]; have != nil {
		conn = have
	} else {
		if len(c.Connections) >= maxConnections || m.entries() >= maxEntries {
			if !c.Truncated {
				c.Truncated = true
				c.revision++
			}
			return
		}
		c.Connections[id] = conn
	}
	if peer.IP.IsValid() {
		conn.addIP(peer.IP.String())
	}
	if sure {
		conn.Guess = nil
	} else if conn.Guess != nil {
		conn.Guess = &Guess{Local: local.addr(), Peer: peer.addr(), Forward: conn.Guess.Forward || !reply}
	}
	conn.Flows++
	conn.LastSeen = now
	conn.Answered = conn.Answered || reply
	c.revision++
	m.want(c, conn.Local, local)
	m.want(c, conn.Peer, peer)
}

// Snapshot devolve uma cópia da coleta. Se a revisão ainda for a que o chamador tem, devolve nil.
func (m *Manager) Snapshot(ns string, have int64) (*Collection, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.items[ns]
	if c == nil {
		return nil, 0, ErrNotFound
	}
	if have == c.revision {
		return nil, have, nil
	}
	return c.clone(), c.revision, nil
}

func (c *Collection) clone() *Collection {
	out := *c
	out.Connections = make(map[string]*Connection, len(c.Connections))
	for k, v := range c.Connections {
		dup := *v
		dup.IPs, dup.Names = slices.Clone(v.IPs), slices.Clone(v.Names)
		out.Connections[k] = &dup
	}
	out.Targets = maps.Clone(c.Targets) // um Target nunca é alterado depois de gravado
	out.Names = maps.Clone(c.Names)
	return &out
}

// Summary é a situação de uma coleta, sem as conexões.
type Summary struct {
	Namespace   string    `json:"namespace"`
	Active      bool      `json:"active"`
	StartedAt   time.Time `json:"startedAt"`
	StartedBy   string    `json:"startedBy"`
	EndsAt      time.Time `json:"endsAt"`
	StoppedAt   time.Time `json:"stoppedAt,omitzero"`
	Connections int       `json:"connections"`
	Truncated   bool      `json:"truncated,omitempty"`
}

// Summary resume a coleta.
func (c *Collection) Summary() Summary {
	return Summary{c.Namespace, c.Active, c.StartedAt, c.StartedBy, c.EndsAt, c.StoppedAt, len(c.Connections), c.Truncated}
}

// List resume todas as coletas, em ordem de namespace.
func (m *Manager) List() []Summary {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Summary, 0, len(m.items))
	for _, c := range m.items {
		out = append(out, c.Summary())
	}
	slices.SortFunc(out, func(a, b Summary) int { return cmp.Compare(a.Namespace, b.Namespace) })
	return out
}

// ---------------------------------------------------------------- disco

func (m *Manager) file(ns string) string { return filepath.Join(m.Dir, ns+".json") }

// save grava em um arquivo ao lado e troca, para uma queda no meio não corromper a coleta.
func (m *Manager) save(c *Collection) error {
	if m.Dir == "" || c.saved == c.revision {
		return nil
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(m.Dir, ".tmp-") // criado com permissão 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), m.file(c.Namespace)); err != nil {
		return err
	}
	c.saved = c.revision
	return nil
}

// Load lê as coletas gravadas. Um arquivo ilegível é ignorado com aviso, para não impedir o
// operador de subir.
func (m *Manager) Load(ctx context.Context) error {
	if m.Dir == "" {
		return nil
	}
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return err
	}
	files, err := os.ReadDir(m.Dir)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[string]*Collection{}
	}
	for _, f := range files {
		ns, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !f.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(m.file(ns))
		c := &Collection{}
		if err == nil {
			err = json.Unmarshal(data, c)
		}
		if err == nil && (c.Namespace != ns || c.Connections == nil || c.Targets == nil || c.Names == nil) {
			err = errors.New("conteúdo inesperado")
		}
		if err != nil {
			logf.FromContext(ctx).WithName("discovery").Error(err, "coleta gravada ignorada", "arquivo", f.Name())
			continue
		}
		c.revision = m.clock().UnixNano()
		c.saved = c.revision
		m.items[ns] = c
	}
	return nil
}
