package discovery

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	certutil "k8s.io/client-go/util/cert"
)

// O receptor só atende por TLS 1.2 ou mais novo, com o certificado do diretório.
func TestReceiverTLS(t *testing.T) {
	dir := t.TempDir()
	cert, key, err := certutil.GenerateSelfSignedCertKey("127.0.0.1", nil, nil)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(dir, "tls.crt"), cert, 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "tls.key"), key, 0o600))
	must(t, os.WriteFile(filepath.Join(dir, "token"), []byte(strings.Repeat("t", minToken)), 0o600))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := l.Addr().String()
	must(t, l.Close())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	r := &Receiver{Addr: addr, CertDir: dir, TokenFile: filepath.Join(dir, "token"), Ingest: func([]Flow) {}}
	go func() { done <- r.Start(ctx) }()

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(cert)
	post := func(url string, cfg *tls.Config) (int, error) {
		c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true}}
		req, err := http.NewRequest(http.MethodPost, url+addr+"/v1/logs", nil)
		must(t, err)
		req.Header.Set("Authorization", "Bearer "+strings.Repeat("t", minToken))
		req.Header.Set("Content-Type", "application/x-protobuf")
		res, err := c.Do(req)
		if err != nil {
			return 0, err
		}
		return res.StatusCode, res.Body.Close()
	}
	code := 0
	for range 50 { // espera o servidor subir
		if code, err = post("https://", &tls.Config{RootCAs: pool}); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || code != http.StatusOK {
		t.Errorf("HTTPS: %d %v", code, err)
	}
	if code, err := post("http://", nil); err == nil && code != http.StatusBadRequest {
		t.Errorf("aceitou HTTP sem TLS: %d", code)
	}
	if _, err := post("https://", &tls.Config{RootCAs: pool, MaxVersion: tls.VersionTLS11}); err == nil {
		t.Error("aceitou TLS 1.1")
	}
	cancel()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(10 * time.Second):
		t.Error("o receptor não encerrou")
	}
}
