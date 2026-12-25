package audit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	filePrefix = "audit-"
	fileSuffix = ".jsonl"
	dayFormat  = "2006-01-02"
	stateFile  = "state.json"
	// maxBuffer limita, em bytes, a auditoria sem volume e a fila de quando ele falha.
	maxBuffer  = 32 << 20
	maxMessage = 2 << 10
	maxName    = 253 // limite do Kubernetes
	hashField  = `{"hash":"`
	hashLen    = 64
)

// Store grava um evento por linha, em um arquivo por dia. Cada linha leva o hash dela e o da
// anterior, então alterar, retirar ou trocar a ordem de registros quebra a sequência.
// Sem diretório, guarda só os últimos eventos em memória.
type Store struct {
	dir       string
	out       io.Writer
	retention time.Duration
	now       func() time.Time

	mu       sync.Mutex
	lock     *os.File
	seq      uint64
	prev     string
	day      string
	last     time.Time
	buffer   buffer // todos os registros, sem volume; com volume, os que faltam gravar
	known    map[string]string
	baseline bool // known já reflete o cluster
	dirty    bool
	writeErr string
	broken   string
}

// buffer guarda as linhas mais novas até maxBuffer.
type buffer struct {
	lines [][]byte
	size  int
}

func (b *buffer) add(line []byte) {
	b.lines, b.size = append(b.lines, line), b.size+len(line)
	drop := 0
	for b.size > maxBuffer {
		b.size -= len(b.lines[drop])
		drop++
	}
	b.lines = slices.Delete(b.lines, 0, drop)
}

// Status diz à interface se a auditoria é confiável neste momento.
type Status struct {
	Persistent bool `json:"persistent"`
	// WriteError é a última falha ao gravar no volume, até uma gravação funcionar.
	WriteError string `json:"writeError,omitempty"`
	// Integrity descreve a primeira quebra na sequência de hashes, se houver.
	Integrity     string `json:"integrity,omitempty"`
	RetentionDays int    `json:"retentionDays,omitempty"`
}

// checkpoint é o estado conhecido dos objetos até Seq.
type checkpoint struct {
	Seq   uint64            `json:"seq"`
	Known map[string]string `json:"known"`
}

// Open abre a auditoria. Com dir vazio ela fica em memória. out recebe uma cópia de cada
// evento, para a coleta de logs do cluster. retention zero guarda para sempre.
func Open(dir string, out io.Writer, retention time.Duration) (*Store, error) {
	s := &Store{dir: dir, out: out, retention: retention, now: time.Now, known: map[string]string{}}
	if dir != "" {
		if err := s.load(); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("abrindo a auditoria em %s: %w", dir, err)
		}
	}
	msg := "auditoria iniciada; não havia registros anteriores"
	if !s.last.IsZero() {
		msg = "auditoria iniciada; o registro anterior é de " + s.last.Format(time.RFC3339)
	}
	if s.broken != "" {
		msg += "; integridade: " + s.broken
	}
	s.Record(context.Background(), Event{Source: SourceSystem, Action: "audit.start", Result: ResultSuccess, Message: msg})
	return s, nil
}

