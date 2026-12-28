package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/cluster"
	"github.com/luizfao/netpol-operator/internal/profile"
)

func TestImpact(t *testing.T) {
	s, _ := newServer(t)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	c, ctx := s.Client, context.Background()
	for _, ns := range []string{"app-1", "app-2", "outro"} {
		must(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	}
	body := func(mode, namespaces, policyTypes string) string {
		return `{"metadata":{"name":"base"},"spec":{"mode":"` + mode + `","namespaces":[` + namespaces +
			`],"policies":[{"name":"deny","spec":{"podSelector":{},"policyTypes":["` + policyTypes + `"]}}]}}`
	}
	ask := func(method, path, in, want string) Impact {
		t.Helper()
		code, out := call(t, srv, "admin-token", method, path, in)
		var i Impact
		must(t, json.Unmarshal([]byte(out), &i))
		var got []string
		for _, l := range []struct {
			name string
			list []ImpactNamespace
		}{{"add", i.Add}, {"update", i.Update}, {"remove", i.Remove}, {"kept", i.Kept}} {
			for _, n := range l.list {
				got = append(got, l.name+":"+n.Name)
			}
		}
		if code != 200 || strings.Join(got, " ") != want {
			t.Errorf("%s %s %s: %d %v, esperado %q", method, path, in, code, got, want)
		}
		return i
	}

	ask("POST", "impact", body("Enforce", `"app-*","ainda-nao-existe"`, "Ingress"), "add:app-1 add:app-2")
	ask("POST", "impact", body("DryRun", `"app-*"`, "Ingress"), "")
	// "*" não alcança a plataforma, nem um nome citado sem a liberação.
	ask("POST", "impact", body("Enforce", `"kube-*","kube-public"`, "Ingress"), "")
	var none v1alpha1.NetworkPolicyProfileList
	must(t, c.List(ctx, &none))
	if len(none.Items) != 0 {
		t.Fatal("conferir gravou o perfil")
	}

	// O perfil está aplicado em app-1 e em outro, que já saiu da lista.
	if code, out := call(t, srv, "admin-token", "PUT", "profiles/base", body("Enforce", `"app-1"`, "Ingress")); code != 200 {
		t.Fatalf("salvar: %d %s", code, out)
	}
	var p v1alpha1.NetworkPolicyProfile
	must(t, c.Get(ctx, client.ObjectKey{Name: "base"}, &p))
	rendered, err := profile.Render(&p, nil)
	must(t, err)
	for _, ns := range []string{"app-1", "outro"} {
		np := rendered[0].DeepCopy()
		np.Namespace = ns
		must(t, c.Create(ctx, np))
	}
	must(t, c.Create(ctx, &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "app-2", Name: "alheia"}}))

	ask("POST", "impact", body("Enforce", `"app-1"`, "Ingress"), "remove:outro")
	ask("POST", "impact", body("Enforce", `"app-1","outro"`, "Egress"), "update:app-1 update:outro")
	ask("POST", "impact", body("DryRun", `"app-1"`, "Egress"), "kept:app-1 kept:outro")
	ask("GET", "profiles/base/impact", "", "remove:app-1 remove:outro")

	seen := ask("POST", "profiles/base/namespaces?dryRun=true", `{"add":["app-2","kube-public"],"allowSystem":true}`, "add:app-2 add:kube-public remove:outro")
	if !seen.Add[1].System || seen.Generation != p.Generation {
		t.Errorf("namespace de sistema e geração: %+v", seen)
	}
	if i := ask("POST", "profiles/base/namespaces?dryRun=true", `{"remove":["app-2"]}`, "remove:outro"); !i.Unchanged {
		t.Error("retirar quem não está na lista não muda o perfil")
	}
	var after v1alpha1.NetworkPolicyProfile
	must(t, c.Get(ctx, client.ObjectKey{Name: "base"}, &after))
	if after.ResourceVersion != p.ResourceVersion {
		t.Fatal("conferir alterou o perfil")
	}

	// Outra pessoa altera o perfil entre a conferência e o sim.
	after.Spec.Description = "mudou"
	must(t, c.Update(ctx, &after))
	if code, out := call(t, srv, "admin-token", "POST", "profiles/base/namespaces", `{"add":["app-2"],"generation":1}`); code != 409 {
		t.Errorf("confirmar uma versão antiga: %d %s", code, out)
	}
	if code, out := call(t, srv, "admin-token", "POST", "profiles/base/namespaces", `{"add":["app-2"],"generation":2}`); code != 200 {
		t.Errorf("confirmar a versão atual: %d %s", code, out)
	}

	t.Run("sem os IPs do cluster, ainda dá para retirar", func(t *testing.T) {
		s.Discover = func(context.Context) (*cluster.Facts, error) { return nil, context.DeadlineExceeded }
		must(t, c.Get(ctx, client.ObjectKey{Name: "base"}, &p))
		p.Spec.Policies[0].Spec.PolicyTypes = []networkingv1.PolicyType{"Egress"}
		p.Spec.Policies[0].ClusterEgress = []v1alpha1.ClusterEgress{{Type: "Routes"}}
		must(t, c.Update(ctx, &p))
		if i := ask("POST", "profiles/base/namespaces?dryRun=true", `{"remove":["app-1"]}`, "add:app-2 remove:app-1 remove:outro"); i.Note == "" {
			t.Error("faltou avisar que a comparação está incompleta")
		}
	})

	t.Run("quem edita perfis sem ver os namespaces não os descobre por aqui", func(t *testing.T) {
		must(t, c.Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "so-perfis"}, Rules: []rbacv1.PolicyRule{{
			APIGroups: []string{v1alpha1.GroupVersion.Group}, Resources: []string{"networkpolicyprofiles"}, Verbs: []string{"*"}}}}))
		must(t, c.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "so-perfis"},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "so-perfis"},
			Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: "joao"}}}))
		waitFor(t, func() bool { code, _ := call(t, srv, "user-token", "GET", "profiles", ""); return code == 200 })
		for _, r := range [][3]string{
			{"POST", "impact", body("Enforce", `"*"`, "Ingress")}, {"GET", "profiles/base/impact", ""},
			{"POST", "profiles/base/namespaces?dryRun=true", `{"add":["outro"]}`},
		} {
			if code, out := call(t, srv, "user-token", r[0], r[1], r[2]); code != 403 || !strings.Contains(out, "namespaces") {
				t.Errorf("%s %s: %d %s", r[0], r[1], code, out)
			}
		}
	})
}

// A versão só aparece para quem entrou, e os documentos citados na ajuda existem.
func TestHelp(t *testing.T) {
	raw, err := os.ReadFile("static/help.js")
	must(t, err)
	docs := regexp.MustCompile(`\['([\w/.-]+\.md)'`).FindAllStringSubmatch(string(raw), -1)
	if len(docs) < 5 {
		t.Fatalf("documentos na ajuda: %v", docs)
	}
	for _, d := range docs {
		if _, err := os.Stat("../../" + d[1]); err != nil {
			t.Error(err)
		}
	}
	srv := httptest.NewServer((&Server{Auth: NoAuth{}}).Handler())
	defer srv.Close()
	if code, out := call(t, srv, "", "GET", "me", ""); code != http.StatusOK || !strings.Contains(out, `"version":`) {
		t.Errorf("me: %d %s", code, out)
	}
}
