// Package discovery registra o tráfego observado em um namespace e o converte em NetworkPolicies.
//
// O pacote não captura pacotes. Uma fonte externa entrega os fluxos em Manager.Ingest; hoje a
// única é o Network Observability, pelo receptor OTLP (otlp.go).
package discovery

import (
	"net/netip"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Endpoint é uma das pontas de um fluxo, com o que a fonte sabe sobre ela.
type Endpoint struct {
	IP   netip.Addr
	Port int32
	// Kind é Pod, Service, Node ou vazio quando o IP não é um objeto do cluster.
	Kind      string
	Namespace string
	Name      string
	OwnerKind string
	OwnerName string
}

// Flow é um trecho de conversa entre duas pontas, em um sentido.
type Flow struct {
	Src, Dst Endpoint
	Protocol corev1.Protocol
	// Syn: a origem abriu a conexão. SynAck: a origem aceitou a conexão.
	Syn, SynAck bool
	// DNSName é o nome consultado, quando o fluxo é uma resposta de DNS bem-sucedida.
	DNSName string
}

const (
	kindPod     = "Pod"
	kindService = "Service"
	kindNode    = "Node"
)

// orient diz quem é o cliente e quem é o servidor. reply é verdadeiro quando o fluxo foi do
// servidor para o cliente, o que prova que a conexão foi aceita.
func (f *Flow) orient() (cl, srv *Endpoint, reply bool) {
	switch {
	case f.Syn && !f.SynAck:
		return &f.Src, &f.Dst, false
	case f.SynAck && !f.Syn:
		return &f.Dst, &f.Src, true
	case f.Dst.Kind == kindService && f.Src.Kind != kindService:
		return &f.Src, &f.Dst, false
	case f.Src.Kind == kindService && f.Dst.Kind != kindService:
		return &f.Dst, &f.Src, true
	}
	// Sem o início da conexão (ou em UDP), vale a porta: a do cliente é sorteada no alto da faixa.
	if f.Src.Port < f.Dst.Port {
		return &f.Dst, &f.Src, true
	}
	return &f.Src, &f.Dst, false
}

// workload identifica quem está na ponta de um jeito que sobrevive à troca de pods.
func (e *Endpoint) workload() Workload {
	w := Workload{Kind: e.Kind, Namespace: e.Namespace, Name: e.Name}
	if e.Kind == kindPod && e.OwnerName != "" {
		w.Kind, w.Name = e.OwnerKind, e.OwnerName
	}
	return w
}

// usableName diz se vale a pena guardar um nome consultado, para achar IPs externos.
//
// O agente do Network Observability guarda só os primeiros 31 bytes da pergunta e descarta o
// último pedaço incompleto: cloudresourcemanager.googleapis.com chega como cloudresourcemanager.
// Por isso um nome sem ponto é aceito: ele não resolve, mas aparece para quem revisa.
func usableName(n string) (string, bool) {
	n = strings.ToLower(strings.TrimSuffix(n, "."))
	if len(n) > 253 || n == "localhost" {
		return "", false
	}
	for _, internal := range []string{".cluster.local", ".svc", ".svc.cluster", ".in-addr.arpa", ".ip6.arpa"} {
		if strings.HasSuffix(n, internal) {
			return "", false
		}
	}
	// O nome vem da rede e chega à tela e ao resolvedor: só o alfabeto de nomes de host passa.
	for label := range strings.SplitSeq(n, ".") {
		if label == "" || len(label) > 63 || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return "", false
		}
	}
	return n, true
}

// cutFrom diz se o nome é de domain e perdeu o final, como loja.apps em apps.lab.example.
func cutFrom(name, domain string) bool {
	labels := strings.Split(domain, ".")
	for i := 1; i < len(labels); i++ {
		if strings.HasSuffix(name, "."+strings.Join(labels[:i], ".")) {
			return true
		}
	}
	return false
}

// addCapped inclui v em uma lista ordenada sem passar de limit itens.
func addCapped(list []string, v string, limit int) ([]string, bool) {
	i, found := slices.BinarySearch(list, v)
	if found || len(list) >= limit {
		return list, false
	}
	return slices.Insert(list, i, v), true
}
