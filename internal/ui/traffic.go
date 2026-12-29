package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/discovery"
	"github.com/luizfao/netpol-operator/internal/profile"
)

func (s *Server) trafficRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/discovery", s.api(s.listTraffic))
	mux.Handle("GET /api/discovery/{namespace}", s.traffic("", s.getTraffic))
	mux.Handle("POST /api/discovery/{namespace}/start", s.traffic("start", s.startTraffic))
	mux.Handle("POST /api/discovery/{namespace}/stop", s.traffic("stop", func(_ *http.Request, _ *authnv1.UserInfo, ns string) (any, string, error) {
		return map[string]bool{"ok": true}, "", s.Traffic.Stop(ns)
	}))
	mux.Handle("DELETE /api/discovery/{namespace}", s.traffic("delete", func(_ *http.Request, _ *authnv1.UserInfo, ns string) (any, string, error) {
		return map[string]bool{"ok": true}, "", s.Traffic.Delete(ns)
	}))
	mux.Handle("POST /api/discovery/{namespace}/export", s.traffic("export", s.exportTraffic))
}

// traffic autoriza uma ação sobre a coleta de um namespace e a registra na auditoria, com note
// como detalhe. action vazia é uma leitura, que a tela repete a cada poucos segundos e não é
// registrada.
func (s *Server) traffic(action string, fn func(*http.Request, *authnv1.UserInfo, string) (res any, note string, err error)) http.Handler {
	return s.api(func(r *http.Request, u *authnv1.UserInfo) (any, error) {
		ns := r.PathValue("namespace")
		ok, err := s.managesNetwork(r, u, ns)
		if err != nil {
			return nil, err
		}
		if !ok { // s.api registra as recusas
			return nil, &httpError{http.StatusForbidden, "seu usuário não gerencia as NetworkPolicies de " + ns}
		}
		if err := s.discardOldTraffic(r.Context(), ns); err != nil {
			return nil, err
		}
		res, note, err := fn(r, u, ns)
		switch {
		case errors.Is(err, discovery.ErrNotFound):
			err = &httpError{http.StatusNotFound, err.Error()}
		case errors.Is(err, discovery.ErrInvalid):
			err = &httpError{http.StatusUnprocessableEntity, err.Error()}
		}
		if action != "" && s.Audit != nil {
			e := audit.Event{Source: audit.SourceUI, Action: "discovery." + action, Result: audit.ResultSuccess,
				Actor: actor(r, u), Object: audit.Object{Kind: "Namespace", Name: ns}, Message: note}
			if err != nil {
				e.Result, e.Message = audit.ResultError, err.Error()
			}
			s.Audit.Record(r.Context(), e)
		}
		return res, err
	})
}

// discardOldTraffic apaga a coleta de um namespace excluído quando outro com o mesmo nome existe.
func (s *Server) discardOldTraffic(ctx context.Context, name string) error {
	var ns corev1.Namespace
	if err := s.Client.Get(ctx, client.ObjectKey{Name: name}, &ns); err != nil {
		return client.IgnoreNotFound(err)
	}
	found, err := s.Traffic.Discard(name, ns.CreationTimestamp.Time)
	if err != nil || !found || s.Audit == nil {
		return err
	}
	s.Audit.Record(ctx, audit.Event{Source: audit.SourceOperator, Action: "discovery.delete", Result: audit.ResultSuccess,
		Actor: audit.Actor{User: "netpol-operator"}, Object: audit.Object{Kind: "Namespace", Name: name},
		Message: "a coleta era de um namespace excluído, que tinha o mesmo nome"})
	return nil
}

// managesNetwork repete a regra da trava de NetworkPolicies: quem edita perfis ou recebeu
// "manage" no namespace. Ver o tráfego revela com quem as aplicações falam, então ler exige o
// mesmo que alterar.
func (s *Server) managesNetwork(r *http.Request, u *authnv1.UserInfo, ns string) (bool, error) {
	ok, err := s.Auth.Allowed(r.Context(), u, authzv1.ResourceAttributes{
		Verb: "update", Group: v1alpha1.GroupVersion.Group, Resource: profileResource})
	if ok || err != nil {
		return ok, err
	}
	return s.Auth.Allowed(r.Context(), u, authzv1.ResourceAttributes{
		Verb: "manage", Group: v1alpha1.GroupVersion.Group, Resource: "networkpolicies", Namespace: ns})
}

// managedNamespaces devolve os namespaces em que managesNetwork vale. all diz se vale no cluster todo.
func (s *Server) managedNamespaces(r *http.Request, u *authnv1.UserInfo) (out []corev1.Namespace, all bool, err error) {
	var list corev1.NamespaceList
	if err := s.Client.List(r.Context(), &list); err != nil {
		return nil, false, err
	}
	if all, err = s.managesNetwork(r, u, ""); err != nil {
		return nil, false, err
	}
	for _, n := range list.Items {
		ok := all
		if !ok {
			if ok, err = s.managesNetwork(r, u, n.Name); err != nil {
				return nil, false, err
			}
		}
		if ok {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, b corev1.Namespace) int { return strings.Compare(a.Name, b.Name) })
	return out, all, nil
}

