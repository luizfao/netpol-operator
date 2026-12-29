package controller

import (
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/effectiveness"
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

		Eventually(func() bool { // relê porque o controlador ainda pode estar retirando o finalizer
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(t), t)).To(Succeed())
			t.Spec.Destinations = nil
			return apierrors.IsInvalid(k8sClient.Update(ctx, t))
		}, wait, tick).Should(BeTrue())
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

	It("troca o monitoramento durante o teste e o devolve a como estava", func() {
		const ns = "monitorado"
		logging := func() string {
			var n corev1.Namespace
			Expect(k8sClient.Get(ctx, client.ObjectKey{Name: ns}, &n)).To(Succeed())
			return n.Annotations[effectiveness.Annotation]
		}
		annotate := func(value string) {
			patch := `{"metadata":{"annotations":{"` + effectiveness.Annotation + `":` + value + `}}}`
			Expect(k8sClient.Patch(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, client.RawPatch(types.MergePatchType, []byte(patch)))).To(Succeed())
		}
		request := func(name string, on bool) *v1alpha1.NetworkPolicyTest {
			t := &v1alpha1.NetworkPolicyTest{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Spec: v1alpha1.NetworkPolicyTestSpec{Monitoring: &on}}
			Expect(k8sClient.Create(ctx, t)).To(Succeed())
			return t
		}
		gone := func(t *v1alpha1.NetworkPolicyTest) {
			EventuallyWithOffset(1, func() bool { return apierrors.IsNotFound(k8sClient.Get(ctx, client.ObjectKeyFromObject(t), t)) }, wait, tick).Should(BeTrue())
		}
		const on = `{"deny":"alert"}`
		const custom = `{"allow":"info","deny":"warning"}`
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())

		// Liga, e continua ligado por alguns segundos depois do fim.
		t := request("liga", true)
		play(ns, "servidor", corev1.PodStatus{Phase: corev1.PodFailed}) // o pod só é criado depois da troca
		Expect(logging()).To(Equal(on))
		Eventually(func() v1alpha1.TestPhase {
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(t), t)).To(Succeed())
			return t.Status.Phase
		}, wait, tick).Should(Equal(v1alpha1.TestError))
		Expect(logging()).To(Equal(on))

		// O segundo teste espera o primeiro soltar o monitoramento, para não guardar o valor errado.
		second := request("espera", true)
		Eventually(func() string {
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(second), second)).To(Succeed())
			return second.Status.Message
		}, wait, tick).Should(ContainSubstring("aguardando o teste liga"))
		Expect(k8sClient.Delete(ctx, second)).To(Succeed())
		gone(second)
		Expect(logging()).To(Equal(on))
		Eventually(logging, monitoringSettle+wait, tick).Should(BeEmpty())
		events, err := auditStore.Query(audit.Filter{Action: "monitoring.start"}, 10)
		Expect(err).NotTo(HaveOccurred())
		Expect(events).To(HaveLen(1))
		Expect(events[0].Object.Name).To(Equal(ns))

		// Desliga, e a exclusão no meio devolve o valor exato que havia.
		annotate(strconv.Quote(custom))
		t = request("desliga", false)
		play(ns, "servidor", running("10.0.0.4"))
		Expect(logging()).To(BeEmpty())
		Expect(k8sClient.Delete(ctx, t)).To(Succeed())
		gone(t)
		Expect(logging()).To(Equal(custom))

		// Se alguém muda a anotação durante o teste, vale a mudança.
		annotate("null")
		t = request("mudado", true)
		play(ns, "servidor", running("10.0.0.5"))
		annotate(strconv.Quote(custom))
		Expect(k8sClient.Delete(ctx, t)).To(Succeed())
		gone(t)
		Expect(logging()).To(Equal(custom))
	})

	It("só deixa trocar o monitoramento quem gerencia as policies do namespace", func() {
		const ns = "delegado"
		Expect(k8sClient.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})).To(Succeed())
		grant := func(user string, rules ...rbacv1.PolicyRule) client.Client {
			Expect(k8sClient.Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: user}, Rules: rules})).To(Succeed())
			Expect(k8sClient.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: user},
				RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: user},
				Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: user}}})).To(Succeed())
			c := rest.CopyConfig(cfg)
			c.Impersonate = rest.ImpersonationConfig{UserName: user}
			cl, err := client.New(c, client.Options{Scheme: scheme.Scheme})
			Expect(err).NotTo(HaveOccurred())
			return cl
		}
		tests := rbacv1.PolicyRule{APIGroups: []string{"netpol.luizfao.github.io"}, Resources: []string{"networkpolicytests"}, Verbs: []string{"create"}}
		manage := rbacv1.PolicyRule{APIGroups: []string{"netpol.luizfao.github.io"}, Resources: []string{"networkpolicies"}, Verbs: []string{"manage"}}
		create := func(c client.Client, monitoring *bool) error {
			return c.Create(ctx, &v1alpha1.NetworkPolicyTest{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "t"},
				Spec: v1alpha1.NetworkPolicyTestSpec{Monitoring: monitoring}}, client.DryRunAll)
		}
		off := false
		tester, manager := grant("testador", tests), grant("gerente", tests, manage)
		Eventually(func() error { return create(tester, &off) }, wait, tick).Should(MatchError(ContainSubstring("netpol-operator-test-monitoring")))
		Eventually(func() error { return create(tester, nil) }, wait, tick).Should(Succeed())
		Eventually(func() error { return create(manager, &off) }, wait, tick).Should(Succeed())
	})

	It("limita a conta do operador aos pods de teste", func() {
		op, err := client.New(operatorConfig(), client.Options{Scheme: scheme.Scheme})
		Expect(err).NotTo(HaveOccurred())
		pod := func(change func(*corev1.Pod)) *corev1.Pod {
			p := nettest.NewPod(nettest.PodOptions{Namespace: "default", Name: "p", TestUID: "u", Image: "controller:latest"})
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
				p.Spec.Containers = append(p.Spec.Containers, corev1.Container{Name: "b", Image: "controller:latest"})
			},
			"imagem": func(p *corev1.Pod) { p.Spec.Containers[0].Image = "outra/manager:1" },
			"conta":  func(p *corev1.Pod) { p.Spec.ServiceAccountName = "outra" },
			"porta": func(p *corev1.Pod) {
				p.Spec.Containers[0].Ports = []corev1.ContainerPort{{ContainerPort: 1, HostPort: 1}}
			},
			"capability": func(p *corev1.Pod) {
				p.Spec.Containers[0].SecurityContext.Capabilities.Add = []corev1.Capability{"NET_RAW"}
			},
			"lifecycle": func(p *corev1.Pod) {
				p.Spec.Containers[0].Lifecycle = &corev1.Lifecycle{PostStart: &corev1.LifecycleHandler{Exec: &corev1.ExecAction{Command: []string{"sh"}}}}
			},
			"sonda": func(p *corev1.Pod) {
				p.Spec.Containers[0].LivenessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"sh"}}}}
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
