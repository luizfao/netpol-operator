package ui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
)

// fakeAuth autentica todos como joao e permite só os recursos listados.
type fakeAuth map[string]bool

func (fakeAuth) Authenticate(*http.Request) (*authnv1.UserInfo, error) {
	return &authnv1.UserInfo{Username: "joao"}, nil
}

func (f fakeAuth) Allowed(_ context.Context, _ *authnv1.UserInfo, a authzv1.ResourceAttributes) (bool, error) {
	return f[a.Resource], nil
}

func post(s *Server, method, path, body string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
	r.Header.Set("X-Netpol-Ui", "1")
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// O corpo só pode ser lido de quem tem permissão, e itens demais são recusados antes de virar objetos.
func TestProfileLimits(t *testing.T) {
	many := func(item string, n int) string { return strings.TrimSuffix(strings.Repeat(item+",", n), ",") }
	policies := `{"metadata":{"name":"a"},"spec":{"policies":[` + many("{}", maxPolicies+1) + `]}}`
	egress := `{"metadata":{"name":"a"},"spec":{"policies":[{"name":"a","spec":{"podSelector":{}},"clusterEgress":[` +
		many(`{"type":"Routes"}`, maxClusterEgress+1) + `]}]}}`
	cidrs := `{"metadata":{"name":"a"},"spec":{"policies":[{"name":"a","spec":{"podSelector":{}},"clusterEgress":[{"type":"Routes","additionalCIDRs":[` +
		many(`"10.0.0.1"`, maxCIDRs+1) + `]}]}]}}`
	list := many(`"a"`, maxNamespaces+1)
	namespaces := `{"metadata":{"name":"a"},"spec":{"namespaces":[` + list + `]}}`
	reader, editor := fakeAuth{"nodes": true}, fakeAuth{"nodes": true, "namespaces": true, profileResource: true}
	for _, route := range [][2]string{{"POST", "yaml/render"}, {"POST", "preview"}, {"POST", "impact"}, {"PUT", "profiles/a"}} {
		for name, body := range map[string]string{"policies": policies, "clusterEgress": egress, "additionalCIDRs": cidrs, "namespaces": namespaces} {
			if w := post(&Server{Auth: reader}, route[0], route[1], body); w.Code != http.StatusForbidden {
				t.Errorf("%s com %s, sem permissão: %d %s", route[1], name, w.Code, w.Body)
			}
			if w := post(&Server{Auth: editor}, route[0], route[1], body); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "no máximo") {
				t.Errorf("%s com %s: %d %s", route[1], name, w.Code, w.Body)
			}
		}
	}
	for _, in := range []string{`{"add":[` + list + `]}`, `{"remove":[` + list + `]}`} {
		if w := post(&Server{Auth: editor}, "POST", "profiles/a/namespaces?dryRun=true", in); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("namespaces demais: %d %s", w.Code, w.Body)
		}
	}
	if w := post(&Server{Auth: editor}, "POST", "yaml/render", profileJSON); w.Code != http.StatusOK {
		t.Errorf("perfil válido: %d %s", w.Code, w.Body)
	}
}

func TestFetchSite(t *testing.T) {
	s := &Server{Auth: fakeAuth{}}
	for site, want := range map[string]int{"": 200, "same-origin": 200, "none": 200, "same-site": 403, "cross-site": 403} {
		if w := post(s, "GET", "me", "", "Sec-Fetch-Site", site); w.Code != want {
			t.Errorf("%q: %d %s", site, w.Code, w.Body)
		}
	}
}

func TestUserSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s userSlots
		var held []func()
		for range userRequests {
			release, err := s.acquire(t.Context(), "joao")
			must(t, err)
			held = append(held, release)
		}
		var he *httpError
		if _, err := s.acquire(t.Context(), "joao"); !errors.As(err, &he) || he.code != http.StatusTooManyRequests {
			t.Errorf("acima do limite: %v", err)
		}
		other, err := s.acquire(t.Context(), "ana")
		must(t, err)
		other()
		go held[0]()
		again, err := s.acquire(t.Context(), "joao") // espera a vaga em vez de falhar
		must(t, err)
		again()
		for _, release := range held[1:] {
			release()
		}
		if len(s.busy) != 0 {
			t.Errorf("filas esquecidas: %d", len(s.busy))
		}
	})
}
