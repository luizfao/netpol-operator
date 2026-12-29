// Package install cria o operador e seus componentes na instalação pelo OLM, conforme as opções
// do NetPolOperator. Ele roda em um pod próprio, com permissões separadas das do operador.
package install

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

// manifests é a instalação completa, gerada de config/operand por "make operand".
//
//go:embed manifests.yaml
var manifests string

const (
	// manifestNamespace é o namespace escrito nos manifestos, trocado pelo da instalação.
	manifestNamespace = "netpol-operator-system"
	operatorName      = "netpol-operator-controller-manager"
	pvcName           = "netpol-operator-data"
	routeName         = "netpol-operator-ui"
	flowsName         = "netpol-operator-flows"
	egressName        = "netpol-operator-egress"
	podGuardName      = "netpol-operator-test-pods"
	ovnBinding        = "netpol-operator-ovn-logs"
	cookieSecret      = "netpol-operator-ui-cookie"
	tokenSecret       = "netpol-operator-flows-token"
	loginPort         = 443
	routerLabel       = "policy-group.network.openshift.io/ingress"
	managerContainer  = "manager"
	proxyContainer    = "oauth-proxy"
	managedByLabel    = "app.kubernetes.io/managed-by"
	managedBy         = "netpol-operator-installer"

	kindDeployment         = "Deployment"
	kindRoute              = "Route"
	kindPVC                = "PersistentVolumeClaim"
	kindPolicy             = "NetworkPolicy"
	kindRoleBinding        = "RoleBinding"
	kindClusterRoleBinding = "ClusterRoleBinding"
	kindGuard              = "ValidatingAdmissionPolicy"
	kindGuardBinding       = "ValidatingAdmissionPolicyBinding"
)

type component int

const (
	core component = iota
	guard
	webInterface
	storage
	auditWebhook
	policyTests
	effectiveness
	discovery
)

// components diz a que opção pertence cada objeto dos manifestos. Um nome fora daqui é um erro,
// para que um objeto novo não seja instalado sem se decidir se ele é opcional.
var components = map[string]component{
	operatorName: core,
	"netpol-operator-controller-manager-metrics-service": core,
	"netpol-operator-leader-election-rolebinding":        core,
	"netpol-operator-manager-rolebinding":                core,
	"netpol-operator-metrics-auth-rolebinding":           core,
	"netpol-operator-ingress":                            core,
	"netpol-operator-isolation":                          core,
	egressName:                                           core,
	"netpol-operator-networkpolicy-guard":                guard,
	routeName:                                            webInterface,
	pvcName:                                              storage,
	"netpol-operator-audit":                              auditWebhook,
	"netpol-operator-tests":                              policyTests,
	podGuardName:                                         policyTests,
	"netpol-operator-test-monitoring":                    policyTests,
	"netpol-operator-test-access":                        policyTests,
	"netpol-operator-effectiveness":                      effectiveness,
	"netpol-operator-namespace-annotation":               effectiveness,
	ovnBinding:                                           effectiveness,
	flowsName:                                            discovery,
	"netpol-operator-discovery":                          discovery,
}

// order é a ordem de criação: as travas vêm antes das permissões que elas limitam, e o operador
// vem por último. A remoção segue a ordem inversa.
var order = []string{kindGuard, kindGuardBinding, "ServiceAccount", kindPolicy, "Service", kindRoute, kindPVC,
	"ValidatingWebhookConfiguration", kindClusterRoleBinding, kindRoleBinding, kindDeployment}

// Images são as imagens usadas pelo operador.
type Images struct {
	Manager, OAuthProxy string
}

// Plan é o que deve existir no cluster e o que as opções desligadas mandam retirar.
type Plan struct {
	Apply, Remove []*unstructured.Unstructured
}

