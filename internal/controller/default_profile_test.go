/*
Licensed under the Apache License, Version 2.0 (the "License").
*/

package controller

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/profile"
)

var _ = Describe("Perfil padrão", Ordered, func() {
	const ns = "instalacao"
	var (
		d    *DefaultProfile
		log  *audit.Store
		name string
	)
	get := func() (*v1alpha1.NetworkPolicyProfile, error) {
		p := &v1alpha1.NetworkPolicyProfile{}
		return p, k8sClient.Get(ctx, client.ObjectKey{Name: name}, p)
	}
	marker := func() *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: defaultProfileMarker}}
	}

	BeforeAll(func() {
		def, err := profile.Default()
		Expect(err).NotTo(HaveOccurred())
		name = def.Name
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())

		// Age como a conta do operador, só com o que os manifestos dão a ela neste namespace.
		raw, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "leader_election_role.yaml"))
		Expect(err).NotTo(HaveOccurred())
		role := &rbacv1.Role{}
		Expect(yaml.UnmarshalStrict(raw, role)).To(Succeed())
		role.Namespace = ns
		Expect(k8sClient.Create(ctx, role)).To(Succeed())
		Expect(k8sClient.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: role.Name},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: role.Name},
			Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: operatorUser}}})).To(Succeed())
		operator, err := client.New(operatorConfig(), client.Options{Scheme: scheme.Scheme})
		Expect(err).NotTo(HaveOccurred())
		log, err = audit.Open("", nil, 0)
		Expect(err).NotTo(HaveOccurred())
		d = &DefaultProfile{Client: operator, Reader: operator, Namespace: ns, Audit: log}
	})
	AfterAll(func() {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: name}}))).To(Succeed())
	})

	It("nasce em simulação, sem namespaces, e fica na auditoria", func() {
		Expect(d.Start(ctx)).To(Succeed())
		p, err := get()
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Spec.Mode).To(Equal(v1alpha1.ModeDryRun))
		Expect(p.Spec.Namespaces).To(BeEmpty())
		Expect(p.Spec.AllowedSystemNamespaces).To(BeEmpty())
		Expect(p.Spec.Annotation).To(BeNil())
		Expect(p.Spec.Policies).To(HaveLen(2))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(marker()), marker())).To(Succeed())

		events, _ := log.Query(audit.Filter{Action: audit.ActionCreate}, 10)
		Expect(events).To(HaveLen(1))
		Expect(events[0].Source).To(Equal(audit.SourceOperator))
		Expect(events[0].Action).To(Equal(audit.ActionCreate))
		Expect(events[0].Object.Name).To(Equal(name))
	})

	It("não desfaz a edição do administrador", func() {
		p, err := get()
		Expect(err).NotTo(HaveOccurred())
		before := p.DeepCopy()
		p.Spec.Description = "editado"
		// Patch, e não Update: o controlador grava o status ao mesmo tempo.
		Expect(k8sClient.Patch(ctx, p, client.MergeFrom(before))).To(Succeed())
		Expect(d.Start(ctx)).To(Succeed())
		p, err = get()
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Spec.Description).To(Equal("editado"))
	})

	It("respeita um perfil com o mesmo nome que já existia", func() {
		Expect(k8sClient.Delete(ctx, marker())).To(Succeed())
		Expect(d.Start(ctx)).To(Succeed())
		p, err := get()
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Spec.Description).To(Equal("editado"))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(marker()), marker())).To(Succeed())
	})

	It("não recria o perfil que o administrador apagou", func() {
		p, err := get()
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Delete(ctx, p)).To(Succeed())
		Expect(d.Start(ctx)).To(Succeed())
		_, err = get()
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})
})
