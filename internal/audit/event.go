// Package audit registra quem alterou perfis e NetworkPolicies, por qual caminho e com qual
// resultado, em um formato que pode ser consultado e processado depois.
package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

// Origem do registro.
const (
	SourceUI       = "interface" // pedido feito na interface web
	SourceOperator = "operador"  // alteração feita pelo próprio operador
	SourceAPI      = "api"       // oc, console, GitOps: visto pelo webhook de admissão
	SourceObserved = "observado" // diferença encontrada no cluster, sem autoria conhecida
	SourceSystem   = "sistema"   // funcionamento da própria auditoria
)

// Ações sobre objetos. Outras partes do operador podem usar as suas, como "discovery.start".
const (
	ActionCreate = "create"
	ActionUpdate = "update"
	ActionDelete = "delete"
)

// Resultado da ação.
const (
	ResultSuccess = "success"
	ResultDenied  = "denied"
	ResultError   = "error"
)

// Tipos acompanhados.
const (
	KindProfile = "NetworkPolicyProfile"
	KindPolicy  = "NetworkPolicy"
	// KindTest não é comparado com o cluster: importa quem pediu o teste, que sonda a rede.
	KindTest = "NetworkPolicyTest"
	// KindInstall guarda as opções da instalação pelo OLM. Desligar uma trava passa por ele.
	KindInstall = "NetPolOperator"
	// KindRoleBinding e KindClusterRoleBinding só são vistos pelo webhook: as concessões dos papéis do operador.
	KindRoleBinding        = "RoleBinding"
	KindClusterRoleBinding = "ClusterRoleBinding"
	// Peças da instalação que, desligadas, abrem um caminho sem trava ou sem auditoria.
	KindGuard        = "ValidatingAdmissionPolicy"
	KindGuardBinding = "ValidatingAdmissionPolicyBinding"
	KindWebhook      = "ValidatingWebhookConfiguration"
)

// tracked são os tipos comparados com o cluster periodicamente.
var tracked = map[string]bool{KindProfile: true, KindPolicy: true, KindGuard: true, KindGuardBinding: true, KindWebhook: true}

// maxDoc evita que um objeto gigante encha o volume. O hash cobre sempre o objeto inteiro.
const maxDoc = 64 << 10

// Actor é quem fez a ação.
type Actor struct {
	User   string   `json:"user,omitempty"`
	Groups []string `json:"groups,omitempty"`
	// Origin é o X-Forwarded-For recebido pela interface. Só os últimos endereços, incluídos
	// pelo router e pelo proxy, são confiáveis; os primeiros podem ter sido forjados.
	Origin string `json:"origin,omitempty"`
}

