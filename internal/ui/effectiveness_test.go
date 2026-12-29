package ui

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/effectiveness"
)

const operatorAccount = "system:serviceaccount:netpol-operator-system:netpol-operator-controller-manager"

func applyManifests(t *testing.T, c client.Client, files ...string) {
	t.Helper()
	for _, file := range files {
		raw, err := os.ReadFile("../../config/" + file)
		must(t, err)
		for doc := range strings.SplitSeq(string(raw), "\n---\n") {
			var obj unstructured.Unstructured
			must(t, yaml.Unmarshal([]byte(strings.TrimPrefix(doc, "---\n")), &obj.Object))
			must(t, c.Create(context.Background(), &obj))
		}
	}
}

// O painel roda aqui com a conta do operador, só com o que os manifestos concedem.
func TestEffectiveness(t *testing.T) {
	s, as := newServer(t)
	root := s.Client
	ctx := context.Background()
	for _, ns := range []string{"loja", "financeiro", "openshift-ovn-kubernetes"} {
		must(t, root.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{"time": ns}}}))
	}
	applyManifests(t, root, "rbac/role.yaml", "effectiveness/role.yaml", "effectiveness/ovn_logs_role.yaml", "effectiveness/namespace_guard.yaml", "tests/role.yaml")
	must(t, root.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "manager"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "manager-role"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: operatorAccount}}}))
	must(t, root.Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "gerencia"}, Rules: []rbacv1.PolicyRule{{
		APIGroups: []string{"netpol.luizfao.github.io"}, Resources: []string{"networkpolicies"}, Verbs: []string{"manage"}}}}))
	must(t, root.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "gerencia"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "gerencia"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: "time-loja"}}}))
	for _, ns := range []string{"loja", "financeiro"} {
		must(t, root.Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "default"}}))
		must(t, root.Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "web"},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "x"}}}}))
	}
	must(t, root.Create(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "base.entrada",
		Labels: map[string]string{"app.kubernetes.io/managed-by": "netpol-operator", "netpol.luizfao.github.io/profile": "base"}}}))
	test := &v1alpha1.NetworkPolicyTest{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "t"}}
	must(t, root.Create(ctx, test))
	test.Status = v1alpha1.NetworkPolicyTestStatus{Phase: v1alpha1.TestCompleted, Checks: []v1alpha1.TestCheck{
		{Direction: "Ingress", Expected: "Blocked", Actual: "Blocked", Result: "Pass"},
		{Direction: "Egress", Expected: "Allowed", Actual: "Blocked", Result: "Fail"},
		{Direction: "Egress", Expected: "Allowed", Actual: "Blocked", Result: "Inconclusive"}}}
	must(t, root.Status().Update(ctx, test))

	off := httptest.NewServer(s.Handler())
	defer off.Close()
	if code, _ := call(t, off, "admin-token", "GET", "effectiveness", ""); code != 404 {
		t.Errorf("painel desligado: %d", code)
	}
	if code, _ := call(t, off, "admin-token", "POST", "namespaces/loja/tests", `{"monitoring":true}`); code != 422 {
		t.Errorf("teste com monitoramento e painel desligado: %d", code)
	}
	operator := as(operatorAccount)
	s.Client = operator
	s.Effect = &effectiveness.Monitor{Client: operator, Pods: operator}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	const on = `{"enabled":true,"allowed":false}`
	for _, tc := range []struct {
		token, method, path, body string
		code                      int
	}{
		{"", "GET", "effectiveness", "", 401},
		{"user-token", "GET", "effectiveness/financeiro", "", 403},
		{"user-token", "PUT", "effectiveness/financeiro/monitoring", on, 403},
		{"user-token", "PUT", "effectiveness/loja/monitoring", on, 200},
		{"user-token", "PUT", "effectiveness/loja/monitoring", `{"deny":"x"}`, 400},
		{"admin-token", "PUT", "effectiveness/nao-existe/monitoring", on, 404},
		{"admin-token", "PUT", "effectiveness/financeiro/monitoring", `{"enabled":true,"allowed":true}`, 200},
	} {
		if code, body := call(t, srv, tc.token, tc.method, tc.path, tc.body); code != tc.code {
			t.Errorf("%s %s %s: %d, esperava %d (%s)", tc.token, tc.method, tc.path, code, tc.code, body)
		}
	}
	annotation := func(name string) string {
		var ns corev1.Namespace
		must(t, root.Get(ctx, client.ObjectKey{Name: name}, &ns))
		if ns.Labels["time"] != name {
			t.Errorf("os labels de %s mudaram: %v", name, ns.Labels)
		}
		return ns.Annotations[effectiveness.Annotation]
	}
	if got := annotation("loja"); got != `{"deny":"alert"}` {
		t.Errorf("anotação de loja: %s", got)
	}
	if got := annotation("financeiro"); got != `{"allow":"notice","deny":"alert"}` {
		t.Errorf("anotação de financeiro: %s", got)
	}

	// Alguém mexe na policy por fora e o operador desfaz; no outro namespace, só uma recusa.
	policy := audit.Object{Kind: audit.KindPolicy, Namespace: "loja", Name: "base.entrada"}
	s.Audit.Record(ctx, audit.Event{Source: audit.SourceAPI, Action: "delete", Result: audit.ResultSuccess, Object: policy})
	s.Audit.Record(ctx, audit.Event{Source: audit.SourceOperator, Action: "create", Result: audit.ResultSuccess, Object: policy, Restored: true})
	s.Audit.Record(ctx, audit.Event{Source: audit.SourceUI, Action: "request", Result: audit.ResultDenied,
		Object: audit.Object{Kind: audit.KindPolicy, Namespace: "financeiro", Name: "x"}})

	var got struct {
		All        bool
		Total      effectiveness.Coverage
		Managed    int
		Profiles   int
		Drift      Drift
		Namespaces []NamespaceEffect
	}
	code, body := call(t, srv, "user-token", "GET", "effectiveness", "")
	must(t, json.Unmarshal([]byte(body), &got))
	if code != 200 || strings.Contains(body, "financeiro") || len(got.Namespaces) != 1 || got.All {
		t.Fatalf("o painel do time deveria ter só loja: %d %s", code, body)
	}
	n := got.Namespaces[0]
	if got.Total != (effectiveness.Coverage{Pods: 1, Ingress: 1}) || got.Managed != 1 || got.Profiles != 1 || !n.Logging.Enabled {
		t.Errorf("indicadores: %s", body)
	}
	if got.Drift.Restored != 1 || got.Drift.Denied != 0 || got.Drift.Seconds == nil || *got.Drift.Seconds > 5 {
		t.Errorf("desvios: %+v", got.Drift)
	}
	if n.Last == nil || *n.Last != (TestSummary{Time: n.Last.Time, Checks: 2, Blocked: 2, ShouldBlock: 1, DidBlock: 1, ShouldPass: 1}) {
		t.Errorf("teste: %+v", n.Last)
	}
	_, body = call(t, srv, "admin-token", "GET", "effectiveness", "")
	must(t, json.Unmarshal([]byte(body), &got))
	if !got.All || got.Total.Pods != 2 || got.Drift.Denied != 1 {
		t.Errorf("o painel do administrador deveria ter tudo: %s", body)
	}

	checkBlocks(t, srv)
	checkTestMonitoring(t, root, srv)
	checkDriftCache(t, s, policy)
	if code, body := call(t, srv, "user-token", "PUT", "effectiveness/loja/monitoring", `{"enabled":false,"allowed":false}`); code != 200 || annotation("loja") != "" {
		t.Errorf("desligar: %d %s", code, body)
	}
	checkMonitoringAudit(t, s.Audit)
	checkNamespaceGuard(t, root, operator)
}

