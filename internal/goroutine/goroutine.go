// Package goroutine starts the goroutines a command needs without letting a
// panic in one of them end the process.
//
// A panic ends the process unless a deferred recover on the goroutine that
// panics stops it; nothing on another goroutine can. That is the CLI's usual
// fate and costs one command, but pkg/engine's concurrent execution runs many
// tenants' commands in one process, so it would cost all of them. The
// invocation goroutine recovers its own panic and fails only that command
// (internal/cmd/run.go). A goroutine a command starts has to do the same, and
// Group is how it does: each goroutine recovers its own panic, and Wait
// returns it as an error to the goroutine that waits — the command's. The
// command returns that error like any other, so it goes through the command's
// error handling: the agent envelope reports it, and the invocation's span is
// marked failed. Panicking again in Wait would skip both, because the
// invocation's recovery sits outside them.
//
// Start every goroutine that code reachable from a command runs through Group.
// internal/cmd's TestEveryGoStatementIsDecided fails for a go statement that
// is not in this package or on its list of host-only goroutines.
package goroutine

import (
	"fmt"
	"runtime/debug"
	"sync"
)

// Group runs goroutines and waits for them, returning the first panic of any of
// them to the goroutine that calls Wait as an error. The zero value is ready to use. A
// Group must not be copied after first use.
type Group struct {
	wg    sync.WaitGroup
	once  sync.Once
	panic *Panic
}

// Go runs f on a new goroutine. A panic in f is recovered on that goroutine
// and kept for Wait; the first one wins, and the others are dropped.
func (g *Group) Go(f func()) {
	g.wg.Add(1)
	go func() {
		// Deferred functions run last in, first out: the recover below stores
		// the panic before Done lets Wait return, so Wait sees it.
		defer g.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				g.once.Do(func() { g.panic = &Panic{Value: r, Stack: debug.Stack()} })
			}
		}()
		f()
	}()
}

// Wait blocks until every goroutine started by Go has returned. If any of them
// panicked, Wait returns a *Panic that carries the first one; otherwise it
// returns nil. The caller returns that error from the command, so a panic
// fails the command the way any other error does, instead of ending the
// process from a goroutine nobody recovers on.
func (g *Group) Wait() error {
	g.wg.Wait()
	if g.panic != nil {
		return g.panic
	}
	return nil
}

// Panic is a panic recovered on a goroutine started by Group.Go, returned by
// Group.Wait.
type Panic struct {
	// Value is what the goroutine panicked with.
	Value any
	// Stack is the panicking goroutine's stack, for a host that logs it. It is
	// not part of Error: the message can reach a caller.
	Stack []byte
}

// Error reports the value the goroutine panicked with.
func (p *Panic) Error() string {
	return fmt.Sprintf("panic in a goroutine of the command: %v", p.Value)
}

// Unwrap returns the value the goroutine panicked with, if it is an error.
func (p *Panic) Unwrap() error {
	err, _ := p.Value.(error)
	return err
}
