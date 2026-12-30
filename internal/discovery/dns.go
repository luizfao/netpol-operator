package discovery

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/cluster"
)

// dnsRule libera o DNS do cluster, com os labels e a porta dos pods dele.
func dnsRule(f *cluster.Facts) networkingv1.NetworkPolicyEgressRule {
	ns, labels, port := "kube-system", map[string]string{"k8s-app": "kube-dns"}, intstr.FromInt32(53)
	if f.OpenShift {
		ns, labels, port = dnsNamespace, map[string]string{"dns.operator.openshift.io/daemonset-dns": "default"}, intstr.FromInt32(5353)
	}
	udp, tcp := corev1.ProtocolUDP, corev1.ProtocolTCP
	return networkingv1.NetworkPolicyEgressRule{
		To: []networkingv1.NetworkPolicyPeer{{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: ns}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: labels}}},
		Ports: []networkingv1.NetworkPolicyPort{{Protocol: &udp, Port: &port}, {Protocol: &tcp, Port: &port}},
	}
}

func dnsNamespaceOf(rule *networkingv1.NetworkPolicyEgressRule) string {
	return rule.To[0].NamespaceSelector.MatchLabels[corev1.LabelMetadataName]
}

// addDNS libera o DNS do cluster para quem tem alguma saída e não foi visto consultando nomes. Um
// processo que já resolveu tudo o que usa pode passar a coleta inteira sem consultar nada, e só vai
// precisar do DNS quando reiniciar. Quem teve a consulta vista e desmarcada fica sem a regra: foi uma
// escolha. Só com entrada, também. Devolve o aviso, vazio se nada mudou.
func (c *Collection) addDNS(groups map[string]*v1alpha1.PolicyTemplate, names map[string]Workload, rows map[string]Row,
	ids []string, f *cluster.Facts) string {
	rule := dnsRule(f)
	ns := dnsNamespaceOf(&rule)
	refused := map[string]bool{}
	for _, r := range rows {
		if r.Direction == Egress && r.Class == ClassPod && r.Peer.Namespace == ns && r.Problem == "" && r.Guess == nil && !slices.Contains(ids, r.ID) {
			raw, _ := json.Marshal(c.labels(r.Local))
			refused[string(raw)] = true
		}
	}
	var added []string
	for k, t := range groups {
		if len(t.Spec.Egress)+len(t.ClusterEgress) == 0 || refused[k] || allowsDNS(t, &rule) {
			continue
		}
		t.Spec.Egress = append(t.Spec.Egress, rule)
		added = append(added, names[k].Name)
	}
	if len(added) == 0 {
		return ""
	}
	slices.Sort(added)
	return fmt.Sprintf("O acesso ao DNS do cluster foi acrescentado sem ter sido visto na coleta, porque costuma ser "+
		"necessário quando o pod inicia: %s. Se algum deles não usa nomes, retire a regra no perfil.", strings.Join(added, ", "))
}

func allowsDNS(t *v1alpha1.PolicyTemplate, rule *networkingv1.NetworkPolicyEgressRule) bool {
	return slices.ContainsFunc(t.Spec.Egress, func(e networkingv1.NetworkPolicyEgressRule) bool {
		return slices.ContainsFunc(e.To, func(p networkingv1.NetworkPolicyPeer) bool {
			return p.NamespaceSelector != nil && p.NamespaceSelector.MatchLabels[corev1.LabelMetadataName] == dnsNamespaceOf(rule)
		}) && slices.ContainsFunc(e.Ports, func(p networkingv1.NetworkPolicyPort) bool {
			return *p.Protocol == corev1.ProtocolUDP && *p.Port == *rule.Ports[0].Port
		})
	})
}
