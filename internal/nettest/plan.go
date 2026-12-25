package nettest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/cluster"
)

const (
	// Egress e Ingress são as direções de TestCheck.
	Egress  = "Egress"
	Ingress = "Ingress"

	// Em clusters grandes, uma amostra dos nós e dos pods basta: a regra é a mesma para todos.
	maxNodes = 5
	maxApps  = 5
	maxPorts = 2
)

// Planner escolhe as conexões e calcula o que as policies definem para cada uma.
type Planner struct {
	// Reader não deve usar cache: os pods do cluster não cabem na memória do operador.
	Reader   client.Reader
	Resolver cluster.Resolver
	Discover func(context.Context) (*cluster.Facts, error)
}

type plan struct {
	Planner
	ctx     context.Context
	checks  []v1alpha1.TestCheck
	pods    map[string]*Pod // namespace -> dados do namespace, sem labels de pod
	svcs    []corev1.Service
	test    Endpoint // pod que escuta no namespace testado
	control Endpoint // pod que escuta no namespace de controle
}

// Plan recebe os dois pods que já estão escutando e devolve as conexões a testar.
func (p Planner) Plan(ctx context.Context, t *v1alpha1.NetworkPolicyTest, test, control *corev1.Pod) ([]v1alpha1.TestCheck, error) {
	pl := &plan{Planner: p, ctx: ctx, pods: map[string]*Pod{}}
	var err error
	if pl.test, err = pl.pod(test, ServerPort); err != nil {
		return nil, err
	}
	if pl.control, err = pl.pod(control, ServerPort); err != nil {
		return nil, err
	}
	var svcs corev1.ServiceList
	if err := p.Reader.List(ctx, &svcs); err != nil {
		return nil, err
	}
	pl.svcs = svcs.Items
	facts, err := p.Discover(ctx)
	if err != nil {
		return nil, fmt.Errorf("descobrindo o cluster: %w", err)
	}
	for _, step := range []func(*cluster.Facts) error{pl.platform, pl.nodes, pl.lateral, pl.apps} {
		if err := step(facts); err != nil {
			return nil, err
		}
	}
	for _, d := range t.Spec.Destinations {
		if err := pl.custom(d); err != nil {
			return nil, err
		}
	}
	return pl.checks, nil
}

func (p *plan) platform(f *cluster.Facts) error {
	for _, dns := range []client.ObjectKey{{Namespace: "openshift-dns", Name: "dns-default"}, {Namespace: "kube-system", Name: "kube-dns"}} {
		i := slices.IndexFunc(p.svcs, func(s corev1.Service) bool { return s.Namespace == dns.Namespace && s.Name == dns.Name })
		if i < 0 {
			continue
		}
		for _, proto := range []corev1.Protocol{corev1.ProtocolUDP, corev1.ProtocolTCP} {
			if err := p.egress("DNS do cluster", p.svcs[i].Spec.ClusterIP, 53, proto); err != nil {
				return err
			}
		}
		break
	}
	i := slices.IndexFunc(p.svcs, func(s corev1.Service) bool { return s.Namespace == "default" && s.Name == "kubernetes" })
	if i >= 0 {
		if err := p.egress("API pelo Service kubernetes", p.svcs[i].Spec.ClusterIP, 443, corev1.ProtocolTCP); err != nil {
			return err
		}
	}
	for _, ip := range unique(f.APIVIPs, f.APIResolved, limit(f.APIEndpoints, maxNodes)) {
		if err := p.egress("API do cluster", ip, f.APIPort, corev1.ProtocolTCP); err != nil {
			return err
		}
	}
	for _, ip := range unique(f.IngressVIPs, f.AppsResolved) {
		if err := p.egress("Rotas do cluster", ip, 443, corev1.ProtocolTCP); err != nil {
			return err
		}
	}
	return nil
}

