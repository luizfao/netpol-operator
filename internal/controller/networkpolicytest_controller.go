package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/nettest"
)

const (
	testFinalizer = "netpol.luizfao.github.io/test-pods"
	testPoll      = 2 * time.Second
	// testTimeout é menor que a vida dos pods, para o motivo da falha ainda poder ser lido.
	testTimeout = nettest.PodLifetime - 2*time.Minute

	accessGuard = "netpol-operator-test-access"
	// guardDelay é a folga para a API passar a aplicar uma trava recém-criada.
	guardDelay = 10 * time.Second
)

// NetworkPolicyTestReconciler executa os testes. As permissões dele ficam em config/tests, e
// não em marcadores, porque só são concedidas quando a função é instalada.
type NetworkPolicyTestReconciler struct {
	client.Client
	// Reader não usa cache: guardar todos os pods do cluster custaria memória demais.
	Reader            client.Reader
	Scheme            *runtime.Scheme
	Planner           nettest.Planner
	OperatorNamespace string
	Image             string
	PullPolicy        corev1.PullPolicy
	// Monitoring permite ao teste trocar o monitoramento do namespace. Exige as permissões de
	// config/effectiveness.
	Monitoring bool
	Audit      audit.Recorder
}

// errTest é uma falha que não se resolve tentando de novo.
type errTest struct{ msg string }

func (e errTest) Error() string { return e.msg }

