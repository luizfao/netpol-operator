package nettest

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
)

// Command é o subcomando do binário do operador que roda dentro dos pods de teste.
// Assim o teste não depende de outra imagem.
const Command = "probe"

// ServerPort é a porta em que os pods de teste escutam.
const ServerPort = 8080

// Um caractere por conexão: a mensagem de término do pod tem limite de 4 KiB.
const (
	answered = 'C' // conectou
	refused  = 'R' // o destino recusou: o pacote chegou lá
	silent   = 'T' // ninguém respondeu
)

const (
	dialTimeout = 4 * time.Second
	attempts    = 2
	parallel    = 20
)

// Main executa o subcomando: --serve escuta; --targets testa e grava o resultado.
func Main(args []string) error {
	fs := flag.NewFlagSet(Command, flag.ContinueOnError)
	serve := fs.Bool("serve", false, "escuta em vez de testar")
	targets := fs.String("targets", "", "lista de protocolo/ip:porta separada por vírgula")
	delay := fs.Duration("delay", 0, "espera antes de testar, para as policies valerem no pod")
	out := fs.String("out", "/dev/termination-log", "arquivo do resultado")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *serve {
		return listen()
	}
	time.Sleep(*delay)
	return os.WriteFile(*out, []byte(Probe(strings.Split(*targets, ","))), 0o600)
}

func listen() error {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", ServerPort))
	if err != nil {
		return err
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		_ = c.Close() // conectar já basta; nada é lido
	}
}

// Probe testa cada destino e devolve um caractere por destino, na mesma ordem.
func Probe(targets []string) string {
	res := make([]byte, len(targets))
	slots := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			proto, addr, _ := strings.Cut(t, "/")
			for range attempts {
				if res[i] = dial(proto, addr); res[i] != silent {
					return
				}
			}
		})
	}
	wg.Wait()
	return string(res)
}

func dial(proto, addr string) byte {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	if proto == string(corev1.ProtocolUDP) {
		// Em UDP só uma resposta prova que passou; por isso o único teste UDP é o de DNS.
		r := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "udp", addr)
		}}
		_, err := r.LookupHost(ctx, "kubernetes.default.svc.cluster.local.")
		var dns *net.DNSError
		if err == nil || errors.As(err, &dns) && dns.IsNotFound {
			return answered
		}
		return silent
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err == nil {
		_ = c.Close()
		return answered
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return refused
	}
	return silent
}
