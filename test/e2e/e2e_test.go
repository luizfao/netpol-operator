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

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/luizfao/netpol-operator/test/utils"
)

// namespace where the project is deployed in
const namespace = "netpol-operator-system"

// serviceAccountName created for the project
const serviceAccountName = "netpol-operator-controller-manager"

// metricsServiceName is the name of the metrics service of the project
const metricsServiceName = "netpol-operator-controller-manager-metrics-service"

// metricsRoleBindingName is the name of the RBAC that will be created to allow get the metrics data
const metricsRoleBindingName = "netpol-operator-metrics-binding"

// isolatedNamespace só libera DNS e exige o padrão de segurança mais restrito para os pods.
const isolatedNamespace = `
apiVersion: v1
kind: Namespace
metadata:
  name: isolado
  labels:
    pod-security.kubernetes.io/enforce: restricted
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: so-dns
  namespace: isolado
spec:
  podSelector: {}
  policyTypes: [Ingress, Egress]
  egress:
  - to:
    - namespaceSelector: {}
      podSelector:
        matchLabels:
          k8s-app: kube-dns
    ports:
    - {protocol: UDP, port: 53}
    - {protocol: TCP, port: 53}
---
apiVersion: netpol.luizfao.github.io/v1alpha1
kind: NetworkPolicyTest
metadata:
  name: t
  namespace: isolado
`

// ovnLogs imita o pod do OVN-Kubernetes, que o kind não tem: um container ovn-acl-logging que
// escreve na saída um bloqueio por segundo, no formato documentado pela Red Hat. As contas servem
// para chamar a API da interface, com e sem permissão.
const ovnLogs = `
apiVersion: v1
kind: Namespace
metadata:
  name: openshift-ovn-kubernetes
---
apiVersion: v1
kind: Pod
metadata:
  name: ovnkube-node-teste
  namespace: openshift-ovn-kubernetes
  labels: {app: ovnkube-node}
spec:
  terminationGracePeriodSeconds: 0
  containers:
  - name: ovn-acl-logging
    image: curlimages/curl:latest
    command: [/bin/sh, -c]
    args:
    - |
      while true; do
        echo "$(date -u +%Y-%m-%dT%H:%M:%S.000Z)|00004|acl_log(ovn_pinctrl0)|INFO|name=\"NP:isolado:Ingress\"," \
          "verdict=drop, severity=alert, direction=to-lport: tcp,nw_src=203.0.113.9,nw_dst=203.0.113.10,nw_tos=0," \
          "nw_ttl=62,tp_src=58496,tp_dst=8080,tcp_flags=syn"
        sleep 1
      done
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: painel-admin, namespace: openshift-ovn-kubernetes}
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: painel-comum, namespace: openshift-ovn-kubernetes}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: painel-admin}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects:
- {kind: ServiceAccount, name: painel-admin, namespace: openshift-ovn-kubernetes}
`