// SetupWithManager registra o controller.
func (r *NetworkPolicyTestReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Audit == nil {
		r.Audit = audit.Discard{}
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.NetworkPolicyTest{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("networkpolicytest").
		Complete(r)
}

// Reconcile avança o teste uma etapa: sobe os pods que escutam, calcula o que as policies
// definem, sobe os pods que conectam e compara.
func (r *NetworkPolicyTestReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var t v1alpha1.NetworkPolicyTest
	if err := r.Get(ctx, req.NamespacedName, &t); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !t.DeletionTimestamp.IsZero() || t.Status.CompletionTime != nil {
		if !controllerutil.ContainsFinalizer(&t, testFinalizer) {
			return ctrl.Result{}, nil
		}
		if err := r.cleanup(ctx, &t); err != nil {
			return ctrl.Result{}, err
		}
		if wait, err := r.restoreMonitoring(ctx, &t); err != nil || wait > 0 {
			return ctrl.Result{RequeueAfter: wait}, err
		}
		controllerutil.RemoveFinalizer(&t, testFinalizer)
		return ctrl.Result{}, r.Update(ctx, &t)
	}
	if controllerutil.AddFinalizer(&t, testFinalizer) {
		if err := r.Update(ctx, &t); err != nil {
			return ctrl.Result{}, err
		}
	}
	before := t.DeepCopy()
	if t.Status.StartTime == nil {
		now := metav1.Now()
		t.Status.StartTime, t.Status.Phase = &now, v1alpha1.TestRunning
	}

	var done bool
	var err error
	if before.Status.StartTime == nil {
		err = r.checkGuarded(ctx, &t)
	}
	if err == nil {
		done, err = r.advance(ctx, &t)
	}
	var fatal errTest
	switch {
	case errors.As(err, &fatal), apierrors.IsForbidden(err), apierrors.IsInvalid(err):
		t.Status.Phase, t.Status.Message, done = v1alpha1.TestError, err.Error(), true
	case err != nil:
		return ctrl.Result{}, err
	case !done && time.Since(t.Status.StartTime.Time) > testTimeout:
		t.Status.Phase, t.Status.Message, done = v1alpha1.TestError, "tempo esgotado; última etapa: "+t.Status.Message, true
	}
	if done {
		now := metav1.Now()
		t.Status.CompletionTime = &now
		logf.FromContext(ctx).Info("teste encerrado", "situação", t.Status.Phase, "divergentes", t.Status.Failed)
	}
	if err := r.Status().Patch(ctx, &t, client.MergeFrom(before)); err != nil {
		return ctrl.Result{}, err
	}
	if done {
		return ctrl.Result{RequeueAfter: time.Millisecond}, nil // volta para apagar os pods
	}
	return ctrl.Result{RequeueAfter: testPoll}, nil
}

// checkGuarded recusa um teste criado antes da trava de acesso. O OLM entrega o CRD, e o direito de
// criar testes a quem tem edit em um namespace, antes de o instalador criar a trava; ligar os testes
// depois executaria o que ficou esperando. Só a instalação pelo catálogo tem esta trava e precisa dela.
func (r *NetworkPolicyTestReconciler) checkGuarded(ctx context.Context, t *v1alpha1.NetworkPolicyTest) error {
	for _, guard := range []client.Object{&admissionv1.ValidatingAdmissionPolicy{}, &admissionv1.ValidatingAdmissionPolicyBinding{}} {
		if err := r.Reader.Get(ctx, client.ObjectKey{Name: accessGuard}, guard); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			return err
		}
		if t.CreationTimestamp.Before(&metav1.Time{Time: guard.GetCreationTimestamp().Add(guardDelay)}) {
			return errTest{"o teste foi criado antes da trava que confere quem pode criar testes; crie outro"}
		}
	}
	return nil
}

func (r *NetworkPolicyTestReconciler) advance(ctx context.Context, t *v1alpha1.NetworkPolicyTest) (bool, error) {
	if t.Namespace == r.OperatorNamespace {
		return false, errTest{"o namespace do operador serve de controle e não pode ser testado"}
	}
	if err := r.checkLabels(ctx, t); err != nil {
		return false, err
	}
	if ready, err := r.applyMonitoring(ctx, t); err != nil || !ready {
		return false, err
	}
	listening := map[string]*corev1.Pod{}
	for _, ns := range []string{t.Namespace, r.OperatorNamespace} {
		pod, err := r.ensurePod(ctx, t, ns, "servidor", "")
		if err != nil {
			return false, err
		}
		if pod.Status.Phase != corev1.PodRunning || pod.Status.PodIP == "" {
			return false, waiting(t, pod)
		}
		listening[ns] = pod
	}
	if len(t.Status.Checks) == 0 {
		checks, err := r.Planner.Plan(ctx, t, listening[t.Namespace], listening[r.OperatorNamespace])
		if err != nil {
			return false, err
		}
		// Grava o esperado antes de conectar, para uma mudança de policy no meio não o alterar.
		t.Status.Checks, t.Status.Message = checks, "testando as conexões"
		return false, nil
	}

	results := map[string]string{}
	for _, ns := range []string{t.Namespace, r.OperatorNamespace} {
		pod, err := r.ensurePod(ctx, t, ns, "cliente", nettest.Targets(r.from(t, ns)))
		if err != nil {
			return false, err
		}
		if pod.Status.Phase != corev1.PodSucceeded {
			return false, waiting(t, pod)
		}
		if s := pod.Status.ContainerStatuses; len(s) > 0 && s[0].State.Terminated != nil {
			results[ns] = s[0].State.Terminated.Message
		}
		if len(results[ns]) != len(r.from(t, ns)) {
			return false, errTest{"o pod " + pod.Name + " não devolveu o resultado completo"}
		}
	}
	r.judge(t, results)
	return true, nil
}

// from devolve as conexões que partem de um namespace. As de saída também partem do controle.
func (r *NetworkPolicyTestReconciler) from(t *v1alpha1.NetworkPolicyTest, ns string) []v1alpha1.TestCheck {
	return slices.DeleteFunc(slices.Clone(t.Status.Checks), func(c v1alpha1.TestCheck) bool {
		return c.Address == "" || c.Source != ns && (ns != r.OperatorNamespace || c.Direction != nettest.Egress)
	})
}

func (r *NetworkPolicyTestReconciler) judge(t *v1alpha1.NetworkPolicyTest, results map[string]string) {
	next := map[string]int{}
	take := func(ns string) byte {
		b := results[ns][next[ns]]
		next[ns]++
		return b
	}
	s := &t.Status
	s.Passed, s.Failed, s.Inconclusive = 0, 0, 0
	for i := range s.Checks {
		c := &s.Checks[i]
		if c.Address != "" {
			direct, control := take(c.Source), byte(0)
			if c.Direction == nettest.Egress {
				control = take(r.OperatorNamespace)
			}
			nettest.Judge(c, direct, control)
		}
		switch c.Result {
		case v1alpha1.ResultPass:
			s.Passed++
		case v1alpha1.ResultFail:
			s.Failed++
		default:
			s.Inconclusive++
		}
	}
	s.Phase, s.Message = v1alpha1.TestCompleted, "o tráfego seguiu as policies"
	if s.Failed > 0 {
		s.Message = fmt.Sprintf("conexões que contrariaram as policies: %d", s.Failed)
	}
}

// checkLabels recusa labels que fariam o pod de teste receber tráfego da aplicação.
func (r *NetworkPolicyTestReconciler) checkLabels(ctx context.Context, t *v1alpha1.NetworkPolicyTest) error {
	if len(t.Spec.PodLabels) == 0 || len(t.Status.Checks) > 0 {
		return nil
	}
	var svcs corev1.ServiceList
	if err := r.List(ctx, &svcs, client.InNamespace(t.Namespace)); err != nil {
		return err
	}
	for _, s := range svcs.Items {
		if s.Spec.PublishNotReadyAddresses && len(s.Spec.Selector) > 0 && labels.SelectorFromSet(s.Spec.Selector).Matches(labels.Set(t.Spec.PodLabels)) {
			return errTest{"com estes labels, os pods de teste entrariam no Service " + s.Name + ", que inclui pods não prontos (publishNotReadyAddresses), e receberiam tráfego da aplicação; deixe os labels em branco ou use outros"}
		}
	}
	return nil
}

func podName(t *v1alpha1.NetworkPolicyTest, role string) string {
	return "netpol-teste-" + string(t.UID) + "-" + role
}

func (r *NetworkPolicyTestReconciler) ensurePod(ctx context.Context, t *v1alpha1.NetworkPolicyTest, ns, role, targets string) (*corev1.Pod, error) {
	o := nettest.PodOptions{Namespace: ns, Name: podName(t, role), TestUID: string(t.UID),
		Image: r.Image, PullPolicy: r.PullPolicy, Targets: targets}
	var pod corev1.Pod
	err := r.Reader.Get(ctx, client.ObjectKey{Namespace: ns, Name: o.Name}, &pod)
	if err == nil && pod.Labels[nettest.LabelTest] != o.TestUID {
		return nil, errTest{"já existe outro pod chamado " + o.Name}
	}
	if !apierrors.IsNotFound(err) {
		return &pod, err
	}
	if ns == t.Namespace {
		o.Labels = t.Spec.PodLabels
		o.Owner = metav1.NewControllerRef(t, v1alpha1.GroupVersion.WithKind("NetworkPolicyTest"))
	}
	created := nettest.NewPod(o)
	return created, r.Create(ctx, created)
}

// waiting explica na tela por que o teste não avançou.
func waiting(t *v1alpha1.NetworkPolicyTest, pod *corev1.Pod) error {
	t.Status.Message = "aguardando o pod " + pod.Name + " em " + pod.Namespace
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			t.Status.Message += ": " + c.Message
		}
	}
	for _, c := range pod.Status.ContainerStatuses {
		if w := c.State.Waiting; w != nil && w.Message != "" {
			t.Status.Message += ": " + w.Message
		}
	}
	if pod.Status.Phase == corev1.PodFailed {
		return errTest{"o pod " + pod.Name + " falhou: " + pod.Status.Reason + " " + pod.Status.Message}
	}
	return nil
}

func (r *NetworkPolicyTestReconciler) cleanup(ctx context.Context, t *v1alpha1.NetworkPolicyTest) error {
	for _, ns := range []string{t.Namespace, r.OperatorNamespace} {
		for _, role := range []string{"servidor", "cliente"} {
			var pod corev1.Pod
			err := r.Reader.Get(ctx, client.ObjectKey{Namespace: ns, Name: podName(t, role)}, &pod)
			if err == nil && pod.Labels[nettest.LabelTest] == string(t.UID) {
				err = r.Delete(ctx, &pod)
			}
			if client.IgnoreNotFound(err) != nil {
				return err
			}
		}
	}
	return nil
}