// Render calcula o Plan de uma instalação. podNetworks são as redes dos pods do cluster, se conhecidas.
func Render(spec *v1alpha1.NetPolOperatorSpec, namespace string, images Images, podNetworks []netip.Prefix) (*Plan, error) {
	enabled := map[component]bool{
		core: true, guard: spec.NetworkPolicyGuard, webInterface: spec.WebInterface, storage: spec.Storage,
		auditWebhook: spec.AuditWebhook, policyTests: spec.PolicyTests,
		effectiveness: spec.EffectivenessPanel, discovery: spec.TrafficDiscovery,
	}
	objs, err := parse(strings.ReplaceAll(manifests, manifestNamespace, namespace))
	if err != nil {
		return nil, err
	}
	p := &Plan{}
	for _, u := range objs {
		c, known := components[u.GetName()]
		if !known || !slices.Contains(order, u.GetKind()) {
			return nil, fmt.Errorf("%s %s não tem componente definido", u.GetKind(), u.GetName())
		}
		if !enabled[c] {
			if c != storage { // o volume tem a auditoria: só uma pessoa o apaga
				p.Remove = append(p.Remove, u)
			}
			continue
		}
		if err := customize(u, spec, enabled, images, podNetworks); err != nil {
			return nil, fmt.Errorf("%s %s: %w", u.GetKind(), u.GetName(), err)
		}
		labels := u.GetLabels()
		if labels == nil {
			labels = map[string]string{}
		}
		labels[managedByLabel] = managedBy
		u.SetLabels(labels)
		p.Apply = append(p.Apply, u)
	}
	rank := func(a, b *unstructured.Unstructured) int {
		return slices.Index(order, a.GetKind()) - slices.Index(order, b.GetKind())
	}
	slices.SortStableFunc(p.Apply, rank)
	slices.SortStableFunc(p.Remove, func(a, b *unstructured.Unstructured) int { return rank(b, a) })
	return p, nil
}

// parse lê os manifestos, sem o que o próprio pacote do OLM entrega.
func parse(raw string) ([]*unstructured.Unstructured, error) {
	var out []*unstructured.Unstructured
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader([]byte(raw)), 4096)
	for {
		u := &unstructured.Unstructured{}
		if err := dec.Decode(u); errors.Is(err, io.EOF) {
			return out, nil
		} else if err != nil {
			return nil, err
		}
		switch u.GetKind() {
		case "", "Namespace", "CustomResourceDefinition", "ClusterRole", "Role":
		default:
			out = append(out, u)
		}
	}
}

func customize(u *unstructured.Unstructured, spec *v1alpha1.NetPolOperatorSpec, enabled map[component]bool, images Images, podNetworks []netip.Prefix) error {
	switch u.GetKind() {
	case kindRoleBinding:
		// No pacote, as Roles são ClusterRoles (config/olm/roles).
		return unstructured.SetNestedField(u.Object, "ClusterRole", "roleRef", "kind")
	case "ServiceAccount":
		if !enabled[webInterface] {
			u.SetAnnotations(nil) // só o login da interface usa a anotação
		}
	case kindPVC:
		if err := unstructured.SetNestedField(u.Object, spec.StorageSize, "spec", "resources", "requests", "storage"); err != nil {
			return err
		}
		if spec.StorageClassName != "" {
			return unstructured.SetNestedField(u.Object, spec.StorageClassName, "spec", "storageClassName")
		}
	case kindPolicy:
		switch u.GetName() {
		case flowsName:
			return setFlowsSource(u, spec.FlowCollectorNamespace)
		case egressName:
			return setEgress(u, spec, podNetworks)
		}
	case kindGuard:
		if u.GetName() == podGuardName {
			return setGuardedImage(u, images.Manager)
		}
	case kindDeployment:
		return customizeDeployment(u, spec, enabled, images)
	}
	return nil
}

