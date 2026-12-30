package profile

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

func TestDefaultIsInertAndMatchesSample(t *testing.T) {
	p, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if p.Spec.Mode != v1alpha1.ModeDryRun || len(p.Spec.Namespaces) > 0 || p.Spec.Annotation != nil || len(p.Spec.AllowedSystemNamespaces) > 0 {
		t.Fatalf("o perfil padrão não pode valer em nenhum namespace: %+v", p.Spec)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "samples", "isolamento-padrao.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var sample v1alpha1.NetworkPolicyProfile
	if err := yaml.UnmarshalStrict(raw, &sample); err != nil {
		t.Fatal(err)
	}
	if p.Name != sample.Name || p.Spec.Description != sample.Spec.Description || !reflect.DeepEqual(p.Spec.Policies, sample.Spec.Policies) {
		t.Fatal("internal/profile/default.yaml e config/samples/isolamento-padrao.yaml têm conteúdos diferentes")
	}
}
