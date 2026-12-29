package ui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/cluster"
)

const tokens = `admin-token,ana,1,system:masters
user-token,joao,2,time-loja
`

// Um kube-apiserver de verdade, com RBAC e tokens, para o teste de permissões valer algo.
func setup(t *testing.T) (*httptest.Server, client.Client, func(user string, groups ...string) client.Client) {
	t.Helper()
	s, as := newServer(t)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv, s.Client, as
}

func newServer(t *testing.T) (*Server, func(user string, groups ...string) client.Client) {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS ausente; use make test")
	}
	file := filepath.Join(t.TempDir(), "tokens.csv")
	if err := os.WriteFile(file, []byte(tokens), 0o600); err != nil {
		t.Fatal(err)
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{"../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
	env.ControlPlane.GetAPIServer().Configure().Append("token-auth-file", file)
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)
	as := func(user string, groups ...string) client.Client {
		c := rest.CopyConfig(cfg)
		if user != "" {
			c.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: groups}
		}
		cl, err := client.NewWithWatch(c, client.Options{Scheme: scheme})
		if err != nil {
			t.Fatal(err)
		}
		return cl
	}
	c := as("")
	store, err := audit.Open("", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return &Server{Client: c, Audit: store, Auth: ClusterAuthorizer{Client: kubernetes.NewForConfigOrDie(cfg)},
		Discover: cluster.Discoverer{Reader: c}.Discover, PolicyTests: true}, as
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a condição não foi atendida em 20 segundos")
		}
	}
}

func call(t *testing.T, srv *httptest.Server, token, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+"/api/"+path, strings.NewReader(body))
	must(t, err)
	if token != "" {
		req.Header.Set("X-Forwarded-Access-Token", token)
	}
	req.Header.Set("X-Netpol-Ui", "1")
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer func() { _ = res.Body.Close() }()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(out)
}

const profileJSON = `{"metadata":{"name":"base"},"spec":{"policies":[{"name":"deny","spec":{"podSelector":{},"policyTypes":["Ingress"]}}]}}`