// setGuardedImage diz à trava dos pods de teste qual é a imagem do operador, a única que ela aceita.
func setGuardedImage(u *unstructured.Unstructured, image string) error {
	if strings.ContainsAny(image, `'\`) {
		return fmt.Errorf("imagem inválida: %q", image)
	}
	vars, _, err := unstructured.NestedSlice(u.Object, "spec", "variables")
	if err != nil {
		return err
	}
	for i := range vars {
		if v, ok := vars[i].(map[string]any); ok && v["name"] == "imagem" {
			v["expression"] = "'" + image + "'"
			return unstructured.SetNestedSlice(u.Object, vars, "spec", "variables")
		}
	}
	return errors.New("a variável imagem não existe")
}

func setFlowsSource(u *unstructured.Unstructured, namespace string) error {
	if namespace == "" {
		return errors.New("flowCollectorNamespace vazio") // um seletor vazio aceitaria qualquer namespace
	}
	return unstructured.SetNestedSlice(u.Object, []any{map[string]any{
		"from": []any{map[string]any{"namespaceSelector": map[string]any{
			"matchLabels": map[string]any{corev1.LabelMetadataName: namespace}}}},
		"ports": []any{map[string]any{"protocol": "TCP", "port": int64(4318)}},
	}}, "spec", "ingress")
}

// setEgress libera toda a saída do operador, quando o admin pede. Senão, retira das regras da API e do
// login a rede dos pods, para que essas portas não alcancem outros namespaces, e retira a do login
// sem a interface. A policy fica sempre, porque a de isolamento vale para o pod.
func setEgress(u *unstructured.Unstructured, spec *v1alpha1.NetPolOperatorSpec, podNetworks []netip.Prefix) error {
	if !spec.RestrictEgress {
		return unstructured.SetNestedSlice(u.Object, []any{map[string]any{}}, "spec", "egress")
	}
	var np networkingv1.NetworkPolicy
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &np); err != nil {
		return err
	}
	isLogin := func(r networkingv1.NetworkPolicyEgressRule) bool {
		return slices.ContainsFunc(r.Ports, func(p networkingv1.NetworkPolicyPort) bool { return p.Port.IntValue() == loginPort })
	}
	if !spec.WebInterface {
		np.Spec.Egress = slices.DeleteFunc(np.Spec.Egress, isLogin)
	}
	for i := range np.Spec.Egress {
		r := &np.Spec.Egress[i]
		if len(r.To) > 0 || len(podNetworks) == 0 {
			continue
		}
		r.To = outside(podNetworks)
		if isLogin(*r) { // a rota do login passa pelo router, que pode rodar na rede dos pods
			r.To = append(r.To, networkingv1.NetworkPolicyPeer{NamespaceSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{routerLabel: ""}}})
		}
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&np)
	if err != nil {
		return err
	}
	delete(obj, "status")
	u.Object = obj
	return nil
}

// outside é qualquer destino, menos as redes dadas.
func outside(networks []netip.Prefix) []networkingv1.NetworkPolicyPeer {
	v4, v6 := &networkingv1.IPBlock{CIDR: "0.0.0.0/0"}, &networkingv1.IPBlock{CIDR: "::/0"}
	for _, n := range networks {
		block := v4
		if n.Addr().Is6() {
			block = v6
		}
		if cidr := n.Masked().String(); !slices.Contains(block.Except, cidr) {
			block.Except = append(block.Except, cidr)
		}
	}
	return []networkingv1.NetworkPolicyPeer{{IPBlock: v4}, {IPBlock: v6}}
}

// optional liga os argumentos, volumes e portas do Deployment à opção de que dependem.
var optional = []struct {
	component component
	args      []string
	volumes   []string
	ports     []string
}{
	{webInterface, []string{"--ui-bind-address="}, []string{"ui-tls", "ui-cookie"}, nil},
	{storage, []string{"--data-dir="}, []string{"data"}, nil},
	{auditWebhook, []string{"--webhook-cert-path="}, []string{"audit-tls"}, nil},
	{policyTests, []string{"--enable-policy-tests"}, nil, nil},
	{effectiveness, []string{"--enable-effectiveness"}, nil, nil},
	{discovery, []string{"--discovery-"}, []string{"discovery-tls", "discovery-token"}, []string{"flows"}},
}

func customizeDeployment(u *unstructured.Unstructured, spec *v1alpha1.NetPolOperatorSpec, enabled map[component]bool, images Images) error {
	var d appsv1.Deployment
	if err := runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(u.Object, &d, true); err != nil {
		return err
	}
	pod := &d.Spec.Template.Spec
	if !enabled[webInterface] {
		pod.Containers = slices.DeleteFunc(pod.Containers, func(c corev1.Container) bool { return c.Name == proxyContainer })
	}
	for i := range pod.Containers {
		c := &pod.Containers[i]
		if c.Name == proxyContainer {
			c.Image = images.OAuthProxy
			if spec.OAuthProxyImage != "" {
				c.Image = spec.OAuthProxyImage
			}
			continue
		}
		c.Image = images.Manager
		c.Args = append(c.Args, fmt.Sprintf("--audit-retention-days=%d", spec.AuditRetentionDays))
		if spec.DebugLogs {
			c.Args = append(c.Args, "--zap-devel")
		}
		if spec.Resources != nil {
			c.Resources = *spec.Resources
		}
	}
	for _, o := range optional {
		if enabled[o.component] {
			continue
		}
		pod.Volumes = slices.DeleteFunc(pod.Volumes, func(v corev1.Volume) bool { return slices.Contains(o.volumes, v.Name) })
		for i := range pod.Containers {
			c := &pod.Containers[i]
			c.VolumeMounts = slices.DeleteFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool { return slices.Contains(o.volumes, m.Name) })
			c.Ports = slices.DeleteFunc(c.Ports, func(p corev1.ContainerPort) bool { return slices.Contains(o.ports, p.Name) })
			c.Args = slices.DeleteFunc(c.Args, func(a string) bool {
				return slices.ContainsFunc(o.args, func(prefix string) bool { return strings.HasPrefix(a, prefix) })
			})
		}
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&d)
	if err != nil {
		return err
	}
	delete(obj, "status")
	u.Object = obj
	return nil
}
