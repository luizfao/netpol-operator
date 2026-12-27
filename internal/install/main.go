package install

import (
	"context"
	"errors"
	"flag"
	"os"

	appsv1 "k8s.io/api/apps/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	discoveryclient "k8s.io/client-go/discovery"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/luizfao/netpol-operator/api/v1alpha1"
)

// Command é o subcomando que inicia o instalador no lugar do operador.
const Command = "install"

const (
	installerAccount = "netpol-operator-installer"
	namespaceRole    = "netpol-operator-installer-namespace"
)

// Main roda o instalador até o processo receber um sinal.
func Main(args []string) error {
	fs := flag.NewFlagSet(Command, flag.ContinueOnError)
	probeAddr := fs.String("health-probe-bind-address", ":8081", "Endereço das sondas.")
	leaderElect := fs.Bool("leader-elect", false, "Eleição de líder.")
	opts := zap.Options{}
	opts.BindFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	namespace := os.Getenv("POD_NAMESPACE")
	images := Images{Manager: os.Getenv("RELATED_IMAGE_MANAGER"), OAuthProxy: os.Getenv("RELATED_IMAGE_OAUTH_PROXY")}
	if namespace == "" || images.Manager == "" || images.OAuthProxy == "" {
		return errors.New("defina POD_NAMESPACE, RELATED_IMAGE_MANAGER e RELATED_IMAGE_OAUTH_PROXY")
	}
	cfg := ctrl.GetConfigOrDie()
	if err := ensureOwnAccess(context.Background(), cfg, namespace); err != nil {
		return err
	}
	mgr, err := ctrl.NewManager(cfg, managerOptions(namespace, *probeAddr, *leaderElect))
	if err != nil {
		return err
	}
	api, err := discoveryclient.NewDiscoveryClientForConfig(mgr.GetConfig())
	if err != nil {
		return err
	}
	if err := (&Reconciler{Client: mgr.GetClient(), Live: mgr.GetAPIReader(), Discovery: api,
		Namespace: namespace, Images: images}).SetupWithManager(mgr); err != nil {
		return err
	}
	if err := errors.Join(mgr.AddHealthzCheck("healthz", healthz.Ping), mgr.AddReadyzCheck("readyz", healthz.Ping)); err != nil {
		return err
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}

// ensureOwnAccess dá ao instalador, só no namespace dele, o papel que não pode vir no CSV: o OLM o
// estenderia ao cluster inteiro. Veja config/olm/installer_role.yaml.
func ensureOwnAccess(ctx context.Context, cfg *rest.Config, namespace string) error {
	c, err := client.New(cfg, client.Options{Scheme: clientgoscheme.Scheme})
	if err != nil {
		return err
	}
	err = c.Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: namespaceRole, Labels: map[string]string{managedByLabel: managedBy}},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: namespaceRole},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Namespace: namespace, Name: installerAccount}},
	})
	return client.IgnoreAlreadyExists(err)
}

func managerOptions(namespace, probeAddr string, leaderElect bool) ctrl.Options {
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(v1alpha1.AddToScheme(scheme))
	return ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         leaderElect,
		LeaderElectionID:       "installer.netpol.luizfao.github.io",
		Cache: cache.Options{ByObject: map[client.Object]cache.ByObject{
			&appsv1.Deployment{}: {Namespaces: map[string]cache.Config{namespace: {}}},
		}},
	}
}
