package ui

import (
	"context"
	"net/http"
	"sync"
	"time"
)

const (
	// userRequests é quantos pedidos de um usuário são atendidos ao mesmo tempo. Cada um pode ler
	// as policies do cluster todo e consultar o RBAC em cada namespace.
	userRequests = 4
	slotWait     = 10 * time.Second
)

// userSlots faz os pedidos de um usuário esperarem a vez, para que um só não ocupe a memória do
// operador nem o limite de consultas à API, que é de todos.
type userSlots struct {
	mu   sync.Mutex
	busy map[string]*userQueue
}

type userQueue struct {
	slots chan struct{}
	// users conta quem usa ou espera; a fila sai do mapa quando chega a zero.
	users int
}

func (s *userSlots) acquire(ctx context.Context, user string) (release func(), err error) {
	s.mu.Lock()
	if s.busy == nil {
		s.busy = map[string]*userQueue{}
	}
	q := s.busy[user]
	if q == nil {
		q = &userQueue{slots: make(chan struct{}, userRequests)}
		s.busy[user] = q
	}
	q.users++
	s.mu.Unlock()
	leave := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if q.users--; q.users == 0 {
			delete(s.busy, user)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, slotWait)
	defer cancel()
	select {
	case q.slots <- struct{}{}:
		return func() { <-q.slots; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, &httpError{http.StatusTooManyRequests, "muitos pedidos ao mesmo tempo; tente de novo em instantes"}
	}
}
