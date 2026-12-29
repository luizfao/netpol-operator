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

package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	netpolv1alpha1 "github.com/luizfao/netpol-operator/api/v1alpha1"
	"github.com/luizfao/netpol-operator/internal/audit"
	"github.com/luizfao/netpol-operator/internal/cluster"
	"github.com/luizfao/netpol-operator/internal/controller"
	"github.com/luizfao/netpol-operator/internal/discovery"
	"github.com/luizfao/netpol-operator/internal/effectiveness"
	"github.com/luizfao/netpol-operator/internal/install"
	"github.com/luizfao/netpol-operator/internal/nettest"
	"github.com/luizfao/netpol-operator/internal/ui"
	// +kubebuilder:scaffold:imports
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(netpolv1alpha1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

// nolint:gocyclo
func main() {
	if len(os.Args) > 1 && os.Args[1] == nettest.Command {
		if err := nettest.Main(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == install.Command {
		if err := install.Main(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	var metricsAddr string
	var metricsCertPath, metricsCertName, metricsCertKey string
	var webhookCertPath, webhookCertName, webhookCertKey string
	var enableLeaderElection bool
	var probeAddr string
	var secureMetrics bool
	var enableHTTP2 bool
	var uiAddr string
	var uiNoAuth bool
	var dataDir string
	var flowsAddr, flowsCertDir, flowsTokenFile string
	var auditRetention int
	var policyTests bool
	var effect bool
	var tlsOpts []func(*tls.Config)
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	flag.StringVar(&webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	flag.StringVar(&webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	flag.StringVar(&uiAddr, "ui-bind-address", "0",
		"Endereço da interface web, por exemplo 127.0.0.1:8090 atrás do oauth-proxy. "+
			"Só aceita loopback. 0 desliga a interface.")
	flag.BoolVar(&uiNoAuth, "ui-insecure-no-auth", false,
		"Desliga a autenticação da interface. Só para desenvolvimento; não use em um cluster.")
	flag.StringVar(&dataDir, "data-dir", "",
		"Diretório de um volume para dados que devem sobreviver a reinícios, como a auditoria e as coletas. "+
			"Vazio guarda em memória.")
	flag.IntVar(&auditRetention, "audit-retention-days", 365,
		"Dias que a auditoria fica no volume. 0 guarda para sempre.")
	flag.StringVar(&flowsAddr, "discovery-bind-address", "0",
		"Endereço que recebe os fluxos do Network Observability (OTLP por HTTPS), por exemplo :4318. "+
			"0 desliga a descoberta de tráfego.")
	flag.StringVar(&flowsCertDir, "discovery-cert-dir", "", "Diretório com tls.crt e tls.key do receptor de fluxos.")
	flag.StringVar(&flowsTokenFile, "discovery-token-file", "", "Arquivo com o token exigido de quem envia fluxos.")
	flag.BoolVar(&policyTests, "enable-policy-tests", false,
		"Liga os testes de NetworkPolicy (NetworkPolicyTest). Exige as permissões de config/tests.")
	flag.BoolVar(&effect, "enable-effectiveness", false,
		"Liga o painel de efetividade e o monitoramento de bloqueios. Exige as permissões de config/effectiveness.")
	opts := zap.Options{} // JSON, para coletores de log; --zap-devel volta ao formato de leitura
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	// Create watchers for metrics and webhooks certificates
	var metricsCertWatcher, webhookCertWatcher *certwatcher.CertWatcher

	// Initial webhook TLS options
	webhookTLSOpts := tlsOpts

	if len(webhookCertPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", webhookCertPath, "webhook-cert-name", webhookCertName, "webhook-cert-key", webhookCertKey)

		var err error
		webhookCertWatcher, err = certwatcher.New(
			filepath.Join(webhookCertPath, webhookCertName),
			filepath.Join(webhookCertPath, webhookCertKey),
		)
		if err != nil {
			setupLog.Error(err, "Failed to initialize webhook certificate watcher")
			os.Exit(1)
		}

		webhookTLSOpts = append(webhookTLSOpts, func(config *tls.Config) {
			config.GetCertificate = webhookCertWatcher.GetCertificate
		})
	}

	webhookServer := webhook.NewServer(webhook.Options{
		TLSOpts: webhookTLSOpts,
	})

	// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. The Metrics options configure the server.
	// More info:
	// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.21.0/pkg/metrics/server
	// - https://book.kubebuilder.io/reference/metrics.html
	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service accounts
		// can access the metrics endpoint. The RBAC are configured in 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.21.0/pkg/metrics/filters#WithAuthenticationAndAuthorization
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// If the certificate is not specified, controller-runtime will automatically
	// generate self-signed certificates for the metrics server. While convenient for development and testing,
	// this setup is not recommended for production.
	//
	// TODO(user): If you enable certManager, uncomment the following lines:
	// - [METRICS-WITH-CERTS] at config/default/kustomization.yaml to generate and use certificates
	// managed by cert-manager for the metrics server.
	// - [PROMETHEUS-WITH-CERTS] at config/prometheus/kustomization.yaml for TLS certification.
	if len(metricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)

		var err error
		metricsCertWatcher, err = certwatcher.New(
			filepath.Join(metricsCertPath, metricsCertName),
			filepath.Join(metricsCertPath, metricsCertKey),
		)
		if err != nil {
			setupLog.Error(err, "to initialize metrics certificate watcher", "error", err)
			os.Exit(1)
		}

		metricsServerOptions.TLSOpts = append(metricsServerOptions.TLSOpts, func(config *tls.Config) {
			config.GetCertificate = metricsCertWatcher.GetCertificate
		})
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Cache:                  cluster.CacheOptions(),
		Metrics:                metricsServerOptions,
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "31ad3932.netpol.luizfao.github.io",
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		// LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	auditStore, err := setupAudit(mgr, dataDir, auditRetention, webhookCertPath != "")
	if err != nil {
		setupLog.Error(err, "unable to set up the audit log")
		os.Exit(1)
	}

	operatorNamespace := os.Getenv("POD_NAMESPACE")
	discover := cluster.Discoverer{Reader: mgr.GetAPIReader(), Resolver: net.DefaultResolver}.Discover
	if err := (&controller.NetworkPolicyProfileReconciler{
		Client:            mgr.GetClient(),
		Reader:            mgr.GetAPIReader(),
		Scheme:            mgr.GetScheme(),
		OperatorNamespace: operatorNamespace,
		Discover:          discover,
		Audit:             auditStore,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "NetworkPolicyProfile")
		os.Exit(1)
	}
	if operatorNamespace != "" { // fora do cluster, em desenvolvimento, não há onde guardar que ele já foi criado
		if err := mgr.Add(&controller.DefaultProfile{Client: mgr.GetClient(), Reader: mgr.GetAPIReader(),
			Namespace: operatorNamespace, Audit: auditStore}); err != nil {
			setupLog.Error(err, "unable to add the default profile to manager")
			os.Exit(1)
		}
	}
	if policyTests {
		if err := setupPolicyTests(mgr, operatorNamespace, discover, effect, auditStore); err != nil {
			setupLog.Error(err, "unable to create controller", "controller", "NetworkPolicyTest")
			os.Exit(1)
		}
	}
	// +kubebuilder:scaffold:builder

	var traffic *discovery.Manager
	if flowsAddr != "0" {
		traffic, err = addDiscovery(mgr, discover, dataDir, &discovery.Receiver{
			Addr: flowsAddr, CertDir: flowsCertDir, TokenFile: flowsTokenFile})
		if err != nil {
			setupLog.Error(err, "unable to set up traffic discovery")
			os.Exit(1)
		}
	}

	var monitor *effectiveness.Monitor
	if effect {
		if monitor, err = addEffectiveness(mgr, operatorNamespace, dataDir); err != nil {
			setupLog.Error(err, "unable to set up the effectiveness panel")
			os.Exit(1)
		}
	}

	if uiAddr != "0" {
		auth, err := uiAuthorizer(mgr, uiAddr, uiNoAuth)
		if err != nil {
			setupLog.Error(err, "unable to configure the web interface")
			os.Exit(1)
		}
		if err := mgr.Add(&ui.Server{
			Addr: uiAddr, Client: mgr.GetClient(), Auth: auth,
			OperatorNamespace: operatorNamespace, Discover: discover, Audit: auditStore,
			PolicyTests: policyTests, Traffic: traffic, Effect: monitor,
		}); err != nil {
			setupLog.Error(err, "unable to add the web interface to manager")
			os.Exit(1)
		}
	}

	if metricsCertWatcher != nil {
		setupLog.Info("Adding metrics certificate watcher to manager")
		if err := mgr.Add(metricsCertWatcher); err != nil {
			setupLog.Error(err, "unable to add metrics certificate watcher to manager")
			os.Exit(1)
		}
	}

	if webhookCertWatcher != nil {
		setupLog.Info("Adding webhook certificate watcher to manager")
		if err := mgr.Add(webhookCertWatcher); err != nil {
			setupLog.Error(err, "unable to add webhook certificate watcher to manager")
			os.Exit(1)
		}
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	err = mgr.Start(ctrl.SetupSignalHandler())
	if closeErr := auditStore.Close(); closeErr != nil {
		setupLog.Error(closeErr, "problem closing the audit log")
	}
	if err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

func addDiscovery(mgr ctrl.Manager, discover func(context.Context) (*cluster.Facts, error), dataDir string,
	receiver *discovery.Receiver) (*discovery.Manager, error) {
	m := &discovery.Manager{
		Pods: mgr.GetAPIReader(), Reader: mgr.GetClient(), Resolver: net.DefaultResolver, Discover: discover}
	if dataDir != "" {
		m.Dir = filepath.Join(dataDir, "discovery")
	}
	if err := m.Load(ctrl.LoggerInto(context.Background(), setupLog)); err != nil {
		return nil, err
	}
	receiver.Ingest = m.Ingest
	if err := mgr.Add(m); err != nil {
		return nil, err
	}
	return m, mgr.Add(receiver)
}

func addEffectiveness(mgr ctrl.Manager, ns, dataDir string) (*effectiveness.Monitor, error) {
	cs, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return nil, err
	}
	m := &effectiveness.Monitor{Client: mgr.GetClient(), Pods: mgr.GetAPIReader(),
		Logs: effectiveness.OVNLogs{Client: cs}, OperatorNamespace: ns}
	if dataDir != "" {
		m.Dir = filepath.Join(dataDir, "effectiveness")
	}
	if err := m.Load(ctrl.LoggerInto(context.Background(), setupLog)); err != nil {
		return nil, err
	}
	return m, mgr.Add(m)
}

// auditInterval é o tempo entre comparações do cluster com a auditoria.
const auditInterval = 10 * time.Second

// setupAudit abre a auditoria e liga as duas fontes externas: o webhook, que sabe quem pediu,
// e a comparação periódica, que encontra o que o webhook não viu. A saída padrão recebe só
// eventos de auditoria; os logs do operador vão para a saída de erros.
func setupAudit(mgr ctrl.Manager, dataDir string, retentionDays int, withWebhook bool) (*audit.Store, error) {
	if retentionDays < 0 {
		return nil, fmt.Errorf("--audit-retention-days não pode ser negativo")
	}
	dir := ""
	if dataDir != "" {
		dir = filepath.Join(dataDir, "audit")
	}
	store, err := audit.Open(dir, os.Stdout, time.Duration(retentionDays)*24*time.Hour)
	if err != nil {
		return nil, err
	}
	if withWebhook {
		cs, err := kubernetes.NewForConfig(mgr.GetConfig())
		if err != nil {
			return nil, err
		}
		self, err := cs.AuthenticationV1().SelfSubjectReviews().Create(
			context.Background(), &authnv1.SelfSubjectReview{}, metav1.CreateOptions{})
		if err != nil {
			return nil, fmt.Errorf("descobrindo a conta do operador: %w", err)
		}
		mgr.GetWebhookServer().Register(audit.WebhookPath, &webhook.Admission{
			Handler: &audit.Webhook{Recorder: store, Self: self.Status.UserInfo.Username}})
	}
	return store, mgr.Add(&audit.Watcher{
		Store: store, Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Interval: auditInterval})
}

// setupPolicyTests usa nos pods de teste a mesma imagem em que o operador está rodando.
func setupPolicyTests(
	mgr ctrl.Manager, ns string, discover func(context.Context) (*cluster.Facts, error),
	monitoring bool, recorder audit.Recorder,
) error {
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	var self corev1.Pod
	key := client.ObjectKey{Namespace: ns, Name: host}
	if err := mgr.GetAPIReader().Get(context.Background(), key, &self); err != nil {
		return fmt.Errorf("lendo o próprio pod para saber a imagem: %w", err)
	}
	i := slices.IndexFunc(self.Spec.Containers, func(c corev1.Container) bool { return c.Name == "manager" })
	if i < 0 {
		return fmt.Errorf("o pod %s não tem o container manager", host)
	}
	return (&controller.NetworkPolicyTestReconciler{
		Client: mgr.GetClient(), Reader: mgr.GetAPIReader(), Scheme: mgr.GetScheme(),
		Planner:           nettest.Planner{Reader: mgr.GetAPIReader(), Resolver: net.DefaultResolver, Discover: discover},
		OperatorNamespace: ns, Monitoring: monitoring, Audit: recorder,
		Image:      self.Spec.Containers[i].Image,
		PullPolicy: self.Spec.Containers[i].ImagePullPolicy,
	}).SetupWithManager(mgr)
}

// uiAuthorizer só aceita loopback: a interface fala HTTP, e em outro endereço os tokens dos
// usuários passariam pela rede sem criptografia. Quem a publica é o proxy do mesmo pod.
func uiAuthorizer(mgr ctrl.Manager, addr string, noAuth bool) (ui.Authorizer, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if !ui.IsLoopback(host) {
		return nil, fmt.Errorf("--ui-bind-address exige um endereço de loopback, recebeu %q", addr)
	}
	if !noAuth {
		// Um usuário comum gera uma consulta de permissão por namespace; o limite padrão
		// do client-go (5 por segundo) travaria a tela.
		cfg := rest.CopyConfig(mgr.GetConfig())
		cfg.QPS, cfg.Burst = 200, 400
		cs, err := kubernetes.NewForConfig(cfg)
		return ui.ClusterAuthorizer{Client: cs}, err
	}
	return ui.NoAuth{}, nil
}
