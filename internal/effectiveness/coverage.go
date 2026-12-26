package effectiveness

import (
	networkingv1 "k8s.io/api/networking/v1"

	"github.com/luizfao/netpol-operator/internal/nettest"
)

// Coverage conta os pods protegidos de um namespace, ou de um grupo deles.
type Coverage struct {
	Pods int `json:"pods"`
	// Ingress e Egress contam os pods em que o sentido só passa pelo que uma policy libera.
	Ingress int `json:"ingress"`
	Egress  int `json:"egress"`
}

// Add soma outro grupo de pods.
func (c *Coverage) Add(o Coverage) {
	c.Pods += o.Pods
	c.Ingress += o.Ingress
	c.Egress += o.Egress
}

// cover avalia os pods de um namespace. Um pod está protegido em um sentido quando ao menos uma
// policy o escolhe e nenhuma libera tudo: as policies se somam, e uma aberta anula as outras.
func cover(pods []pod, policies []*networkingv1.NetworkPolicy) Coverage {
	c := Coverage{Pods: len(pods)}
	for i := range pods {
		if protected(pods[i].labels, policies, networkingv1.PolicyTypeIngress) {
			c.Ingress++
		}
		if protected(pods[i].labels, policies, networkingv1.PolicyTypeEgress) {
			c.Egress++
		}
	}
	return c
}

func protected(labels map[string]string, policies []*networkingv1.NetworkPolicy, dir networkingv1.PolicyType) bool {
	selected := false
	for _, np := range policies {
		if !nettest.HasType(np, dir) || !nettest.Selects(&np.Spec.PodSelector, labels) {
			continue
		}
		if opensAll(np, dir) {
			return false
		}
		selected = true
	}
	return selected
}

// opensAll diz se a policy tem uma regra sem origem ou destino e sem porta.
func opensAll(np *networkingv1.NetworkPolicy, dir networkingv1.PolicyType) bool {
	if dir == networkingv1.PolicyTypeIngress {
		for _, r := range np.Spec.Ingress {
			if len(r.From) == 0 && len(r.Ports) == 0 {
				return true
			}
		}
		return false
	}
	for _, r := range np.Spec.Egress {
		if len(r.To) == 0 && len(r.Ports) == 0 {
			return true
		}
	}
	return false
}
