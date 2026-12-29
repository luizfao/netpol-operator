/*
Licensed under the Apache License, Version 2.0 (the "License").
*/

package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/cluster"
	"github.com/luizfao/netpol-operator/internal/profile"
)

const (
	// Um conflito ou uma recusa da API só some quando alguém muda a policy alheia, a cota ou uma
	// trava, que não são observadas.
	refusedRetry = 5 * time.Minute
	// DNS, VIPs e configuração de rede não são observados; os nós são.
	clusterRefresh = 10 * time.Minute
)

// NetworkPolicyProfileReconciler aplica cada perfil aos namespaces que ele escolhe.
type NetworkPolicyProfileReconciler struct {
	client.Client
	// Reader não usa cache: as cotas só são lidas antes de criar policies.
	Reader client.Reader
	Scheme *runtime.Scheme
	// OperatorNamespace é tratado como namespace de sistema.
	OperatorNamespace string
	// Discover devolve os IPs do cluster para as regras de clusterEgress.
	Discover func(context.Context) (*cluster.Facts, error)
	// Audit recebe cada alteração feita nas NetworkPolicies. Opcional.
	Audit audit.Recorder

	// applied guarda o que esta execução gravou em cada policy. Se o desejado continua igual e
	// o cluster mudou, a mudança veio de fora do perfil. Só o laço de reconciliação o usa.
	applied map[client.ObjectKey]networkingv1.NetworkPolicySpec
}

const restoredReason = "desfez uma alteração feita fora do perfil"

// restores diz se gravar want desfaz uma mudança alheia, e não uma edição do perfil.
func (r *NetworkPolicyProfileReconciler) restores(want *networkingv1.NetworkPolicy) bool {
	last, ok := r.applied[client.ObjectKeyFromObject(want)]
	return ok && equality.Semantic.DeepEqual(last, want.Spec)
}

func (r *NetworkPolicyProfileReconciler) remember(np *networkingv1.NetworkPolicy) {
	if r.applied == nil {
		r.applied = map[client.ObjectKey]networkingv1.NetworkPolicySpec{}
	}
	r.applied[client.ObjectKeyFromObject(np)] = *np.Spec.DeepCopy()
}

// forget descarta as policies de um namespace excluído: recriá-lo não é desfazer nada.
func (r *NetworkPolicyProfileReconciler) forget(gone func(ns string) bool) {
	maps.DeleteFunc(r.applied, func(k client.ObjectKey, _ networkingv1.NetworkPolicySpec) bool { return gone(k.Namespace) })
}

// forgetProfile faz o mesmo para um perfil excluído ou em simulação.
func (r *NetworkPolicyProfileReconciler) forgetProfile(name string) {
	maps.DeleteFunc(r.applied, func(k client.ObjectKey, _ networkingv1.NetworkPolicySpec) bool {
		i := strings.LastIndex(k.Name, ".") // o nome da policy não tem ponto; o do perfil pode ter
		return i > 0 && k.Name[:i] == name
	})
}

// +kubebuilder:rbac:groups=netpol.luizfao.github.io,resources=networkpolicyprofiles,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups=netpol.luizfao.github.io,resources=networkpolicyprofiles/status,verbs=patch
// +kubebuilder:rbac:groups=netpol.luizfao.github.io,resources=networkpolicyprofiles/finalizers,verbs=update
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=resourcequotas,verbs=list