func (s *Server) listTraffic(r *http.Request, u *authnv1.UserInfo) (any, error) {
	list, all, err := s.managedNamespaces(r, u)
	if err != nil {
		return nil, err
	}
	namespaces, collections := []Namespace{}, []discovery.Summary{}
	allowed := map[string]bool{}
	for _, n := range list {
		allowed[n.Name] = true
		if err := s.discardOldTraffic(r.Context(), n.Name); err != nil {
			return nil, err
		}
		namespaces = append(namespaces, Namespace{Name: n.Name, System: profile.IsSystem(n.Name, s.OperatorNamespace)})
	}
	for _, c := range s.Traffic.List() {
		if all || allowed[c.Namespace] { // o administrador vê também as de namespaces já excluídos
			collections = append(collections, c)
		}
	}
	return map[string]any{"persistent": s.Traffic.Persistent(), "lastFlow": s.lastFlow(),
		"namespaces": namespaces, "collections": collections}, nil
}

func (s *Server) lastFlow() *time.Time {
	if t := s.Traffic.LastFlow(); !t.IsZero() {
		return &t
	}
	return nil
}

// getTraffic devolve "view" só se algo mudou desde a revisão que a tela já tem.
func (s *Server) getTraffic(r *http.Request, _ *authnv1.UserInfo, ns string) (any, string, error) {
	have, _ := strconv.ParseInt(r.URL.Query().Get("rev"), 10, 64)
	facts := s.Traffic.Facts(r.Context()) // antes da cópia, porque pode mudar a revisão
	c, rev, err := s.Traffic.Snapshot(ns, have)
	if err != nil {
		return nil, "", err
	}
	// A revisão vai como texto: não cabe com exatidão em um número do JavaScript.
	out := map[string]any{"rev": strconv.FormatInt(rev, 10), "lastFlow": s.lastFlow()}
	if c != nil {
		out["view"] = c.View(facts)
	}
	return out, "", nil
}

func (s *Server) startTraffic(r *http.Request, u *authnv1.UserInfo, ns string) (any, string, error) {
	var in struct {
		Minutes int64 `json:"minutes"`
		// Reset descarta a coleta anterior em vez de continuar dela.
		Reset bool `json:"reset"`
	}
	if err := decode(r.Body, &in); err != nil {
		return nil, "", err
	}
	if in.Minutes < 1 || in.Minutes > int64(discovery.MaxDuration/time.Minute) {
		return nil, "", &httpError{http.StatusUnprocessableEntity, "a coleta deve durar de 5 minutos a 30 dias"}
	}
	if err := s.Client.Get(r.Context(), client.ObjectKey{Name: ns}, &corev1.Namespace{}); err != nil {
		return nil, "", err
	}
	d := time.Duration(in.Minutes) * time.Minute
	note := "por " + d.String()
	if in.Reset {
		note += ", descartando a coleta anterior"
	}
	return map[string]bool{"ok": true}, note, s.Traffic.Begin(ns, u.Username, d, in.Reset)
}

// exportTraffic só gera: nada é gravado no cluster. O administrador salva o perfil pelo
// editor; quem gerencia um namespace aplica o YAML com a própria conta.
func (s *Server) exportTraffic(r *http.Request, _ *authnv1.UserInfo, ns string) (any, string, error) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := decode(r.Body, &in); err != nil {
		return nil, "", err
	}
	c, _, err := s.Traffic.Snapshot(ns, -1)
	if err != nil {
		return nil, "", err
	}
	facts, err := s.Discover(r.Context())
	if err != nil {
		return nil, "", err
	}
	p, notes, err := c.Profile(facts, in.IDs)
	if err != nil {
		return nil, "", err
	}
	policies, err := profile.Render(p, facts)
	if err != nil {
		return nil, "", &httpError{http.StatusUnprocessableEntity, err.Error()}
	}
	docs := make([]string, 0, len(policies))
	for _, np := range policies {
		// Sem os labels do operador: com eles, ele trataria a policy como sua e a removeria.
		doc, err := policyYAML(np, map[string]any{"name": np.Name, "namespace": ns})
		if err != nil {
			return nil, "", err
		}
		docs = append(docs, doc)
	}
	if notes == nil {
		notes = []string{}
	}
	return map[string]any{"profile": p, "notes": notes, "yaml": strings.Join(docs, "---\n")},
		fmt.Sprintf("%d conexões escolhidas", len(in.IDs)), nil
}
