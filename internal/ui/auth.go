package ui

import (
	"context"
	"net"
	"net/http"
	"strings"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/client-go/kubernetes"
)

// +kubebuilder:rbac:groups=authentication.k8s.io,resources=tokenreviews,verbs=create
// +kubebuilder:rbac:groups=authorization.k8s.io,resources=subjectaccessreviews,verbs=create

// Authorizer decide se quem fez a requisição pode executar uma ação no cluster.
type Authorizer interface {
	// Authenticate devolve a identidade ou nil quando a requisição não tem token válido.
	Authenticate(r *http.Request) (*authnv1.UserInfo, error)
	Allowed(ctx context.Context, u *authnv1.UserInfo, attr authzv1.ResourceAttributes) (bool, error)
}

// ClusterAuthorizer aplica o RBAC do próprio cluster. A interface lê e grava com a conta do
// operador, que é poderosa; por isso cada ação só acontece se o usuário também puder fazê-la.
type ClusterAuthorizer struct{ Client kubernetes.Interface }

// Authenticate valida o token repassado pelo oauth-proxy ou enviado como Bearer.
// Cabeçalhos com nome de usuário não são aceitos: só o token prova a identidade.
func (a ClusterAuthorizer) Authenticate(r *http.Request) (*authnv1.UserInfo, error) {
	token := r.Header.Get("X-Forwarded-Access-Token")
	forwarded := token != ""
	if !forwarded {
		token, _ = strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if token == "" {
		return nil, nil
	}
	res, err := a.Client.AuthenticationV1().TokenReviews().Create(r.Context(),
		&authnv1.TokenReview{Spec: authnv1.TokenReviewSpec{Token: token}}, metaCreate)
	if err != nil {
		return nil, err
	}
	if !res.Status.Authenticated {
		return nil, nil
	}
	if forwarded {
		// O token do oauth-proxy tem escopo reduzido (user:info), que negaria tudo; o que vale
		// aqui é o RBAC do usuário e dos grupos. Um Bearer, ao contrário, conserva os escopos:
		// um token limitado, dado a outro aplicativo, não pode valer mais aqui do que na API.
		res.Status.User.Extra = nil
	}
	return &res.Status.User, nil
}

// Allowed consulta o RBAC do usuário e dos grupos.
func (a ClusterAuthorizer) Allowed(ctx context.Context, u *authnv1.UserInfo, attr authzv1.ResourceAttributes) (bool, error) {
	extra := make(map[string]authzv1.ExtraValue, len(u.Extra))
	for k, v := range u.Extra {
		extra[k] = authzv1.ExtraValue(v)
	}
	res, err := a.Client.AuthorizationV1().SubjectAccessReviews().Create(ctx, &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{User: u.Username, UID: u.UID, Groups: u.Groups, Extra: extra, ResourceAttributes: &attr},
	}, metaCreate)
	if err != nil {
		return false, err
	}
	return res.Status.Allowed, nil
}

// NoAuth libera tudo; só para desenvolvimento local (--ui-insecure-no-auth).
type NoAuth struct{}

// Authenticate devolve um usuário fictício. Só atende por um nome local: um site malicioso
// pode apontar o próprio domínio para 127.0.0.1 e chegar aqui pelo navegador (DNS rebinding).
func (NoAuth) Authenticate(r *http.Request) (*authnv1.UserInfo, error) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if !IsLoopback(host) {
		return nil, nil
	}
	return &authnv1.UserInfo{Username: "dev"}, nil
}

// Allowed sempre permite.
func (NoAuth) Allowed(context.Context, *authnv1.UserInfo, authzv1.ResourceAttributes) (bool, error) {
	return true, nil
}

// IsLoopback diz se o host, sem porta, é a própria máquina.
func IsLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}