func TestPermissions(t *testing.T) {
	srv, c, as := setup(t)
	ctx := context.Background()
	for _, ns := range []string{"loja", "financeiro"} {
		must(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
		must(t, c.Create(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "existente"}}))
		must(t, c.Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "edita"}, Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{"networking.k8s.io"}, Resources: []string{"networkpolicies"}, Verbs: []string{"*"}}}}))
	}
	// O mesmo acesso que o papel "edit" dá: ler e escrever policies no próprio namespace.
	must(t, c.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "time"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "edita"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: "time-loja"}}}))

	t.Run("interface", func(t *testing.T) {
		if code, _ := call(t, srv, "", "GET", "me", ""); code != 401 {
			t.Errorf("sem token: %d", code)
		}
		if code, _ := call(t, srv, "forjado", "GET", "me", ""); code != 401 {
			t.Errorf("token inválido: %d", code)
		}
		if _, body := call(t, srv, "user-token", "GET", "me", ""); !strings.Contains(body, `"admin":false`) {
			t.Errorf("usuário comum: %s", body)
		}
		if _, body := call(t, srv, "admin-token", "GET", "me", ""); !strings.Contains(body, `"admin":true`) {
			t.Errorf("admin: %s", body)
		}
		for _, r := range [][3]string{
			{"GET", "cluster", ""}, {"GET", "profiles", ""}, {"PUT", "profiles/base", profileJSON},
			{"DELETE", "profiles/base", ""}, {"POST", "profiles/base/namespaces", `{"add":["loja"]}`}, {"POST", "preview", profileJSON},
			{"POST", "impact", profileJSON}, {"GET", "profiles/base/impact", ""}, {"POST", "profiles/base/namespaces?dryRun=true", `{"add":["loja"]}`},
			{"POST", "yaml/render", profileJSON}, {"POST", "yaml/parse", `{"yaml":""}`},
			{"GET", "tests", ""}, {"POST", "namespaces/loja/tests", `{}`}, {"DELETE", "namespaces/loja/tests/t", ""},
		} {
			if code, body := call(t, srv, "user-token", r[0], r[1], r[2]); code != 403 {
				t.Errorf("usuário comum em %s %s: %d %s", r[0], r[1], code, body)
			}
		}
		_, body := call(t, srv, "user-token", "GET", "policies", "")
		if !strings.Contains(body, `"namespace":"loja"`) || strings.Contains(body, "financeiro") {
			t.Errorf("usuário deveria ver só o próprio namespace: %s", body)
		}
		if _, body = call(t, srv, "admin-token", "GET", "policies", ""); !strings.Contains(body, "financeiro") {
			t.Errorf("admin deveria ver tudo: %s", body)
		}
	})

	t.Run("sem cabeçalho próprio, escrita é recusada (CSRF)", func(t *testing.T) {
		req, _ := http.NewRequest("DELETE", srv.URL+"/api/profiles/base", nil)
		req.Header.Set("X-Forwarded-Access-Token", "admin-token")
		res, err := http.DefaultClient.Do(req)
		must(t, err)
		_ = res.Body.Close()
		if res.StatusCode != 403 {
			t.Fatalf("status %d", res.StatusCode)
		}
	})

	t.Run("admin grava, aplica e retira", func(t *testing.T) {
		if code, body := call(t, srv, "admin-token", "PUT", "profiles/base?dryRun=true", profileJSON); code != 200 {
			t.Fatalf("validar: %d %s", code, body)
		}
		if _, body := call(t, srv, "admin-token", "GET", "profiles", ""); body != "[]\n" {
			t.Fatalf("validar gravou: %s", body)
		}
		if code, body := call(t, srv, "admin-token", "PUT", "profiles/base", profileJSON); code != 200 {
			t.Fatalf("salvar: %d %s", code, body)
		}
		bad := strings.Replace(profileJSON, `"policyTypes"`, `"egress":[{"to":[{"ipBlock":{"cidr":"1.2.3.4/99"}}]}],"policyTypes"`, 1)
		if code, body := call(t, srv, "admin-token", "PUT", "profiles/base", bad); code != 422 {
			t.Fatalf("CIDR inválido: %d %s", code, body)
		}
		get := func() v1alpha1.NetworkPolicyProfileSpec {
			var p v1alpha1.NetworkPolicyProfile
			must(t, c.Get(ctx, client.ObjectKey{Name: "base"}, &p))
			return p.Spec
		}
		assign := func(body string) int {
			code, _ := call(t, srv, "admin-token", "POST", "profiles/base/namespaces", body)
			return code
		}
		assign(`{"add":["loja","kube-public"],"allowSystem":true}`)
		if s := get(); !slices.Equal(s.Namespaces, []string{"loja", "kube-public"}) || !slices.Equal(s.AllowedSystemNamespaces, []string{"kube-public"}) {
			t.Fatalf("depois de incluir: %+v", s)
		}
		assign(`{"remove":["kube-public"]}`)
		if s := get(); !slices.Equal(s.Namespaces, []string{"loja"}) || len(s.AllowedSystemNamespaces) != 0 {
			t.Fatalf("depois de retirar: %+v", s)
		}
		assign(`{"add":["fin*"]}`)
		if code := assign(`{"remove":["financeiro"]}`); code != 409 {
			t.Fatalf("retirar um namespace que vem de padrão: %d", code)
		}
	})

	t.Run("editor", func(t *testing.T) { testEditor(t, srv, c) })

	t.Run("admin pede, vê e apaga um teste", func(t *testing.T) { testPolicyTests(t, srv) })

	t.Run("a API recusa NetworkPolicy de quem não é admin", func(t *testing.T) {
		raw, err := os.ReadFile("../../config/admission/networkpolicy_guard.yaml")
		must(t, err)
		docs := strings.Split(string(raw), "\n---\n")
		var pol admissionv1.ValidatingAdmissionPolicy
		var bind admissionv1.ValidatingAdmissionPolicyBinding
		must(t, yaml.UnmarshalStrict([]byte(docs[0]), &pol))
		must(t, yaml.UnmarshalStrict([]byte(docs[1]), &bind))
		np := func(name string) *networkingv1.NetworkPolicy {
			return &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: name}}
		}
		user := as("joao", "time-loja", "system:authenticated")
		must(t, user.Create(ctx, np("antes"))) // sem a trava, o RBAC deixa
		must(t, c.Create(ctx, &pol))
		must(t, c.Create(ctx, &bind))
		deadline := time.Now().Add(20 * time.Second)
		for user.Create(ctx, np("sonda"), client.DryRunAll) == nil { // a trava leva alguns segundos para valer
			if time.Now().After(deadline) {
				t.Fatal("a trava não entrou em vigor")
			}
			time.Sleep(200 * time.Millisecond)
		}
		if err := user.Create(ctx, np("depois")); !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "NetworkPolicyProfile") {
			t.Errorf("criar: %v", err)
		}
		if err := user.Delete(ctx, np("antes")); !apierrors.IsForbidden(err) {
			t.Errorf("apagar: %v", err)
		}
		must(t, user.List(ctx, &networkingv1.NetworkPolicyList{}, client.InNamespace("loja"))) // ler continua livre

		// Uma ServiceAccount do próprio usuário não é um atalho.
		must(t, c.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "sa"},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "edita"},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: "loja", Name: "robo"}}}))
		if err := as("system:serviceaccount:loja:robo").Create(ctx, np("robo")); !apierrors.IsForbidden(err) {
			t.Errorf("ServiceAccount: %v", err)
		}
		// Das contas da plataforma, a de templates segue a regra de quem fez o pedido; as outras passam.
		for sa, refused := range map[string]bool{"openshift-infra:template-instance-controller": true, "openshift-gitops:argocd": false} {
			ns, name, _ := strings.Cut(sa, ":")
			must(t, c.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: name},
				RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "edita"},
				Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: ns, Name: name}}}))
			waitFor(t, func() bool { // o RBAC leva um instante; a mensagem da trava é outra
				err = as("system:serviceaccount:"+sa).Create(ctx, np("plataforma-"+name), client.DryRunAll)
				return err == nil || strings.Contains(err.Error(), "NetworkPolicyProfile")
			})
			if apierrors.IsForbidden(err) != refused {
				t.Errorf("%s: %v", sa, err)
			}
		}
		must(t, as("ana", "system:masters").Create(ctx, np("admin")))
		testDelegation(t, c, as, np)
		// O garbage collector precisa apagar as policies de um perfil excluído.
		must(t, as("system:serviceaccount:kube-system:generic-garbage-collector", "system:masters").Delete(ctx, np("antes")))
	})
}

