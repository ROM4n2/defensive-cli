package process

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// manualDeadline is a parent context whose deadline the test expires explicitly
// after an observed precondition; Err() reports context.DeadlineExceeded like a real deadline.
type manualDeadline struct {
	context.Context
	done  chan struct{}
	once  sync.Once
	fired atomic.Bool
}

func newManualDeadline() *manualDeadline {
	return &manualDeadline{Context: context.Background(), done: make(chan struct{})}
}

func (m *manualDeadline) Done() <-chan struct{} { return m.done }

func (m *manualDeadline) Err() error {
	if m.fired.Load() {
		return context.DeadlineExceeded
	}
	return nil
}

func (m *manualDeadline) Expire() {
	m.once.Do(func() {
		m.fired.Store(true)
		close(m.done)
	})
}

// expireWhen polls ready until it returns true, then expires md.
// It stops promptly when md expires or after maxWait.
func (m *manualDeadline) expireWhen(maxWait time.Duration, ready func() bool) {
	go func() {
		deadline := time.Now().Add(maxWait)
		for time.Now().Before(deadline) {
			if ready() {
				m.Expire()
				return
			}
			select {
			case <-m.done:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
}