var _ = Describe("Manager", Ordered, func() {
	var controllerPodName string

	// Before running the tests, set up the environment by creating the namespace,
	// enforce the restricted security policy to the namespace, installing CRDs,
	// and deploying the controller.
	BeforeAll(func() {
		By("creating manager namespace")
		cmd := exec.Command("kubectl", "create", "ns", namespace)
		_, err := utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred(), "Failed to create namespace")

		By("labeling the namespace to enforce the restricted security policy")
		cmd = exec.Command("kubectl", "label", "--overwrite", "ns", namespace,
			"pod-security.kubernetes.io/enforce=restricted")
		_, err = utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred(), "Failed to label namespace with restricted policy")

		By("installing CRDs")
		cmd = exec.Command("make", "install")
		_, err = utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred(), "Failed to install CRDs")

		By("deploying the controller-manager")
		cmd = exec.Command("make", "deploy", fmt.Sprintf("IMG=%s", projectImage))
		_, err = utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred(), "Failed to deploy the controller-manager")
	})

	// After all tests have been executed, clean up by undeploying the controller, uninstalling CRDs,
	// and deleting the namespace.
	AfterAll(func() {
		By("cleaning up the curl pod for metrics")
		cmd := exec.Command("kubectl", "delete", "pod", "curl-metrics", "-n", namespace)
		_, _ = utils.Run(cmd)

		By("removing the policy tests")
		cmd = exec.Command("kubectl", "delete", "ns", "isolado", "--ignore-not-found")
		_, _ = utils.Run(cmd)
		cmd = exec.Command("kubectl", "delete", "-k", "config/tests", "--ignore-not-found")
		_, _ = utils.Run(cmd)

		By("removing the effectiveness panel")
		cmd = exec.Command("kubectl", "delete", "-k", "config/effectiveness", "--ignore-not-found")
		_, _ = utils.Run(cmd)
		cmd = exec.Command("kubectl", "delete", "ns/openshift-ovn-kubernetes", "clusterrolebinding/painel-admin",
			"--ignore-not-found")
		_, _ = utils.Run(cmd)

		By("undeploying the controller-manager")
		cmd = exec.Command("make", "undeploy")
		_, _ = utils.Run(cmd)

		By("uninstalling CRDs")
		cmd = exec.Command("make", "uninstall")
		_, _ = utils.Run(cmd)

		By("removing manager namespace")
		cmd = exec.Command("kubectl", "delete", "ns", namespace)
		_, _ = utils.Run(cmd)
	})

	// After each test, check for failures and collect logs, events,
	// and pod descriptions for debugging.
	AfterEach(func() {
		specReport := CurrentSpecReport()
		if specReport.Failed() {
			By("Fetching controller manager pod logs")
			cmd := exec.Command("kubectl", "logs", controllerPodName, "-n", namespace)
			controllerLogs, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(GinkgoWriter, "Controller logs:\n %s", controllerLogs)
			} else {
				_, _ = fmt.Fprintf(GinkgoWriter, "Failed to get Controller logs: %s", err)
			}

			By("Fetching Kubernetes events")
			cmd = exec.Command("kubectl", "get", "events", "-n", namespace, "--sort-by=.lastTimestamp")
			eventsOutput, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(GinkgoWriter, "Kubernetes events:\n%s", eventsOutput)
			} else {
				_, _ = fmt.Fprintf(GinkgoWriter, "Failed to get Kubernetes events: %s", err)
			}

			By("Fetching curl-metrics logs")
			cmd = exec.Command("kubectl", "logs", "curl-metrics", "-n", namespace)
			metricsOutput, err := utils.Run(cmd)
			if err == nil {
				_, _ = fmt.Fprintf(GinkgoWriter, "Metrics logs:\n %s", metricsOutput)
			} else {
				_, _ = fmt.Fprintf(GinkgoWriter, "Failed to get curl-metrics logs: %s", err)
			}

			By("Fetching controller manager pod description")
			cmd = exec.Command("kubectl", "describe", "pod", controllerPodName, "-n", namespace)
			podDescription, err := utils.Run(cmd)
			if err == nil {
				fmt.Println("Pod description:\n", podDescription)
			} else {
				fmt.Println("Failed to describe controller pod")
			}
		}
	})

	SetDefaultEventuallyTimeout(2 * time.Minute)
	SetDefaultEventuallyPollingInterval(time.Second)

	Context("Manager", func() {
		It("should run successfully", func() {
			By("validating that the controller-manager pod is running as expected")
			verifyControllerUp := func(g Gomega) {
				// Get the name of the controller-manager pod
				cmd := exec.Command("kubectl", "get",
					"pods", "-l", "control-plane=controller-manager",
					"-o", "go-template={{ range .items }}"+
						"{{ if not .metadata.deletionTimestamp }}"+
						"{{ .metadata.name }}"+
						"{{ \"\\n\" }}{{ end }}{{ end }}",
					"-n", namespace,
				)

				podOutput, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred(), "Failed to retrieve controller-manager pod information")
				podNames := utils.GetNonEmptyLines(podOutput)
				g.Expect(podNames).To(HaveLen(1), "expected 1 controller pod running")
				controllerPodName = podNames[0]
				g.Expect(controllerPodName).To(ContainSubstring("controller-manager"))

				// Validate the pod's status
				cmd = exec.Command("kubectl", "get",
					"pods", controllerPodName, "-o", "jsonpath={.status.phase}",
					"-n", namespace,
				)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("Running"), "Incorrect controller-manager pod status")
			}
			Eventually(verifyControllerUp).Should(Succeed())
		})

		It("should ensure the metrics endpoint is serving metrics", func() {
			By("creating a ClusterRoleBinding for the service account to allow access to metrics")
			cmd := exec.Command("kubectl", "create", "clusterrolebinding", metricsRoleBindingName,
				"--clusterrole=netpol-operator-metrics-reader",
				fmt.Sprintf("--serviceaccount=%s:%s", namespace, serviceAccountName),
			)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create ClusterRoleBinding")

			By("validating that the metrics service is available")
			cmd = exec.Command("kubectl", "get", "service", metricsServiceName, "-n", namespace)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Metrics service should exist")

			By("getting the service account token")
			token, err := serviceAccountToken()
			Expect(err).NotTo(HaveOccurred())
			Expect(token).NotTo(BeEmpty())

			By("waiting for the metrics endpoint to be ready")
			verifyMetricsEndpointReady := func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "endpoints", metricsServiceName, "-n", namespace)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(ContainSubstring("8443"), "Metrics endpoint is not ready")
			}
			Eventually(verifyMetricsEndpointReady).Should(Succeed())

			By("verifying that the controller manager is serving the metrics server")
			verifyMetricsServerStarted := func(g Gomega) {
				cmd := exec.Command("kubectl", "logs", controllerPodName, "-n", namespace)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(ContainSubstring("Serving metrics server"),
					"Metrics server not yet started")
			}
			Eventually(verifyMetricsServerStarted).Should(Succeed())

			By("creating the curl-metrics pod to access the metrics endpoint")
			cmd = exec.Command("kubectl", "run", "curl-metrics", "--restart=Never",
				"--namespace", namespace,
				"--image=curlimages/curl:latest",
				"--overrides",
				fmt.Sprintf(`{
					"spec": {
						"containers": [{
							"name": "curl",
							"image": "curlimages/curl:latest",
							"command": ["/bin/sh", "-c"],
							"args": ["curl -v -k -H 'Authorization: Bearer %s' https://%s.%s.svc.cluster.local:8443/metrics"],
							"securityContext": {
								"allowPrivilegeEscalation": false,
								"capabilities": {
									"drop": ["ALL"]
								},
								"runAsNonRoot": true,
								"runAsUser": 1000,
								"seccompProfile": {
									"type": "RuntimeDefault"
								}
							}
						}],
						"serviceAccount": "%s"
					}
				}`, token, metricsServiceName, namespace, serviceAccountName))
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred(), "Failed to create curl-metrics pod")

			By("waiting for the curl-metrics pod to complete.")
			verifyCurlUp := func(g Gomega) {
				cmd := exec.Command("kubectl", "get", "pods", "curl-metrics",
					"-o", "jsonpath={.status.phase}",
					"-n", namespace)
				output, err := utils.Run(cmd)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(output).To(Equal("Succeeded"), "curl pod in wrong status")
			}
			Eventually(verifyCurlUp, 5*time.Minute).Should(Succeed())

			By("getting the metrics by checking curl-metrics logs")
			metricsOutput := getMetricsOutput()
			Expect(metricsOutput).To(ContainSubstring(
				"controller_runtime_reconcile_total",
			))
		})

		It("should bring the default profile, without any namespace", func() {
			Eventually(func(g Gomega) {
				// Sem namespaces escolhidos, o operador não grava as contagens zeradas: a condição diz que ele viu o perfil.
				out, err := exec.Command("kubectl", "get", "npp", "isolamento-padrao", "-o",
					`jsonpath={.spec.mode}/{.spec.namespaces}/{.status.namespaces}/`+
						`{.status.conditions[?(@.type=="Ready")].reason}`).Output()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(string(out)).To(Equal("DryRun///DryRun"))
			}).Should(Succeed())
		})

		// +kubebuilder:scaffold:e2e-webhooks-checks

		It("should test the policies in force with real connections", func() {
			By("enabling the policy tests")
			// A trava só aceita a imagem do operador, que a instalação grava nela.
			manifests, err := utils.Run(exec.Command("kubectl", "kustomize", "config/tests"))
			Expect(err).NotTo(HaveOccurred())
			Expect(manifests).To(ContainSubstring("controller:latest"))
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(strings.ReplaceAll(manifests, "controller:latest", projectImage))
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			for _, args := range [][]string{
				{"patch", "deployment", serviceAccountName, "-n", namespace, "--type=json", "-p",
					`[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--enable-policy-tests"}]`},
				{"rollout", "status", "deployment", serviceAccountName, "-n", namespace, "--timeout=3m"},
			} {
				_, err := utils.Run(exec.Command("kubectl", args...))
				Expect(err).NotTo(HaveOccurred())
			}

			By("isolating a namespace, except for DNS")
			cmd = exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(isolatedNamespace)
			_, err = utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())

			var result struct {
				Status struct {
					Phase, Message string
					Passed, Failed int
					Checks         []struct{ Description, Protocol, Address, Expected, Actual, Control, Result string }
				}
			}
			Eventually(func(g Gomega) {
				out, err := exec.Command("kubectl", "get", "npt", "-n", "isolado", "t", "-o", "json").Output()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(json.Unmarshal(out, &result)).To(Succeed())
				g.Expect(result.Status.Phase).To(Or(Equal("Completed"), Equal("Error")))
			}, 4*time.Minute).Should(Succeed())
			for _, c := range result.Status.Checks {
				_, _ = fmt.Fprintf(GinkgoWriter, "CHECK %+v\n", c)
			}
			Expect(result.Status.Phase).To(Equal("Completed"), result.Status.Message)
			Expect(result.Status.Failed).To(BeZero())
			seen := map[string]bool{}
			for _, c := range result.Status.Checks {
				if c.Result == "Pass" {
					seen[c.Description+" "+c.Actual] = true
				}
			}
			Expect(seen).To(HaveKey("DNS do cluster Allowed"))
			Expect(seen).To(HaveKey("Outro namespace (" + namespace + ") Blocked"))
			Expect(seen).To(HaveKey("Pod de teste, vindo de outro namespace Blocked"))

			By("removing the test pods")
			Eventually(func(g Gomega) {
				out, err := exec.Command("kubectl", "get", "pods", "-A",
					"-l", "netpol.luizfao.github.io/test", "-o", "name").Output()
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(string(out)).To(BeEmpty())
			}).Should(Succeed())
		})

		// Depende do namespace isolado, criado no teste anterior.
		It("should show what the policies blocked when a namespace is monitored", func() {
			By("enabling the panel, with a pod that logs like OVN-Kubernetes")
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(ovnLogs)
			_, err := utils.Run(cmd)
			Expect(err).NotTo(HaveOccurred())
			for _, args := range [][]string{
				{"wait", "pod/ovnkube-node-teste", "-n", "openshift-ovn-kubernetes", "--for=condition=Ready", "--timeout=2m"},
				{"apply", "-k", "config/effectiveness"},
				{"patch", "deployment", serviceAccountName, "-n", namespace, "--type=json", "-p",
					`[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--ui-bind-address=127.0.0.1:8090"},` +
						`{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--enable-effectiveness"}]`},
				{"rollout", "status", "deployment", serviceAccountName, "-n", namespace, "--timeout=3m"},
			} {
				_, err := utils.Run(exec.Command("kubectl", args...))
				Expect(err).NotTo(HaveOccurred())
			}

			forward := exec.Command("kubectl", "port-forward", "-n", namespace, "deployment/"+serviceAccountName, "18090:8090")
			Expect(forward.Start()).To(Succeed())
			DeferCleanup(func() { _ = forward.Process.Kill(); _ = forward.Wait() })

			token := func(account string) string {
				out, err := exec.Command("kubectl", "create", "token", account, "-n", "openshift-ovn-kubernetes").Output()
				Expect(err).NotTo(HaveOccurred())
				return strings.TrimSpace(string(out))
			}
			admin, common := token("painel-admin"), token("painel-comum")

			By("refusing a user who does not manage the namespace")
			Eventually(func(g Gomega) {
				status, _, err := callUI(http.MethodPut, "effectiveness/isolado/monitoring", common, `{"enabled":true}`)
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(status).To(Equal(http.StatusForbidden))
			}, time.Minute).Should(Succeed())

			By("turning the monitoring on")
			status, body, err := callUI(http.MethodPut, "effectiveness/isolado/monitoring", admin, `{"enabled":true}`)
			Expect(err).NotTo(HaveOccurred())
			Expect(status).To(Equal(http.StatusOK), string(body))
			annotation := func() string {
				out, err := exec.Command("kubectl", "get", "ns", "isolado", "-o",
					`jsonpath={.metadata.annotations.k8s\.ovn\.org/acl-logging}`).Output()
				Expect(err).NotTo(HaveOccurred())
				return string(out)
			}
			Expect(annotation()).To(Equal(`{"deny":"alert"}`))

			By("showing the blocked connections")
			Eventually(func(g Gomega) {
				status, body, err := callUI(http.MethodGet, "effectiveness/isolado", admin, "")
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(status).To(Equal(http.StatusOK), string(body))
				var got struct {
					View struct {
						Blocked int
						Rows    []struct {
							Direction string
							Port      int
							Peer      struct{ Name string }
						}
					}
				}
				g.Expect(json.Unmarshal(body, &got)).To(Succeed())
				g.Expect(got.View.Blocked).To(BeNumerically(">", 0))
				g.Expect(got.View.Rows).To(HaveLen(1))
				g.Expect(got.View.Rows[0].Direction).To(Equal("Ingress"))
				g.Expect(got.View.Rows[0].Port).To(Equal(8080))
				g.Expect(got.View.Rows[0].Peer.Name).To(Equal("203.0.113.9"))
			}, 2*time.Minute).Should(Succeed())

			By("turning the monitoring off")
			status, body, err = callUI(http.MethodPut, "effectiveness/isolado/monitoring", admin, `{"enabled":false}`)
			Expect(err).NotTo(HaveOccurred())
			Expect(status).To(Equal(http.StatusOK), string(body))
			Expect(annotation()).To(BeEmpty())
		})
	})
})