func testPolicyTests(t *testing.T, srv *httptest.Server) {
	t.Helper()
	code, body := call(t, srv, "admin-token", "POST", "namespaces/loja/tests", `{"destinations":[{"host":"192.0.2.1","port":443}]}`)
	var created v1alpha1.NetworkPolicyTest
	must(t, json.Unmarshal([]byte(body), &created))
	if code != 200 || created.Annotations[AnnotationRequestedBy] == "" {
		t.Fatalf("criar: %d %s", code, body)
	}
	if _, body = call(t, srv, "admin-token", "GET", "tests", ""); !strings.Contains(body, created.Name) {
		t.Fatalf("listar: %s", body)
	}
	if code, body = call(t, srv, "admin-token", "POST", "namespaces/loja/tests", `{"destinations":[{"host":"a b","port":443}]}`); code != 422 {
		t.Fatalf("destino inválido: %d %s", code, body)
	}
	if code, body = call(t, srv, "admin-token", "DELETE", "namespaces/loja/tests/"+created.Name, ""); code != 200 {
		t.Fatalf("apagar: %d %s", code, body)
	}
}

// O administrador libera um grupo em um namespace, e só nele. A trava já está ativa.
func testDelegation(t *testing.T, c client.Client, as func(string, ...string) client.Client, np func(string) *networkingv1.NetworkPolicy) {
	t.Helper()
	ctx := context.Background()
	raw, err := os.ReadFile("../../config/ui/namespace_editor_role.yaml")
	must(t, err)
	var role rbacv1.ClusterRole
	must(t, yaml.UnmarshalStrict(raw, &role))
	must(t, c.Create(ctx, &role))
	grant := func(ns, group string) *rbacv1.RoleBinding {
		return &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "rede-" + group},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role.Name},
			Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "Group", Name: group}}}
	}
	must(t, c.Create(ctx, grant("loja", "redes-loja")))
	// bia também tem "edita" no financeiro: o RBAC deixaria, e quem recusa é a trava.
	must(t, c.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "financeiro", Name: "bia"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "edita"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: "bia"}}}))
	bia := as("bia", "redes-loja", "system:authenticated")
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if err = bia.Create(ctx, np("delegada")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("grupo liberado não conseguiu criar: %v", err)
		}
	}
	changed := np("delegada")
	must(t, bia.Get(ctx, client.ObjectKeyFromObject(changed), changed))
	changed.Labels = map[string]string{"a": "b"}
	must(t, bia.Update(ctx, changed))
	must(t, bia.Delete(ctx, changed))

	// O acesso por namespace não alcança as policies do operador, nem para se passar por ele.
	managed := map[string]string{"app.kubernetes.io/managed-by": "netpol-operator"}
	fake, own := np("forjada"), np("do-perfil")
	fake.Labels, own.Labels = managed, managed
	refused := func(what string, err error) {
		t.Helper()
		if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "pertence a um perfil") {
			t.Errorf("%s: %v", what, err)
		}
	}
	refused("criar com o label do operador", bia.Create(ctx, fake))
	fake = np("forjada")
	fake.OwnerReferences = []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NetworkPolicyProfile", Name: "x", UID: "x"}}
	refused("criar com dono do operador", bia.Create(ctx, fake))
	must(t, c.Create(ctx, own))
	own.Labels = nil
	refused("retirar o label do operador", bia.Update(ctx, own))
	refused("apagar policy do operador", bia.Delete(ctx, np("do-perfil")))
	must(t, c.Delete(ctx, np("do-perfil")))
	other := np("delegada")
	other.Namespace = "financeiro"
	if err := bia.Create(ctx, other); !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "NetworkPolicyProfile") {
		t.Errorf("outro namespace: %v", err)
	}
	if err := bia.Create(ctx, &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: "da-bia"}}); !apierrors.IsForbidden(err) {
		t.Errorf("perfil: %v", err)
	}

	// Quem administra o namespace não consegue conceder o acesso a si mesmo.
	must(t, c.Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "dono"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{rbacv1.GroupName}, Resources: []string{"rolebindings", "roles"}, Verbs: []string{"create"}},
		{APIGroups: []string{"networking.k8s.io"}, Resources: []string{"networkpolicies"}, Verbs: []string{"*"}},
		{APIGroups: []string{""}, Resources: []string{"namespaces"}, Verbs: []string{"get"}}}}))
	must(t, c.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "dono"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "dono"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: "caio"}}}))
	caio := as("caio", "system:authenticated")
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		// Espera o papel de dono valer, para a recusa abaixo não ser só atraso do RBAC.
		err := caio.Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "vazia"}}, client.DryRunAll)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	if err := caio.Create(ctx, grant("loja", "time-do-caio")); !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "manage") {
		t.Errorf("conceder a si mesmo: %v", err)
	}
}

