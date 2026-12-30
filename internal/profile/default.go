/*
Licensed under the Apache License, Version 2.0 (the "License").
*/

package profile

import (
	_ "embed"

	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

//go:embed default.yaml
var defaultProfile []byte

// Default é o perfil que a instalação já traz: isolamento de entrada e saída, em simulação e sem namespaces.
func Default() (*v1alpha1.NetworkPolicyProfile, error) {
	p := &v1alpha1.NetworkPolicyProfile{}
	return p, yaml.UnmarshalStrict(defaultProfile, p)
}
