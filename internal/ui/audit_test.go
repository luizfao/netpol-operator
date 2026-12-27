package ui

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/internal/audit"
)

func TestAudit(t *testing.T) {
	srv, c, _ := setup(t)
	list := func(token, query string) []audit.Event {
		t.Helper()
		code, body := call(t, srv, token, "GET", "audit?"+query, "")
		if code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		var out struct{ Events []audit.Event }
		must(t, json.Unmarshal([]byte(body), &out))
		return out.Events
	}

	for _, path := range []string{"audit", "audit/export?format=jsonl"} {
		if code, _ := call(t, srv, "", "GET", path, ""); code != 401 {
			t.Errorf("%s sem token: %d", path, code)
		}
		if code, _ := call(t, srv, "user-token", "GET", path, ""); code != 403 {
			t.Errorf("%s sem permissão: %d", path, code)
		}
	}
	for range 3 {
		if code, _ := call(t, srv, "user-token", "DELETE", "profiles/base", ""); code != 403 {
			t.Fatalf("excluir sem permissão: %d", code)
		}
	}
	if l := list("admin-token", "result=denied&q=DELETE"); len(l) != 1 || l[0].Actor.User != "joao" || l[0].Object.Name != "base" {
		t.Errorf("recusas repetidas devem virar um registro: %+v", l)
	}

	call(t, srv, "user-token", "POST", "profiles/"+strings.Repeat("x", 100_000)+"/namespaces", `{"add":["loja"]}`)
	if l := list("admin-token", "result=denied&q=POST"); len(l) != 1 || len(l[0].Message)+len(l[0].Object.Name) > 3000 {
		t.Errorf("uma recusa não pode gravar um endereço enorme: %d registros", len(l))
	}

	call(t, srv, "admin-token", "PUT", "profiles/base?dryRun=true", profileJSON)
	if l := list("admin-token", "user=ana"); len(l) != 0 {
		t.Errorf("validar não altera nada: %+v", l)
	}
	call(t, srv, "admin-token", "PUT", "profiles/base", profileJSON)
	call(t, srv, "admin-token", "POST", "profiles/base/namespaces", `{"add":["loja"]}`)
	call(t, srv, "admin-token", "DELETE", "profiles/base", "")
	l := list("admin-token", "user=ana&source=interface")
	if len(l) != 3 || l[2].Action != "create" || l[1].Action != "update" || l[0].Action != "delete" {
		t.Fatalf("%+v", l)
	}
	if strings.Contains(string(l[1].Before), "loja") || !strings.Contains(string(l[1].After), "loja") {
		t.Errorf("antes %s, depois %s", l[1].Before, l[1].After)
	}

	// O teste é criado pela conta do operador; a auditoria guarda quem pediu.
	must(t, c.Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "loja"}}))
	if code, body := call(t, srv, "admin-token", "POST", "namespaces/loja/tests", "{}"); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	call(t, srv, "user-token", "POST", "namespaces/loja/tests", "{}")
	if l := list("admin-token", "namespace=loja"); len(l) != 2 || l[1].Actor.User != "ana" || l[1].Object.Kind != audit.KindTest ||
		l[0].Actor.User != "joao" || l[0].Result != audit.ResultDenied {
		t.Errorf("%+v", l)
	}
	if l := list("admin-token", "limit=1"); len(l) != 1 {
		t.Errorf("limit: %d", len(l))
	}
	for _, q := range []string{"limit=0", "limit=9999", "since=ontem", "before=x"} {
		if code, _ := call(t, srv, "admin-token", "GET", "audit?"+q, ""); code != 400 {
			t.Errorf("%s: %d", q, code)
		}
	}
	testAuditorRole(t, srv, c)
}

// O papel de auditor basta para ver e exportar, e não dá acesso à edição.
func testAuditorRole(t *testing.T, srv *httptest.Server, c client.Client) {
	t.Helper()
	must(t, c.Create(context.Background(), &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "auditor"}, Rules: []rbacv1.PolicyRule{{
		APIGroups: []string{"netpol.luizfao.github.io"}, Resources: []string{"auditevents"}, Verbs: []string{"get"}}}}))
	must(t, c.Create(context.Background(), &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "auditor"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "auditor"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: "joao"}}}))
	waitFor(t, func() bool {
		_, body := call(t, srv, "user-token", "GET", "me", "")
		return strings.Contains(body, `"audit":true`) && strings.Contains(body, `"admin":false`)
	})
	code, body := call(t, srv, "user-token", "GET", "audit/export?format=jsonl&source=interface", "")
	if code != 200 || !strings.HasPrefix(body, `{"hash":"`) || !strings.Contains(body, `"action":"audit.export"`) {
		t.Errorf("jsonl: %d %s", code, body)
	}
	if code, body = call(t, srv, "user-token", "GET", "audit/export?format=csv", ""); code != 200 || !strings.HasPrefix(body, "seq,data,") {
		t.Errorf("csv: %d %s", code, body)
	}
}

func TestSafeCell(t *testing.T) {
	for in, want := range map[string]string{"=1+1": "'=1+1", "@x": "'@x", "loja": "loja", "": "", "a;=1+1": "a,=1+1", "\t=1": " =1", "\n@x": " @x"} {
		if got := safeCell(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
