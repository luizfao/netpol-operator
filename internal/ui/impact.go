package ui

import (
	"context"
	"net/http"

	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/profile"
)

// Impact é o que gravar ou excluir um perfil muda no cluster. Parte das policies que existem, e não
// do status, que pode estar atrasado e não conta o que um perfil em simulação já tinha aplicado.
type Impact struct {
	// Generation é a do perfil gravado; volta no pedido que confirma a mudança.
	Generation int64 `json:"generation,omitempty"`
	// Add ganham as policies, Update têm alguma alterada e Remove deixam de tê-las.
	Add    []ImpactNamespace `json:"add"`
	Update []ImpactNamespace `json:"update"`
	Remove []ImpactNamespace `json:"remove"`
	// Kept continuam com as policies de antes, porque um perfil em simulação não altera nada.
	Kept []ImpactNamespace `json:"kept"`
	// Unchanged diz que o pedido não altera o perfil.
	Unchanged bool `json:"unchanged,omitempty"`
	// Note explica por que Update pode estar incompleto.
	Note string `json:"note,omitempty"`
}

// ImpactNamespace é um namespace afetado.
type ImpactNamespace struct {
	Name   string `json:"name"`
	System bool   `json:"system"`
}

// saveImpact responde o que mudaria se o perfil do corpo fosse gravado.
func (s *Server) saveImpact(r *http.Request, u *authnv1.UserInfo) (any, error) {
	ctx := r.Context()
	if err := s.requireEditor(r, u); err != nil {
		return nil, err
	}
	if err := s.require(ctx, u, "list", "", "namespaces", ""); err != nil {
		return nil, err
	}
	in, err := decodeProfile(r.Body)
	if err != nil {
		return nil, err
	}
	p := &v1alpha1.NetworkPolicyProfile{}
	if err := s.Client.Get(ctx, client.ObjectKey{Name: in.Name}, p); err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	p.Name, p.Spec = in.Name, in.Spec
	return s.impact(ctx, p)
}

// deleteImpact responde de onde as policies sairiam se o perfil fosse excluído.
func (s *Server) deleteImpact(r *http.Request, u *authnv1.UserInfo) (any, error) {
	ctx, name := r.Context(), r.PathValue("name")
	if err := s.require(ctx, u, "delete", v1alpha1.GroupVersion.Group, profileResource, name); err != nil {
		return nil, err
	}
	if err := s.require(ctx, u, "list", "", "namespaces", ""); err != nil {
		return nil, err
	}
	p := &v1alpha1.NetworkPolicyProfile{}
	if err := s.Client.Get(ctx, client.ObjectKey{Name: name}, p); err != nil {
		return nil, err
	}
	p.Spec = v1alpha1.NetworkPolicyProfileSpec{Mode: v1alpha1.ModeEnforce}
	return s.impact(ctx, p)
}

// impact segue as regras do controlador. p tem o spec novo e o UID do perfil gravado, se houver.
func (s *Server) impact(ctx context.Context, p *v1alpha1.NetworkPolicyProfile) (*Impact, error) {
	var namespaces corev1.NamespaceList
	if err := s.Client.List(ctx, &namespaces); err != nil {
		return nil, err
	}
	var policies networkingv1.NetworkPolicyList
	if err := s.Client.List(ctx, &policies); err != nil {
		return nil, err
	}
	owned := map[string][]*networkingv1.NetworkPolicy{}
	for i := range policies.Items {
		if np := &policies.Items[i]; profile.Owns(p, np) {
			owned[np.Namespace] = append(owned[np.Namespace], np)
		}
	}
	out := &Impact{Generation: p.Generation, Add: []ImpactNamespace{}, Update: []ImpactNamespace{},
		Remove: []ImpactNamespace{}, Kept: []ImpactNamespace{}}
	var desired []*networkingv1.NetworkPolicy
	rendered := false
	if p.Spec.Mode != v1alpha1.ModeDryRun {
		var err error
		if desired, err = s.render(ctx, p); err != nil {
			// Retirar um perfil precisa funcionar mesmo sem os IPs do cluster.
			out.Note = "Não foi possível comparar as policies: " + err.Error()
		}
		rendered = err == nil
	}
	for i := range namespaces.Items {
		ns := &namespaces.Items[i]
		if !ns.DeletionTimestamp.IsZero() {
			continue
		}
		have := owned[ns.Name]
		item := ImpactNamespace{Name: ns.Name, System: profile.IsSystem(ns.Name, s.OperatorNamespace)}
		selected := profile.Selects(p, ns, s.OperatorNamespace)
		switch {
		case p.Spec.Mode == v1alpha1.ModeDryRun:
			if len(have) > 0 {
				out.Kept = append(out.Kept, item)
			}
		case !selected && len(have) > 0:
			out.Remove = append(out.Remove, item)
		case selected && len(have) == 0 && len(p.Spec.Policies) > 0:
			out.Add = append(out.Add, item)
		case selected && rendered && !sameSpecs(desired, have):
			out.Update = append(out.Update, item)
		}
	}
	return out, nil
}

func sameSpecs(want, have []*networkingv1.NetworkPolicy) bool {
	specs := make(map[string]*networkingv1.NetworkPolicySpec, len(have))
	for _, np := range have {
		specs[np.Name] = &np.Spec
	}
	if len(want) != len(specs) {
		return false
	}
	for _, np := range want {
		if spec := specs[np.Name]; spec == nil || !equality.Semantic.DeepEqual(*spec, np.Spec) {
			return false
		}
	}
	return true
}
