package profile

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

func TestMatches(t *testing.T) {
	custom := v1alpha1.AnnotationTrigger{Key: "empresa.io/rede", Value: "restrita"}
	cases := []struct {
		name        string
		trigger     v1alpha1.AnnotationTrigger
		annotations map[string]string
		want        bool
	}{
		{"padrão usa o nome do perfil", v1alpha1.AnnotationTrigger{}, map[string]string{"netpol.luizfao.github.io/profile": "web"}, true},
		{"lista de perfis", v1alpha1.AnnotationTrigger{}, map[string]string{"netpol.luizfao.github.io/profile": "base, web"}, true},
		{"nome parcial não vale", v1alpha1.AnnotationTrigger{}, map[string]string{"netpol.luizfao.github.io/profile": "web-2"}, false},
		{"sem anotação", v1alpha1.AnnotationTrigger{}, nil, false},
		{"anotação própria", custom, map[string]string{"empresa.io/rede": "restrita"}, true},
		{"anotação própria ignora a padrão", custom, map[string]string{"netpol.luizfao.github.io/profile": "web"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: "web"}}
			p.Spec.Annotation = c.trigger
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "x", Annotations: c.annotations}}
			if got := Matches(p, ns); got != c.want {
				t.Fatalf("Matches = %v, esperado %v", got, c.want)
			}
		})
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