func (p *plan) nodes(f *cluster.Facts) error {
	for _, n := range limit(f.Nodes, maxNodes) {
		i := slices.IndexFunc(n.IPs, isIPv4)
		if i < 0 {
			continue
		}
		for _, svc := range []struct {
			name string
			port int32
		}{{"SSH", 22}, {"Kubelet", 10250}} {
			if err := p.egress(svc.name+" do nó "+n.Name, n.IPs[i], svc.port, corev1.ProtocolTCP); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *plan) lateral(*cluster.Facts) error {
	p.add(Egress, p.test, "Outro namespace ("+p.control.Pod.Namespace+")", p.control)
	p.add(Ingress, p.control, "Pod de teste, vindo de outro namespace", p.test)
	p.add(Ingress, p.test, "Pod de teste, vindo do mesmo namespace", p.test)
	return nil
}

// apps testa a entrada nos pods reais da aplicação, um por conjunto de labels.
func (p *plan) apps(*cluster.Facts) error {
	var list corev1.PodList
	if err := p.Reader.List(p.ctx, &list, client.InNamespace(p.test.Pod.Namespace), client.MatchingFields{"status.phase": string(corev1.PodRunning)}); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i := range list.Items {
		pod := &list.Items[i]
		l := maps.Clone(pod.Labels)
		for _, k := range []string{"pod-template-hash", "controller-revision-hash", "statefulset.kubernetes.io/pod-name", "apps.kubernetes.io/pod-index", "deployment"} {
			delete(l, k)
		}
		key := labels.Set(l).String()
		if pod.Labels[LabelTest] != "" || pod.Spec.HostNetwork || !isIPv4(pod.Status.PodIP) || seen[key] || len(seen) == maxApps {
			continue
		}
		seen[key] = true
		ports := 0
		for _, c := range pod.Spec.Containers {
			for _, port := range c.Ports {
				if port.Protocol != "" && port.Protocol != corev1.ProtocolTCP || ports == maxPorts {
					continue
				}
				ports++
				dst, err := p.pod(pod, port.ContainerPort)
				if err != nil {
					return err
				}
				p.add(Ingress, p.control, "Pod "+pod.Name+", vindo de outro namespace", dst)
				p.add(Ingress, p.test, "Pod "+pod.Name+", vindo do mesmo namespace", dst)
			}
		}
	}
	return nil
}

func (p *plan) custom(d v1alpha1.TestDestination) error {
	name := d.Host + ":" + strconv.Itoa(int(d.Port))
	if _, err := netip.ParseAddr(d.Host); err == nil {
		return p.egress("Destino escolhido", d.Host, d.Port, corev1.ProtocolTCP)
	}
	addrs, err := p.Resolver.LookupNetIP(p.ctx, "ip4", d.Host)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			p.checks = append(p.checks, v1alpha1.TestCheck{Direction: Egress, Source: p.test.Pod.Namespace, Description: name,
				Protocol: string(corev1.ProtocolTCP), Result: v1alpha1.ResultInconclusive, Message: "o nome não resolve no DNS do cluster"})
			return nil
		}
		return err
	}
	if len(addrs) == 0 {
		return nil
	}
	return p.egress(name, addrs[0].Unmap().String(), d.Port, corev1.ProtocolTCP)
}

// egress acrescenta uma saída para um IP que pode ser de um Service. O OVN-Kubernetes avalia
// a policy depois de traduzir o Service, então o cálculo usa os endpoints dele.
func (p *plan) egress(desc, ip string, port int32, proto corev1.Protocol) error {
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() {
		return nil // só IPv4, como nas regras calculadas
	}
	ends, err := p.behind(addr, port, proto)
	if err != nil {
		return err
	}
	c := v1alpha1.TestCheck{Direction: Egress, Source: p.test.Pod.Namespace, Description: desc,
		Protocol: string(proto), Address: netip.AddrPortFrom(addr, uint16(port)).String()} //nolint:gosec // G115: a API só aceita portas de 1 a 65535
	for i, e := range ends {
		access, why := verdict(p.test, e, proto)
		if i > 0 && access != c.Expected {
			c.Expected, c.Reason = "", "as policies liberam só parte dos endpoints deste Service"
			break
		}
		c.Expected, c.Reason = access, why
	}
	if len(ends) == 0 {
		c.Reason = "o Service não tem endpoints"
	}
	p.checks = append(p.checks, c)
	return nil
}

func (p *plan) add(dir string, from Endpoint, desc string, to Endpoint) {
	access, why := verdict(from, to, corev1.ProtocolTCP)
	p.checks = append(p.checks, v1alpha1.TestCheck{Direction: dir, Source: from.Pod.Namespace, Description: desc,
		Protocol: string(corev1.ProtocolTCP), Address: netip.AddrPortFrom(to.IP, uint16(to.Port)).String(), Expected: access, Reason: why}) //nolint:gosec // G115: idem
}

func verdict(from, to Endpoint, proto corev1.Protocol) (v1alpha1.Access, string) {
	ok, why := Evaluate(from, to, proto)
	if ok {
		return v1alpha1.AccessAllowed, why
	}
	return v1alpha1.AccessBlocked, why
}

// behind devolve os endpoints reais de um IP:porta.
func (p *plan) behind(ip netip.Addr, port int32, proto corev1.Protocol) ([]Endpoint, error) {
	for i := range p.svcs {
		s := &p.svcs[i]
		ips := slices.Concat(s.Spec.ClusterIPs, []string{s.Spec.ClusterIP}, s.Spec.ExternalIPs)
		for _, lb := range s.Status.LoadBalancer.Ingress {
			ips = append(ips, lb.IP)
		}
		if !slices.Contains(ips, ip.String()) {
			continue
		}
		for _, sp := range s.Spec.Ports {
			if sp.Port == port && cmp.Or(sp.Protocol, corev1.ProtocolTCP) == proto {
				return p.endpoints(s, sp.Name)
			}
		}
	}
	e, err := p.podByIP(ip.String(), port)
	if err != nil {
		return nil, err
	}
	e.IP = ip
	return []Endpoint{e}, nil
}

