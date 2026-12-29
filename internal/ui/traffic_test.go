package ui

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/discovery"
)

// Quem tem só "edit" no namespace não vê nem controla coletas; "manage" libera só o próprio.
func TestTrafficPermissions(t *testing.T) {
	s, _ := newServer(t)
	c := s.Client
	ctx := context.Background()
	for _, ns := range []string{"loja", "financeiro"} {
		must(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	}
	role := func(ns, name string, rule rbacv1.PolicyRule) {
		must(t, c.Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, Rules: []rbacv1.PolicyRule{rule}}))
		must(t, c.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: name},
			Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: "time-loja"}}}))
	}
	role("loja", "gerencia", rbacv1.PolicyRule{APIGroups: []string{"netpol.luizfao.github.io"}, Resources: []string{"networkpolicies"}, Verbs: []string{"manage"}})
	role("financeiro", "edita", rbacv1.PolicyRule{APIGroups: []string{"networking.k8s.io"}, Resources: []string{"networkpolicies"}, Verbs: []string{"*"}})

	off := httptest.NewServer(s.Handler()) // sem Traffic, a interface não tem as rotas
	defer off.Close()
	if code, _ := call(t, off, "admin-token", "GET", "discovery", ""); code != 404 {
		t.Errorf("descoberta desligada: %d", code)
	}

	d := &discovery.Manager{Pods: c, Reader: c, Discover: s.Discover}
	s.Traffic = d
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	const start = `{"minutes":60}`
	for _, tc := range []struct {
		token, method, path, body string
		code                      int
	}{
		{"", "GET", "discovery", "", 401},
		{"user-token", "GET", "discovery/financeiro", "", 403},
		{"user-token", "POST", "discovery/financeiro/start", start, 403},
		{"user-token", "GET", "discovery/loja", "", 404},
		{"user-token", "POST", "discovery/loja/start", `{"minutes":1}`, 422},
		{"user-token", "POST", "discovery/loja/start", `{"minutes":9223372036854775807}`, 422},
		{"user-token", "POST", "discovery/loja/start", start, 200},
		{"admin-token", "POST", "discovery/financeiro/start", start, 200},
		{"admin-token", "POST", "discovery/nao-existe/start", start, 404},
		{"user-token", "POST", "discovery/financeiro/stop", "", 403},
		{"user-token", "POST", "discovery/financeiro/export", `{"ids":[]}`, 403},
		{"user-token", "DELETE", "discovery/financeiro", "", 403},
	} {
		if code, body := call(t, srv, tc.token, tc.method, tc.path, tc.body); code != tc.code {
			t.Errorf("%s %s %s: %d, esperava %d (%s)", tc.token, tc.method, tc.path, code, tc.code, body)
		}
	}
	events, err := s.Audit.Query(audit.Filter{}, 100)
	must(t, err)
	seen := map[string]string{}
	for _, e := range events {
		seen[strings.Join([]string{e.Actor.User, e.Action, e.Object.Kind, e.Object.Name, e.Result}, " ")] = e.Message
	}
	if seen["joao discovery.start Namespace loja success"] != "por 1h0m0s" {
		t.Errorf("o início da coleta não foi auditado: %q", seen)
	}
	if _, ok := seen["joao request Namespace financeiro denied"]; !ok {
		t.Errorf("a recusa não foi auditada: %q", seen)
	}

	_, body := call(t, srv, "user-token", "GET", "discovery", "")
	if strings.Contains(body, "financeiro") || !strings.Contains(body, "loja") {
		t.Errorf("a lista vazou outro namespace: %s", body)
	}

	d.Ingest([]discovery.Flow{{Protocol: corev1.ProtocolTCP, Syn: true,
		Src: discovery.Endpoint{IP: netip.MustParseAddr("10.128.0.5"), Port: 40000, Kind: "Pod", Namespace: "loja", Name: "web-1"},
		Dst: discovery.Endpoint{IP: netip.MustParseAddr("203.0.113.5"), Port: 443}}})
	_, body = call(t, srv, "user-token", "GET", "discovery/loja", "")
	var res struct {
		Rev  string          `json:"rev"`
		View *discovery.View `json:"view"`
	}
	must(t, json.Unmarshal([]byte(body), &res))
	if res.View == nil || len(res.View.Rows) != 1 {
		t.Fatalf("coleta: %s", body)
	}
	if _, body = call(t, srv, "user-token", "GET", "discovery/loja?rev="+res.Rev, ""); strings.Contains(body, `"view"`) {
		t.Errorf("reenviou a coleta sem mudança: %s", body)
	}
	testRecreatedNamespace(t, s, srv)

	// O YAML não pode levar os labels do operador, que o apagaria por não reconhecer o perfil.
	code, body := call(t, srv, "user-token", "POST", "discovery/loja/export", `{"ids":[]}`)
	if code != 200 || !strings.Contains(body, "namespace: loja") || strings.Contains(body, "managed-by") {
		t.Errorf("exportação: %d %s", code, body)
	}
}

// Quem recebe um namespace não vê o tráfego do anterior, que tinha o mesmo nome.
func testRecreatedNamespace(t *testing.T, s *Server, srv *httptest.Server) {
	t.Helper()
	real := s.Client
	defer func() { s.Client = real }()
	must(t, s.Traffic.Begin("financeiro", "ana", time.Hour, false))
	s.Client = interceptor.NewClient(real.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			err := c.Get(ctx, key, obj, opts...)
			if ns, ok := obj.(*corev1.Namespace); ok && key.Name == "financeiro" {
				ns.CreationTimestamp = metav1.NewTime(time.Now().Add(time.Hour))
			}
			return err
		}})
	if code, body := call(t, srv, "admin-token", "GET", "discovery/financeiro", ""); code != 404 {
		t.Errorf("mostrou a coleta do namespace anterior: %d %s", code, body)
	}
	events, err := s.Audit.Query(audit.Filter{Action: "discovery.delete", Namespace: "financeiro"}, 10)
	must(t, err)
	if len(events) != 1 || events[0].Source != audit.SourceOperator {
		t.Errorf("o descarte não foi auditado: %+v", events)
	}
}
