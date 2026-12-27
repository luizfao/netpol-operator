// Package cluster descobre as redes e os IPs do cluster e calcula as regras de saída que
// dependem deles. É a versão em Go do descobre_ips.sh (luizfao/eap-hardening).
package cluster

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

// +kubebuilder:rbac:groups="",resources=nodes,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=configmaps,resourceNames=cluster-config-v1,verbs=get
// +kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;list;watch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=servicecidrs,verbs=list
// +kubebuilder:rbac:groups=config.openshift.io,resources=networks;infrastructures;ingresses,resourceNames=cluster,verbs=get
// +kubebuilder:rbac:groups=operator.openshift.io,resources=ingresscontrollers,resourceNames=default,verbs=get

// LabelIngressGroup marca os namespaces do router no OpenShift.
const LabelIngressGroup = "policy-group.network.openshift.io/ingress"

// Node é um nó e seus IPs internos.
type Node struct {
	Name string   `json:"name"`
	IPs  []string `json:"ips"`
	// ExternalIPs são os IPs públicos, comuns em nuvem. Só servem para bloquear a saída até o nó.
	ExternalIPs []string `json:"externalIPs,omitempty"`
	Roles       []string `json:"roles"`
}

// Facts são os valores descobertos. Só IPv4 entra nas regras calculadas.
type Facts struct {
	OpenShift       bool     `json:"openshift"`
	NetworkType     string   `json:"networkType,omitempty"`
	PodNetworks     []string `json:"podNetworks"`
	ServiceNetworks []string `json:"serviceNetworks"`
	MachineNetworks []string `json:"machineNetworks"`
	Nodes           []Node   `json:"nodes"`
	APIVIPs         []string `json:"apiVIPs"`
	IngressVIPs     []string `json:"ingressVIPs"`
	APIEndpoints    []string `json:"apiEndpoints"`
	APIPort         int32    `json:"apiPort"`
	// Portas da API que ExternalNetworks nunca libera, em nenhum IP: o endereço público dela pode
	// não ser visível de dentro do cluster.
	APIBlockedPorts []int32 `json:"apiBlockedPorts"`
	// IPs a que os nomes da API e das rotas resolvem no DNS do cluster.
	APIResolved   []string `json:"apiResolved"`
	AppsResolved  []string `json:"appsResolved"`
	AppsDomain    string   `json:"appsDomain,omitempty"`
	RouterPublish string   `json:"routerPublish,omitempty"`
	Warnings      []string `json:"warnings"`
}

// Resolver é a parte de net.Resolver usada aqui.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Discoverer lê o cluster. Reader não deve usar cache para objetos avulsos (ConfigMap):
// use o APIReader do manager.
type Discoverer struct {
	Reader   client.Reader
	Resolver Resolver
}

func missing(err error) bool { return meta.IsNoMatchError(err) || apierrors.IsNotFound(err) }

func (d Discoverer) config(ctx context.Context, kind string) (map[string]any, error) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: "config.openshift.io", Version: "v1", Kind: kind})
	if err := d.Reader.Get(ctx, client.ObjectKey{Name: "cluster"}, u); err != nil {
		if missing(err) {
			return nil, nil
		}
		return nil, err
	}
	return u.Object, nil
}

// Discover coleta os valores. O que a plataforma não tem vira aviso; falha de leitura ou de
// DNS vira erro, para que ninguém calcule uma regra com dados pela metade.
func (d Discoverer) Discover(ctx context.Context) (*Facts, error) {
	f := &Facts{
		PodNetworks: []string{}, ServiceNetworks: []string{}, MachineNetworks: []string{}, Nodes: []Node{},
		APIVIPs: []string{}, IngressVIPs: []string{}, APIEndpoints: []string{}, APIResolved: []string{},
		AppsResolved: []string{}, APIBlockedPorts: []int32{}, Warnings: []string{},
	}
	var nodes corev1.NodeList
	if err := d.Reader.List(ctx, &nodes); err != nil {
		return nil, err
	}
	for _, n := range nodes.Items {
		node := Node{Name: n.Name, IPs: []string{}, Roles: []string{}}
		for _, a := range n.Status.Addresses {
			switch a.Type {
			case corev1.NodeInternalIP:
				node.IPs = append(node.IPs, a.Address)
			case corev1.NodeExternalIP:
				node.ExternalIPs = append(node.ExternalIPs, a.Address)
			}
		}
		for l := range n.Labels {
			if role, ok := strings.CutPrefix(l, "node-role.kubernetes.io/"); ok && role != "" {
				node.Roles = append(node.Roles, role)
			}
		}
		slices.Sort(node.IPs)
		slices.Sort(node.ExternalIPs)
		slices.Sort(node.Roles)
		f.Nodes = append(f.Nodes, node)
	}
	slices.SortFunc(f.Nodes, func(a, b Node) int { return strings.Compare(a.Name, b.Name) })

	if err := d.networks(ctx, nodes.Items, f); err != nil {
		return nil, err
	}
	if err := d.infrastructure(ctx, f); err != nil {
		return nil, err
	}
	if err := d.apiEndpoints(ctx, f); err != nil {
		return nil, err
	}
	f.blockAPIPort(f.APIPort)
	for _, l := range []*[]string{&f.PodNetworks, &f.ServiceNetworks, &f.MachineNetworks, &f.APIVIPs, &f.IngressVIPs, &f.APIEndpoints} {
		if *l == nil {
			*l = []string{}
		}
		slices.Sort(*l)
		*l = slices.Compact(*l)
	}
	if len(f.PodNetworks) == 0 {
		f.Warnings = append(f.Warnings, "rede de pods não encontrada: a regra ExternalNetworks não pode ser calculada")
	}
	if len(f.MachineNetworks) == 0 {
		f.Warnings = append(f.Warnings, "rede dos nós (machineNetwork) não encontrada: ExternalNetworks bloqueia os IPs dos nós um a um")
	}
	return f, nil
}