func (p *plan) endpoints(s *corev1.Service, portName string) ([]Endpoint, error) {
	var l discoveryv1.EndpointSliceList
	if err := p.Reader.List(p.ctx, &l, client.InNamespace(s.Namespace), client.MatchingLabels{discoveryv1.LabelServiceName: s.Name}); err != nil {
		return nil, err
	}
	var out []Endpoint
	for _, slice := range l.Items {
		for _, sp := range slice.Ports {
			if sp.Port == nil || sp.Name != nil && *sp.Name != portName {
				continue
			}
			for _, ep := range slice.Endpoints {
				if len(out) == maxNodes { // amostra: um Service pode ter centenas de pods iguais
					return out, nil
				}
				if len(ep.Addresses) == 0 || !isIPv4(ep.Addresses[0]) || ep.Conditions.Ready != nil && !*ep.Conditions.Ready {
					continue
				}
				e := Endpoint{IP: netip.MustParseAddr(ep.Addresses[0]), Port: *sp.Port}
				if ep.TargetRef != nil && ep.TargetRef.Kind == "Pod" {
					var pod corev1.Pod
					err := p.Reader.Get(p.ctx, client.ObjectKey{Namespace: ep.TargetRef.Namespace, Name: ep.TargetRef.Name}, &pod)
					if apierrors.IsNotFound(err) {
						continue
					}
					if err != nil {
						return nil, err
					}
					if e, err = p.pod(&pod, *sp.Port); err != nil {
						return nil, err
					}
				}
				out = append(out, e)
			}
		}
	}
	return out, nil
}

func (p *plan) podByIP(ip string, port int32) (Endpoint, error) {
	var l corev1.PodList
	if err := p.Reader.List(p.ctx, &l, client.MatchingFields{"status.podIP": ip}); err != nil {
		return Endpoint{}, err
	}
	for i := range l.Items {
		if l.Items[i].Status.Phase == corev1.PodRunning {
			return p.pod(&l.Items[i], port)
		}
	}
	return Endpoint{Port: port}, nil
}

func (p *plan) pod(pod *corev1.Pod, port int32) (Endpoint, error) {
	ip, err := netip.ParseAddr(pod.Status.PodIP)
	if err != nil {
		return Endpoint{}, fmt.Errorf("pod %s/%s sem IP: %w", pod.Namespace, pod.Name, err)
	}
	e := Endpoint{IP: ip, Port: port}
	if pod.Spec.HostNetwork {
		return e, nil
	}
	base := p.pods[pod.Namespace]
	if base == nil {
		var ns corev1.Namespace
		if err := p.Reader.Get(p.ctx, client.ObjectKey{Name: pod.Namespace}, &ns); err != nil {
			return e, err
		}
		var np networkingv1.NetworkPolicyList
		if err := p.Reader.List(p.ctx, &np, client.InNamespace(pod.Namespace)); err != nil {
			return e, err
		}
		base = &Pod{Namespace: pod.Namespace, NamespaceLabels: ns.Labels, Policies: np.Items}
		p.pods[pod.Namespace] = base
	}
	full := *base
	full.Labels = pod.Labels
	for _, c := range pod.Spec.Containers {
		full.Ports = append(full.Ports, c.Ports...)
	}
	e.Pod = &full
	return e, nil
}

// Targets monta o argumento --targets das conexões de uma origem.
func Targets(checks []v1alpha1.TestCheck) string {
	out := make([]string, 0, len(checks))
	for _, c := range checks {
		out = append(out, c.Protocol+"/"+c.Address)
	}
	return strings.Join(out, ",")
}

// Judge preenche o resultado. direct vem do pod no lugar de origem; control, do namespace de
// controle, e é 0 quando a conexão não tem controle.
func Judge(c *v1alpha1.TestCheck, direct, control byte) {
	c.Actual = access(direct)
	if control != 0 {
		c.Control = access(control)
	}
	blocked := v1alpha1.AccessBlocked
	switch {
	case c.Expected == "":
		c.Result, c.Message = v1alpha1.ResultInconclusive, c.Reason
	case c.Actual == blocked && c.Control == blocked:
		// Pode ser firewall, serviço desligado ou outra camada: as policies não explicam.
		c.Result, c.Message = v1alpha1.ResultInconclusive, "o destino também não responde fora deste namespace"
	case c.Actual == c.Expected:
		c.Result = v1alpha1.ResultPass
	case c.Actual == blocked:
		c.Result, c.Message = v1alpha1.ResultFail, "as policies liberam, mas a conexão não passou; verifique outras camadas, como AdminNetworkPolicy e EgressFirewall"
	default:
		c.Result, c.Message = v1alpha1.ResultFail, "as policies bloqueiam, mas a conexão passou"
	}
	if direct == refused && c.Result != v1alpha1.ResultInconclusive {
		c.Message = strings.TrimPrefix(c.Message+"; o destino recusou a conexão, ou seja, o tráfego chegou a ele", "; ")
	}
}

func access(b byte) v1alpha1.Access {
	if b == answered || b == refused {
		return v1alpha1.AccessAllowed
	}
	return v1alpha1.AccessBlocked
}

func isIPv4(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Is4()
}

func limit[T any](l []T, n int) []T { return l[:min(len(l), n)] }

func unique(lists ...[]string) []string {
	l := slices.Concat(lists...)
	slices.Sort(l)
	return slices.Compact(l)
}
