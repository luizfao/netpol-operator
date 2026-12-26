// Package nettest confere, com conexões reais, se o tráfego segue as NetworkPolicies.
package nettest

import (
	"net/netip"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// Endpoint é uma ponta da conexão, já depois da tradução do Service.
type Endpoint struct {
	IP   netip.Addr
	Port int32
	// Pod é nil para o que está fora do cluster e para o que usa a rede do nó: as policies
	// só enxergam o IP deles.
	Pod *Pod
}

// Pod é o que as policies enxergam de um pod, mais as policies do namespace dele.
type Pod struct {
	Namespace       string
	NamespaceLabels map[string]string
	Labels          map[string]string
	Ports           []corev1.ContainerPort
	Policies        []networkingv1.NetworkPolicy
}

// Evaluate diz se as NetworkPolicies deixam a conexão passar e quais decidiram isso.
func Evaluate(from, to Endpoint, proto corev1.Protocol) (bool, string) {
	ok, out := side(networkingv1.PolicyTypeEgress, from, to, to, proto)
	if !ok {
		return false, out
	}
	ok, in := side(networkingv1.PolicyTypeIngress, to, from, to, proto)
	if !ok {
		return false, in
	}
	reasons := slices.DeleteFunc([]string{out, in}, func(s string) bool { return s == "" })
	if len(reasons) == 0 {
		return true, "nenhuma policy se aplica"
	}
	return true, strings.Join(reasons, "; ")
}

// side avalia uma das pontas. dst é sempre o destino, porque a porta é dele nos dois sentidos.
func side(dir networkingv1.PolicyType, subject, peer, dst Endpoint, proto corev1.Protocol) (bool, string) {
	if subject.Pod == nil {
		return true, ""
	}
	var selecting, allowing []string
	for i := range subject.Pod.Policies {
		np := &subject.Pod.Policies[i]
		if !HasType(np, dir) || !Selects(&np.Spec.PodSelector, subject.Pod.Labels) {
			continue
		}
		name := np.Namespace + "/" + np.Name
		selecting = append(selecting, name)
		if allows(np, dir, peer, dst, proto) {
			allowing = append(allowing, name)
		}
	}
	switch {
	case len(selecting) == 0:
		return true, ""
	case len(allowing) > 0:
		return true, "liberada por " + strings.Join(allowing, ", ")
	}
	return false, "não liberada por " + strings.Join(selecting, ", ")
}

// HasType diz se a policy controla o sentido, com os padrões do Kubernetes.
func HasType(np *networkingv1.NetworkPolicy, dir networkingv1.PolicyType) bool {
	if len(np.Spec.PolicyTypes) > 0 {
		return slices.Contains(np.Spec.PolicyTypes, dir)
	}
	return dir == networkingv1.PolicyTypeIngress || len(np.Spec.Egress) > 0
}

func allows(np *networkingv1.NetworkPolicy, dir networkingv1.PolicyType, peer, dst Endpoint, proto corev1.Protocol) bool {
	match := func(peers []networkingv1.NetworkPolicyPeer, ports []networkingv1.NetworkPolicyPort) bool {
		return (len(peers) == 0 || slices.ContainsFunc(peers, func(p networkingv1.NetworkPolicyPeer) bool { return matchPeer(np.Namespace, p, peer) })) &&
			(len(ports) == 0 || slices.ContainsFunc(ports, func(p networkingv1.NetworkPolicyPort) bool { return matchPort(p, dst, proto) }))
	}
	if dir == networkingv1.PolicyTypeIngress {
		return slices.ContainsFunc(np.Spec.Ingress, func(r networkingv1.NetworkPolicyIngressRule) bool { return match(r.From, r.Ports) })
	}
	return slices.ContainsFunc(np.Spec.Egress, func(r networkingv1.NetworkPolicyEgressRule) bool { return match(r.To, r.Ports) })
}

func matchPeer(ns string, p networkingv1.NetworkPolicyPeer, e Endpoint) bool {
	if p.IPBlock != nil {
		in := func(cidr string) bool {
			c, err := netip.ParsePrefix(cidr)
			return err == nil && c.Contains(e.IP)
		}
		return in(p.IPBlock.CIDR) && !slices.ContainsFunc(p.IPBlock.Except, in)
	}
	if e.Pod == nil {
		return false
	}
	if p.NamespaceSelector == nil {
		return e.Pod.Namespace == ns && Selects(p.PodSelector, e.Pod.Labels)
	}
	return Selects(p.NamespaceSelector, e.Pod.NamespaceLabels) && (p.PodSelector == nil || Selects(p.PodSelector, e.Pod.Labels))
}

func matchPort(p networkingv1.NetworkPolicyPort, dst Endpoint, proto corev1.Protocol) bool {
	want := corev1.ProtocolTCP
	if p.Protocol != nil {
		want = *p.Protocol
	}
	switch {
	case want != proto:
		return false
	case p.Port == nil:
		return true
	case p.Port.Type == intstr.String:
		return dst.Pod != nil && slices.ContainsFunc(dst.Pod.Ports, func(c corev1.ContainerPort) bool {
			return c.Name == p.Port.StrVal && c.ContainerPort == dst.Port && (c.Protocol == proto || c.Protocol == "" && proto == corev1.ProtocolTCP)
		})
	case p.EndPort != nil:
		return dst.Port >= p.Port.IntVal && dst.Port <= *p.EndPort
	}
	return dst.Port == p.Port.IntVal
}

// Selects aplica um seletor; um seletor inválido não escolhe nada.
func Selects(s *metav1.LabelSelector, l map[string]string) bool {
	sel, err := metav1.LabelSelectorAsSelector(s)
	return err == nil && sel.Matches(labels.Set(l))
}
