package discovery

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	serversEvery = 30 * time.Second
	// maxServers limita as portas aprendidas; ao encher, o aprendizado recomeça.
	maxServers = 20_000
)

// Guess acompanha uma conexão cujo sentido foi deduzido só das portas, sem prova: ela já estava aberta
// quando a coleta começou, e as duas portas podem ser de cliente. Guarda o último par visto, para
// corrigir a conexão quando uma prova aparecer.
type Guess struct {
	Local netip.AddrPort `json:"local"`
	Peer  netip.AddrPort `json:"peer"`
	// Forward: houve tráfego do suposto cliente para o suposto servidor. Se o sentido for o outro, é
	// ele que prova a resposta.
	Forward bool `json:"forward,omitempty"`
}

func (e *Endpoint) addr() netip.AddrPort {
	return netip.AddrPortFrom(e.IP, uint16(e.Port)) //nolint:gosec // G115: flowOf só aceita portas de 1 a 65535
}

// byIP diz se o IP é a única identidade de quem está na ponta.
func (w Workload) byIP() bool { return w.Kind == "" || w.Kind == kindNode }

func serverKey(w Workload, at netip.AddrPort, proto corev1.Protocol) string {
	if w.byIP() {
		return fmt.Sprintf("%s/%s", at, proto)
	}
	return fmt.Sprintf("%s:%d/%s", w.key(), at.Port(), proto)
}

// endpointKey leva o namespace do pod: um EndpointSlice só vale para os pods do próprio namespace.
// Sem isso, quem edita um namespace influenciaria a coleta de outro.
func endpointKey(ns string, at netip.AddrPort, proto corev1.Protocol) string {
	return fmt.Sprintf("%s|%s/%s", ns, at, proto)
}

// serves diz se há prova de que a porta é de um servidor: ela aceitou uma conexão durante a coleta
// ou é o destino de um Service.
func (m *Manager) serves(w Workload, at netip.AddrPort, proto corev1.Protocol) bool {
	return m.accepted[serverKey(w, at, proto)] ||
		!w.byIP() && w.Kind != kindService && m.endpoints[endpointKey(w.Namespace, at, proto)]
}

// learn guarda uma porta que aceitou uma conexão. De fora dos pods, só interessa a que a comparação
// de portas não acertaria.
func (m *Manager) learn(cl, srv *Endpoint, proto corev1.Protocol) {
	w := srv.workload()
	if w.byIP() && clearPorts(srv.Port, cl.Port) {
		return
	}
	if m.accepted == nil || len(m.accepted) >= maxServers {
		m.accepted = map[string]bool{}
	}
	m.accepted[serverKey(w, srv.addr(), proto)] = true
}

// refreshServers relê os endpoints dos Services e corrige as conexões de sentido incerto.
func (m *Manager) refreshServers(ctx context.Context) error {
	m.mu.Lock()
	fresh := m.clock().Before(m.endpointsAt.Add(serversEvery))
	if !fresh {
		m.endpointsAt = m.clock() // também depois de uma falha, para não insistir a cada ciclo
	}
	m.mu.Unlock()
	var found map[string]bool
	if !fresh {
		var list discoveryv1.EndpointSliceList
		// Os objetos do cache não são alterados aqui, então não é preciso copiá-los.
		if err := m.Reader.List(ctx, &list, client.UnsafeDisableDeepCopy); err != nil {
			return err
		}
		found = map[string]bool{}
		for i := range list.Items {
			addEndpoints(found, &list.Items[i])
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if found != nil {
		m.endpoints = found
	}
	for _, c := range m.items {
		m.settle(c)
	}
	return nil
}

func addEndpoints(to map[string]bool, s *discoveryv1.EndpointSlice) {
	for _, ep := range s.Endpoints {
		if ep.TargetRef == nil || ep.TargetRef.Kind != kindPod {
			continue
		}
		for _, a := range ep.Addresses {
			ip, err := netip.ParseAddr(a)
			if err != nil {
				continue
			}
			for _, p := range s.Ports {
				if p.Port != nil && *p.Port > 0 && *p.Port <= 65535 {
					proto := corev1.ProtocolTCP
					if p.Protocol != nil {
						proto = *p.Protocol
					}
					to[endpointKey(s.Namespace, netip.AddrPortFrom(ip.Unmap(), uint16(*p.Port)), proto)] = true //nolint:gosec // G115: conferido acima
				}
			}
		}
	}
}

// settle confirma ou inverte as conexões de sentido incerto para as quais já há prova.
func (m *Manager) settle(c *Collection) {
	var wrong []string
	for id, conn := range c.Connections {
		if conn.Guess == nil {
			continue
		}
		local, peer := m.serves(conn.Local, conn.Guess.Local, conn.Protocol), m.serves(conn.Peer, conn.Guess.Peer, conn.Protocol)
		if local == peer {
			continue // sem prova, ou prova dos dois lados
		}
		if local == (conn.Direction == Ingress) {
			conn.Guess = nil
			c.revision++
		} else {
			wrong = append(wrong, id)
		}
	}
	for _, id := range wrong {
		conn := c.Connections[id]
		delete(c.Connections, id)
		conn.invert()
		c.revision++
		have := c.Connections[conn.id()]
		if have == nil {
			c.Connections[conn.id()] = conn
			continue
		}
		have.Guess = nil
		have.Flows += conn.Flows
		have.Answered = have.Answered || conn.Answered
		have.MoreIPs = have.MoreIPs || conn.MoreIPs
		for _, ip := range conn.IPs {
			have.addIP(ip)
		}
		if conn.FirstSeen.Before(have.FirstSeen) {
			have.FirstSeen = conn.FirstSeen
		}
		if conn.LastSeen.After(have.LastSeen) {
			have.LastSeen = conn.LastSeen
		}
	}
}

// invert troca quem é o cliente e quem é o servidor.
func (c *Connection) invert() {
	g := c.Guess
	if c.Direction == Ingress {
		c.Direction, c.Port = Egress, int32(g.Peer.Port())
	} else {
		c.Direction, c.Port = Ingress, int32(g.Local.Port())
	}
	if c.Peer.byIP() {
		c.Peer = peerByIP(c.Peer.Kind, c.Direction, g.Peer.Addr())
		c.IPs, c.MoreIPs = []string{g.Peer.Addr().String()}, false
	}
	c.Answered, c.Guess, c.Names = g.Forward, nil, nil
}

// peerByIP identifica o outro lado que só tem IP. As sondas do kubelet chegam de todos os nós; uma
// linha basta.
func peerByIP(kind string, dir Direction, ip netip.Addr) Workload {
	if kind == kindNode && dir == Ingress {
		return Workload{Kind: kindNode, Name: "nós do cluster"}
	}
	return Workload{Kind: kind, Name: ip.String()}
}

func (c *Connection) addIP(ip string) {
	c.IPs, _ = addCapped(c.IPs, ip, maxIPs)
	c.MoreIPs = c.MoreIPs || !slices.Contains(c.IPs, ip)
}
