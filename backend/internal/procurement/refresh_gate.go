package procurement

import (
	"context"
	"errors"
	"sync"
)

var errRefreshBusy = errors.New("warehouse refresh busy or queue full")
var stockRounds = newRefreshGate()

type refreshKey struct {
	repo                      *Repository
	owner, account, warehouse string
	revision                  int64
}
type refreshRound struct {
	key     refreshKey
	done    chan struct{}
	waiting bool
	err     error
}
type refreshGate struct {
	mu       sync.Mutex
	accounts map[string]*refreshRound
	slots    chan struct{}
	queued   int
}

func newRefreshGate() *refreshGate {
	return &refreshGate{accounts: make(map[string]*refreshRound), slots: make(chan struct{}, 2)}
}

// One waiting caller per account, including a queued leader. Duplicate
// callers share completion, never the leader's lease or credentials.
func (g *refreshGate) run(ctx context.Context, key refreshKey, work func() (Lease, error)) (Lease, error) {
	if err := ctx.Err(); err != nil {
		return Lease{}, err
	}
	g.mu.Lock()
	if current := g.accounts[key.account]; current != nil {
		if current.waiting || g.queued >= 8 || current.key != key {
			g.mu.Unlock()
			return Lease{}, errRefreshBusy
		}
		current.waiting = true
		g.queued++
		g.mu.Unlock()
		defer func() { g.mu.Lock(); current.waiting = false; g.queued--; g.mu.Unlock() }()
		select {
		case <-ctx.Done():
			return Lease{}, ctx.Err()
		case <-current.done:
			return Lease{Joined: true}, current.err
		}
	}
	round := &refreshRound{key: key, done: make(chan struct{})}
	select {
	case g.slots <- struct{}{}:
	default:
		if g.queued >= 8 {
			g.mu.Unlock()
			return Lease{}, errRefreshBusy
		}
		round.waiting = true
		g.queued++
	}
	queued := round.waiting
	g.accounts[key.account] = round
	g.mu.Unlock()
	if queued {
		select {
		case g.slots <- struct{}{}:
			g.mu.Lock()
			g.queued--
			round.waiting = false
			g.mu.Unlock()
		case <-ctx.Done():
			g.mu.Lock()
			g.queued--
			delete(g.accounts, key.account)
			g.mu.Unlock()
			return Lease{}, ctx.Err()
		}
	}
	defer func() {
		g.mu.Lock()
		delete(g.accounts, key.account)
		<-g.slots
		close(round.done)
		g.mu.Unlock()
	}()
	var lease Lease
	lease, round.err = work()
	return lease, round.err
}