func (d Discoverer) networks(ctx context.Context, nodes []corev1.Node, f *Facts) error {
	network, err := d.config(ctx, "Network")
	if err != nil {
		return err
	}
	if network != nil {
		f.OpenShift = true
		f.NetworkType, _, _ = unstructured.NestedString(network, "status", "networkType")
		// Durante uma migração de rede, status e spec diferem; valem as duas.
		for _, part := range []string{"status", "spec"} {
			l, _, _ := unstructured.NestedSlice(network, part, "clusterNetwork")
			for _, e := range l {
				if m, ok := e.(map[string]any); ok {
					if cidr, _ := m["cidr"].(string); cidr != "" {
						f.PodNetworks = append(f.PodNetworks, cidr)
					}
				}
			}
			svc, _, _ := unstructured.NestedStringSlice(network, part, "serviceNetwork")
			f.ServiceNetworks = append(f.ServiceNetworks, svc...)
		}
	}
	if len(f.PodNetworks) == 0 {
		for _, n := range nodes {
			f.PodNetworks = append(f.PodNetworks, n.Spec.PodCIDRs...)
		}
	}
	if len(f.ServiceNetworks) == 0 {
		var l networkingv1.ServiceCIDRList
		if err := d.Reader.List(ctx, &l); err != nil && !missing(err) {
			return err
		}
		for _, s := range l.Items {
			f.ServiceNetworks = append(f.ServiceNetworks, s.Spec.CIDRs...)
		}
	}
	return nil
}

func (d Discoverer) infrastructure(ctx context.Context, f *Facts) error {
	infra, err := d.config(ctx, "Infrastructure")
	if err != nil || infra == nil {
		return err
	}
	// platformStatus tem uma chave por plataforma (baremetal, vsphere, ...).
	platform, _, _ := unstructured.NestedMap(infra, "status", "platformStatus")
	for _, v := range platform {
		m, ok := v.(map[string]any)
		if !ok {
			continue
		}
		for field, dst := range map[string]*[]string{
			"machineNetworks": &f.MachineNetworks, "apiServerInternalIPs": &f.APIVIPs, "ingressIPs": &f.IngressVIPs,
		} {
			l, _, _ := unstructured.NestedStringSlice(m, field)
			*dst = append(*dst, l...)
		}
	}
	if len(f.MachineNetworks) == 0 {
		if f.MachineNetworks, err = d.installConfigNetworks(ctx); err != nil {
			return err
		}
	}

	for _, field := range []string{"apiServerURL", "apiServerInternalURI"} {
		raw, _, _ := unstructured.NestedString(infra, "status", field)
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			port, err := strconv.ParseUint(cmp.Or(u.Port(), "443"), 10, 16)
			if err != nil {
				return fmt.Errorf("%s: %w", field, err)
			}
			f.blockAPIPort(int32(port))
			if f.APIResolved, err = d.resolve(ctx, f, f.APIResolved, u.Hostname()); err != nil {
				return err
			}
		}
	}
	ingress, err := d.config(ctx, "Ingress")
	if err != nil {
		return err
	}
	if domain, _, _ := unstructured.NestedString(ingress, "spec", "domain"); domain != "" {
		f.AppsDomain = domain
		// O domínio das rotas é um curinga: qualquer nome nele resolve para o router.
		if f.AppsResolved, err = d.resolve(ctx, f, f.AppsResolved, "netpol-operator."+domain); err != nil {
			return err
		}
	}

	router := &unstructured.Unstructured{}
	router.SetGroupVersionKind(schema.GroupVersionKind{Group: "operator.openshift.io", Version: "v1", Kind: "IngressController"})
	err = d.Reader.Get(ctx, client.ObjectKey{Namespace: "openshift-ingress-operator", Name: "default"}, router)
	if err != nil && !missing(err) {
		return err
	}
	f.RouterPublish, _, _ = unstructured.NestedString(router.Object, "status", "endpointPublishingStrategy", "type")
	return nil
}

