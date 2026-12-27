package audit

import (
	"context"
	"encoding/json"
	"fmt"

	admissionapi "k8s.io/api/admission/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

// WebhookPath é o endereço configurado em config/audit/webhook.yaml.
const WebhookPath = "/audit"

// Webhook registra as alterações feitas fora do operador, com o usuário que o kube-apiserver
// autenticou. Ele sempre permite: quem recusa é o RBAC e a trava.
type Webhook struct {
	Recorder Recorder
	// Self é a conta do operador, que já registra as próprias ações com mais detalhes.
	Self string
}

// Handle registra o pedido e o deixa passar.
func (h *Webhook) Handle(ctx context.Context, req admission.Request) admission.Response {
	ok := admission.Allowed("")
	if req.UserInfo.Username == h.Self || req.DryRun != nil && *req.DryRun {
		return ok
	}
	before, err := decode(req.Kind.Kind, req.OldObject.Raw)
	after, err2 := decode(req.Kind.Kind, req.Object.Raw)
	if err != nil || err2 != nil || before == nil && after == nil {
		logf.FromContext(ctx).Info("pedido de admissão ilegível, não registrado", "tipo", req.Kind.Kind, "erro", fmt.Sprint(err, err2))
		return ok
	}
	if req.Operation == admissionapi.Delete {
		after = nil
	}
	e := Change(SourceAPI, before, after)
	if e.Action == ActionUpdate && string(e.Before) == string(e.After) {
		return ok // só anotações, status ou managedFields
	}
	e.Actor = Actor{User: req.UserInfo.Username, Groups: req.UserInfo.Groups}
	h.Recorder.Record(ctx, e)
	return ok
}

func decode(kind string, raw []byte) (client.Object, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var obj client.Object
	switch kind {
	case KindPolicy:
		obj = &networkingv1.NetworkPolicy{}
	case KindProfile:
		obj = &v1alpha1.NetworkPolicyProfile{}
	case KindTest:
		obj = &v1alpha1.NetworkPolicyTest{}
	case KindInstall:
		obj = &v1alpha1.NetPolOperator{}
	case KindRoleBinding:
		obj = &rbacv1.RoleBinding{}
	case KindClusterRoleBinding:
		obj = &rbacv1.ClusterRoleBinding{}
	default:
		return nil, fmt.Errorf("tipo %q não esperado", kind)
	}
	return obj, json.Unmarshal(raw, obj)
}