// testEditor confere os dados do editor: o que o cluster tem, a prévia e as gravações recusadas.
func testEditor(t *testing.T, srv *httptest.Server, c client.Client) {
	ctx := context.Background()
	must(t, c.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "loja", Name: "pedidos"}, Spec: corev1.ServiceSpec{
		Selector: map[string]string{"app": "pedidos"}, Ports: []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromInt32(8080)}}}}))
	var got Cluster
	code, body := call(t, srv, "admin-token", "GET", "cluster", "")
	must(t, json.Unmarshal([]byte(body), &got))
	i := slices.IndexFunc(got.Services, func(s Service) bool { return s.Namespace == "loja" && s.Name == "pedidos" })
	if code != 200 || i < 0 || got.Services[i].Egress == nil || !slices.Equal(got.Services[i].Ports, []string{"8080/TCP"}) {
		t.Errorf("Service: %d %s", code, body)
	}
	if !slices.Contains(got.Namespaces, Namespace{Name: "loja"}) || !slices.Contains(got.Namespaces, Namespace{Name: "kube-system", System: true}) {
		t.Errorf("namespaces: %+v", got.Namespaces)
	}

	if code, body := call(t, srv, "admin-token", "POST", "preview", profileJSON); code != 200 || !strings.Contains(body, "name: base.deny") || !strings.Contains(body, "podSelector: {}") {
		t.Errorf("prévia: %d %s", code, body)
	}
	for _, r := range []struct {
		name, method, path, body string
		want                     int
	}{
		{"prévia ilegível", "POST", "preview", `{`, 400},
		{"nome diferente do endereço", "PUT", "profiles/outro", profileJSON, 400},
		{"criar por cima de um perfil que existe", "PUT", "profiles/base", profileJSON, 409},
		{"versão antiga", "PUT", "profiles/base", strings.Replace(profileJSON, `"name":"base"`, `"name":"base","resourceVersion":"1"`, 1), 409},
	} {
		if code, body := call(t, srv, "admin-token", r.method, r.path, r.body); code != r.want {
			t.Errorf("%s: %d %s", r.name, code, body)
		}
	}
}

