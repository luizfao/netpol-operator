// Package ui serve a interface web do operador e a API que ela usa.
package ui

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/yaml"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/cluster"
	"github.com/luizfao/netpol-operator/internal/discovery"
	"github.com/luizfao/netpol-operator/internal/effectiveness"
	"github.com/luizfao/netpol-operator/internal/profile"
	"github.com/luizfao/netpol-operator/internal/version"
)

//go:embed static
var static embed.FS

var metaCreate = metav1.CreateOptions{}

const maxBody = 1 << 20

// Server é um Runnable do manager.
type Server struct {
	Addr              string
	Client            client.Client
	Auth              Authorizer
	OperatorNamespace string
	Discover          func(context.Context) (*cluster.Facts, error)
	// Traffic guarda as coletas de tráfego; nil desliga a descoberta.
	Traffic *discovery.Manager
	// Effect mede a efetividade das policies; nil desliga o painel.
	Effect *effectiveness.Monitor
	// PolicyTests publica as rotas de teste. Fica desligado quando o operador não as executa.
	PolicyTests bool
	// Audit guarda as ações da interface e as mostra a quem tem acesso à auditoria.
	Audit *audit.Store

	denied deniedLog
	slots  userSlots
	drifts driftCache
}

// NeedLeaderElection deixa a interface disponível em todas as réplicas.
func (*Server) NeedLeaderElection() bool { return false }

// Start atende até o contexto terminar.
func (s *Server) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() { //nolint:gosec // G118: ctx já terminou; o encerramento precisa de prazo próprio
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(stop)
	}()
	logf.FromContext(ctx).WithName("ui").Info("interface no ar", "endereço", ln.Addr().String())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

type apiFunc func(r *http.Request, u *authnv1.UserInfo) (any, error)

