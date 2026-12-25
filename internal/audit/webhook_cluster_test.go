package audit

import (
	"os"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

// O manifesto instalado, chamado por um kube-apiserver de verdade.
func TestWebhookInCluster(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS ausente; use make test")
	}
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{"../../config/crd/bases"},
		ErrorIfCRDPathMissing: true,
		WebhookInstallOptions: envtest.WebhookInstallOptions{Paths: []string{"../../config/audit/webhook.yaml"}},
	}
	cfg, err := env.Start()
	must(t, err)
	t.Cleanup(func() { _ = env.Stop() })
	opts := env.WebhookInstallOptions
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"},
		WebhookServer: webhook.NewServer(webhook.Options{Host: opts.LocalServingHost, Port: opts.LocalServingPort, CertDir: opts.LocalServingCertDir})})
	must(t, err)
	s := open(t, "")
	mgr.GetWebhookServer().Register(WebhookPath, &webhook.Admission{Handler: &Webhook{Recorder: s, Self: "operador"}})
	go func() { _ = mgr.Start(t.Context()) }()

	as := func(user string) client.Client {
		c := rest.CopyConfig(cfg)
		c.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: []string{"system:masters"}}
		cl, err := client.New(c, client.Options{Scheme: scheme})
		must(t, err)
		return cl
	}
	ana, bia := as("ana"), as("bia")
	must(t, ana.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "loja"}}))
	probe := func() bool {
		must(t, client.IgnoreAlreadyExists(ana.Create(ctx, policy("sonda", nil))))
		must(t, ana.Delete(ctx, policy("sonda", nil)))
		return len(query(t, s, Filter{User: "ana"})) > 0
	}
	for deadline := time.Now().Add(20 * time.Second); !probe(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("o webhook não foi chamado")
		}
	}
	w := &Watcher{Store: s, Client: ana, Live: ana}
	must(t, w.sweep(ctx))

	np := policy("p", nil)
	np.Spec = networkingv1.NetworkPolicySpec{
		PolicyTypes: []networkingv1.PolicyType{"Ingress"},
		Ingress:     []networkingv1.NetworkPolicyIngressRule{{Ports: []networkingv1.NetworkPolicyPort{{}}, From: []networkingv1.NetworkPolicyPeer{}}},
	}
	must(t, bia.Create(ctx, np))
	prof := &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: "base"}, Spec: v1alpha1.NetworkPolicyProfileSpec{
		Namespaces: []string{}, Policies: []v1alpha1.PolicyTemplate{{Name: "x", Spec: np.Spec}}}}
	must(t, bia.Create(ctx, prof))
	must(t, bia.Create(ctx, policy("simulada", nil), client.DryRunAll))
	bind := func(name, role string) *rbacv1.ClusterRoleBinding {
		return &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role},
			Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: "redes"}}}
	}
	must(t, bia.Create(ctx, bind("concessao", "netpol-operator-admin")))
	must(t, bia.Create(ctx, bind("outra", "view")))
	must(t, bia.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "role-do-time"},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "netpol-operator-falsa"}}))
	must(t, bia.Delete(ctx, bind("concessao", "netpol-operator-admin")))
	must(t, bia.DeleteAllOf(ctx, &networkingv1.NetworkPolicy{}, client.InNamespace("loja")))

	want := []string{"create NetworkPolicy p", "create NetworkPolicyProfile base", "create ClusterRoleBinding concessao",
		"delete ClusterRoleBinding concessao", "delete NetworkPolicy p"}
	got := query(t, s, Filter{User: "bia"})
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i, e := range got {
		if line := e.Action + " " + e.Object.Kind + " " + e.Object.Name; line != want[len(want)-1-i] {
			t.Errorf("%d: %s", i, line)
		}
	}

	// O hash do pedido tem de ser igual ao do objeto lido depois, ou tudo pareceria adulterado.
	must(t, bia.Create(ctx, policy("fica", map[string]string{"a": "b"})))
	must(t, w.sweep(ctx))
	must(t, w.sweep(ctx))
	if l := query(t, s, Filter{Source: SourceObserved}); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	// E alterar a própria instalação, que o webhook não vê, aparece na comparação.
	must(t, bia.Delete(ctx, env.WebhookInstallOptions.ValidatingWebhooks[0]))
	must(t, w.sweep(ctx))
	must(t, w.sweep(ctx))
	if l := query(t, s, Filter{Source: SourceObserved}); len(l) != 1 || l[0].Object.Kind != KindWebhook || l[0].Action != ActionDelete {
		t.Fatalf("%+v", l)
	}
}
