package audit

import (
	"context"
	"fmt"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

// +kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=validatingadmissionpolicies;validatingadmissionpolicybindings,resourceNames=netpol-operator-networkpolicy-guard;netpol-operator-test-pods;netpol-operator-test-monitoring;netpol-operator-test-access;netpol-operator-namespace-annotation,verbs=get
// +kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=validatingwebhookconfigurations,resourceNames=netpol-operator-audit,verbs=get

const (
	guardName   = "netpol-operator-networkpolicy-guard"
	podGuard    = "netpol-operator-test-pods"
	testGuard   = "netpol-operator-test-monitoring"
	accessGuard = "netpol-operator-test-access"
	nsGuard     = "netpol-operator-namespace-annotation"
	webhookName = "netpol-operator-audit"
)

// Watcher compara o cluster com o último estado registrado. Ele encontra o que o webhook não
// viu, inclusive com o operador parado, e registros de pedidos que não se confirmaram.
type Watcher struct {
	Store *Store
	// Client lê do cache; Live lê direto da API as peças da instalação.
	Client client.Client
	Live   client.Reader
	// Interval é o tempo entre comparações.
	Interval time.Duration

	hashes  map[string]cached
	pending map[string]diff
}

type cached struct{ version, hash string }

type diff struct{ known, actual string }

// seen é um objeto encontrado no cluster; obj é nil se só o hash é conhecido.
type seen struct {
	id   Object
	hash string
	obj  client.Object
}

// Start compara até o contexto terminar.
func (w *Watcher) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("audit")
	tick := time.NewTicker(w.Interval)
	defer tick.Stop()
	for {
		if err := w.sweep(ctx); err != nil && ctx.Err() == nil {
			log.Error(err, "falha ao comparar o cluster com a auditoria")
		}
		if err := w.Store.maintain(ctx); err != nil {
			log.Error(err, "falha na manutenção da auditoria")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// sweep registra uma diferença só quando ela se repete em duas comparações seguidas: o cache
// e o registro de uma mesma alteração não chegam juntos.
func (w *Watcher) sweep(ctx context.Context) error {
	known, baseline := w.Store.knownStates()
	actual, err := w.observe(ctx, known)
	if err != nil {
		return err
	}
	if !baseline {
		w.start(ctx, actual)
		return nil
	}
	found := map[string]diff{}
	check := func(key string, d diff, report func()) {
		switch {
		case d.known == d.actual:
		case w.pending[key] == d && w.confirmed(ctx, key, d):
			report()
		default:
			found[key] = d
		}
	}
	for key, s := range actual {
		check(key, diff{known[key], s.hash}, func() { w.report(ctx, s, known[key]) })
	}
	for key := range known {
		if _, ok := actual[key]; !ok {
			check(key, diff{known[key], ""}, func() { w.report(ctx, seen{id: parseKey(key)}, known[key]) })
		}
	}
	w.pending = found
	return nil
}

// confirmed confere a diferença direto na API. Com a conexão interrompida, o cache fica atrás do
// registro do webhook, e o que ele ainda não viu pareceria apagado ou alterado.
func (w *Watcher) confirmed(ctx context.Context, key string, d diff) bool {
	id := parseKey(key)
	var obj client.Object
	switch id.Kind {
	case KindPolicy:
		obj = &networkingv1.NetworkPolicy{}
	case KindProfile:
		obj = &v1alpha1.NetworkPolicyProfile{}
	default:
		return true // as peças da instalação já são lidas direto da API
	}
	actual := ""
	err := w.Live.Get(ctx, client.ObjectKey{Namespace: id.Namespace, Name: id.Name}, obj)
	switch {
	case err == nil:
		if obj.GetDeletionTimestamp() == nil {
			actual = hashOf(Doc(obj))
		}
	case !apierrors.IsNotFound(err):
		logf.FromContext(ctx).Error(err, "não foi possível conferir", "tipo", id.Kind, "nome", id.Name)
		return false
	}
	return actual == d.actual
}

func (w *Watcher) start(ctx context.Context, actual map[string]seen) {
	states := make(map[string]string, len(actual))
	count := map[string]int{}
	for key, s := range actual {
		states[key] = s.hash
		count[s.id.Kind]++
	}
	w.Store.setBaseline(states)
	w.Store.Record(ctx, Event{Source: SourceSystem, Action: "audit.baseline", Result: ResultSuccess,
		Message: fmt.Sprintf("ponto de partida: %d perfis e %d NetworkPolicies já existiam; alterações anteriores são desconhecidas",
			count[KindProfile], count[KindPolicy])})
}

const unknownAuthor = "o estado no cluster difere do último registrado: alteração sem autoria conhecida, ou pedido registrado que não se confirmou"

func (w *Watcher) report(ctx context.Context, s seen, known string) {
	e := Event{Source: SourceObserved, Action: ActionUpdate, Result: ResultSuccess, Object: s.id, State: s.hash, Message: unknownAuthor}
	switch {
	case known == "":
		e.Action = ActionCreate
	case s.hash == "":
		e.Action = ActionDelete
	}
	if s.obj != nil {
		e.After = Doc(s.obj)
		if m := lastManager(s.obj); m != "" {
			e.Message += "; última ferramenta em managedFields: " + m
		}
	}
	w.Store.Record(ctx, e)
}

// observe devolve o hash atual de cada objeto acompanhado.
func (w *Watcher) observe(ctx context.Context, known map[string]string) (map[string]seen, error) {
	out := map[string]seen{}
	hashes := map[string]cached{}
	add := func(obj client.Object) {
		if obj.GetDeletionTimestamp() != nil {
			return // a exclusão já foi pedida; só falta terminar
		}
		id := ObjectOf(obj)
		key := id.key()
		version := string(obj.GetUID()) + "/" + obj.GetResourceVersion()
		c, ok := w.hashes[key]
		if !ok || c.version != version {
			c = cached{version, hashOf(Doc(obj))}
		}
		hashes[key] = c
		out[key] = seen{id, c.hash, obj}
	}

	// Só leitura: evita copiar todas as policies do cluster a cada comparação.
	var policies networkingv1.NetworkPolicyList
	if err := w.Client.List(ctx, &policies, client.UnsafeDisableDeepCopy); err != nil {
		return nil, err
	}
	for i := range policies.Items {
		add(&policies.Items[i])
	}
	var profiles v1alpha1.NetworkPolicyProfileList
	if err := w.Client.List(ctx, &profiles, client.UnsafeDisableDeepCopy); err != nil {
		return nil, err
	}
	for i := range profiles.Items {
		add(&profiles.Items[i])
	}
	for _, obj := range []client.Object{
		&admissionv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: guardName}},
		&admissionv1.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: guardName}},
		&admissionv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: podGuard}},
		&admissionv1.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: podGuard}},
		&admissionv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: testGuard}},
		&admissionv1.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: testGuard}},
		&admissionv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: accessGuard}},
		&admissionv1.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: accessGuard}},
		&admissionv1.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: nsGuard}},
		&admissionv1.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: nsGuard}},
		&admissionv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: webhookName}},
	} {
		id := ObjectOf(obj)
		err := w.Live.Get(ctx, client.ObjectKeyFromObject(obj), obj)
		switch {
		case err == nil:
			add(obj)
		case !apierrors.IsNotFound(err):
			// Sem resposta não dá para dizer que mudou.
			logf.FromContext(ctx).Error(err, "não foi possível conferir", "tipo", id.Kind, "nome", id.Name)
			if h := known[id.key()]; h != "" {
				out[id.key()] = seen{id: id, hash: h}
			}
		}
	}
	w.hashes = hashes
	return out, nil
}

// lastManager é uma pista, não prova: o cliente escolhe o próprio nome.
func lastManager(obj client.Object) string {
	var name string
	var at time.Time
	for _, m := range obj.GetManagedFields() {
		if m.Time != nil && m.Subresource == "" && !m.Time.Time.Before(at) {
			name, at = m.Manager, m.Time.Time
		}
	}
	return name
}