// Os bloqueios mostram quem fala com quem: só os vê quem gerencia as policies do namespace.
func checkBlocks(t *testing.T, srv *httptest.Server) {
	t.Helper()
	var got struct {
		Name     string
		System   bool
		Policies int
		Logging  effectiveness.Logging
	}
	code, body := call(t, srv, "user-token", "GET", "effectiveness/loja", "")
	must(t, json.Unmarshal([]byte(body), &got))
	if code != 200 || got.Name != "loja" || got.System || got.Policies != 1 || !got.Logging.Enabled {
		t.Errorf("bloqueios de loja: %d %s", code, body)
	}
	if code, body := call(t, srv, "user-token", "GET", "effectiveness/financeiro", ""); code != 403 {
		t.Errorf("bloqueios de outro time: %d %s", code, body)
	}
	if code, body := call(t, srv, "admin-token", "GET", "effectiveness/nao-existe", ""); code != 404 {
		t.Errorf("namespace que não existe: %d %s", code, body)
	}
}

// Trocar o monitoramento em um teste exige gerenciar as policies do namespace, além de criar testes.
func checkTestMonitoring(t *testing.T, root client.Client, srv *httptest.Server) {
	t.Helper()
	ctx := context.Background()
	must(t, root.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "testador"}, Rules: []rbacv1.PolicyRule{{
		APIGroups: []string{"netpol.luizfao.github.io"}, Resources: []string{"networkpolicytests"}, Verbs: []string{"create"}}}}))
	// O OLM dá esta permissão a quem tem edit em um namespace. Ela não basta: o teste sonda a rede.
	must(t, root.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "testador"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "testador"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: "time-loja"}}}))
	waitFor(t, func() bool {
		sar := &authzv1.SubjectAccessReview{Spec: authzv1.SubjectAccessReviewSpec{User: "x", Groups: []string{"time-loja"},
			ResourceAttributes: &authzv1.ResourceAttributes{Namespace: "loja", Verb: "create", Group: "netpol.luizfao.github.io", Resource: "networkpolicytests"}}}
		must(t, root.Create(ctx, sar))
		return sar.Status.Allowed
	})
	if code, body := call(t, srv, "user-token", "POST", "namespaces/loja/tests", `{}`); code != 403 {
		t.Errorf("permissão só no namespace criou um teste: %d %s", code, body)
	}
	must(t, root.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "testador"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "testador"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: "time-loja"}}}))
	waitFor(t, func() bool {
		code, _ := call(t, srv, "user-token", "POST", "namespaces/financeiro/tests", `{}`)
		return code == 200
	})
	for ns, want := range map[string]int{"financeiro": 403, "loja": 200} {
		if code, body := call(t, srv, "user-token", "POST", "namespaces/"+ns+"/tests", `{"monitoring":true}`); code != want {
			t.Errorf("teste com monitoramento em %s: %d, esperava %d (%s)", ns, code, want, body)
		}
	}
}

