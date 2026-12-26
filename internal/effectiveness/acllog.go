// Package effectiveness mede o efeito das NetworkPolicies: quanto do cluster elas protegem e
// o que bloquearam, segundo o log do OVN-Kubernetes.
package effectiveness

import (
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Direction é o sentido da conexão, visto do namespace da policy.
type Direction string

const (
	// Ingress entra no namespace.
	Ingress Direction = "Ingress"
	// Egress sai dele.
	Egress Direction = "Egress"
)

// Record é uma linha do log de ACLs do OVN.
type Record struct {
	Time time.Time
	// Namespace é o da policy. Quando Cropped é verdadeiro, é só o começo do nome.
	Namespace string
	Cropped   bool
	// Policy é vazio no bloqueio padrão, que vale quando nenhuma policy libera a conexão.
	Policy string
	// Firewall indica uma regra de EgressFirewall, e não uma NetworkPolicy.
	Firewall  bool
	Direction Direction
	Allowed   bool
	Protocol  string
	Src, Dst  netip.Addr
	Port      int32
}

const (
	aclMarker = "|acl_log("
	// aclNameLimit é o tamanho em que o OVN corta o nome da regra.
	aclNameLimit = 63
)

// parseRecord lê uma linha como
//
//	2023-11-02T16:28:54.139Z|00004|acl_log(ovn_pinctrl0)|INFO|name="NP:loja:Ingress", verdict=drop, severity=alert, direction=to-lport: tcp,…,nw_src=10.131.0.39,nw_dst=10.129.2.35,…,tp_src=58496,tp_dst=8080,tcp_flags=syn
//
// ok é falso para o que não é um registro de NetworkPolicy ou EgressFirewall.
func parseRecord(line string) (r Record, ok bool) {
	stamp, _, _ := strings.Cut(line, "|")
	_, rest, found := strings.Cut(line, aclMarker)
	if !found {
		return r, false
	}
	var err error
	if r.Time, err = time.Parse(time.RFC3339Nano, stamp); err != nil {
		return r, false
	}
	_, rest, found = strings.Cut(rest, `name="`)
	if !found {
		return r, false
	}
	name, rest, found := strings.Cut(rest, `"`)
	if !found {
		return r, false
	}
	head, flow, found := strings.Cut(rest, ": ")
	if !found {
		return r, false
	}
	for part := range strings.SplitSeq(head, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "verdict":
			switch v {
			case "allow":
				r.Allowed = true
			case "drop", "reject":
			default:
				return r, false
			}
		case "direction":
			r.Direction = Egress
			if v == "to-lport" {
				r.Direction = Ingress
			}
		}
	}
	if !r.parseName(name) || r.Direction == "" {
		return r, false
	}
	return r, r.parseFlow(flow)
}

// parseName separa "NP:namespace:Ingress", "NP:namespace:policy:Ingress:0" e "EF:namespace:10".
func (r *Record) parseName(name string) bool {
	kind, rest, _ := strings.Cut(name, ":")
	r.Firewall = kind == "EF"
	if kind != "NP" && !r.Firewall {
		return false
	}
	ns, rest, complete := strings.Cut(rest, ":")
	r.Namespace, r.Cropped = ns, !complete
	if ns == "" || r.Cropped && len(name) < aclNameLimit {
		return false
	}
	// Nomes do Kubernetes só têm minúsculas, então "Ingress" nunca é o nome de uma policy.
	if policy, _, _ := strings.Cut(rest, ":"); !r.Firewall && policy != string(Ingress) && policy != string(Egress) {
		r.Policy = policy
		// O bloqueio padrão de um namespace de nome longo também chega cortado ("Ingr").
		if len(name) >= aclNameLimit && !strings.Contains(rest, ":") && policy != strings.ToLower(policy) {
			r.Policy = ""
		}
	}
	return true
}

func (r *Record) parseFlow(flow string) bool {
	proto, rest, _ := strings.Cut(flow, ",")
	proto = strings.TrimSuffix(strings.TrimSpace(proto), "6") // tcp6, udp6
	switch proto {
	case "tcp", "udp", "sctp", "icmp":
		r.Protocol = strings.ToUpper(proto)
	default:
		return false
	}
	for part := range strings.SplitSeq(rest, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "nw_src", "ipv6_src":
			r.Src, _ = netip.ParseAddr(v)
		case "nw_dst", "ipv6_dst":
			r.Dst, _ = netip.ParseAddr(v)
		case "tp_dst":
			n, err := strconv.ParseUint(v, 10, 16)
			if err != nil {
				return false
			}
			r.Port = int32(n)
		}
	}
	return r.Src.IsValid() && r.Dst.IsValid()
}

// ends devolve o pod do namespace da policy e a outra ponta.
func (r *Record) ends() (local, peer netip.Addr) {
	if r.Direction == Ingress {
		return r.Dst, r.Src
	}
	return r.Src, r.Dst
}