// Reconcile leva todos os namespaces do perfil ao estado desejado.
func (r *NetworkPolicyProfileReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var p v1alpha1.NetworkPolicyProfile
	if err := r.Get(ctx, req.NamespacedName, &p); err != nil {
		r.forgetProfile(req.Name)
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if p.Spec.Mode == v1alpha1.ModeDryRun {
		r.forgetProfile(p.Name)
	}
	if !p.DeletionTimestamp.IsZero() {
		// As policies têm ownerReference para o perfil: o garbage collector as remove.
		r.forgetProfile(p.Name)
		return ctrl.Result{}, nil
	}

	var namespaces corev1.NamespaceList
	if err := r.List(ctx, &namespaces); err != nil {
		return ctrl.Result{}, err
	}
	owned, err := r.ownedPolicies(ctx, &p)
	if err != nil {
		return ctrl.Result{}, err
	}

	var facts *cluster.Facts
	var desired []*networkingv1.NetworkPolicy
	var renderErr, retry error // retry: falha passageira de descoberta, vale tentar de novo
	if profile.NeedsCluster(&p) {
		facts, retry = r.Discover(ctx)
		renderErr = retry
	}
	if renderErr == nil {
		desired, renderErr = profile.Render(&p, facts)
	}

	var (
		statuses []v1alpha1.NamespaceStatus
		errs     []error
		targets  = map[string]bool{}
		existing = map[string]bool{}
	)
	for i := range namespaces.Items {
		ns := &namespaces.Items[i]
		existing[ns.Name] = true
		if !ns.DeletionTimestamp.IsZero() {
			targets[ns.Name] = true // o próprio namespace está levando as policies embora
			r.forget(func(n string) bool { return n == ns.Name })
			continue
		}
		match := profile.Matches(&p, ns)
		if match == profile.NoMatch {
			continue
		}
		if profile.IsSystem(ns.Name, r.OperatorNamespace) && !profile.SystemAllowed(&p, ns.Name) {
			if match == profile.ByPattern {
				continue // "*" quer dizer as aplicações; só avisa quando o namespace foi citado
			}
			statuses = append(statuses, v1alpha1.NamespaceStatus{
				Name: ns.Name, State: v1alpha1.StateBlocked,
				Message: "namespace de sistema: inclua-o em spec.allowedSystemNamespaces para liberar",
			})
			continue
		}
		targets[ns.Name] = true
		if renderErr != nil {
			// As policies que já existem ficam como estão.
			statuses = append(statuses, v1alpha1.NamespaceStatus{Name: ns.Name, State: v1alpha1.StateError, Message: renderErr.Error()})
			continue
		}
		st, err := r.syncNamespace(ctx, &p, ns.Name, desired, owned[ns.Name])
		statuses = append(statuses, st)
		if err != nil {
			errs = append(errs, fmt.Errorf("namespace %s: %w", ns.Name, err))
		}
	}

	r.forget(func(n string) bool { return !existing[n] })

	for _, name := range p.Spec.Namespaces {
		if !strings.Contains(name, "*") && !existing[name] {
			statuses = append(statuses, v1alpha1.NamespaceStatus{
				Name: name, State: v1alpha1.StateNotFound, Message: "o namespace não existe; o perfil vale assim que ele for criado",
			})
		}
	}

	// Namespaces que o perfil deixou de escolher ou de poder usar.
	if p.Spec.Mode != v1alpha1.ModeDryRun {
		for ns, list := range owned {
			if targets[ns] {
				continue
			}
			for _, np := range list {
				if err := r.deletePolicy(ctx, &p, np, "o namespace deixou de ser escolhido pelo perfil"); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}

	if err := r.updateStatus(ctx, &p, statuses); err != nil {
		errs = append(errs, err)
	}
	if retry != nil {
		errs = append(errs, fmt.Errorf("descobrindo os IPs do cluster: %w", retry))
	}
	if err := errors.Join(errs...); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: nextCheck(&p, statuses)}, nil
}

// nextCheck é quando conferir de novo o que não é observado; zero dispensa.
func nextCheck(p *v1alpha1.NetworkPolicyProfile, statuses []v1alpha1.NamespaceStatus) time.Duration {
	switch {
	case slices.ContainsFunc(statuses, func(s v1alpha1.NamespaceStatus) bool {
		return s.State == v1alpha1.StateConflict || s.State == v1alpha1.StateError
	}):
		return refusedRetry
	case profile.NeedsCluster(p):
		return clusterRefresh
	}
	return 0
}

// ownedPolicies devolve as policies que pertencem ao perfil, por namespace.
func (r *NetworkPolicyProfileReconciler) ownedPolicies(ctx context.Context, p *v1alpha1.NetworkPolicyProfile) (map[string][]*networkingv1.NetworkPolicy, error) {
	var list networkingv1.NetworkPolicyList
	if err := r.List(ctx, &list); err != nil {
		return nil, err
	}
	out := map[string][]*networkingv1.NetworkPolicy{}
	for i := range list.Items {
		if np := &list.Items[i]; profile.Owns(p, np) {
			out[np.Namespace] = append(out[np.Namespace], np)
		}
	}
	return out, nil
}

// wasApplied diz se esta mesma versão do perfil já estava em dia no namespace. Nesse caso todos
// os nomes dela já eram do operador, e uma policy que deixou de parecer dele foi adulterada:
// sem isto, trocar os labels e o dono bastaria para o operador desistir de desfazer a mudança.
// É o que resta depois de um reinício; antes dele, applied sabe mais, porque uma falha passageira
// troca a situação do namespace no status.
func wasApplied(p *v1alpha1.NetworkPolicyProfile, ns string) bool {
	return p.Status.ObservedGeneration == p.Generation && slices.ContainsFunc(p.Status.Namespaces,
		func(s v1alpha1.NamespaceStatus) bool { return s.Name == ns && s.State == v1alpha1.StateApplied })
}

// syncNamespace aplica o perfil em um namespace. Todas as mudanças são antes validadas
// em dry-run no servidor: aplicar o bloqueio geral e falhar na liberação de DNS, por
// exemplo, deixaria as aplicações sem rede.
func (r *NetworkPolicyProfileReconciler) syncNamespace(ctx context.Context, p *v1alpha1.NetworkPolicyProfile, ns string, desired, owned []*networkingv1.NetworkPolicy) (v1alpha1.NamespaceStatus, error) {
	st := v1alpha1.NamespaceStatus{Name: ns}
	fail := func(err error) (v1alpha1.NamespaceStatus, error) {
		st.State, st.Message = v1alpha1.StateError, err.Error()
		if apierrors.IsInvalid(err) || apierrors.IsForbidden(err) && !apierrors.HasStatusCause(err, corev1.NamespaceTerminatingCause) {
			// Repetir não resolve um perfil inválido; uma mudança nele dispara nova tentativa.
			return st, nil
		}
		return st, err
	}

	var create, update []*networkingv1.NetworkPolicy
	current := map[string]*networkingv1.NetworkPolicy{}
	stale := map[string]*networkingv1.NetworkPolicy{}
	for _, np := range owned {
		stale[np.Name] = np
	}
	for _, tmpl := range desired {
		want := tmpl.DeepCopy()
		want.Namespace = ns
		if err := controllerutil.SetControllerReference(p, want, r.Scheme); err != nil {
			return fail(err)
		}
		have, ok := stale[want.Name]
		delete(stale, want.Name)
		if !ok {
			var other networkingv1.NetworkPolicy
			err := r.Get(ctx, client.ObjectKeyFromObject(want), &other)
			if apierrors.IsNotFound(err) {
				create = append(create, want)
				continue
			}
			if err != nil {
				return fail(err)
			}
			if _, ours := r.applied[client.ObjectKeyFromObject(want)]; !ours && !wasApplied(p, ns) {
				st.State = v1alpha1.StateConflict
				st.Message = fmt.Sprintf("já existe a NetworkPolicy %q, que não foi criada pelo operador; nada foi alterado", want.Name)
				return st, nil
			}
			logf.FromContext(ctx).Info("policy do perfil perdeu a identificação do operador e será restaurada",
				"namespace", ns, "policy", want.Name)
			have = &other
		}
		merged := have.DeepCopy()
		if merged.Labels == nil {
			merged.Labels = map[string]string{}
		}
		maps.Copy(merged.Labels, want.Labels)
		merged.OwnerReferences = want.OwnerReferences
		merged.Spec = want.Spec
		if !equality.Semantic.DeepEqual(have, merged) {
			update = append(update, merged)
			current[want.Name] = have
		} else if p.Spec.Mode != v1alpha1.ModeDryRun {
			r.remember(want)
		}
	}

	if err := r.checkQuota(ctx, ns, len(create)); err != nil {
		return fail(err)
	}
	for _, np := range create {
		if err := r.Create(ctx, np.DeepCopy(), client.DryRunAll); err != nil {
			return fail(err)
		}
	}
	for _, np := range update {
		if err := r.Update(ctx, np.DeepCopy(), client.DryRunAll); err != nil {
			return fail(err)
		}
	}
	if p.Spec.Mode == v1alpha1.ModeDryRun {
		st.State = v1alpha1.StateDryRun
		st.Message = fmt.Sprintf("criaria %d, atualizaria %d e removeria %d policies", len(create), len(update), len(stale))
		return st, nil
	}

	// Por último, a policy que só bloqueia: uma interrupção no meio não a deixa sem as que liberam.
	slices.SortStableFunc(create, func(a, b *networkingv1.NetworkPolicy) int {
		return rules(b) - rules(a)
	})
	for _, np := range create {
		restored := r.restores(np)
		err := r.Create(ctx, np)
		r.record(ctx, p, nil, np, err, "", restored)
		if err != nil {
			return fail(err)
		}
		r.remember(np)
	}
	for _, np := range update {
		restored := r.restores(np)
		err := r.Update(ctx, np)
		if !apierrors.IsConflict(err) { // o cache estava atrasado; a próxima tentativa registra
			r.record(ctx, p, current[np.Name], np, err, "", restored)
		}
		if err != nil {
			return fail(err)
		}
		r.remember(np)
	}
	for _, np := range stale {
		if err := r.deletePolicy(ctx, p, np, "a policy saiu do perfil"); err != nil {
			return fail(err)
		}
	}
	if n := len(create) + len(update) + len(stale); n > 0 {
		logf.FromContext(ctx).Info("namespace sincronizado", "namespace", ns,
			"criadas", len(create), "atualizadas", len(update), "removidas", len(stale))
	}
	st.State = v1alpha1.StateApplied
	return st, nil
}

// rules é 1 se a policy libera algo e 0 se só bloqueia.
func rules(np *networkingv1.NetworkPolicy) int {
	return min(1, len(np.Spec.Ingress)+len(np.Spec.Egress))
}

const quotaResource = "count/networkpolicies.networking.k8s.io"

// checkQuota confere se n policies novas cabem nas cotas do namespace. O dry-run não ajuda aqui: ele
// valida uma de cada vez, sem somar, e o namespace ficaria com só uma parte das policies.
func (r *NetworkPolicyProfileReconciler) checkQuota(ctx context.Context, ns string, n int) error {
	if n == 0 {
		return nil
	}
	var list corev1.ResourceQuotaList
	if err := r.Reader.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return err
	}
	for i := range list.Items {
		q := &list.Items[i]
		hard, limited := q.Spec.Hard[quotaResource]
		if !limited {
			continue
		}
		if used := q.Status.Used[quotaResource]; used.Value()+int64(n) > hard.Value() {
			return apierrors.NewForbidden(networkingv1.Resource("networkpolicies"), "", fmt.Errorf(
				"faltam %d policies, e a cota %s permite %d, com %d em uso; nada foi alterado", n, q.Name, hard.Value(), used.Value()))
		}
	}
	return nil
}

func (r *NetworkPolicyProfileReconciler) deletePolicy(ctx context.Context, p *v1alpha1.NetworkPolicyProfile, np *networkingv1.NetworkPolicy, reason string) error {
	err := r.Delete(ctx, np)
	delete(r.applied, client.ObjectKeyFromObject(np))
	if apierrors.IsNotFound(err) {
		return nil // outra pessoa apagou antes; não é uma ação do operador
	}
	r.record(ctx, p, np, nil, err, reason, false)
	return err
}

// record registra o que o operador fez e a versão do perfil que motivou.
func (r *NetworkPolicyProfileReconciler) record(ctx context.Context, p *v1alpha1.NetworkPolicyProfile, before, after client.Object, err error, reason string, restored bool) {
	if r.Audit == nil {
		return
	}
	e := audit.Change(audit.SourceOperator, before, after)
	e.Actor.User, e.Profile = "netpol-operator", p.Name
	e.Message = fmt.Sprintf("perfil %s, geração %d", p.Name, p.Generation)
	if restored && err == nil {
		e.Restored, reason = true, restoredReason
	}
	if reason != "" {
		e.Message += ": " + reason
	}
	if err != nil {
		e.Result = audit.ResultError
		e.Message += ": " + err.Error()
	}
	r.Audit.Record(ctx, e)
}

func (r *NetworkPolicyProfileReconciler) updateStatus(ctx context.Context, p *v1alpha1.NetworkPolicyProfile, statuses []v1alpha1.NamespaceStatus) error {
	sort.Slice(statuses, func(i, j int) bool { return statuses[i].Name < statuses[j].Name })
	before := p.DeepCopy()
	p.Status.ObservedGeneration = p.Generation
	p.Status.Namespaces = statuses
	p.Status.MatchedNamespaces = 0
	p.Status.AppliedNamespaces = 0
	problems := 0
	for _, s := range statuses {
		if s.State != v1alpha1.StateNotFound {
			p.Status.MatchedNamespaces++
		}
		switch s.State {
		case v1alpha1.StateApplied:
			p.Status.AppliedNamespaces++
		case v1alpha1.StateDryRun, v1alpha1.StateNotFound:
		default:
			problems++
		}
	}
	cond := metav1.Condition{
		Type: "Ready", Status: metav1.ConditionTrue, Reason: "Synced",
		Message: "perfil em dia em todos os namespaces escolhidos", ObservedGeneration: p.Generation,
	}
	switch {
	case problems > 0:
		cond.Status, cond.Reason = metav1.ConditionFalse, "NamespacesPending"
		cond.Message = fmt.Sprintf("%d namespace(s) sem as policies; veja status.namespaces", problems)
	case p.Spec.Mode == v1alpha1.ModeDryRun:
		cond.Reason, cond.Message = "DryRun", "modo de simulação: nada é alterado no cluster"
	}
	meta.SetStatusCondition(&p.Status.Conditions, cond)
	if equality.Semantic.DeepEqual(before.Status, p.Status) {
		return nil
	}
	return client.IgnoreNotFound(r.Status().Patch(ctx, p, client.MergeFrom(before)))
}

// profilesForNamespace é chamado com o objeto antigo e com o novo em cada atualização,
// então remover a anotação também dispara o perfil que estava nela.
func (r *NetworkPolicyProfileReconciler) profilesForNamespace(ctx context.Context, obj client.Object) []reconcile.Request {
	ns, ok := obj.(*corev1.Namespace)
	if !ok {
		return nil
	}
	var list v1alpha1.NetworkPolicyProfileList
	if err := r.List(ctx, &list); err != nil {
		logf.FromContext(ctx).Error(err, "falha ao listar perfis")
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		if profile.Matches(&list.Items[i], ns) != profile.NoMatch {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Name: list.Items[i].Name}})
		}
	}
	return reqs
}

