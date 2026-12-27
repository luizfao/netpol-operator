package cluster

import (
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// CacheOptions guarda dos Services e endpoints só o que o operador usa. Eles são do cluster todo e
// de qualquer usuário, e um objeto aceita centenas de KB de anotações. O operador nunca os altera,
// então gravar uma cópia incompleta por engano não é um risco.
func CacheOptions() cache.Options {
	return cache.Options{ByObject: map[client.Object]cache.ByObject{
		&corev1.Service{}:            {Transform: slim},
		&discoveryv1.EndpointSlice{}: {Transform: slim},
	}}
}

func slim(in any) (any, error) {
	obj, ok := in.(client.Object)
	if !ok { // um aviso de exclusão perdido chega em outro formato
		return in, nil
	}
	var labels map[string]string
	if svc, ok := obj.GetLabels()[discoveryv1.LabelServiceName]; ok {
		labels = map[string]string{discoveryv1.LabelServiceName: svc}
	}
	obj.SetLabels(labels)
	obj.SetAnnotations(nil)
	obj.SetManagedFields(nil)
	return obj, nil
}
