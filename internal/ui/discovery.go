package ui

import (
	"cmp"
	"context"
	"fmt"
	"net/netip"
	"slices"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/internal/cluster"
	"github.com/luizfao/netpol-operator/internal/profile"
)

// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch

// Cluster é o que a interface precisa saber para montar policies sem digitar IPs.
type Cluster struct {
	Facts      *cluster.Facts `json:"facts"`
	Namespaces []Namespace    `json:"namespaces"`
	Services   []Service      `json:"services"`
}

// Namespace traz as anotações para a tela mostrar os perfis em uso.
type Namespace struct {
	Name        string            `json:"name"`
	System      bool              `json:"system"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Service é um destino pronto para egress.
type Service struct {
	Namespace   string   `json:"namespace"`
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	ClusterIPs  []string `json:"clusterIPs,omitempty"`
	ExternalIPs []string `json:"externalIPs,omitempty"`
	Endpoints   []string `json:"endpoints,omitempty"`
	Ports       []string `json:"ports,omitempty"`
	// Egress é a regra que libera este Service; nula quando não há como expressá-la.
	Egress *networkingv1.NetworkPolicyEgressRule `json:"egress,omitempty"`
	// Note explica a regra ou por que ela não existe.
	Note string `json:"note,omitempty"`
}

func (s *Server) inventory(ctx context.Context) (*Cluster, error) {
	facts, err := s.Discover(ctx)
	if err != nil {
		return nil, err
	}
	out := &Cluster{Facts: facts, Namespaces: []Namespace{}, Services: []Service{}}
	nodeIPs := map[string]bool{}
	for _, n := range facts.Nodes {
		for _, ip := range n.IPs {
			nodeIPs[ip] = true
		}
	}
	var namespaces corev1.NamespaceList
	var services corev1.ServiceList
	var epSlices discoveryv1.EndpointSliceList
	for _, l := range []client.ObjectList{&namespaces, &services, &epSlices} {
		if err := s.Client.List(ctx, l); err != nil {
			return nil, err
		}
	}
	for _, n := range namespaces.Items {
		out.Namespaces = append(out.Namespaces, Namespace{
			Name: n.Name, System: profile.IsSystem(n.Name, s.OperatorNamespace),
			Labels: n.Labels, Annotations: publicAnnotations(n.Annotations),
		})
	}

	bySvc := map[string][]discoveryv1.EndpointSlice{}
	for _, s := range epSlices.Items {
		key := s.Namespace + "/" + s.Labels[discoveryv1.LabelServiceName]
		bySvc[key] = append(bySvc[key], s)
	}
	for i := range services.Items {
		svc := &services.Items[i]
		out.Services = append(out.Services, describeService(svc, bySvc[svc.Namespace+"/"+svc.Name], nodeIPs))
	}
	slices.SortFunc(out.Namespaces, func(a, b Namespace) int { return cmp.Compare(a.Name, b.Name) })
	slices.SortFunc(out.Services, func(a, b Service) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

// publicAnnotations descarta o last-applied, que é grande e não interessa à tela.
func publicAnnotations(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		if k != corev1.LastAppliedConfigAnnotation {
			out[k] = v
		}
	}
	return out
}

// describeService traduz um Service para uma regra de egress.
//
// A NetworkPolicy é avaliada depois da tradução do ClusterIP para o pod de destino, então
// liberar o ClusterIP em ipBlock não funciona. A regra usa os labels e a porta do pod; só
// quando o destino está fora da rede de pods (hostNetwork ou endpoint externo) usa IPs.
func describeService(s *corev1.Service, eps []discoveryv1.EndpointSlice, nodeIPs map[string]bool) Service {
	out := Service{Namespace: s.Namespace, Name: s.Name, Type: string(s.Spec.Type)}
	if s.Spec.ClusterIP != "" && s.Spec.ClusterIP != corev1.ClusterIPNone {
		out.ClusterIPs = s.Spec.ClusterIPs
	}
	out.ExternalIPs = append(out.ExternalIPs, s.Spec.ExternalIPs...)
	for _, lb := range s.Status.LoadBalancer.Ingress {
		out.ExternalIPs = append(out.ExternalIPs, cmp.Or(lb.IP, lb.Hostname))
	}
	if s.Spec.Type == corev1.ServiceTypeExternalName {
		out.ExternalIPs = append(out.ExternalIPs, s.Spec.ExternalName)
		out.Note = "ExternalName aponta para um DNS externo; NetworkPolicy só aceita IPs. Use um bloco de IP."
		return out
	}

	var ports []networkingv1.NetworkPolicyPort
	addPort := func(proto corev1.Protocol, port intstr.IntOrString) {
		proto = cmp.Or(proto, corev1.ProtocolTCP)
		label := fmt.Sprintf("%s/%s", port.String(), proto)
		if !slices.Contains(out.Ports, label) {
			out.Ports = append(out.Ports, label)
			ports = append(ports, networkingv1.NetworkPolicyPort{Protocol: &proto, Port: &port})
		}
	}
	external := false
	for _, slice := range eps {
		for _, ep := range slice.Endpoints {
			for _, a := range ep.Addresses {
				if !slices.Contains(out.Endpoints, a) {
					out.Endpoints = append(out.Endpoints, a)
				}
				external = external || nodeIPs[a]
			}
		}
		for _, p := range slice.Ports {
			if p.Port != nil {
				addPort(ptrOr(p.Protocol, corev1.ProtocolTCP), intstr.FromInt32(*p.Port))
			}
		}
	}
	slices.Sort(out.Endpoints)
	if len(ports) == 0 { // Service sem endpoints no momento: usa o que ele declara
		for _, p := range s.Spec.Ports {
			target := p.TargetPort
			if target.Type == intstr.Int && target.IntVal == 0 {
				target = intstr.FromInt32(p.Port)
			}
			addPort(p.Protocol, target)
		}
	}

	rule := &networkingv1.NetworkPolicyEgressRule{Ports: ports}
	switch {
	case len(s.Spec.Selector) > 0 && !external:
		rule.To = []networkingv1.NetworkPolicyPeer{{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: s.Namespace}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: s.Spec.Selector},
		}}
	case len(out.Endpoints) > 0:
		for _, ip := range out.Endpoints {
			if cidr := hostCIDR(ip); cidr != "" {
				rule.To = append(rule.To, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidr}})
			}
		}
		out.Note = "Destino na rede dos nós ou fora do cluster: a regra usa os IPs atuais. Se eles mudarem, atualize o perfil."
	}
	if len(rule.To) == 0 {
		out.Note = "Service sem seletor e sem endpoints: não há destino para liberar."
		return out
	}
	out.Egress = rule
	return out
}

func hostCIDR(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	return netip.PrefixFrom(a, a.BitLen()).String()
}

func ptrOr[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}
