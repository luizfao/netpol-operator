package ui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// Um token limitado do OAuth só vale pelo RBAC inteiro quando chega pelo oauth-proxy.
func TestTokenScopes(t *testing.T) {
	const scopes = "scopes.authorization.openshift.io"
	cs := fake.NewClientset()
	cs.PrependReactor("create", "tokenreviews", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, &authnv1.TokenReview{Status: authnv1.TokenReviewStatus{Authenticated: true, User: authnv1.UserInfo{
			Username: "ana", Extra: map[string]authnv1.ExtraValue{scopes: {"user:info"}}}}}, nil
	})
	var sent map[string]authzv1.ExtraValue
	cs.PrependReactor("create", "subjectaccessreviews", func(a clienttesting.Action) (bool, runtime.Object, error) {
		sar := a.(clienttesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		sent = sar.Spec.Extra
		return true, sar, nil
	})
	a := ClusterAuthorizer{Client: cs}
	for header, want := range map[string]int{"X-Forwarded-Access-Token": 0, "Authorization": 1} {
		r := httptest.NewRequest("GET", "/api/me", nil)
		r.Header.Set(header, "Bearer t")
		u, err := a.Authenticate(r)
		must(t, err)
		_, err = a.Allowed(context.Background(), u, authzv1.ResourceAttributes{})
		must(t, err)
		if len(sent[scopes]) != want {
			t.Errorf("%s: escopos enviados: %v", header, sent)
		}
	}
}

func TestNoAuthOnlyAnswersToLocalNames(t *testing.T) {
	for host, ok := range map[string]bool{"localhost:8090": true, "127.0.0.1:8090": true, "[::1]:8090": true,
		"rebind.example:8090": false, "rebind.example": false} {
		r := httptest.NewRequest("GET", "/api/me", nil)
		r.Host = host
		if u, _ := (NoAuth{}).Authenticate(r); (u != nil) != ok {
			t.Errorf("%s: %v", host, u)
		}
	}
}

type brokenAuth struct{ NoAuth }

func (brokenAuth) Authenticate(*http.Request) (*authnv1.UserInfo, error) {
	return nil, errors.New("dial tcp 10.0.0.1:6443: recusada")
}

func TestInternalErrorsStayInTheLog(t *testing.T) {
	w := httptest.NewRecorder()
	(&Server{Auth: brokenAuth{}}).Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/me", nil))
	if w.Code != 500 || strings.Contains(w.Body.String(), "10.0.0.1") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
