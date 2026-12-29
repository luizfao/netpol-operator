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
// servidor para o cliente, o que prova que a conexão foi aceita. sure é falso quando o sentido é só
// um palpite. serves diz se há prova de que a ponta é um servidor.
func (f *Flow) orient(serves func(*Endpoint) bool) (cl, srv *Endpoint, reply, sure bool) {
	switch {
	case f.Syn && !f.SynAck:
		return &f.Src, &f.Dst, false, true
	case f.SynAck && !f.Syn:
		return &f.Dst, &f.Src, true, true
	case f.Dst.Kind == kindService && f.Src.Kind != kindService:
		return &f.Src, &f.Dst, false, true
	case f.Src.Kind == kindService && f.Dst.Kind != kindService:
		return &f.Dst, &f.Src, true, true
	}
	// Sem o início da conexão (ou em UDP), vale o que se sabe das pontas e, por último, as portas.
	if src, dst := serves(&f.Src), serves(&f.Dst); src != dst {
		if src {
			return &f.Dst, &f.Src, true, true
		}
		return &f.Src, &f.Dst, false, true
	}
	if f.Src.Port < f.Dst.Port {
		return &f.Dst, &f.Src, true, clearPorts(f.Src.Port, f.Dst.Port)
	}
	return &f.Src, &f.Dst, false, clearPorts(f.Dst.Port, f.Src.Port)
}

// clearPorts diz se as portas bastam para saber quem é o servidor. O Linux sorteia a do cliente entre
// 32768 e 60999, e abaixo de 1024 ficam os serviços. Com as duas na mesma faixa, não dá para
// saber: um servidor gRPC na 50051 fala com clientes na 47786.
func clearPorts(server, client int32) bool {
	const reserved, ephemeral = 1024, 32768
	return server < reserved && client >= reserved || server < ephemeral && client >= ephemeral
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