func (d Discoverer) installConfigNetworks(ctx context.Context) ([]string, error) {
	var cm corev1.ConfigMap
	if err := d.Reader.Get(ctx, client.ObjectKey{Namespace: "kube-system", Name: "cluster-config-v1"}, &cm); err != nil {
		if missing(err) {
			return nil, nil
		}
		return nil, err
	}
	var cfg struct {
		Networking struct {
			MachineNetwork []struct {
				CIDR string `json:"cidr"`
			} `json:"machineNetwork"`
		} `json:"networking"`
	}
	if err := yaml.Unmarshal([]byte(cm.Data["install-config"]), &cfg); err != nil {
		return nil, fmt.Errorf("install-config: %w", err)
	}
	var out []string
	for _, n := range cfg.Networking.MachineNetwork {
		out = append(out, n.CIDR)
	}
	return out, nil
}

func (d Discoverer) apiEndpoints(ctx context.Context, f *Facts) error {
	var l discoveryv1.EndpointSliceList
	if err := d.Reader.List(ctx, &l, client.InNamespace(metav1.NamespaceDefault),
		client.MatchingLabels{discoveryv1.LabelServiceName: "kubernetes"}); err != nil {
		return err
	}
	f.APIPort = 6443
	for _, s := range l.Items {
		for _, ep := range s.Endpoints {
			f.APIEndpoints = append(f.APIEndpoints, ep.Addresses...)
		}
		for _, p := range s.Ports {
			if p.Port != nil {
				f.APIPort = *p.Port
			}
		}
	}
	return nil
}

// blockAPIPort inclui uma porta da API. A 443 fica de fora: bloqueá-la cortaria toda a internet.
func (f *Facts) blockAPIPort(port int32) {
	if port == 443 {
		const warning = "a API usa a porta 443, que não pode ser bloqueada em todos os IPs: se ela tiver um IP público fora desta lista, informe-o em additionalCIDRs"
		if !slices.Contains(f.Warnings, warning) {
			f.Warnings = append(f.Warnings, warning)
		}
		return
	}
	if port > 0 && !slices.Contains(f.APIBlockedPorts, port) {
		f.APIBlockedPorts = append(f.APIBlockedPorts, port)
		slices.Sort(f.APIBlockedPorts)
	}
}

func (d Discoverer) resolve(ctx context.Context, f *Facts, into []string, host string) ([]string, error) {
	addrs, err := d.Resolver.LookupNetIP(ctx, "ip4", host)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) && dns.IsNotFound {
			f.Warnings = append(f.Warnings, fmt.Sprintf("%s não resolve no DNS do cluster", host))
			return into, nil
		}
		return nil, fmt.Errorf("resolvendo %s: %w", host, err)
	}
	for _, a := range addrs {
		into = append(into, a.Unmap().String())
	}
	slices.Sort(into)
	return slices.Compact(into), nil
}

// EgressRule calcula a regra de saída de um item de clusterEgress. Nunca devolve uma regra
// sem destinos: em NetworkPolicy, "to" vazio libera tudo.
func (f *Facts) EgressRule(e v1alpha1.ClusterEgress) (networkingv1.NetworkPolicyEgressRule, error) {
	var rule networkingv1.NetworkPolicyEgressRule
	extra, err := parseAll(e.AdditionalCIDRs)
	if err != nil {
		return rule, err
	}
	switch e.Type {
	case v1alpha1.EgressExternalNetworks:
		except, err := f.internal(e.NodeMatch)
		if err != nil {
			return rule, err
		}
		for _, p := range extra {
			except = add(except, p)
		}
		block := &networkingv1.IPBlock{CIDR: "0.0.0.0/0"}
		for _, p := range except {
			block.Except = append(block.Except, p.String())
		}
		rule.To = []networkingv1.NetworkPolicyPeer{{IPBlock: block}}
		rule.Ports = allExcept(f.APIBlockedPorts)
		return rule, nil

	case v1alpha1.EgressRoutes:
		// Com o router publicado por LoadBalancerService, o destino pode ser traduzido para o
		// pod do router; o seletor de namespace cobre esse caso e os IPs cobrem os demais.
		rule.To = append(rule.To, networkingv1.NetworkPolicyPeer{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{LabelIngressGroup: ""}},
		})
		rule.To = append(rule.To, peers(slices.Concat(f.IngressVIPs, f.AppsResolved), extra)...)
		rule.Ports = tcp(80, 443)
		return rule, nil

	case v1alpha1.EgressAPIServer:
		// O Service "kubernetes" é traduzido para estes endpoints antes da policy.
		rule.To = peers(slices.Concat(f.APIEndpoints, f.APIVIPs), extra)
		rule.Ports = tcp(f.APIPort)
		if len(rule.To) == 0 {
			return rule, errors.New("nenhum endpoint IPv4 da API foi encontrado")
		}
		return rule, nil
	}
	return rule, fmt.Errorf("tipo de clusterEgress desconhecido: %q", e.Type)
}