func TestDescribeService(t *testing.T) {
	port, udp := int32(8443), corev1.ProtocolUDP
	svc := func(sel map[string]string, typ corev1.ServiceType) *corev1.Service {
		return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "db", Name: "pg"}, Spec: corev1.ServiceSpec{
			Type: typ, ClusterIP: "172.30.1.1", ClusterIPs: []string{"172.30.1.1"}, Selector: sel, ExternalName: "x.example",
			Ports: []corev1.ServicePort{{Port: 443, TargetPort: intstr.FromString("https")}}}}
	}
	eps := func(ip string) []discoveryv1.EndpointSlice {
		return []discoveryv1.EndpointSlice{{Endpoints: []discoveryv1.Endpoint{{Addresses: []string{ip}}},
			Ports: []discoveryv1.EndpointPort{{Port: &port}, {Port: &port, Protocol: &udp}}}}
	}
	sel := map[string]string{"app": "pg"}

	s := describeService(svc(sel, corev1.ServiceTypeClusterIP), eps("10.128.0.9"), nil)
	if s.Egress == nil || s.Egress.To[0].PodSelector == nil || s.Egress.To[0].IPBlock != nil || !slices.Equal(s.Ports, []string{"8443/TCP", "8443/UDP"}) {
		t.Errorf("Service comum deve usar labels e a porta do pod: %+v", s)
	}
	s = describeService(svc(sel, corev1.ServiceTypeClusterIP), eps("192.0.2.5"), map[string]bool{"192.0.2.5": true})
	if s.Egress == nil || s.Egress.To[0].IPBlock == nil || s.Egress.To[0].IPBlock.CIDR != "192.0.2.5/32" {
		t.Errorf("pod em hostNetwork deve usar o IP do nó: %+v", s)
	}
	s = describeService(svc(nil, corev1.ServiceTypeClusterIP), eps("198.51.100.4"), nil)
	if s.Egress == nil || s.Egress.To[0].IPBlock == nil {
		t.Errorf("Service para fora do cluster deve usar o endpoint: %+v", s)
	}
	for _, s := range []Service{describeService(svc(nil, corev1.ServiceTypeClusterIP), nil, nil), describeService(svc(nil, corev1.ServiceTypeExternalName), nil, nil)} {
		if s.Egress != nil || s.Note == "" {
			t.Errorf("sem destino conhecido não pode haver regra: %+v", s)
		}
	}
}

func TestYAMLRoundTrip(t *testing.T) {
	srv := httptest.NewServer((&Server{Auth: NoAuth{}}).Handler())
	defer srv.Close()
	_, body := call(t, srv, "", "POST", "yaml/render", profileJSON)
	code, body := call(t, srv, "", "POST", "yaml/parse", body)
	var p v1alpha1.NetworkPolicyProfile
	must(t, json.Unmarshal([]byte(body), &p))
	if code != 200 || p.Name != "base" || len(p.Spec.Policies) != 1 {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := call(t, srv, "", "POST", "yaml/parse", `{"yaml":"kind: Pod"}`); code != 400 {
		t.Fatalf("aceitou outro tipo: %d", code)
	}
}

// Os arquivos citados na página existem, e só os que têm versão no endereço ficam em cache.
func TestStatic(t *testing.T) {
	srv := httptest.NewServer((&Server{}).Handler())
	defer srv.Close()
	get := func(path string) (*http.Response, string) {
		res, err := http.Get(srv.URL + "/" + path)
		must(t, err)
		defer func() { _ = res.Body.Close() }()
		body, err := io.ReadAll(res.Body)
		must(t, err)
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
		return res, string(body)
	}
	_, index := get("")
	refs := regexp.MustCompile(`<(?:link|script|img)[^>]+(?:href|src)="([^"]+)"`).FindAllStringSubmatch(index, -1)
	if len(refs) < 5 {
		t.Fatalf("arquivos na página: %v", refs)
	}
	for _, m := range refs {
		res, body := get(m[1])
		vendor := strings.HasPrefix(m[1], "vendor/")
		if cached := strings.Contains(res.Header.Get("Cache-Control"), "immutable"); cached != vendor {
			t.Errorf("%s: Cache-Control %q", m[1], res.Header.Get("Cache-Control"))
		}
		if strings.HasSuffix(m[1], ".css") {
			for _, f := range regexp.MustCompile(`url\("([^"]+)"\)`).FindAllStringSubmatch(body, -1) {
				get(m[1][:strings.LastIndex(m[1], "/")+1] + f[1])
			}
		}
	}
}
