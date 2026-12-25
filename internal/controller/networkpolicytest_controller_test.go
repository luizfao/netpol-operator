package controller

import (
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/nettest"
)

const (
	testOperatorNS = "netpol-operator-system"
	operatorUser   = "system:serviceaccount:netpol-operator-system:netpol-operator-controller-manager"
)

var _ = Describe("NetworkPolicyTest", Ordered, func() {
	const wait, tick = 15 * time.Second, 100 * time.Millisecond
	pods := func(ns string) []corev1.Pod {
		var l corev1.PodList
		Expect(k8sClient.List(ctx, &l, client.InNamespace(ns), client.HasLabels{nettest.LabelTest})).To(Succeed())
		return l.Items
	}
	// O envtest não tem kubelet: o teste faz o papel dele.
	play := func(ns, role string, status corev1.PodStatus) corev1.Pod {
		var found corev1.Pod
		EventuallyWithOffset(1, func() bool {
			for _, p := range pods(ns) {
				if strings.HasSuffix(p.Name, role) {
					found = p
					return true
				}
			}
			return false
		}, wait, tick).Should(BeTrue())
		found.Status = status
		ExpectWithOffset(1, k8sClient.Status().Update(ctx, &found)).To(Succeed())
		return found
	}
	running := func(ip string) corev1.PodStatus {
		return corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip, PodIPs: []corev1.PodIP{{IP: ip}}}
	}
	finished := func(result string) corev1.PodStatus {
		return corev1.PodStatus{Phase: corev1.PodSucceeded, ContainerStatuses: []corev1.ContainerStatus{{
			Name: "teste", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: result}}}}}
	}
	count := func(p corev1.Pod) int { return strings.Count(p.Spec.Containers[0].Args[2], "/") }

	BeforeAll(func() {
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testOperatorNS}}))).To(Succeed())
	})

	It("compara o tráfego com as policies e apaga os pods", func() {
		const ns = "testado"
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		Expect(k8sClient.Create(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "fecha"},
			Spec: networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{"Ingress", "Egress"}}})).To(Succeed())
		t := &v1alpha1.NetworkPolicyTest{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "t"},
			Spec: v1alpha1.NetworkPolicyTestSpec{PodLabels: map[string]string{"app": "web"}, Destinations: []v1alpha1.TestDestination{{Host: "192.0.2.10", Port: 443}}}}
		Expect(k8sClient.Create(ctx, t)).To(Succeed())

		server := play(ns, "servidor", running("10.0.0.1"))
		Expect(server.Labels).To(HaveKeyWithValue("app", "web"))
		Expect(server.OwnerReferences).To(HaveLen(1))
		Expect(*server.OwnerReferences[0].Controller).To(BeTrue())
		play(testOperatorNS, "servidor", running("10.0.0.2"))

		probe := play(ns, "cliente", corev1.PodStatus{Phase: corev1.PodPending})
		play(ns, "cliente", finished(strings.Repeat("T", count(probe)-1)+"C")) // o destino escolhido passou
		control := play(testOperatorNS, "cliente", corev1.PodStatus{Phase: corev1.PodPending})
		play(testOperatorNS, "cliente", finished(strings.Repeat("C", count(control))))

		Eventually(func() v1alpha1.TestPhase {
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(t), t)).To(Succeed())
			return t.Status.Phase
		}, wait, tick).Should(Equal(v1alpha1.TestCompleted))
		results := map[string]v1alpha1.TestResult{}
		for _, c := range t.Status.Checks {
			Expect(c.Expected).To(Equal(v1alpha1.AccessBlocked), c.Description)
			results[c.Description] = c.Result
		}
		Expect(results["Destino escolhido"]).To(Equal(v1alpha1.ResultFail))
		Expect(results["Outro namespace ("+testOperatorNS+")"]).To(Equal(v1alpha1.ResultPass))
		Expect(results["Pod de teste, vindo de outro namespace"]).To(Equal(v1alpha1.ResultFail)) // o "kubelet" respondeu C
		Eventually(func() int { return len(pods(ns)) + len(pods(testOperatorNS)) }, wait, tick).Should(BeZero())

		t.Spec.Destinations = nil
		Expect(apierrors.IsInvalid(k8sClient.Update(ctx, t))).To(BeTrue())
	})

	It("apaga os pods do controle quando o teste é excluído no meio", func() {
		const ns = "interrompido"
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		t := &v1alpha1.NetworkPolicyTest{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "t"}}
		Expect(k8sClient.Create(ctx, t)).To(Succeed())
		play(ns, "servidor", running("10.0.0.3"))
		Eventually(func() int { return len(pods(testOperatorNS)) }, wait, tick).Should(Equal(1))
		Expect(k8sClient.Delete(ctx, t)).To(Succeed())
		Eventually(func() int { return len(pods(testOperatorNS)) }, wait, tick).Should(BeZero())
		Eventually(func() bool { return apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(t), t)) }, wait, tick).Should(BeTrue())
	})

	It("recusa labels que receberiam tráfego da aplicação", func() {
		const ns = "headless"
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		Expect(k8sClient.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "banco"}, Spec: corev1.ServiceSpec{
			PublishNotReadyAddresses: true, Selector: map[string]string{"app": "db"}, Ports: []corev1.ServicePort{{Port: 5432}}}})).To(Succeed())
		// O controller lê os Services do cache.
		t := &v1alpha1.NetworkPolicyTest{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "t"},
			Spec: v1alpha1.NetworkPolicyTestSpec{PodLabels: map[string]string{"app": "db"}}}
		Eventually(func() bool { return cacheHasService(ns, "banco") }, wait, tick).Should(BeTrue())
		Expect(k8sClient.Create(ctx, t)).To(Succeed())
		Eventually(func() v1alpha1.TestPhase {
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(t), t)).To(Succeed())
			return t.Status.Phase
		}, wait, tick).Should(Equal(v1alpha1.TestError))
		Expect(pods(ns)).To(BeEmpty())
	})

	It("limita a conta do operador aos pods de teste", func() {
		for _, f := range []string{"role.yaml", "pod_guard.yaml"} {
			raw, err := os.ReadFile("../../config/tests/" + f)
			Expect(err).NotTo(HaveOccurred())
			for i, doc := range strings.Split(string(raw), "\n---\n") {
				obj := map[string][]client.Object{
					"role.yaml":      {&rbacv1.ClusterRole{}, &rbacv1.ClusterRoleBinding{}},
					"pod_guard.yaml": {&admissionv1.ValidatingAdmissionPolicy{}, &admissionv1.ValidatingAdmissionPolicyBinding{}},
				}[f][i]
				Expect(yaml.UnmarshalStrict([]byte(doc), obj)).To(Succeed())
				Expect(k8sClient.Create(ctx, obj)).To(Succeed())
			}
		}
		c := rest.CopyConfig(cfg)
		c.Impersonate = rest.ImpersonationConfig{UserName: operatorUser}
		op, err := client.New(c, client.Options{Scheme: scheme.Scheme})
		Expect(err).NotTo(HaveOccurred())
		pod := func(change func(*corev1.Pod)) *corev1.Pod {
			p := nettest.NewPod(nettest.PodOptions{Namespace: "default", Name: "p", TestUID: "u", Image: "x"})
			change(p)
			return p
		}
		Eventually(func() error {
			return op.Create(ctx, pod(func(p *corev1.Pod) { p.Labels = nil }), client.DryRunAll)
		}, wait, tick).Should(MatchError(ContainSubstring("só cria e apaga pods de teste")))
		Expect(op.Create(ctx, pod(func(*corev1.Pod) {}))).To(Succeed())
		Expect(op.Delete(ctx, pod(func(*corev1.Pod) {}))).To(Succeed())

		yes := true
		for name, change := range map[string]func(*corev1.Pod){
			"token": func(p *corev1.Pod) { p.Spec.AutomountServiceAccountToken = nil },
			"secret": func(p *corev1.Pod) {
				p.Spec.Volumes = []corev1.Volume{{Name: "s", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "s"}}}}
			},
			"env": func(p *corev1.Pod) {
				p.Spec.Containers[0].EnvFrom = []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "s"}}}}
			},
			"comando":    func(p *corev1.Pod) { p.Spec.Containers[0].Command = []string{"sh"} },
			"sem prova":  func(p *corev1.Pod) { p.Spec.Containers[0].Args = nil },
			"rede do nó": func(p *corev1.Pod) { p.Spec.HostNetwork = true },
			"privilégio": func(p *corev1.Pod) { p.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{Privileged: &yes} },
			"outro cont.": func(p *corev1.Pod) {
				p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: "b", Image: "x"})
			},
		} {
			err := op.Create(ctx, pod(change), client.DryRunAll)
			Expect(err).To(MatchError(ContainSubstring("netpol-operator-test-pods")), name)
		}
		app := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "app"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "a", Image: "x"}}}}
		Expect(k8sClient.Create(ctx, app)).To(Succeed())
		Expect(op.Delete(ctx, app)).To(MatchError(ContainSubstring("só cria e apaga pods de teste")))
		Expect(k8sClient.Delete(ctx, app)).To(Succeed())
	})
})