// linkLocal nunca é uma rede externa. Em nuvem, 169.254.169.254 entrega as credenciais do nó
// a qualquer pod que o alcance.
const linkLocal = "169.254.0.0/16"

// internal lista o que é do próprio cluster: redes, nós, VIPs e endpoints da API.
func (f *Facts) internal(match v1alpha1.NodeMatch) ([]netip.Prefix, error) {
	pods := v4(f.PodNetworks)
	if len(pods) == 0 {
		return nil, errors.New("rede de pods IPv4 não encontrada; ExternalNetworks liberaria o tráfego entre namespaces")
	}
	lists := [][]string{f.ServiceNetworks}
	if match != v1alpha1.NodeMatchIndividual {
		lists = append(lists, f.MachineNetworks)
	}
	// Os nós entram sempre: podem estar fora da machineNetwork.
	for _, n := range f.Nodes {
		lists = append(lists, n.IPs, n.ExternalIPs)
	}
	lists = append(lists, f.APIVIPs, f.IngressVIPs, f.APIEndpoints, f.APIResolved, []string{linkLocal})
	out := []netip.Prefix{}
	for _, p := range pods {
		out = add(out, p)
	}
	for _, l := range lists {
		for _, p := range v4(l) {
			out = add(out, p)
		}
	}
	return out, nil
}

// add inclui o prefixo se ele ainda não estiver coberto e retira os que ele cobre.
func add(list []netip.Prefix, p netip.Prefix) []netip.Prefix {
	for _, have := range list {
		if have.Bits() <= p.Bits() && have.Contains(p.Addr()) {
			return list
		}
	}
	list = slices.DeleteFunc(list, func(have netip.Prefix) bool { return p.Bits() <= have.Bits() && p.Contains(have.Addr()) })
	return append(list, p)
}

func parse(s string) (netip.Prefix, error) {
	if a, err := netip.ParseAddr(s); err == nil {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, err := netip.ParsePrefix(s)
	return p.Masked(), err
}

func parseAll(in []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range in {
		p, err := parse(s)
		if err != nil || !p.Addr().Is4() {
			return nil, fmt.Errorf("additionalCIDRs: %q não é um IP ou rede IPv4", s)
		}
		out = append(out, p)
	}
	return out, nil
}

// v4 descarta IPv6 e valores que não são IP.
func v4(in []string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range in {
		if p, err := parse(s); err == nil && p.Addr().Is4() {
			out = append(out, p)
		}
	}
	return out
}

func peers(ips []string, extra []netip.Prefix) []networkingv1.NetworkPolicyPeer {
	var list []netip.Prefix
	for _, p := range slices.Concat(v4(ips), extra) {
		list = add(list, p)
	}
	var out []networkingv1.NetworkPolicyPeer
	for _, p := range list {
		out = append(out, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: p.String()}})
	}
	return out
}

// allExcept libera todas as portas menos as TCP informadas, que vêm em ordem. NetworkPolicy não
// tem negação de porta, então o resultado são as faixas entre elas.
func allExcept(blocked []int32) []networkingv1.NetworkPolicyPort {
	if len(blocked) == 0 {
		return nil
	}
	var out []networkingv1.NetworkPolicyPort
	next := int32(1)
	for _, b := range append(slices.Clone(blocked), 65536) {
		if next < b {
			r := tcp(next)[0]
			if end := b - 1; end > next {
				r.EndPort = &end
			}
			out = append(out, r)
		}
		next = b + 1
	}
	for _, proto := range []corev1.Protocol{corev1.ProtocolUDP, corev1.ProtocolSCTP} {
		out = append(out, networkingv1.NetworkPolicyPort{Protocol: &proto})
	}
	return out
}

func tcp(ports ...int32) []networkingv1.NetworkPolicyPort {
	var out []networkingv1.NetworkPolicyPort
	for _, p := range ports {
		proto, port := corev1.ProtocolTCP, intstr.FromInt32(p)
		out = append(out, networkingv1.NetworkPolicyPort{Protocol: &proto, Port: &port})
	}
	return out
}
