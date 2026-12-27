package controller

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/effectiveness"
)

// monitoringSettle é quanto o monitoramento ainda fica ligado depois do teste. O operador só lê o
// log do OVN enquanto há um namespace monitorado e leva até 10 segundos para começar; sem esta
// folga, os bloqueios de um teste rápido poderiam não aparecer.
const monitoringSettle = 15 * time.Second

// applyMonitoring põe o monitoramento como o teste pediu, em duas etapas: guarda o valor anterior
// no status e só depois altera o namespace. Assim, um reinício no meio não perde o que restaurar.
// Devolve false enquanto o teste precisa esperar.
func (r *NetworkPolicyTestReconciler) applyMonitoring(ctx context.Context, t *v1alpha1.NetworkPolicyTest) (bool, error) {
	if t.Spec.Monitoring == nil {
		return true, nil
	}
	if !r.Monitoring {
		return false, errTest{"o painel de efetividade está desligado neste operador, e o monitoramento depende dele"}
	}
	if m := t.Status.Monitoring; m != nil {
		if m.State != v1alpha1.MonitoringPending {
			return true, nil
		}
		if err := r.setMonitoring(ctx, t, m.Previous, m.Applied); err != nil {
			return false, err
		}
		m.State = v1alpha1.MonitoringActive
		return false, nil
	}

	// Dois testes não podem controlar o mesmo namespace: o segundo guardaria como anterior o valor
	// posto pelo primeiro. Reader não usa cache, e o controlador trata um teste por vez.
	var tests v1alpha1.NetworkPolicyTestList
	if err := r.Reader.List(ctx, &tests, client.InNamespace(t.Namespace)); err != nil {
		return false, err
	}
	for i := range tests.Items {
		o := &tests.Items[i]
		if m := o.Status.Monitoring; o.UID != t.UID && m != nil && m.State != v1alpha1.MonitoringRestored {
			t.Status.Message = "aguardando o teste " + o.Name + ", que controla o monitoramento deste namespace"
			return false, nil
		}
	}
	var ns corev1.Namespace
	if err := r.Reader.Get(ctx, client.ObjectKey{Name: t.Namespace}, &ns); err != nil {
		return false, err
	}
	previous := ns.Annotations[effectiveness.Annotation]
	m := &v1alpha1.TestMonitoring{State: v1alpha1.MonitoringActive, Previous: previous, Applied: previous}
	current := effectiveness.LoggingOf(ns.Annotations)
	switch {
	case *t.Spec.Monitoring && !current.Enabled:
		m.Applied = effectiveness.Logging{Enabled: true, Allowed: current.Allowed}.Value()
	case !*t.Spec.Monitoring && (current.Enabled || current.Allowed):
		m.Applied = ""
	}
	if m.Applied != previous {
		m.State = v1alpha1.MonitoringPending
	}
	t.Status.Monitoring = m
	return m.State == v1alpha1.MonitoringActive, nil
}

// restoreMonitoring devolve o monitoramento a como estava. Devolve quanto falta esperar.
func (r *NetworkPolicyTestReconciler) restoreMonitoring(ctx context.Context, t *v1alpha1.NetworkPolicyTest) (time.Duration, error) {
	m := t.Status.Monitoring
	if m == nil || m.State == v1alpha1.MonitoringRestored {
		return 0, nil
	}
	if m.Applied != m.Previous && r.Monitoring {
		if t.DeletionTimestamp.IsZero() && *t.Spec.Monitoring {
			if wait := monitoringSettle - time.Since(t.Status.CompletionTime.Time); wait > 0 {
				return wait, nil
			}
		}
		if err := r.setMonitoring(ctx, t, m.Applied, m.Previous); client.IgnoreNotFound(err) != nil {
			return 0, err
		}
	}
	before := t.DeepCopy()
	m.State = v1alpha1.MonitoringRestored
	return 0, client.IgnoreNotFound(r.Status().Patch(ctx, t, client.MergeFrom(before)))
}

// setMonitoring troca a anotação do OVN só se ela ainda tiver o valor esperado: se alguém a mudou
// durante o teste, vale a escolha dessa pessoa.
func (r *NetworkPolicyTestReconciler) setMonitoring(ctx context.Context, t *v1alpha1.NetworkPolicyTest, from, to string) error {
	var ns corev1.Namespace
	if err := r.Reader.Get(ctx, client.ObjectKey{Name: t.Namespace}, &ns); err != nil {
		return err
	}
	if ns.Annotations[effectiveness.Annotation] != from {
		return nil
	}
	before := ns.DeepCopy()
	if to == "" {
		delete(ns.Annotations, effectiveness.Annotation)
	} else {
		if ns.Annotations == nil {
			ns.Annotations = map[string]string{}
		}
		ns.Annotations[effectiveness.Annotation] = to
	}
	if err := r.Patch(ctx, &ns, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return err
	}
	e := audit.Event{Source: audit.SourceOperator, Action: "monitoring.stop", Result: audit.ResultSuccess,
		Actor: audit.Actor{User: "netpol-operator"}, Object: audit.Object{Kind: "Namespace", Name: t.Namespace},
		Message: "pelo teste " + t.Name + "; valor novo: " + orNone(to) + "; valor anterior: " + orNone(from)}
	if effectiveness.LoggingOf(ns.Annotations).Enabled {
		e.Action = "monitoring.start"
	}
	r.Audit.Record(ctx, e)
	return nil
}

func orNone(v string) string {
	if v == "" {
		return "nenhum"
	}
	return v
}
