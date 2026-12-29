package discovery

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/certwatcher"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	maxOTLPBody = 8 << 20
	minToken    = 32
)

// Receiver recebe os fluxos do Network Observability, que os envia como logs do OpenTelemetry
// (FlowCollector, spec.exporters, tipo OpenTelemetry com protocolo http).
//
// Quem conseguir escrever aqui influencia as policies sugeridas. Por isso a entrada exige TLS
// e um token.
type Receiver struct {
	Addr string
	// CertDir tem tls.crt e tls.key. TokenFile tem o token esperado em Authorization: Bearer.
	CertDir, TokenFile string
	Ingest             func([]Flow)
}

// NeedLeaderElection acompanha o Manager.
func (*Receiver) NeedLeaderElection() bool { return false }

// Start atende até o contexto terminar.
func (r *Receiver) Start(ctx context.Context) error {
	if _, err := r.token(); err != nil {
		return err
	}
	certs, err := certwatcher.New(r.CertDir+"/tls.crt", r.CertDir+"/tls.key")
	if err != nil {
		return err
	}
	go func() {
		if err := certs.Start(ctx); err != nil {
			logf.FromContext(ctx).WithName("discovery").Error(err, "falha ao acompanhar o certificado do receptor")
		}
	}()
	srv := &http.Server{
		Addr: r.Addr, Handler: r.Handler(),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certs.GetCertificate},
		// HTTP/2 fica desligado, como nos outros servidores do operador.
		TLSNextProto: map[string]func(*http.Server, *tls.Conn, http.Handler){},
	}
	go func() { //nolint:gosec // G118: ctx já terminou; o encerramento precisa de prazo próprio
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(stop)
	}()
	if err := srv.ListenAndServeTLS("", ""); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// token relê o arquivo a cada uso, para a troca do Secret valer sem reinício.
func (r *Receiver) token() ([]byte, error) {
	b, err := os.ReadFile(r.TokenFile)
	if err != nil {
		return nil, err
	}
	b = []byte(strings.TrimSpace(string(b)))
	if len(b) < minToken {
		return nil, fmt.Errorf("o token de %s precisa ter ao menos %d caracteres", r.TokenFile, minToken)
	}
	return b, nil
}

// Handler atende POST /v1/logs em protobuf.
func (r *Receiver) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/logs", func(w http.ResponseWriter, req *http.Request) {
		want, err := r.token()
		if err != nil {
			logf.FromContext(req.Context()).WithName("discovery").Error(err, "token do receptor indisponível")
			http.Error(w, "indisponível", http.StatusServiceUnavailable)
			return
		}
		got, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), want) != 1 {
			http.Error(w, "não autorizado", http.StatusUnauthorized)
			return
		}
		if req.Header.Get("Content-Type") != "application/x-protobuf" || req.Header.Get("Content-Encoding") != "" {
			http.Error(w, "use application/x-protobuf, sem compressão", http.StatusUnsupportedMediaType)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxOTLPBody))
		if err != nil {
			http.Error(w, "corpo inválido ou grande demais", http.StatusRequestEntityTooLarge)
			return
		}
		// ExportLogsServiceRequest e LogsData têm o mesmo formato; este não traz o gRPC junto.
		var data logspb.LogsData
		if err := proto.Unmarshal(body, &data); err != nil {
			http.Error(w, "protobuf inválido", http.StatusBadRequest)
			return
		}
		r.Ingest(flowsOf(&data))
		w.Header().Set("Content-Type", "application/x-protobuf")
	})
	return mux
}

func flowsOf(data *logspb.LogsData) []Flow {
	var out []Flow
	for _, res := range data.GetResourceLogs() {
		for _, scope := range res.GetScopeLogs() {
			for _, rec := range scope.GetLogRecords() {
				if f, ok := flowOf(rec.GetAttributes()); ok {
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// Flags de um fluxo, com os números do Network Observability. As combinadas são de um só pacote: um
// RST_ACK sozinho é a resposta de uma porta fechada.
const (
	flagSyn    = 0x02
	flagRst    = 0x04
	flagSynAck = 0x100
	flagRstAck = 0x400
	flagOther  = 0x10 // qualquer outra, como ACK e PSH, só existe em uma conexão aberta
)

var tcpFlags = map[string]int64{"SYN": flagSyn, "RST": flagRst, "SYN_ACK": flagSynAck, "RST_ACK": flagRstAck,
	"FIN": flagOther, "PSH": flagOther, "ACK": flagOther, "URG": flagOther, "FIN_ACK": flagOther}

// flowOf lê os atributos no formato padrão do exportador OpenTelemetry do Network Observability.
func flowOf(attrs []*commonpb.KeyValue) (Flow, bool) {
	m := make(map[string]*commonpb.AnyValue, len(attrs))
	for _, kv := range attrs {
		m[kv.GetKey()] = kv.GetValue()
	}
	var f Flow
	switch number(m["protocol"]) {
	case 6:
		f.Protocol = corev1.ProtocolTCP
	case 17:
		f.Protocol = corev1.ProtocolUDP
	case 132:
		f.Protocol = corev1.ProtocolSCTP
	default:
		return f, false // NetworkPolicy não expressa os demais, como ICMP
	}
	for prefix, e := range map[string]*Endpoint{"source.": &f.Src, "destination.": &f.Dst} {
		ip, err := netip.ParseAddr(m[prefix+"address"].GetStringValue())
		port := number(m[prefix+"port"])
		if err != nil || port < 1 || port > 65535 {
			return f, false
		}
		text := func(key string) string { return m[prefix+"k8s."+key].GetStringValue() }
		*e = Endpoint{IP: ip.Unmap(), Port: int32(port), Kind: text("kind"), Name: text("name"),
			Namespace: text("namespace.name"), OwnerKind: text("owner.kind"), OwnerName: text("owner.name")}
	}
	// As flags chegam como lista de nomes ou, em versões antigas, como o número original.
	flags := number(m["tcp.flags"])
	if list := m["tcp.flags"].GetArrayValue(); list != nil {
		for _, v := range list.GetValues() {
			flags |= tcpFlags[v.GetStringValue()]
		}
	}
	if flags != 0 && flags&^(flagRst|flagRstAck) == 0 {
		return f, false // só recusa ou encerra: não prova que houve conexão nem diz quem a abriu
	}
	f.Syn, f.SynAck = flags&flagSyn != 0, flags&flagSynAck != 0
	if m["dns.responsecode"].GetStringValue() == "NoError" {
		f.DNSName = m["dns.name"].GetStringValue()
	}
	return f, true
}

func number(v *commonpb.AnyValue) int64 {
	switch x := v.GetValue().(type) {
	case *commonpb.AnyValue_IntValue:
		return x.IntValue
	case *commonpb.AnyValue_DoubleValue:
		return int64(x.DoubleValue)
	case *commonpb.AnyValue_StringValue:
		n, _ := strconv.ParseInt(x.StringValue, 10, 64)
		return n
	}
	return 0
}