// profilesUsingCluster são os perfis a recalcular quando um nó entra, sai ou muda de IP.
func (r *NetworkPolicyProfileReconciler) profilesUsingCluster(ctx context.Context, _ client.Object) []reconcile.Request {
	var list v1alpha1.NetworkPolicyProfileList
	if err := r.List(ctx, &list); err != nil {
		logf.FromContext(ctx).Error(err, "falha ao listar perfis")
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		if profile.NeedsCluster(&list.Items[i]) {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Name: list.Items[i].Name}})
		}
	}
	return reqs
}

// nodeAddressChanged ignora os heartbeats dos nós, que são frequentes.
var nodeAddressChanged = predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
	before, ok1 := e.ObjectOld.(*corev1.Node)
	after, ok2 := e.ObjectNew.(*corev1.Node)
	return !ok1 || !ok2 || !equality.Semantic.DeepEqual(before.Status.Addresses, after.Status.Addresses) ||
		!equality.Semantic.DeepEqual(before.Spec.PodCIDRs, after.Spec.PodCIDRs)
}}

// SetupWithManager registra o controlador.
func (r *NetworkPolicyProfileReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.NetworkPolicyProfile{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&networkingv1.NetworkPolicy{}). // desfaz alterações manuais
		Watches(&corev1.Namespace{}, handler.EnqueueRequestsFromMapFunc(r.profilesForNamespace),
			builder.WithPredicates(predicate.AnnotationChangedPredicate{})).
		Watches(&corev1.Node{}, handler.EnqueueRequestsFromMapFunc(r.profilesUsingCluster),
			builder.WithPredicates(nodeAddressChanged)).
		Named("networkpolicyprofile").
		Complete(r)
}
