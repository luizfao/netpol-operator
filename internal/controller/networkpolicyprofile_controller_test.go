/*
Licensed under the Apache License, Version 2.0 (the "License").
*/

package controller

import (
	"fmt"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
)

var _ = Describe("NetworkPolicyProfile", func() {
	const wait, tick = 10 * time.Second, 100 * time.Millisecond
	var seq int
	var id string

	BeforeEach(func() {
		seq++
		id = fmt.Sprintf("t%d", seq)
	})

	denyAll := v1alpha1.PolicyTemplate{Name: "default-deny", Spec: networkingv1.NetworkPolicySpec{
		PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
	}}
	port := intstr.FromInt32(5353)
	// Sem protocol nem policyTypes, para exercitar os defaults do servidor.
	allowDNS := v1alpha1.PolicyTemplate{Name: "allow-dns", Spec: networkingv1.NetworkPolicySpec{
		Egress: []networkingv1.NetworkPolicyEgressRule{{Ports: []networkingv1.NetworkPolicyPort{{Port: &port}}}},
	}}

	newProfile := func(policies ...v1alpha1.PolicyTemplate) *v1alpha1.NetworkPolicyProfile {
		return &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: id},
			Spec: v1alpha1.NetworkPolicyProfileSpec{Policies: policies, Annotation: &v1alpha1.AnnotationTrigger{}}}
	}
	newNamespace := func(name string, annotated bool) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if annotated {
			ns.Annotations = map[string]string{"netpol.luizfao.github.io/profile": id}
		}
		ExpectWithOffset(1, k8sClient.Create(ctx, ns)).To(Succeed())
	}
	names := func(ns string) func() []string {
		return func() []string {
			var l networkingv1.NetworkPolicyList
			Expect(k8sClient.List(ctx, &l, client.InNamespace(ns))).To(Succeed())
			out := []string{}
			for _, np := range l.Items {
				out = append(out, np.Name)
			}
			return out
		}
	}
	restored := func() []string {
		events, err := auditStore.Query(audit.Filter{Text: id + "."}, 100)
		Expect(err).NotTo(HaveOccurred())
		out := []string{}
		for _, e := range events {
			if e.Restored && e.Profile == id {
				out = append(out, e.Action)
			}
		}
		return out
	}
	state := func(ns string) func() v1alpha1.NamespaceState {
		return func() v1alpha1.NamespaceState {
			var p v1alpha1.NetworkPolicyProfile
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: id}, &p)).To(Succeed())
			for _, s := range p.Status.Namespaces {
				if s.Name == ns {
					return s.State
				}
			}
			return ""
		}
	}
	annotate := func(ns, value string) {
		var n corev1.Namespace
		ExpectWithOffset(1, k8sClient.Get(ctx, types.NamespacedName{Name: ns}, &n)).To(Succeed())
		before := n.DeepCopy()
		if value == "" {
			delete(n.Annotations, "netpol.luizfao.github.io/profile")
		} else {
			n.Annotations = map[string]string{"netpol.luizfao.github.io/profile": value}
		}
		ExpectWithOffset(1, k8sClient.Patch(ctx, &n, client.MergeFrom(before))).To(Succeed())
	}

	mutate := func(fn func(*v1alpha1.NetworkPolicyProfile)) {
		EventuallyWithOffset(1, func() error {
			var p v1alpha1.NetworkPolicyProfile
			if err := k8sClient.Get(ctx, types.NamespacedName{Name: id}, &p); err != nil {
				return err
			}
			fn(&p)
			return k8sClient.Update(ctx, &p)
		}, wait, tick).Should(Succeed())
	}

	It("aplica o mesmo perfil a um grupo de namespaces e só a ele", func() {
		newNamespace(id+"-a", true)
		newNamespace(id+"-b", true)
		newNamespace(id+"-fora", false)
		Expect(k8sClient.Create(ctx, newProfile(denyAll, allowDNS))).To(Succeed())
		for _, ns := range []string{id + "-a", id + "-b"} {
			Eventually(names(ns), wait, tick).Should(ConsistOf(id+".default-deny", id+".allow-dns"))
			Eventually(state(ns), wait, tick).Should(Equal(v1alpha1.StateApplied))
		}
		Consistently(names(id+"-fora"), time.Second, tick).Should(BeEmpty())
	})

	It("audita o que faz, com o antes e o depois", func() {
		ns := id + "-a"
		newNamespace(ns, true)
		Expect(k8sClient.Create(ctx, newProfile(denyAll))).To(Succeed())
		actions := func() []string {
			l, err := auditStore.Query(audit.Filter{Namespace: ns}, 100)
			Expect(err).NotTo(HaveOccurred())
			out := []string{}
			for _, e := range l {
				Expect(e.Source).To(Equal(audit.SourceOperator))
				Expect(e.Profile).To(Equal(id))
				out = append(out, e.Action)
			}
			return out
		}
		Eventually(actions, wait, tick).Should(Equal([]string{"create"}))

		// Mesmo que ninguém tenha visto a adulteração, o registro de quem a desfez a mostra.
		var np networkingv1.NetworkPolicy
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: id + ".default-deny"}, &np)).To(Succeed())
		np.Spec.PodSelector.MatchLabels = map[string]string{"adulterado": "sim"}
		Expect(k8sClient.Update(ctx, &np)).To(Succeed())
		Eventually(actions, wait, tick).Should(Equal([]string{"update", "create"}))
		l, err := auditStore.Query(audit.Filter{Namespace: ns, Action: "update"}, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(l[0].Before)).To(ContainSubstring("adulterado"))
		Expect(string(l[0].After)).NotTo(ContainSubstring("adulterado"))

		annotate(ns, "")
		Eventually(actions, wait, tick).Should(Equal([]string{"delete", "update", "create"}))
	})

	It("aplica quando a anotação chega depois e remove quando ela sai", func() {
		Expect(k8sClient.Create(ctx, newProfile(denyAll))).To(Succeed())
		ns := id + "-a"
		newNamespace(ns, false)
		annotate(ns, "outro, "+id)
		Eventually(names(ns), wait, tick).Should(ConsistOf(id + ".default-deny"))
		annotate(ns, "")
		Eventually(names(ns), wait, tick).Should(BeEmpty())
	})

	It("usa a lista de namespaces do perfil sem tocar neles", func() {
		newNamespace(id+"-web", false)
		newNamespace(id+"-outro", false)
		newNamespace("openshift-"+id, false)
		p := newProfile(denyAll)
		p.Spec.Annotation = nil
		p.Spec.Namespaces = []string{id + "-web", id + "-futuro", "openshift-" + id}
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		Eventually(names(id+"-web"), wait, tick).Should(HaveLen(1))
		Eventually(state(id+"-futuro"), wait, tick).Should(Equal(v1alpha1.StateNotFound))
		Expect(state("openshift-" + id)()).To(Equal(v1alpha1.StateBlocked))
		Expect(names(id + "-outro")()).To(BeEmpty())

		newNamespace(id+"-futuro", false)
		Eventually(names(id+"-futuro"), wait, tick).Should(HaveLen(1))

		mutate(func(p *v1alpha1.NetworkPolicyProfile) { p.Spec.Namespaces = []string{id + "-o*ro", "*-" + id} })
		Eventually(names(id+"-outro"), wait, tick).Should(HaveLen(1))
		Eventually(names(id+"-web"), wait, tick).Should(BeEmpty())
		Expect(names("openshift-" + id)()).To(BeEmpty()) // padrão não libera sistema
		Eventually(state("openshift-"+id), wait, tick).Should(BeEmpty())

		var ns corev1.Namespace
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: id + "-outro"}, &ns)).To(Succeed())
		Expect(ns.Annotations).To(BeEmpty())
	})

	It("ignora a anotação quando o perfil não a usa", func() {
		newNamespace(id+"-a", true)
		p := newProfile(denyAll)
		p.Spec.Annotation = nil
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		Consistently(names(id+"-a"), time.Second, tick).Should(BeEmpty())
	})

	It("propaga mudanças do perfil e remove policies que saíram dele", func() {
		Expect(k8sClient.Create(ctx, newProfile(denyAll, allowDNS))).To(Succeed())
		ns := id + "-a"
		newNamespace(ns, true)
		Eventually(names(ns), wait, tick).Should(HaveLen(2))
		mutate(func(p *v1alpha1.NetworkPolicyProfile) { p.Spec.Policies = p.Spec.Policies[:1] })
		Eventually(names(ns), wait, tick).Should(ConsistOf(id + ".default-deny"))
	})

	It("desfaz alteração e remoção manuais, sem ficar atualizando em laço", func() {
		Expect(k8sClient.Create(ctx, newProfile(allowDNS))).To(Succeed())
		ns := id + "-a"
		newNamespace(ns, true)
		key := types.NamespacedName{Namespace: ns, Name: id + ".allow-dns"}
		var np networkingv1.NetworkPolicy
		get := func() error { return k8sClient.Get(ctx, key, &np) }
		Eventually(get, wait, tick).Should(Succeed())

		np.Spec.Egress = nil
		np.Spec.PodSelector.MatchLabels = map[string]string{"intruso": "sim"}
		np.Labels = nil
		Expect(k8sClient.Update(ctx, &np)).To(Succeed())
		Eventually(func() bool {
			Expect(get()).To(Succeed())
			return len(np.Spec.Egress) == 1 && len(np.Spec.PodSelector.MatchLabels) == 0 && np.Labels["netpol.luizfao.github.io/profile"] == id
		}, wait, tick).Should(BeTrue())

		rv := np.ResourceVersion
		Consistently(func() string { Expect(get()).To(Succeed()); return np.ResourceVersion }, 2*time.Second, tick).Should(Equal(rv))

		uid := np.UID
		Expect(k8sClient.Delete(ctx, &np)).To(Succeed())
		Eventually(func() bool { return get() == nil && np.UID != uid }, wait, tick).Should(BeTrue())
		// Do mais novo ao mais antigo. A criação pelo perfil não conta como desvio.
		Eventually(restored, wait, tick).Should(Equal([]string{"create", "update"}))
	})

	It("restaura uma policy adulterada para parecer de outro dono", func() {
		Expect(k8sClient.Create(ctx, newProfile(denyAll))).To(Succeed())
		ns := id + "-a"
		newNamespace(ns, true)
		Eventually(state(ns), wait, tick).Should(Equal(v1alpha1.StateApplied))
		var np networkingv1.NetworkPolicy
		get := func() {
			Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: id + ".default-deny"}, &np)).To(Succeed())
		}
		get()
		yes := true
		np.Labels = nil
		np.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "x", UID: "x", Controller: &yes}}
		np.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{}}
		Expect(k8sClient.Update(ctx, &np)).To(Succeed())
		Eventually(func() bool {
			get()
			return len(np.Spec.Ingress) == 0 && np.OwnerReferences[0].Kind == "NetworkPolicyProfile" && np.Labels["netpol.luizfao.github.io/profile"] == id
		}, wait, tick).Should(BeTrue())
		Expect(state(ns)()).To(Equal(v1alpha1.StateApplied))
		Eventually(restored, wait, tick).Should(Equal([]string{"update"}))

		By("não contar como desvio o que volta com o namespace ou com o perfil")
		var p v1alpha1.NetworkPolicyProfile
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: id}, &p)).To(Succeed())
		Expect(k8sClient.Delete(ctx, &p)).To(Succeed())
		time.Sleep(500 * time.Millisecond)
		get()
		Expect(k8sClient.Delete(ctx, &np)).To(Succeed()) // o envtest não tem garbage collector
		Expect(k8sClient.Create(ctx, newProfile(denyAll))).To(Succeed())
		Eventually(names(ns), wait, tick).Should(HaveLen(1))
		Consistently(restored, time.Second, tick).Should(HaveLen(1))
	})

	It("não aplica só uma parte das policies quando a cota não comporta todas", func() {
		ns := id + "-a"
		newNamespace(ns, true)
		quota := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "limite"},
			Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{quotaResource: resource.MustParse("1")}}}
		Expect(k8sClient.Create(ctx, quota)).To(Succeed())
		quota.Status = corev1.ResourceQuotaStatus{Hard: quota.Spec.Hard, Used: corev1.ResourceList{quotaResource: resource.MustParse("0")}}
		Expect(k8sClient.Status().Update(ctx, quota)).To(Succeed())
		Expect(k8sClient.Create(ctx, newProfile(denyAll, allowDNS))).To(Succeed())
		Eventually(state(ns), wait, tick).Should(Equal(v1alpha1.StateError))
		var p v1alpha1.NetworkPolicyProfile
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: id}, &p)).To(Succeed())
		Expect(p.Status.Namespaces[0].Message).To(ContainSubstring("a cota limite permite 1"))
		Consistently(names(ns), time.Second, tick).Should(BeEmpty())

		By("aplicar quando a cota cresce")
		quota.Spec.Hard[quotaResource] = resource.MustParse("2")
		Expect(k8sClient.Update(ctx, quota)).To(Succeed())
		quota.Status.Hard = quota.Spec.Hard
		Expect(k8sClient.Status().Update(ctx, quota)).To(Succeed())
		mutate(func(p *v1alpha1.NetworkPolicyProfile) { p.Spec.Description = "nova geração" })
		Eventually(names(ns), wait, tick).Should(HaveLen(2))
		// A que só bloqueia entra por último.
		events, err := auditStore.Query(audit.Filter{Namespace: ns, Action: audit.ActionCreate}, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(events[0].Object.Name).To(Equal(id + ".default-deny"))
	})

	It("não toca em namespace de sistema sem liberação explícita", func() {
		ns := "openshift-" + id
		newNamespace(ns, true)
		Expect(k8sClient.Create(ctx, newProfile(denyAll))).To(Succeed())
		Eventually(state(ns), wait, tick).Should(Equal(v1alpha1.StateBlocked))
		Expect(names(ns)()).To(BeEmpty())

		mutate(func(p *v1alpha1.NetworkPolicyProfile) { p.Spec.AllowedSystemNamespaces = []string{ns} })
		Eventually(names(ns), wait, tick).Should(HaveLen(1))

		mutate(func(p *v1alpha1.NetworkPolicyProfile) { p.Spec.AllowedSystemNamespaces = nil })
		Eventually(names(ns), wait, tick).Should(BeEmpty())
	})

	It("não aplica nada se uma das policies for inválida", func() {
		ns := id + "-a"
		newNamespace(ns, true)
		bad := v1alpha1.PolicyTemplate{Name: "ip-errado", Spec: networkingv1.NetworkPolicySpec{
			Egress: []networkingv1.NetworkPolicyEgressRule{{To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.300/32"}}}}},
		}}
		Expect(k8sClient.Create(ctx, newProfile(denyAll, bad))).To(Succeed())
		Eventually(state(ns), wait, tick).Should(Equal(v1alpha1.StateError))
		Expect(names(ns)()).To(BeEmpty())
	})

	It("não sobrescreve policy criada por outra pessoa", func() {
		ns := id + "-a"
		newNamespace(ns, true)
		other := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: id + ".default-deny"}}
		Expect(k8sClient.Create(ctx, other)).To(Succeed())
		Expect(k8sClient.Create(ctx, newProfile(denyAll, allowDNS))).To(Succeed())
		Eventually(state(ns), wait, tick).Should(Equal(v1alpha1.StateConflict))
		Expect(names(ns)()).To(HaveLen(1))
	})

	It("em DryRun só relata", func() {
		ns := id + "-a"
		newNamespace(ns, true)
		p := newProfile(denyAll, allowDNS)
		p.Spec.Mode = v1alpha1.ModeDryRun
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		Eventually(state(ns), wait, tick).Should(Equal(v1alpha1.StateDryRun))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(p), p)).To(Succeed())
		Expect(p.Status.Namespaces[0].Message).To(ContainSubstring("criaria 2"))
		Expect(names(ns)()).To(BeEmpty())
	})

	external := v1alpha1.PolicyTemplate{Name: "externo",
		Spec:          networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress}},
		ClusterEgress: []v1alpha1.ClusterEgress{{Type: v1alpha1.EgressExternalNetworks}}}

	It("recalcula os IPs quando um nó entra e mantém as policies se a descoberta falhar", func() {
		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: id}, Spec: corev1.NodeSpec{PodCIDR: "10.128.0.0/23", PodCIDRs: []string{"10.128.0.0/23"}}}
		Expect(k8sClient.Create(ctx, node)).To(Succeed())
		ns := id + "-a"
		newNamespace(ns, true)
		Expect(k8sClient.Create(ctx, newProfile(external))).To(Succeed())
		except := func() []string {
			var np networkingv1.NetworkPolicy
			if k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: id + ".externo"}, &np) != nil {
				return nil
			}
			return np.Spec.Egress[0].To[0].IPBlock.Except
		}
		Eventually(except, wait, tick).Should(ContainElement("10.128.0.0/23"))

		node2 := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: id + "-2"}}
		Expect(k8sClient.Create(ctx, node2)).To(Succeed())
		node2.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "192.0.2.77"}}
		Expect(k8sClient.Status().Update(ctx, node2)).To(Succeed())
		Eventually(except, wait, tick).Should(ContainElement("192.0.2.77/32"))

		discoverFails.Store(true)
		defer discoverFails.Store(false)
		mutate(func(p *v1alpha1.NetworkPolicyProfile) { p.Spec.Description = "nova geração" })
		Eventually(state(ns), wait, tick).Should(Equal(v1alpha1.StateError))
		Expect(except()).To(ContainElement("192.0.2.77/32"))
	})

	It("recusa clusterEgress sem Egress em policyTypes", func() {
		bad := external
		bad.Spec.PolicyTypes = nil
		ns := id + "-a"
		newNamespace(ns, true)
		Expect(k8sClient.Create(ctx, newProfile(bad))).To(Succeed())
		Eventually(state(ns), wait, tick).Should(Equal(v1alpha1.StateError))
		Expect(names(ns)()).To(BeEmpty())
	})

	It("recusa nome de perfil que não cabe em um label", func() {
		p := newProfile(denyAll)
		p.Name = strings.Repeat("a", 64)
		Expect(k8sClient.Create(ctx, p)).To(MatchError(ContainSubstring("63 caracteres")))
	})
})
