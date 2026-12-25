package profile

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

func TestMatches(t *testing.T) {
	std := &v1alpha1.AnnotationTrigger{}
	custom := &v1alpha1.AnnotationTrigger{Key: "empresa.io/rede", Value: "restrita"}
	cases := []struct {
		name        string
		namespaces  []string
		trigger     *v1alpha1.AnnotationTrigger
		annotations map[string]string
		want        Match
	}{
		{"nome exato", []string{"loja-web"}, nil, nil, ByName},
		{"prefixo", []string{"loja-*"}, nil, nil, ByPattern},
		{"todos", []string{"*"}, nil, nil, ByPattern},
		{"nome tem precedência", []string{"*", "loja-web"}, nil, nil, ByName},
		{"nome parcial não vale", []string{"loja"}, nil, nil, NoMatch},
		{"perfil sem escolha", nil, nil, nil, NoMatch},
		{"anotação desligada", nil, nil, map[string]string{LabelProfile: "web"}, NoMatch},
		{"anotação usa o nome do perfil", nil, std, map[string]string{LabelProfile: "web"}, ByAnnotation},
		{"lista de perfis", nil, std, map[string]string{LabelProfile: "base, web"}, ByAnnotation},
		{"valor parcial não vale", nil, std, map[string]string{LabelProfile: "web-2"}, NoMatch},
		{"anotação própria", nil, custom, map[string]string{"empresa.io/rede": "restrita"}, ByAnnotation},
		{"anotação própria ignora a padrão", nil, custom, map[string]string{LabelProfile: "web"}, NoMatch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: "web"}}
			p.Spec.Namespaces, p.Spec.Annotation = c.namespaces, c.trigger
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "loja-web", Annotations: c.annotations}}
			if got := Matches(p, ns); got != c.want {
				t.Fatalf("Matches = %v, esperado %v", got, c.want)
			}
		})
	}
}

func TestNamespacePatterns(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"app-*-xyz", "app-homol1-xyz", true},
		{"app-*-xyz", "app-homol2-xyz", true},
		{"app-*-xyz", "app-homol1-abc", false},
		{"app-*-xyz", "app-xyz", false},
		{"app-*-xyz", "app-homol1-xyz-2", false},
		{"app-*-xyz", "meu-app-homol1-xyz", false},
		{"*-xyz", "app-homol1-xyz", true},
		{"app-*-homol*-xyz", "app-loja-homol1-xyz", true},
		{"app-*-homol*-xyz", "app-loja-prod-xyz", false},
	} {
		if got := matchesAny([]string{c.pattern}, c.name); got != c.want {
			t.Errorf("%q com %q = %v", c.pattern, c.name, got)
		}
	}
}

func TestSystemNamespaces(t *testing.T) {
	for name, want := range map[string]bool{
		"default": true, "openshift": true, "openshift-dns": true, "kube-system": true, "netpol": true,
		"loja": false, "openshifter": false, "kubernetes-apps": false,
	} {
		if got := IsSystem(name, "netpol"); got != want {
			t.Errorf("IsSystem(%q) = %v", name, got)
		}
	}
	p := &v1alpha1.NetworkPolicyProfile{}
	p.Spec.AllowedSystemNamespaces = []string{"openshift-logging", "openshift-gitops*"}
	for name, want := range map[string]bool{
		"openshift-logging": true, "openshift-logging-2": false,
		"openshift-gitops": true, "openshift-gitops-operator": true, "kube-system": false,
	} {
		if got := SystemAllowed(p, name); got != want {
			t.Errorf("SystemAllowed(%q) = %v", name, got)
		}
	}
}

func TestRenderAppliesServerDefaults(t *testing.T) {
	p := &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: "web"}}
	p.Spec.Policies = []v1alpha1.PolicyTemplate{{Name: "out", Spec: networkingv1.NetworkPolicySpec{
		Egress: []networkingv1.NetworkPolicyEgressRule{{Ports: []networkingv1.NetworkPolicyPort{{}}}},
	}}}
	list, err := Render(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	np := list[0]
	if np.Name != "web.out" {
		t.Fatalf("nome %s", np.Name)
	}
	if len(np.Spec.PolicyTypes) != 2 || np.Spec.Egress[0].Ports[0].Protocol == nil {
		t.Fatalf("defaults ausentes: %+v", np.Spec)
	}
	if p.Spec.Policies[0].Spec.Egress[0].Ports[0].Protocol != nil {
		t.Fatal("Render alterou o perfil de origem")
	}
}