// Handler monta as rotas.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	files, _ := fs.Sub(static, "static")
	mux.Handle("GET /", http.FileServerFS(files))
	mux.Handle("GET /api/me", s.api(s.me))
	mux.Handle("GET /api/policies", s.api(s.listPolicies))
	mux.Handle("GET /api/cluster", s.api(s.getCluster))
	mux.Handle("GET /api/profiles", s.api(s.listProfiles))
	mux.Handle("PUT /api/profiles/{name}", s.api(s.saveProfile))
	mux.Handle("DELETE /api/profiles/{name}", s.api(s.deleteProfile))
	mux.Handle("POST /api/profiles/{name}/namespaces", s.api(s.assign))
	mux.Handle("GET /api/profiles/{name}/impact", s.api(s.deleteImpact))
	mux.Handle("POST /api/impact", s.api(s.saveImpact))
	mux.Handle("POST /api/preview", s.api(s.preview))
	mux.Handle("GET /api/audit", s.api(s.listAudit))
	mux.HandleFunc("GET /api/audit/export", s.exportAudit)
	mux.Handle("POST /api/yaml/render", s.api(s.renderYAML))
	mux.Handle("POST /api/yaml/parse", s.api(s.parseYAML))
	if s.Traffic != nil {
		s.trafficRoutes(mux)
	}
	if s.Effect != nil {
		s.effectivenessRoutes(mux)
	}
	if s.PolicyTests {
		mux.Handle("GET /api/tests", s.api(s.listTests))
		mux.Handle("POST /api/namespaces/{namespace}/tests", s.api(s.createTest))
		mux.Handle("DELETE /api/namespaces/{namespace}/tests/{name}", s.api(s.deleteTest))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; "+
			"img-src 'self'; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/vendor/") { // a versão faz parte do endereço
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && fromOtherSite(r) {
			writeError(w, r, &httpError{http.StatusForbidden, "pedido iniciado por outro site"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// fromOtherSite usa o cabeçalho que o navegador preenche e a página não altera. As rotas do mesmo
// cluster contam como "same-site", então só a própria origem e o endereço digitado são aceitos.
func fromOtherSite(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site != "" && site != "same-origin" && site != "none"
}

func (s *Server) api(fn apiFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := func() (any, error) {
			// A sessão do oauth-proxy é um cookie. Um cabeçalho próprio não pode ser enviado
			// por outro site sem CORS, que não é habilitado aqui, e isso barra CSRF.
			if r.Method != http.MethodGet && r.Header.Get("X-Netpol-Ui") == "" {
				return nil, &httpError{http.StatusForbidden, "cabeçalho X-Netpol-Ui ausente"}
			}
			u, err := s.Auth.Authenticate(r)
			if err != nil {
				return nil, err
			}
			if u == nil {
				return nil, &httpError{http.StatusUnauthorized, "sessão ausente ou expirada; entre novamente"}
			}
			release, err := s.slots.acquire(r.Context(), u.Username)
			if err != nil {
				return nil, err
			}
			defer release()
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			res, err := fn(r, u)
			s.recordDenied(r, u, err)
			return res, err
		}()
		if err != nil {
			writeError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(res)
	})
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	// O detalhe de uma falha interna, como endereços do cluster, vai só para o log.
	code, msg := http.StatusInternalServerError, "falha interna; o motivo está no log do operador"
	var he *httpError
	var st apierrors.APIStatus
	switch {
	case errors.As(err, &he):
		code, msg = he.code, he.msg
	case errors.As(err, &st) && st.Status().Code >= 400 && st.Status().Code < 500:
		code, msg = int(st.Status().Code), err.Error()
	}
	if code >= 500 {
		logf.FromContext(r.Context()).WithName("ui").Error(err, "falha na requisição", "rota", r.URL.Path)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

const profileResource = "networkpolicyprofiles"

func (s *Server) require(ctx context.Context, u *authnv1.UserInfo, verb, group, resource, name string) error {
	ok, err := s.Auth.Allowed(ctx, u, authzv1.ResourceAttributes{Verb: verb, Group: group, Resource: resource, Name: name})
	if err != nil {
		return err
	}
	if !ok {
		return &httpError{http.StatusForbidden, "seu usuário não tem permissão de " + verb + " em " + resource}
	}
	return nil
}

// me diz à tela o que mostrar. A autorização de verdade é refeita em cada rota.
func (s *Server) me(r *http.Request, u *authnv1.UserInfo) (any, error) {
	admin := true
	for _, a := range []authzv1.ResourceAttributes{
		{Verb: "update", Group: v1alpha1.GroupVersion.Group, Resource: profileResource},
		{Verb: "list", Resource: "nodes"},
		{Verb: "list", Resource: "services"},
	} {
		ok, err := s.Auth.Allowed(r.Context(), u, a)
		if err != nil {
			return nil, err
		}
		admin = admin && ok
	}
	auditor, err := s.canAudit(r.Context(), u)
	if err != nil {
		return nil, err
	}
	return map[string]any{"user": u.Username, "admin": admin, "audit": auditor, "version": version.Version,
		"policyTests": s.PolicyTests, "discovery": s.Traffic != nil, "effectiveness": s.Effect != nil}, nil
}

// PolicyView é uma NetworkPolicy existente, de qualquer origem.
type PolicyView struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// System diz se o namespace é da plataforma.
	System bool `json:"system"`
	// Profile é vazio quando a policy não foi criada pelo operador.
	Profile string `json:"profile,omitempty"`
	YAML    string `json:"yaml"`
}

// listPolicies devolve só as policies dos namespaces em que o usuário pode listá-las.
func (s *Server) listPolicies(r *http.Request, u *authnv1.UserInfo) (any, error) {
	ctx := r.Context()
	attr := authzv1.ResourceAttributes{Verb: "list", Group: networkingv1.GroupName, Resource: "networkpolicies"}
	all, err := s.Auth.Allowed(ctx, u, attr)
	if err != nil {
		return nil, err
	}
	var list networkingv1.NetworkPolicyList
	if err := s.Client.List(ctx, &list); err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	out := []PolicyView{}
	for i := range list.Items {
		np := &list.Items[i]
		if !all {
			ok, seen := allowed[np.Namespace]
			if !seen {
				attr.Namespace = np.Namespace
				if ok, err = s.Auth.Allowed(ctx, u, attr); err != nil {
					return nil, err
				}
				allowed[np.Namespace] = ok
			}
			if !ok {
				continue
			}
		}
		metadata := map[string]any{"name": np.Name, "namespace": np.Namespace}
		if len(np.Labels) > 0 {
			metadata["labels"] = np.Labels
		}
		doc, err := policyYAML(np, metadata)
		if err != nil {
			return nil, err
		}
		v := PolicyView{Namespace: np.Namespace, Name: np.Name, System: profile.IsSystem(np.Namespace, s.OperatorNamespace), YAML: doc}
		if np.Labels[profile.LabelManagedBy] == profile.ManagerName {
			v.Profile = np.Labels[profile.LabelProfile]
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b PolicyView) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

func policyYAML(np *networkingv1.NetworkPolicy, metadata map[string]any) (string, error) {
	doc, err := yaml.Marshal(map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": metadata, "spec": np.Spec,
	})
	return string(doc), err
}

func (s *Server) getCluster(r *http.Request, u *authnv1.UserInfo) (any, error) {
	for _, res := range []string{"namespaces", "nodes", "services"} {
		if err := s.require(r.Context(), u, "list", "", res, ""); err != nil {
			return nil, err
		}
	}
	return s.inventory(r.Context())
}

func (s *Server) listProfiles(r *http.Request, u *authnv1.UserInfo) (any, error) {
	if err := s.require(r.Context(), u, "list", v1alpha1.GroupVersion.Group, profileResource, ""); err != nil {
		return nil, err
	}
	var l v1alpha1.NetworkPolicyProfileList
	if err := s.Client.List(r.Context(), &l); err != nil {
		return nil, err
	}
	slices.SortFunc(l.Items, func(a, b v1alpha1.NetworkPolicyProfile) int { return strings.Compare(a.Name, b.Name) })
	for i := range l.Items {
		l.Items[i].ManagedFields = nil
	}
	return l.Items, nil
}

// saveProfile cria ou substitui o spec. Com ?dryRun=true só valida. As policies passam
// pela validação do kube-apiserver antes de gravar, para o erro aparecer na tela.
func (s *Server) saveProfile(r *http.Request, u *authnv1.UserInfo) (any, error) {
	ctx, name := r.Context(), r.PathValue("name")
	// Só o corpo diz se é para criar ou alterar, e ele só é lido de quem pode uma das duas coisas.
	if err := s.require(ctx, u, "update", v1alpha1.GroupVersion.Group, profileResource, name); err != nil {
		if s.require(ctx, u, "create", v1alpha1.GroupVersion.Group, profileResource, name) != nil {
			return nil, err
		}
	}
	in, err := decodeProfile(r.Body)
	if err != nil {
		return nil, err
	}
	if in.Name != name {
		return nil, &httpError{http.StatusBadRequest, "o nome do perfil não confere com o endereço"}
	}
	create := in.ResourceVersion == ""
	verb := "update"
	if create {
		verb = "create"
	}
	if err := s.require(ctx, u, verb, v1alpha1.GroupVersion.Group, profileResource, name); err != nil {
		return nil, err
	}
	policies, err := s.render(ctx, in)
	if err != nil {
		return nil, err
	}
	for _, np := range policies {
		np.Name, np.GenerateName, np.Namespace = "", "netpol-ui-", metav1.NamespaceDefault
		if err := s.Client.Create(ctx, np, client.DryRunAll); err != nil {
			return nil, err
		}
	}

	var dry []client.CreateOption
	var dryUpdate []client.UpdateOption
	if r.URL.Query().Get("dryRun") == "true" {
		dry, dryUpdate = append(dry, client.DryRunAll), append(dryUpdate, client.DryRunAll)
	}
	obj := &v1alpha1.NetworkPolicyProfile{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: in.Spec}
	if create {
		err := s.Client.Create(ctx, obj, dry...)
		if dry == nil {
			s.recordChange(r, u, nil, obj, err)
		}
		if err != nil {
			return nil, err
		}
		return obj, nil
	}
	if err := s.Client.Get(ctx, client.ObjectKey{Name: name}, obj); err != nil {
		return nil, err
	}
	before := obj.DeepCopy()
	obj.Spec, obj.ResourceVersion = in.Spec, in.ResourceVersion // recusa se alguém editou no meio
	err = s.Client.Update(ctx, obj, dryUpdate...)
	if dryUpdate == nil {
		s.recordChange(r, u, before, obj, err)
	}
	if err != nil {
		return nil, err
	}
	return obj, nil
}

// discover mostra a causa da falha: só chega aqui quem pode editar perfis ou ver os nós.
func (s *Server) discover(ctx context.Context) (*cluster.Facts, error) {
	facts, err := s.Discover(ctx)
	if err != nil {
		return nil, &httpError{http.StatusBadGateway, "falha ao descobrir os IPs do cluster: " + err.Error()}
	}
	return facts, nil
}

func (s *Server) render(ctx context.Context, p *v1alpha1.NetworkPolicyProfile) ([]*networkingv1.NetworkPolicy, error) {
	var facts *cluster.Facts
	if profile.NeedsCluster(p) {
		var err error
		if facts, err = s.discover(ctx); err != nil {
			return nil, err
		}
	}
	out, err := profile.Render(p, facts)
	if err != nil {
		return nil, &httpError{http.StatusUnprocessableEntity, err.Error()}
	}
	return out, nil
}

// preview mostra as NetworkPolicies como ficariam neste cluster, com os IPs já calculados.
func (s *Server) preview(r *http.Request, u *authnv1.UserInfo) (any, error) {
	if err := s.requireEditor(r, u); err != nil {
		return nil, err
	}
	// O resultado revela os IPs dos nós.
	if err := s.require(r.Context(), u, "list", "", "nodes", ""); err != nil {
		return nil, err
	}
	p, err := decodeProfile(r.Body)
	if err != nil {
		return nil, err
	}
	list, err := s.render(r.Context(), p)
	if err != nil {
		return nil, err
	}
	docs := make([]string, 0, len(list))
	for _, np := range list {
		doc, err := policyYAML(np, map[string]any{"name": np.Name, "labels": np.Labels})
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return map[string]string{"yaml": strings.Join(docs, "---\n")}, nil
}

func (s *Server) deleteProfile(r *http.Request, u *authnv1.UserInfo) (any, error) {
	name := r.PathValue("name")
	if err := s.require(r.Context(), u, "delete", v1alpha1.GroupVersion.Group, profileResource, name); err != nil {
		return nil, err
	}
	var p v1alpha1.NetworkPolicyProfile
	if err := s.Client.Get(r.Context(), client.ObjectKey{Name: name}, &p); err != nil {
		return nil, err
	}
	err := s.Client.Delete(r.Context(), &p)
	s.recordChange(r, u, &p, nil, err)
	return map[string]bool{"ok": true}, err
}

// assign inclui ou retira namespaces da lista do perfil. Os namespaces não são alterados.
// Com ?dryRun=true, só devolve o que mudaria no cluster.
func (s *Server) assign(r *http.Request, u *authnv1.UserInfo) (any, error) {
	ctx, name := r.Context(), r.PathValue("name")
	if err := s.require(ctx, u, "update", v1alpha1.GroupVersion.Group, profileResource, name); err != nil {
		return nil, err
	}
	dryRun := r.URL.Query().Get("dryRun") == "true"
	if dryRun {
		if err := s.require(ctx, u, "list", "", "namespaces", ""); err != nil {
			return nil, err
		}
	}
	var in struct {
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
		// AllowSystem libera também os namespaces de sistema incluídos.
		AllowSystem bool `json:"allowSystem"`
		// Generation é a do perfil que a pessoa conferiu. Se ele mudou desde então, nada é gravado.
		Generation int64 `json:"generation"`
	}
	if err := decode(r.Body, &in); err != nil {
		return nil, err
	}
	if max(len(in.Add), len(in.Remove)) > maxNamespaces {
		return nil, tooMany("namespaces", maxNamespaces)
	}
	var before, p *v1alpha1.NetworkPolicyProfile
	tried := false
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		p, tried = &v1alpha1.NetworkPolicyProfile{}, false
		if err := s.Client.Get(ctx, client.ObjectKey{Name: name}, p); err != nil {
			return err
		}
		if in.Generation != 0 && in.Generation != p.Generation {
			return &httpError{http.StatusConflict, "o perfil mudou enquanto você conferia; confira de novo antes de confirmar"}
		}
		before = p.DeepCopy()
		for _, n := range in.Remove {
			drop := func(v string) bool { return v == n }
			p.Spec.Namespaces = slices.DeleteFunc(p.Spec.Namespaces, drop)
			p.Spec.AllowedSystemNamespaces = slices.DeleteFunc(p.Spec.AllowedSystemNamespaces, drop)
			var ns corev1.Namespace
			if err := s.Client.Get(ctx, client.ObjectKey{Name: n}, &ns); client.IgnoreNotFound(err) != nil {
				return err
			}
			ns.Name = n
			switch profile.Matches(p, &ns) {
			case profile.ByPattern:
				return &httpError{http.StatusConflict, n + " é escolhido por um padrão com * do perfil; edite a lista de namespaces dele"}
			case profile.ByAnnotation:
				return &httpError{http.StatusConflict, n + " é escolhido pela anotação do namespace; retire-a de lá"}
			}
		}
		for _, n := range in.Add {
			if !slices.Contains(p.Spec.Namespaces, n) {
				p.Spec.Namespaces = append(p.Spec.Namespaces, n)
			}
			if in.AllowSystem && profile.IsSystem(n, s.OperatorNamespace) && !profile.SystemAllowed(p, n) {
				p.Spec.AllowedSystemNamespaces = append(p.Spec.AllowedSystemNamespaces, n)
			}
		}
		if dryRun {
			return nil
		}
		tried = true
		return s.Client.Update(ctx, p)
	})
	if dryRun {
		if err != nil {
			return nil, err
		}
		out, err := s.impact(ctx, p)
		if err != nil {
			return nil, err
		}
		out.Unchanged = equality.Semantic.DeepEqual(before.Spec, p.Spec)
		return out, nil
	}
	if tried {
		s.recordChange(r, u, before, p, err)
	}
	return map[string]bool{"ok": true}, err
}

// requireEditor protege o que só o editor de perfis usa e custa memória a cada pedido.
func (s *Server) requireEditor(r *http.Request, u *authnv1.UserInfo) error {
	return s.require(r.Context(), u, "update", v1alpha1.GroupVersion.Group, profileResource, "")
}

func (s *Server) renderYAML(r *http.Request, u *authnv1.UserInfo) (any, error) {
	if err := s.requireEditor(r, u); err != nil {
		return nil, err
	}
	p, err := decodeProfile(r.Body)
	if err != nil {
		return nil, err
	}
	out, err := yaml.Marshal(map[string]any{
		"apiVersion": v1alpha1.GroupVersion.String(), "kind": "NetworkPolicyProfile",
		"metadata": map[string]string{"name": p.Name}, "spec": p.Spec,
	})
	return map[string]string{"yaml": string(out)}, err
}

func (s *Server) parseYAML(r *http.Request, u *authnv1.UserInfo) (any, error) {
	if err := s.requireEditor(r, u); err != nil {
		return nil, err
	}
	var in struct {
		YAML string `json:"yaml"`
	}
	if err := decode(r.Body, &in); err != nil {
		return nil, err
	}
	raw, err := yaml.YAMLToJSONStrict([]byte(in.YAML))
	if err != nil {
		return nil, &httpError{http.StatusBadRequest, "YAML inválido: " + err.Error()}
	}
	p, err := decodeProfile(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if p.Kind != "NetworkPolicyProfile" || p.APIVersion != v1alpha1.GroupVersion.String() {
		return nil, &httpError{http.StatusBadRequest, "o YAML precisa ser um NetworkPolicyProfile de " + v1alpha1.GroupVersion.String()}
	}
	return p, nil
}

func decode(body io.Reader, into any) error {
	d := json.NewDecoder(body)
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return &httpError{http.StatusBadRequest, "requisição inválida: " + err.Error()}
	}
	return nil
}

// Os limites são os do CRD. Aqui eles valem antes de o perfil ser montado: cada item vazio ocupa
// poucos bytes no pedido e muita memória depois de lido.
const (
	maxPolicies      = 100
	maxClusterEgress = 3
	maxCIDRs         = 100
	maxNamespaces    = 1000
)

func decodeProfile(body io.Reader) (*v1alpha1.NetworkPolicyProfile, error) {
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, &httpError{http.StatusBadRequest, "requisição inválida: " + err.Error()}
	}
	var count struct {
		Spec struct {
			Policies []json.RawMessage `json:"policies"`
		} `json:"spec"`
	}
	// Um erro aqui se repete na leitura completa, com a mensagem dela.
	if json.Unmarshal(raw, &count) == nil && len(count.Spec.Policies) > maxPolicies {
		return nil, tooMany("policies", maxPolicies)
	}
	p := &v1alpha1.NetworkPolicyProfile{}
	if err := decode(bytes.NewReader(raw), p); err != nil {
		return nil, err
	}
	if max(len(p.Spec.Namespaces), len(p.Spec.AllowedSystemNamespaces)) > maxNamespaces {
		return nil, tooMany("namespaces", maxNamespaces)
	}
	for _, t := range p.Spec.Policies {
		if len(t.ClusterEgress) > maxClusterEgress {
			return nil, tooMany("itens em clusterEgress", maxClusterEgress)
		}
		for _, e := range t.ClusterEgress {
			if len(e.AdditionalCIDRs) > maxCIDRs {
				return nil, tooMany("redes em additionalCIDRs", maxCIDRs)
			}
		}
	}
	return p, nil
}

func tooMany(what string, limit int) error {
	return &httpError{http.StatusUnprocessableEntity, fmt.Sprintf("o perfil aceita no máximo %d %s", limit, what)}
}
