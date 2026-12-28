// Package profile reúne as regras puras do perfil: quem ele seleciona e o que ele gera.
package profile

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/cluster"
)

const (
	// LabelManagedBy e LabelProfile identificam as policies criadas pelo operador.
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelProfile   = "netpol.luizfao.github.io/profile"
	ManagerName    = "netpol-operator"
)

// Trigger devolve a chave e o valor da anotação, já com os padrões. ok é falso quando o
// perfil não usa anotação.
func Trigger(p *v1alpha1.NetworkPolicyProfile) (key, value string, ok bool) {
	if p.Spec.Annotation == nil {
		return "", "", false
	}
	return cmp.Or(p.Spec.Annotation.Key, v1alpha1.DefaultAnnotationKey), cmp.Or(p.Spec.Annotation.Value, p.Name), true
}

// Values separa os valores de uma anotação ("a, b" vira [a b]).
func Values(annotation string) []string {
	var out []string
	for v := range strings.SplitSeq(annotation, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Match é como um perfil escolheu um namespace.
type Match int

const (
	// NoMatch: o perfil não vale para o namespace.
	NoMatch Match = iota
	// ByPattern: escolhido por um padrão com "*".
	ByPattern
	// ByAnnotation: escolhido pela anotação do namespace.
	ByAnnotation
	// ByName: citado pelo nome no perfil.
	ByName
)

// Matches diz se e como o perfil escolhe o namespace. O nome exato tem precedência.
func Matches(p *v1alpha1.NetworkPolicyProfile, ns *corev1.Namespace) Match {
	if slices.Contains(p.Spec.Namespaces, ns.Name) {
		return ByName
	}
	if key, value, ok := Trigger(p); ok && slices.Contains(Values(ns.Annotations[key]), value) {
		return ByAnnotation
	}
	if matchesAny(p.Spec.Namespaces, ns.Name) {
		return ByPattern
	}
	return NoMatch
}

func matchesAny(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		// O CRD só aceita letras, números, "-" e "*", então nada mais é especial aqui.
		ok, err := path.Match(pattern, name)
		return err == nil && ok
	})
}

// IsSystem diz se o namespace é da plataforma ou do próprio operador.
func IsSystem(name, operatorNamespace string) bool {
	return name == "default" || name == "openshift" ||
		strings.HasPrefix(name, "openshift-") || strings.HasPrefix(name, "kube-") ||
		(operatorNamespace != "" && name == operatorNamespace)
}

// SystemAllowed diz se o perfil libera explicitamente o namespace de sistema.
func SystemAllowed(p *v1alpha1.NetworkPolicyProfile, name string) bool {
	return matchesAny(p.Spec.AllowedSystemNamespaces, name)
}

// Selects diz se o perfil põe policies no namespace: ele o escolhe e, se for de sistema, o libera.
func Selects(p *v1alpha1.NetworkPolicyProfile, ns *corev1.Namespace, operatorNamespace string) bool {
	return Matches(p, ns) != NoMatch && (!IsSystem(ns.Name, operatorNamespace) || SystemAllowed(p, ns.Name))
}

// Owns diz se a policy pertence ao perfil. Aceita o ownerReference ou os labels, para que apagar
// só um deles à mão não faça o operador perder a policy de vista.
func Owns(p *v1alpha1.NetworkPolicyProfile, np *networkingv1.NetworkPolicy) bool {
	if ref := metav1.GetControllerOf(np); ref != nil {
		return ref.UID == p.UID
	}
	return np.Labels[LabelManagedBy] == ManagerName && np.Labels[LabelProfile] == p.Name
}

// PolicyName é o nome do objeto no namespace. O nome da policy não pode ter ponto,
// então a combinação nunca é ambígua entre perfis.
func PolicyName(profileName, policyName string) string {
	return profileName + "." + policyName
}

// NeedsCluster diz se alguma policy depende dos IPs do cluster.
func NeedsCluster(p *v1alpha1.NetworkPolicyProfile) bool {
	for i := range p.Spec.Policies {
		if len(p.Spec.Policies[i].ClusterEgress) > 0 {
			return true
		}
	}
	return false
}

// Render gera as NetworkPolicies do perfil, ainda sem namespace. facts só é usado (e só
// precisa existir) quando NeedsCluster é verdadeiro.
func Render(p *v1alpha1.NetworkPolicyProfile, facts *cluster.Facts) ([]*networkingv1.NetworkPolicy, error) {
	out := make([]*networkingv1.NetworkPolicy, 0, len(p.Spec.Policies))
	for i := range p.Spec.Policies {
		t := &p.Spec.Policies[i]
		np := &networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{
				Name:   PolicyName(p.Name, t.Name),
				Labels: map[string]string{LabelManagedBy: ManagerName, LabelProfile: p.Name},
			},
			Spec: *t.Spec.DeepCopy(),
		}
		if len(t.ClusterEgress) > 0 && !slices.Contains(t.Spec.PolicyTypes, networkingv1.PolicyTypeEgress) {
			// Sem policyTypes, o Kubernetes assumiria também Ingress e fecharia a entrada.
			return nil, fmt.Errorf("policy %s: clusterEgress exige Egress em spec.policyTypes", t.Name)
		}
		for _, e := range t.ClusterEgress {
			rule, err := facts.EgressRule(e)
			if err != nil {
				return nil, fmt.Errorf("policy %s, %s: %w", t.Name, e.Type, err)
			}
			np.Spec.Egress = append(np.Spec.Egress, rule)
		}
		setDefaults(&np.Spec)
		out = append(out, np)
	}
	return out, nil
}

// setDefaults repete os defaults do kube-apiserver. Sem isso, a comparação com o objeto
// gravado acusaria diferença sempre e o operador ficaria atualizando em laço.
func setDefaults(s *networkingv1.NetworkPolicySpec) {
	tcp := corev1.ProtocolTCP
	ports := func(list []networkingv1.NetworkPolicyPort) {
		for i := range list {
			if list[i].Protocol == nil {
				list[i].Protocol = &tcp
			}
		}
	}
	for i := range s.Ingress {
		ports(s.Ingress[i].Ports)
	}
	for i := range s.Egress {
		ports(s.Egress[i].Ports)
	}
	if len(s.PolicyTypes) == 0 {
		s.PolicyTypes = []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}
		if len(s.Egress) > 0 {
			s.PolicyTypes = append(s.PolicyTypes, networkingv1.PolicyTypeEgress)
		}
	}
}
