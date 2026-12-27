package ui

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
)

// auditResource só existe para o RBAC: dá para conceder a auditoria sem dar a edição de perfis.
const auditResource = "auditevents"

const (
	auditPage    = 50
	maxAuditPage = 200
	maxOrigin    = 256
)

func (s *Server) canAudit(ctx context.Context, u *authnv1.UserInfo) (bool, error) {
	if s.Audit == nil {
		return false, nil
	}
	return s.Auth.Allowed(ctx, u, authzv1.ResourceAttributes{
		Verb: "get", Group: v1alpha1.GroupVersion.Group, Resource: auditResource})
}

func (s *Server) requireAudit(ctx context.Context, u *authnv1.UserInfo) error {
	if s.Audit == nil {
		return &httpError{http.StatusNotFound, "a auditoria não está configurada"}
	}
	return s.require(ctx, u, "get", v1alpha1.GroupVersion.Group, auditResource, "")
}

func actor(r *http.Request, u *authnv1.UserInfo) audit.Actor {
	origin := strings.Join(r.Header.Values("X-Forwarded-For"), ", ")
	if len(origin) > maxOrigin { // os endereços confiáveis ficam no fim
		origin = "…" + origin[len(origin)-maxOrigin:]
	}
	return audit.Actor{User: u.Username, Groups: u.Groups, Origin: strings.ToValidUTF8(origin, "")}
}

// recordChange registra o resultado de uma escrita. before ou after pode ser nil.
func (s *Server) recordChange(r *http.Request, u *authnv1.UserInfo, before, after client.Object, err error) {
	if s.Audit == nil {
		return
	}
	e := audit.Change(audit.SourceUI, before, after)
	e.Actor = actor(r, u)
	if e.Object.Kind == audit.KindProfile {
		e.Profile = e.Object.Name
	}
	if err != nil {
		e.Result, e.Message = audit.ResultError, err.Error()
	}
	s.Audit.Record(r.Context(), e)
}

// deniedLog junta recusas repetidas, para um usuário não encher a auditoria de propósito.
type deniedLog struct {
	mu   sync.Mutex
	last map[string]time.Time
}

const deniedInterval = time.Minute

func (d *deniedLog) first(key string, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if now.Sub(d.last[key]) < deniedInterval {
		return false
	}
	for k, t := range d.last {
		if now.Sub(t) >= deniedInterval {
			delete(d.last, k)
		}
	}
	if d.last == nil {
		d.last = map[string]time.Time{}
	}
	d.last[key] = now
	return true
}

// recordDenied registra a tentativa de quem não tem permissão. A chave usa a rota, e não o
// endereço, porque o usuário poderia variar o nome do perfil sem limite.
func (s *Server) recordDenied(r *http.Request, u *authnv1.UserInfo, err error) {
	var he *httpError
	if s.Audit == nil || !errors.As(err, &he) || he.code != http.StatusForbidden ||
		!s.denied.first(u.Username+" "+r.Pattern, time.Now()) {
		return
	}
	e := audit.Event{Source: audit.SourceUI, Action: "request", Result: audit.ResultDenied, Actor: actor(r, u),
		Message: r.Method + " " + r.URL.Path + ": " + he.msg}
	if ns := r.PathValue("namespace"); ns != "" {
		e.Object = audit.Object{Kind: audit.KindTest, Namespace: ns, Name: r.PathValue("name")}
		if strings.Contains(r.Pattern, "/discovery/") || strings.Contains(r.Pattern, "/effectiveness/") {
			e.Object = audit.Object{Kind: "Namespace", Name: ns}
		}
	} else if name := r.PathValue("name"); name != "" {
		e.Object = audit.Object{Kind: audit.KindProfile, Name: name}
	}
	s.Audit.Record(r.Context(), e)
}

func auditFilter(r *http.Request) (audit.Filter, error) {
	q := r.URL.Query()
	f := audit.Filter{User: q.Get("user"), Namespace: q.Get("namespace"), Source: q.Get("source"),
		Action: q.Get("action"), Result: q.Get("result"), Text: q.Get("q")}
	for name, into := range map[string]*time.Time{"since": &f.Since, "until": &f.Until} {
		if v := q.Get(name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, &httpError{http.StatusBadRequest, name + " deve ser uma data em RFC 3339, como 2026-01-31T10:00:00Z"}
			}
			*into = t
		}
	}
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return f, &httpError{http.StatusBadRequest, "before deve ser um número"}
		}
		f.Before = n
	}
	return f, nil
}