func (s *Store) load() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	// Dois processos gravando ao mesmo tempo quebrariam a sequência.
	lock, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	s.lock = lock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("outro processo usa este diretório: %w", err)
	}

	var cp checkpoint
	raw, err := os.ReadFile(filepath.Join(s.dir, stateFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	case json.Unmarshal(raw, &cp) != nil:
		s.broken = stateFile + " ilegível"
		cp = checkpoint{}
	default:
		s.baseline = cp.Known != nil
	}
	if cp.Known != nil {
		s.known = cp.Known
	}

	files, err := s.files()
	if err != nil {
		return err
	}
	for i, f := range files {
		if i == len(files)-1 {
			if err := s.dropPartialLine(f); err != nil {
				return err
			}
			s.day = dayOf(f)
		}
		first := i == 0
		err := readLines(f, func(line []byte) error {
			e, sum, ok := parseLine(line)
			switch {
			case s.broken != "":
			case !ok:
				s.broken = "registro alterado depois do seq " + fmt.Sprint(s.seq) + ", em " + filepath.Base(f)
			case !first && (e.Prev != s.prev || e.Seq != s.seq+1):
				s.broken = fmt.Sprintf("faltam registros entre o seq %d e o %d", s.seq, e.Seq)
			}
			first = false
			if e.Seq > s.seq {
				s.seq = e.Seq
			}
			s.prev, s.last = sum, e.Time
			if e.Seq > cp.Seq {
				s.learn(&e)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if cp.Seq > s.seq && s.broken == "" {
		s.broken = fmt.Sprintf("os registros terminam no seq %d, mas já houve o seq %d", s.seq, cp.Seq)
	}
	s.seq = max(s.seq, cp.Seq)
	return nil
}

// dropPartialLine descarta uma linha cortada por queda no meio da gravação.
func (s *Store) dropPartialLine(path string) error {
	raw, err := os.ReadFile(path) //nolint:gosec // path vem de --data-dir, nunca de um pedido
	if err != nil || len(raw) == 0 || raw[len(raw)-1] == '\n' {
		return err
	}
	return os.Truncate(path, int64(bytes.LastIndexByte(raw, '\n')+1))
}

// Close grava o estado e libera o diretório.
func (s *Store) Close() error {
	err := s.checkpoint()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
		s.lock = nil
	}
	return err
}

// Record completa e grava o evento.
func (s *Store) Record(ctx context.Context, e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.Seq, e.Time, e.Prev = s.seq+1, s.now().UTC(), s.prev
	if e.State == "" {
		e.State = hashOf(e.After)
	}
	e.Before, e.After = limit(e.Before), limit(e.After)
	e.Message, e.Object.Name = cut(e.Message, maxMessage), cut(e.Object.Name, maxName)
	line, sum, err := formatLine(&e)
	if err != nil {
		logf.FromContext(ctx).Error(err, "falha ao montar o registro de auditoria")
		return
	}
	s.learn(&e)
	s.seq, s.prev = e.Seq, sum
	if s.out != nil {
		_, _ = s.out.Write(line)
	}
	s.buffer.add(line)
	s.flush(ctx)
}

// flush grava a fila no volume. Se falhar, a fila espera a próxima tentativa; se o processo
// terminar antes, a falta dos registros aparece como quebra na sequência.
func (s *Store) flush(ctx context.Context) {
	if s.dir == "" || len(s.buffer.lines) == 0 {
		return
	}
	if err := s.append(bytes.Join(s.buffer.lines, nil)); err != nil {
		s.writeErr = err.Error()
		logf.FromContext(ctx).Error(err, "falha ao gravar a auditoria no volume", "pendentes", len(s.buffer.lines))
		return
	}
	s.writeErr, s.buffer = "", buffer{}
}

// learn atualiza o último estado conhecido do objeto.
func (s *Store) learn(e *Event) {
	if e.Result != ResultSuccess || !tracked[e.Object.Kind] {
		return
	}
	switch e.Action {
	case ActionCreate, ActionUpdate:
		if e.State == "" {
			return
		}
		s.known[e.Object.key()] = e.State
	case ActionDelete:
		delete(s.known, e.Object.key())
	default:
		return
	}
	s.dirty = true
}

func (s *Store) append(lines []byte) error {
	// Se o relógio voltar, continua no arquivo mais novo para manter a ordem.
	day := max(s.now().UTC().Format(dayFormat), s.day)
	path := filepath.Join(s.dir, filePrefix+day+fileSuffix)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // path vem de --data-dir, nunca de um pedido
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if _, err = f.Write(lines); err == nil {
		err = f.Sync()
	}
	if err != nil {
		return errors.Join(err, os.Truncate(path, info.Size()))
	}
	s.day = day
	return nil
}

// checkpoint grava o estado conhecido, se mudou.
func (s *Store) checkpoint() error {
	s.mu.Lock()
	if s.dir == "" || !s.dirty || !s.baseline || s.lock == nil {
		s.mu.Unlock()
		return nil
	}
	raw, err := json.Marshal(checkpoint{Seq: s.seq, Known: s.known})
	s.dirty = false
	s.mu.Unlock()
	if err == nil {
		tmp := filepath.Join(s.dir, stateFile+".tmp")
		if err = writeSync(tmp, raw); err == nil {
			err = os.Rename(tmp, filepath.Join(s.dir, stateFile))
		}
	}
	if err != nil {
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
	}
	return err
}

func writeSync(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600) //nolint:gosec // path vem de --data-dir, nunca de um pedido
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	return errors.Join(err, f.Sync(), f.Close())
}

// prune apaga os arquivos de dias além da retenção.
func (s *Store) prune(ctx context.Context) error {
	if s.dir == "" || s.retention <= 0 {
		return nil
	}
	files, err := s.files()
	if err != nil {
		return err
	}
	limit := s.now().UTC().Add(-s.retention).Format(dayFormat)
	for _, f := range files {
		if day := dayOf(f); day < limit {
			if err := os.Remove(f); err != nil {
				return err
			}
			s.Record(ctx, Event{Source: SourceSystem, Action: "audit.prune", Result: ResultSuccess,
				Message: "registros de " + day + " apagados pela retenção"})
		}
	}
	return nil
}

// maintain tenta gravar o que ficou pendente, aplica a retenção e salva o estado.
func (s *Store) maintain(ctx context.Context) error {
	s.mu.Lock()
	s.flush(ctx)
	s.mu.Unlock()
	return errors.Join(s.prune(ctx), s.checkpoint())
}

// Status informa a situação da auditoria.
func (s *Store) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Status{Persistent: s.dir != "", WriteError: s.writeErr, Integrity: s.broken,
		RetentionDays: int(s.retention / (24 * time.Hour))}
}

// Filter seleciona eventos. Campos vazios não filtram.
type Filter struct {
	Since, Until                            time.Time
	User, Namespace, Source, Action, Result string
	// Text procura em qualquer parte do registro, sem diferenciar maiúsculas.
	Text string
	// Before limita aos eventos anteriores a este seq, para paginar.
	Before uint64
}

func (f *Filter) match(e *Event, line []byte) bool {
	return (f.Since.IsZero() || !e.Time.Before(f.Since)) &&
		(f.Until.IsZero() || e.Time.Before(f.Until)) &&
		(f.Before == 0 || e.Seq < f.Before) &&
		(f.User == "" || strings.Contains(strings.ToLower(e.Actor.User), strings.ToLower(f.User))) &&
		(f.Namespace == "" || e.Object.Namespace == f.Namespace || e.Object.Kind == "Namespace" && e.Object.Name == f.Namespace) &&
		(f.Source == "" || e.Source == f.Source) &&
		(f.Action == "" || e.Action == f.Action) &&
		(f.Result == "" || e.Result == f.Result) &&
		(f.Text == "" || bytes.Contains(bytes.ToLower(line), []byte(strings.ToLower(f.Text))))
}

// Query devolve os eventos mais novos primeiro, até limit.
func (s *Store) Query(f Filter, limit int) ([]Event, error) {
	var out []Event
	page := func(each func(func(line []byte) error) error) error {
		var part []Event
		err := each(func(line []byte) error {
			if e, _, ok := parseLine(line); ok && f.match(&e, line) {
				part = append(part, e)
				if len(part) > 2*limit { // só interessam os últimos
					part = slices.Delete(part, 0, len(part)-limit)
				}
			}
			return nil
		})
		slices.Reverse(part)
		out = append(out, part...)
		out = out[:min(len(out), limit)]
		return err
	}
	if s.dir == "" {
		return out, page(func(fn func([]byte) error) error { return s.eachInMemory(fn) })
	}
	files, err := s.filesFor(f)
	if err != nil {
		return nil, err
	}
	for _, path := range slices.Backward(files) {
		if err := page(func(fn func([]byte) error) error { return readLines(path, fn) }); err != nil {
			return nil, err
		}
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Each percorre todos os eventos do filtro, do mais antigo ao mais novo. line é o registro
// original, com o hash, e só vale durante a chamada.
func (s *Store) Each(f Filter, fn func(e *Event, line []byte) error) error {
	visit := func(line []byte) error {
		if e, _, ok := parseLine(line); ok && f.match(&e, line) {
			return fn(&e, line)
		}
		return nil
	}
	if s.dir == "" {
		return s.eachInMemory(visit)
	}
	files, err := s.filesFor(f)
	if err != nil {
		return err
	}
	for _, path := range files {
		if err := readLines(path, visit); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) eachInMemory(fn func([]byte) error) error {
	s.mu.Lock()
	lines := slices.Clone(s.buffer.lines)
	s.mu.Unlock()
	for _, line := range lines {
		if err := fn(bytes.TrimSuffix(line, []byte("\n"))); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) files() ([]string, error) {
	files, err := filepath.Glob(filepath.Join(s.dir, filePrefix+"*"+fileSuffix))
	slices.Sort(files)
	return files, err
}

func (s *Store) filesFor(f Filter) ([]string, error) {
	files, err := s.files()
	return slices.DeleteFunc(files, func(path string) bool {
		// Um arquivo pode ter eventos de um dia anterior se o relógio voltou, nunca posterior.
		return !f.Since.IsZero() && dayOf(path) < f.Since.UTC().Format(dayFormat)
	}), err
}

func dayOf(path string) string {
	return strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), filePrefix), fileSuffix)
}

// readLines lê até o tamanho atual do arquivo e ignora uma linha ainda sem fim.
func readLines(path string, fn func(line []byte) error) error {
	f, err := os.Open(path) //nolint:gosec // path vem de --data-dir, nunca de um pedido
	if errors.Is(err, os.ErrNotExist) {
		return nil // apagado pela retenção durante a leitura
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := fn(line[:len(line)-1]); err != nil {
			return err
		}
	}
}

// formatLine põe o hash na frente. Ele cobre o resto da linha como está escrito, então pode
// ser conferido sem este programa (veja docs/auditoria.md).
func formatLine(e *Event) (line []byte, sum string, err error) {
	body, err := json.Marshal(e)
	if err != nil {
		return nil, "", err
	}
	sum = hashOf(body)
	line = append([]byte(hashField+sum+`",`), body[1:]...)
	return append(line, '\n'), sum, nil
}

func parseLine(line []byte) (e Event, sum string, ok bool) {
	start := len(hashField) + hashLen + len(`",`)
	if len(line) <= start || !bytes.HasPrefix(line, []byte(hashField)) {
		return e, "", false
	}
	sum = string(line[len(hashField) : len(hashField)+hashLen])
	body := append([]byte{'{'}, line[start:]...)
	if json.Unmarshal(body, &e) != nil {
		return e, sum, false
	}
	return e, sum, hashOf(body) == sum
}

// cut limita textos que vêm do pedido. Sem isto, qualquer usuário do cluster poderia encher o
// volume com endereços enormes em tentativas recusadas.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func limit(doc json.RawMessage) json.RawMessage {
	if len(doc) <= maxDoc {
		return doc
	}
	return fmt.Appendf(nil, `{"omitido":"%d bytes, acima do limite de %d","sha256":"%s"}`, len(doc), maxDoc, hashOf(doc))
}

// knownStates devolve uma cópia do que se conhece e se ela já reflete o cluster.
func (s *Store) knownStates() (map[string]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.known), s.baseline
}

// setBaseline toma o estado atual do cluster como ponto de partida.
func (s *Store) setBaseline(states map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.known, s.baseline, s.dirty = states, true, true
}