// callUI chama a API da interface pelo port-forward.
func callUI(method, path, token, body string) (int, []byte, error) {
	req, err := http.NewRequest(method, "http://127.0.0.1:18090/api/"+path, strings.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Netpol-Ui", "1")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	out, err := io.ReadAll(res.Body)
	return res.StatusCode, out, err
}

// serviceAccountToken returns a token for the specified service account in the given namespace.
// It uses the Kubernetes TokenRequest API to generate a token by directly sending a request
// and parsing the resulting token from the API response.
func serviceAccountToken() (string, error) {
	const tokenRequestRawString = `{
		"apiVersion": "authentication.k8s.io/v1",
		"kind": "TokenRequest"
	}`

	// Temporary file to store the token request
	secretName := fmt.Sprintf("%s-token-request", serviceAccountName)
	tokenRequestFile := filepath.Join("/tmp", secretName)
	err := os.WriteFile(tokenRequestFile, []byte(tokenRequestRawString), os.FileMode(0o644))
	if err != nil {
		return "", err
	}

	var out string
	verifyTokenCreation := func(g Gomega) {
		// Execute kubectl command to create the token
		cmd := exec.Command("kubectl", "create", "--raw", fmt.Sprintf(
			"/api/v1/namespaces/%s/serviceaccounts/%s/token",
			namespace,
			serviceAccountName,
		), "-f", tokenRequestFile)

		output, err := cmd.CombinedOutput()
		g.Expect(err).NotTo(HaveOccurred())

		// Parse the JSON output to extract the token
		var token tokenRequest
		err = json.Unmarshal(output, &token)
		g.Expect(err).NotTo(HaveOccurred())

		out = token.Status.Token
	}
	Eventually(verifyTokenCreation).Should(Succeed())

	return out, err
}

// getMetricsOutput retrieves and returns the logs from the curl pod used to access the metrics endpoint.
func getMetricsOutput() string {
	By("getting the curl-metrics logs")
	cmd := exec.Command("kubectl", "logs", "curl-metrics", "-n", namespace)
	metricsOutput, err := utils.Run(cmd)
	Expect(err).NotTo(HaveOccurred(), "Failed to retrieve logs from curl pod")
	Expect(metricsOutput).To(ContainSubstring("< HTTP/1.1 200 OK"))
	return metricsOutput
}

// tokenRequest is a simplified representation of the Kubernetes TokenRequest API response,
// containing only the token field that we need to extract.
type tokenRequest struct {
	Status struct {
		Token string `json:"token"`
	} `json:"status"`
}