func checkDriftCache(t *testing.T, s *Server, policy audit.Object) {
	t.Helper()
	// A tela se repete a cada 5 segundos; a auditoria só é relida depois de driftMaxAge.
	s.Audit.Record(context.Background(), audit.Event{Source: audit.SourceOperator, Action: "create", Result: audit.ResultSuccess, Object: policy, Restored: true})
	if d, err := s.drift(nil, true); err != nil || d.Restored != 1 {
		t.Errorf("a auditoria foi relida antes do prazo: %+v %v", d, err)
	}
	s.drifts.at = time.Now().Add(-driftMaxAge)
	if d, err := s.drift(nil, true); err != nil || d.Restored != 2 {
		t.Errorf("a auditoria não foi relida depois do prazo: %+v %v", d, err)
	}
}

func checkMonitoringAudit(t *testing.T, store *audit.Store) {
	t.Helper()
	events, err := store.Query(audit.Filter{Namespace: "loja"}, 100)
	must(t, err)
	seen := map[string]string{}
	for _, e := range events {
		seen[e.Actor.User+" "+e.Action+" "+e.Result] = e.Message
	}
	if !strings.Contains(seen["joao monitoring.start success"], `{"deny":"alert"}`) || !strings.Contains(seen["joao monitoring.stop success"], `valor anterior: {"deny":"alert"}`) {
		t.Errorf("auditoria: %q", seen)
	}
}

func checkNamespaceGuard(t *testing.T, root, operator client.Client) {
	t.Helper()
	// A trava: com a conta do operador, nada além da anotação muda em um namespace.
	refused := func(err error) bool { return err != nil && strings.Contains(err.Error(), "ValidatingAdmissionPolicy") }
	waitFor(t, func() bool { // a trava leva um instante para valer
		return refused(patchLoja(operator, `{"metadata":{"labels":{"pod-security.kubernetes.io/enforce":"privileged"}}}`))
	})
	for _, patch := range []string{
		`{"metadata":{"labels":{"time":null}}}`,
		`{"metadata":{"annotations":{"outra":"x"}}}`,
		`{"metadata":{"annotations":{"k8s.ovn.org/acl-logging":"{}","openshift.io/node-selector":"x"}}}`,
		`{"metadata":{"finalizers":["x/y"]}}`,
	} {
		if err := patchLoja(operator, patch); !refused(err) {
			t.Errorf("a trava aceitou %s: %v", patch, err)
		}
	}
	must(t, patchLoja(operator, `{"metadata":{"annotations":{"k8s.ovn.org/acl-logging":"{}"}}}`))
	must(t, patchLoja(root, `{"metadata":{"labels":{"outro":"x"}}}`)) // os demais usuários não mudam
}

func patchLoja(c client.Client, patch string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return c.Patch(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "loja"}}, client.RawPatch("application/merge-patch+json", []byte(patch)))
}
