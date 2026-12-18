// Package oplock provides the shared operation gate that serializes mutations
// of the media tree and their SQLite state with library scans and importing.
package oplock

import (
	"context"
	"sync"
)

/*
 * Gate is a context-aware exclusive lock. Reads from SQLite and HTTP read
 * endpoints do not acquire it, so they remain parallel. Mutations of the
 * filesystem and matching SQLite rows acquire the gate for the whole logical
 * operation, including rollback and the nested scan performed by an import.
 * Acquire with a context allows startup/shutdown and request cancellation to
 * stop a waiter instead of blocking forever.
 */
type Gate struct {
	token   chan struct{}
	mu      sync.Mutex
	waiters int
}

func New() *Gate {
	gate := &Gate{token: make(chan struct{}, 1)}
	gate.token <- struct{}{}
	return gate
}

// Acquire blocks until the gate is free or ctx is canceled. The returned
// release function is idempotent.
func (g *Gate) Acquire(ctx context.Context) (func(), error) {
	if g == nil {
		return func() {}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	g.waiters++
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.waiters--
		g.mu.Unlock()
	}()
	select {
	case <-g.token:
		return g.releaseFunc(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Waiters reports how many goroutines are currently blocked in Acquire.
func (g *Gate) Waiters() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.waiters
}

// TryAcquire returns the release function and true when the gate is free.
func (g *Gate) TryAcquire() (func(), bool) {
	if g == nil {
		return func() {}, true
	}
	select {
	case <-g.token:
		return g.releaseFunc(), true
	default:
		return nil, false
	}
}

func (g *Gate) releaseFunc() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			g.token <- struct{}{}
		})
	}
}
