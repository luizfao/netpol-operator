/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/yaml"

	netpolv1alpha1 "github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/cluster"
	"github.com/luizfao/netpol-operator/internal/nettest"
	// +kubebuilder:scaffold:imports
)

// These tests use Ginkgo (BDD-style Go testing framework). Refer to
// http://onsi.github.io/ginkgo/ to learn more about Ginkgo.

var (
	ctx       context.Context
	cancel    context.CancelFunc
	testEnv   *envtest.Environment
	cfg       *rest.Config
	k8sClient client.Client

	discoverFails   atomic.Bool
	auditStore      *audit.Store
	cacheHasService func(ns, name string) bool
)

func TestControllers(t *testing.T) {
	RegisterFailHandler(Fail)

	RunSpecs(t, "Controller Suite")
}

var _ = BeforeSuite(func() {
	logf.SetLogger(zap.New(zap.WriteTo(GinkgoWriter), zap.UseDevMode(true)))

	ctx, cancel = context.WithCancel(context.TODO())

	var err error
	err = netpolv1alpha1.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())

	// +kubebuilder:scaffold:scheme

	By("bootstrapping test environment")
	testEnv = &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}

	// Retrieve the first found binary directory to allow running tests from IDEs
	if getFirstFoundEnvTestBinaryDir() != "" {
		testEnv.BinaryAssetsDirectory = getFirstFoundEnvTestBinaryDir()
	}

	// cfg is defined in this file globally.
	cfg, err = testEnv.Start()
	Expect(err).NotTo(HaveOccurred())
	Expect(cfg).NotTo(BeNil())

	k8sClient, err = client.New(cfg, client.Options{Scheme: scheme.Scheme})
	Expect(err).NotTo(HaveOccurred())
	Expect(k8sClient).NotTo(BeNil())

	installOperatorAccess()
	mgr, err := ctrl.NewManager(operatorConfig(), ctrl.Options{Scheme: scheme.Scheme, Metrics: metricsserver.Options{BindAddress: "0"}})
	Expect(err).NotTo(HaveOccurred())
	auditStore, err = audit.Open("", nil, 0)
	Expect(err).NotTo(HaveOccurred())
	discover := cluster.Discoverer{Reader: mgr.GetAPIReader(), Resolver: net.DefaultResolver}.Discover
	Expect((&NetworkPolicyProfileReconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Scheme: mgr.GetScheme(), Audit: auditStore,
		Discover: func(ctx context.Context) (*cluster.Facts, error) {
			if discoverFails.Load() {
				return nil, errors.New("falha simulada")
			}
			return discover(ctx)
		},
	}).SetupWithManager(mgr)).To(Succeed())
	Expect((&NetworkPolicyTestReconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Scheme: mgr.GetScheme(),
		Planner:           nettest.Planner{Reader: mgr.GetAPIReader(), Resolver: net.DefaultResolver, Discover: discover},
		OperatorNamespace: testOperatorNS, Image: "controller:latest", Monitoring: true, Audit: auditStore,
	}).SetupWithManager(mgr)).To(Succeed())
	cacheHasService = func(ns, name string) bool {
		return mgr.GetClient().Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &corev1.Service{}) == nil
	}
	go func() {
		defer GinkgoRecover()
		Expect(mgr.Start(ctx)).To(Succeed())
	}()
})

// installOperatorAccess instala as permissões e a trava de pods dos manifestos, para os
// controllers rodarem nos testes só com o que recebem no cluster.
func installOperatorAccess() {
	apply := func(file string) {
		raw, err := os.ReadFile(filepath.Join("..", "..", "config", file))
		Expect(err).NotTo(HaveOccurred())
		for doc := range strings.SplitSeq(string(raw), "\n---\n") {
			var obj unstructured.Unstructured
			Expect(yaml.Unmarshal([]byte(strings.TrimPrefix(doc, "---\n")), &obj.Object)).To(Succeed())
			Expect(k8sClient.Create(ctx, &obj)).To(Succeed())
		}
	}
	apply("rbac/role.yaml")
	apply("tests/role.yaml")
	apply("tests/pod_guard.yaml")
	apply("tests/monitoring_guard.yaml")
	apply("effectiveness/role.yaml")
	apply("effectiveness/namespace_guard.yaml")
	Expect(k8sClient.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "manager-role"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "manager-role"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: operatorUser}}})).To(Succeed())
}

// operatorConfig age como a conta do operador.
func operatorConfig() *rest.Config {
	c := rest.CopyConfig(cfg)
	c.Impersonate = rest.ImpersonationConfig{UserName: operatorUser}
	return c
}

var _ = AfterSuite(func() {
	By("tearing down the test environment")
	cancel()
	err := testEnv.Stop()
	Expect(err).NotTo(HaveOccurred())
})

// getFirstFoundEnvTestBinaryDir locates the first binary in the specified path.
// ENVTEST-based tests depend on specific binaries, usually located in paths set by
// controller-runtime. When running tests directly (e.g., via an IDE) without using
// Makefile targets, the 'BinaryAssetsDirectory' must be explicitly configured.
//
// This function streamlines the process by finding the required binaries, similar to
// setting the 'KUBEBUILDER_ASSETS' environment variable. To ensure the binaries are
// properly set up, run 'make setup-envtest' beforehand.
func getFirstFoundEnvTestBinaryDir() string {
	basePath := filepath.Join("..", "..", "bin", "k8s")
	entries, err := os.ReadDir(basePath)
	if err != nil {
		logf.Log.Error(err, "Failed to read directory", "path", basePath)
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return filepath.Join(basePath, entry.Name())
		}
	}
	return ""
}
