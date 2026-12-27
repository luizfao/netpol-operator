package ui

import (
	"net/http"
	"slices"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

const (
	testResource = "networkpolicytests"
	// AnnotationRequestedBy guarda quem pediu o teste, já que o objeto é criado pelo operador.
	AnnotationRequestedBy = "netpol.luizfao.github.io/requested-by"
)

// requireTests exige a permissão no cluster todo, mesmo para um só namespace: em uma instalação pelo
// OLM, quem tem edit em um namespace recebe a permissão nele, e a trava só vê a conta do operador.
func (s *Server) requireTests(r *http.Request, u *authnv1.UserInfo, verb string) error {
	ok, err := s.Auth.Allowed(r.Context(), u, authzv1.ResourceAttributes{
		Verb: verb, Group: v1alpha1.GroupVersion.Group, Resource: testResource})
	if err != nil {
		return err
	}
	if !ok {
		return &httpError{http.StatusForbidden, "seu usuário não tem permissão de " + verb + " em " + testResource}
	}
	return nil
}

// listTests devolve os testes, do mais novo para o mais antigo. O resultado revela IPs do
// cluster, então exige permissão no cluster todo.
func (s *Server) listTests(r *http.Request, u *authnv1.UserInfo) (any, error) {
	if err := s.requireTests(r, u, "list"); err != nil {
		return nil, err
	}
	var l v1alpha1.NetworkPolicyTestList
	if err := s.Client.List(r.Context(), &l); err != nil {
		return nil, err
	}
	for i := range l.Items {
		l.Items[i].ManagedFields = nil
	}
	slices.SortFunc(l.Items, func(a, b v1alpha1.NetworkPolicyTest) int {
		return b.CreationTimestamp.Compare(a.CreationTimestamp.Time)
	})
	return l.Items, nil
}

func (s *Server) createTest(r *http.Request, u *authnv1.UserInfo) (any, error) {
	ns := r.PathValue("namespace")
	if err := s.requireTests(r, u, "create"); err != nil {
		return nil, err
	}
	t := &v1alpha1.NetworkPolicyTest{ObjectMeta: metav1.ObjectMeta{Namespace: ns, GenerateName: "teste-",
		Annotations: map[string]string{AnnotationRequestedBy: u.Username}}}
	if err := decode(r.Body, &t.Spec); err != nil {
		return nil, err
	}
	if t.Spec.Monitoring != nil {
		if s.Effect == nil {
			return nil, &httpError{http.StatusUnprocessableEntity, "o painel de efetividade está desligado neste operador, e o monitoramento depende dele"}
		}
		// O operador é quem cria o teste, então a trava do cluster não vê o usuário.
		if _, err := s.requireManage(r, u); err != nil {
			return nil, err
		}
	}
	err := s.Client.Create(r.Context(), t)
	s.recordChange(r, u, nil, t, err)
	return t, err
}

func (s *Server) deleteTest(r *http.Request, u *authnv1.UserInfo) (any, error) {
	ns := r.PathValue("namespace")
	if err := s.requireTests(r, u, "delete"); err != nil {
		return nil, err
	}
	t := &v1alpha1.NetworkPolicyTest{}
	if err := s.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: r.PathValue("name")}, t); err != nil {
		return nil, err
	}
	err := s.Client.Delete(r.Context(), t)
	s.recordChange(r, u, t, nil, err)
	return map[string]bool{"ok": true}, err
}