func (s *Server) listAudit(r *http.Request, u *authnv1.UserInfo) (any, error) {
	if err := s.requireAudit(r.Context(), u); err != nil {
		return nil, err
	}
	f, err := auditFilter(r)
	if err != nil {
		return nil, err
	}
	limit := auditPage
	if v := r.URL.Query().Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > maxAuditPage {
			return nil, &httpError{http.StatusBadRequest, fmt.Sprintf("limit deve ficar entre 1 e %d", maxAuditPage)}
		}
	}
	events, err := s.Audit.Query(f, limit+1)
	if err != nil {
		return nil, err
	}
	out := struct {
		Events []audit.Event `json:"events"`
		More   bool          `json:"more"`
		Status audit.Status  `json:"status"`
	}{Events: []audit.Event{}, Status: s.Audit.Status()}
	if len(events) > limit {
		events, out.More = events[:limit], true
	}
	out.Events = append(out.Events, events...)
	return out, nil
}

// exportAudit envia todos os registros do filtro. Em jsonl vão as linhas originais, com os
// hashes; em csv, um resumo para planilhas.
func (s *Server) exportAudit(w http.ResponseWriter, r *http.Request) {
	u, err := s.Auth.Authenticate(r)
	if err == nil && u == nil {
		err = &httpError{http.StatusUnauthorized, "sessão ausente ou expirada; entre novamente"}
	}
	if err == nil {
		err = s.requireAudit(r.Context(), u)
		s.recordDenied(r, u, err)
	}
	if err == nil {
		var release func()
		if release, err = s.slots.acquire(r.Context(), u.Username); err == nil {
			defer release()
		}
	}
	var f audit.Filter
	if err == nil {
		f, err = auditFilter(r)
	}
	format := r.URL.Query().Get("format")
	if err == nil && format != "jsonl" && format != "csv" {
		err = &httpError{http.StatusBadRequest, "format deve ser jsonl ou csv"}
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	s.Audit.Record(r.Context(), audit.Event{Source: audit.SourceUI, Action: "audit.export", Result: audit.ResultSuccess,
		Actor: actor(r, u), Message: "formato " + format + ", filtro: " + r.URL.Query().Encode()})

	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="auditoria-%s.%s"`,
		time.Now().UTC().Format("20060102-150405"), format))
	if format == "jsonl" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		err = s.Audit.Each(f, func(_ *audit.Event, line []byte) error {
			_, err := fmt.Fprintf(w, "%s\n", line)
			return err
		})
	} else {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		err = s.exportCSV(w, f)
	}
	if err != nil {
		logf.FromContext(r.Context()).WithName("ui").Error(err, "exportação da auditoria interrompida")
		// Derruba a conexão, para um arquivo cortado não parecer completo.
		panic(http.ErrAbortHandler)
	}
}

func (s *Server) exportCSV(w http.ResponseWriter, f audit.Filter) error {
	out := csv.NewWriter(w)
	if err := out.Write([]string{"seq", "data", "origem", "acao", "resultado", "usuario", "grupos", "endereco",
		"tipo", "namespace", "nome", "perfil", "mensagem"}); err != nil {
		return err
	}
	err := s.Audit.Each(f, func(e *audit.Event, _ []byte) error {
		row := []string{strconv.FormatUint(e.Seq, 10), e.Time.Format(time.RFC3339), e.Source, e.Action, e.Result, e.Actor.User,
			strings.Join(e.Actor.Groups, " "), e.Actor.Origin, e.Object.Kind, e.Object.Namespace, e.Object.Name, e.Profile, e.Message}
		for i := range row {
			row[i] = safeCell(row[i])
		}
		return out.Write(row)
	})
	out.Flush()
	return errors.Join(err, out.Error())
}

// cellBreaks troca o que algumas planilhas leem como separador: em português, o Excel separa por ";".
var cellBreaks = strings.NewReplacer(";", ",", "\t", " ", "\r", " ", "\n", " ")

// safeCell impede que um texto escolhido por um usuário vire fórmula ao abrir na planilha. O
// conteúdo exato fica na exportação em JSON.
func safeCell(v string) string {
	v = cellBreaks.Replace(v)
	if v != "" && strings.ContainsRune("=+-@", rune(v[0])) {
		return "'" + v
	}
	return v
}