// Object é o alvo da ação.
type Object struct {
	Kind      string `json:"kind,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
}

func (o Object) key() string { return o.Kind + "/" + o.Namespace + "/" + o.Name }

func parseKey(key string) Object {
	kind, rest, _ := strings.Cut(key, "/")
	ns, name, _ := strings.Cut(rest, "/")
	return Object{Kind: kind, Namespace: ns, Name: name}
}

// Event é uma linha da auditoria. Seq, Time e Prev são preenchidos por Store.
type Event struct {
	Seq     uint64    `json:"seq"`
	Time    time.Time `json:"time"`
	Source  string    `json:"source"`
	Action  string    `json:"action"`
	Result  string    `json:"result"`
	Actor   Actor     `json:"actor"`
	Object  Object    `json:"object"`
	Profile string    `json:"profile,omitempty"`
	Message string    `json:"message,omitempty"`
	// Restored marca a alteração do operador que desfez uma mudança feita fora do perfil.
	Restored bool `json:"restored,omitempty"`
	// Before e After guardam labels, ownerReferences e spec.
	Before json.RawMessage `json:"before,omitempty"`
	After  json.RawMessage `json:"after,omitempty"`
	// State é o hash do objeto depois da ação; vazio quando ele deixou de existir.
	State string `json:"state,omitempty"`
	// Prev é o hash do registro anterior.
	Prev string `json:"prev,omitempty"`
}

// Recorder recebe os eventos. Record não devolve erro: falhar em registrar não desfaz uma
// ação que já aconteceu, e a falha aparece na interface e nos logs.
type Recorder interface {
	Record(ctx context.Context, e Event)
}

// Discard não registra nada.
type Discard struct{}

// Record ignora o evento.
func (Discard) Record(context.Context, Event) {}

type document struct {
	Labels          map[string]string       `json:"labels,omitempty"`
	OwnerReferences []metav1.OwnerReference `json:"ownerReferences,omitempty"`
	Spec            any                     `json:"spec"`
}

// Doc devolve o que se audita de um objeto. Status, managedFields e anotações ficam de fora.
func Doc(obj client.Object) json.RawMessage {
	d := document{Labels: obj.GetLabels(), OwnerReferences: obj.GetOwnerReferences()}
	switch o := obj.(type) {
	case *networkingv1.NetworkPolicy:
		d.Spec = o.Spec
	case *v1alpha1.NetworkPolicyProfile:
		d.Spec = o.Spec
	case *v1alpha1.NetworkPolicyTest:
		d.Spec = o.Spec
	case *v1alpha1.NetPolOperator:
		d.Spec = o.Spec
	case *rbacv1.RoleBinding:
		d.Spec = grant{o.RoleRef, o.Subjects}
	case *rbacv1.ClusterRoleBinding:
		d.Spec = grant{o.RoleRef, o.Subjects}
	case *admissionv1.ValidatingAdmissionPolicy:
		d.Spec = o.Spec
	case *admissionv1.ValidatingAdmissionPolicyBinding:
		d.Spec = o.Spec
	case *admissionv1.ValidatingWebhookConfiguration:
		hooks := o.DeepCopy().Webhooks
		for i := range hooks {
			hooks[i].ClientConfig.CABundle = nil // o OpenShift o preenche e renova sozinho
		}
		d.Spec = hooks
	default:
		return nil
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	return raw
}

type grant struct {
	RoleRef  rbacv1.RoleRef   `json:"roleRef"`
	Subjects []rbacv1.Subject `json:"subjects,omitempty"`
}

// ObjectOf identifica o objeto no registro.
func ObjectOf(obj client.Object) Object {
	o := Object{Namespace: obj.GetNamespace(), Name: obj.GetName()}
	switch obj.(type) {
	case *networkingv1.NetworkPolicy:
		o.Kind = KindPolicy
	case *v1alpha1.NetworkPolicyProfile:
		o.Kind = KindProfile
	case *v1alpha1.NetworkPolicyTest:
		o.Kind = KindTest
	case *v1alpha1.NetPolOperator:
		o.Kind = KindInstall
	case *rbacv1.RoleBinding:
		o.Kind = KindRoleBinding
	case *rbacv1.ClusterRoleBinding:
		o.Kind = KindClusterRoleBinding
	case *admissionv1.ValidatingAdmissionPolicy:
		o.Kind = KindGuard
	case *admissionv1.ValidatingAdmissionPolicyBinding:
		o.Kind = KindGuardBinding
	case *admissionv1.ValidatingWebhookConfiguration:
		o.Kind = KindWebhook
	}
	return o
}

// Change monta o evento de uma alteração. before é nil ao criar e after é nil ao apagar.
func Change(source string, before, after client.Object) Event {
	e := Event{Source: source, Result: ResultSuccess, Action: ActionUpdate}
	switch {
	case before == nil:
		e.Action, e.Object, e.After = ActionCreate, ObjectOf(after), Doc(after)
	case after == nil:
		e.Action, e.Object, e.Before = ActionDelete, ObjectOf(before), Doc(before)
	default:
		e.Object, e.Before, e.After = ObjectOf(after), Doc(before), Doc(after)
	}
	return e
}

func hashOf(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
