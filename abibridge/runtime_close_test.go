package abibridge

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type retryCloser struct {
	mu      sync.Mutex
	calls   int
	failFor int
	entered chan struct{}
	release chan struct{}
	err     error
}

func (c *retryCloser) Close() error {
	c.mu.Lock()
	c.calls++
	n := c.calls
	failFor := c.failFor
	entered, release := c.entered, c.release
	err := c.err
	c.mu.Unlock()
	if n == 1 && entered != nil {
		close(entered)
		<-release
	}
	if n <= failFor {
		return err
	}
	return nil
}

func TestRuntimeCloseRetryAndConcurrentWait(t *testing.T) {
	sentinel := errors.New("pending native teardown")
	closer := &retryCloser{
		failFor: 1,
		entered: make(chan struct{}),
		release: make(chan struct{}),
		err:     sentinel,
	}
	r := &Runtime{closer: closer}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(1)
	go func() {
		defer wg.Done()
		errs[0] = r.Close()
	}()
	<-closer.entered

	// A concurrent Close joins the in-flight attempt and sees the same error.
	started := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		close(started)
		errs[1] = r.Close()
	}()
	<-started
	time.Sleep(15 * time.Millisecond)
	close(closer.release)
	wg.Wait()

	for i, err := range errs {
		if !errors.Is(err, sentinel) {
			t.Fatalf("attempt %d: got %v, want %v", i, err, sentinel)
		}
	}
	if closer.calls != 1 {
		t.Fatalf("concurrent Close should share first attempt: got %d closer calls, want 1", closer.calls)
	}
	if err := r.begin(); !errors.Is(err, ErrClosed) {
		t.Fatalf("retired runtime begin: got %v, want %v", err, ErrClosed)
	}

	// Retry succeeds once the underlying closer succeeds.
	if err := r.Close(); err != nil {
		t.Fatalf("retry Close: %v", err)
	}
	// Subsequent Close is a no-op and does not invoke closer again.
	if err := r.Close(); err != nil {
		t.Fatalf("second Close after success: %v", err)
	}
	if closer.calls != 2 {
		t.Fatalf("closer called %d times, want 2", closer.calls)
	}
}
