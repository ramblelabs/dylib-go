package module

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	dylib "github.com/ramblelabs/dylib-go"
)

type blockingContextCloser struct {
	unblock chan struct{}
	calls   atomic.Int32
}

func (c *blockingContextCloser) Close() error {
	return c.CloseContext(context.Background())
}

func (c *blockingContextCloser) CloseContext(ctx context.Context) error {
	c.calls.Add(1)
	select {
	case <-c.unblock:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestGraphCloseContextRetryAndOrder(t *testing.T) {
	if err := (*Graph)(nil).CloseContext(nil); err == nil {
		t.Fatal("expected nil context error")
	}
	if err := (*Graph)(nil).CloseContext(context.Background()); err != nil {
		t.Fatalf("nil graph CloseContext: %v", err)
	}

	providerClosed := atomic.Int32{}
	consumer := &blockingContextCloser{unblock: make(chan struct{})}
	provider := closeFunc(func() error {
		providerClosed.Add(1)
		return nil
	})
	g := retryGraph(provider, consumer)

	// Pre-canceled context does not retire an open graph.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := g.CloseContext(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled CloseContext = %v, want context.Canceled", err)
	}
	if !g.isOpen() {
		t.Fatal("pre-canceled CloseContext unexpectedly retired graph")
	}

	// Timeout while consumer is blocked keeps provider open and preserves order for retry.
	ctx, timeoutCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	err := g.CloseContext(ctx)
	timeoutCancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed-out CloseContext = %v, want DeadlineExceeded", err)
	}
	if g.isOpen() {
		t.Fatal("graph should stay retired after timed-out CloseContext")
	}
	if providerClosed.Load() != 0 {
		t.Fatal("provider closed while consumer was still blocked")
	}

	// Release consumer and retry; both consumer and provider finish cleanly.
	close(consumer.unblock)
	if err := g.CloseContext(context.Background()); err != nil {
		t.Fatalf("retry CloseContext: %v", err)
	}
	if providerClosed.Load() != 1 || consumer.calls.Load() != 2 {
		t.Fatalf("providerClosed=%d consumer.calls=%d, want 1 and 2", providerClosed.Load(), consumer.calls.Load())
	}
	// Idempotent after full drain.
	if err := g.CloseContext(context.Background()); err != nil {
		t.Fatalf("idempotent CloseContext: %v", err)
	}
}

func TestManagerCloseContextAndActiveScopes(t *testing.T) {
	if (*Manager)(nil).ActiveScopes() != 0 {
		t.Fatal("nil Manager ActiveScopes != 0")
	}
	if err := (*Manager)(nil).CloseContext(nil); err == nil {
		t.Fatal("expected nil context error")
	}
	var closed atomic.Int32
	g := retryGraph(closeFunc(func() error { closed.Add(1); return nil }))
	m, err := NewManager(g)
	if err != nil {
		t.Fatal(err)
	}
	if m.ActiveScopes() != 0 {
		t.Fatalf("initial ActiveScopes = %d, want 0", m.ActiveScopes())
	}

	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- m.WithGraph(func(*Graph) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	if m.ActiveScopes() != 1 {
		t.Fatalf("ActiveScopes during WithGraph = %d, want 1", m.ActiveScopes())
	}

	// Two consecutive timed-out CloseContext calls must both return DeadlineExceeded, never nil.
	for attempt := 1; attempt <= 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		err := m.CloseContext(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("attempt %d: got %v, want DeadlineExceeded", attempt, err)
		}
	}
	if err := m.WithGraph(func(*Graph) error { return nil }); !errors.Is(err, dylib.ErrClosed) {
		t.Fatalf("WithGraph on retired Manager = %v, want ErrClosed", err)
	}
	if closed.Load() != 0 {
		t.Fatal("graph closed while scope still active")
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("WithGraph: %v", err)
	}
	if m.ActiveScopes() != 0 {
		t.Fatalf("ActiveScopes after scope exit = %d, want 0", m.ActiveScopes())
	}
	if err := m.CloseContext(context.Background()); err != nil {
		t.Fatalf("final CloseContext: %v", err)
	}
	if closed.Load() != 1 {
		t.Fatalf("graph closed %d times, want 1", closed.Load())
	}
	if err := m.CloseContext(context.Background()); err != nil {
		t.Fatalf("idempotent CloseContext: %v", err)
	}
}

func TestManagerCloseContextWhileReplacing(t *testing.T) {
	var currentClosed, candidateClosed atomic.Int32
	current := retryGraph(closeFunc(func() error { currentClosed.Add(1); return nil }))
	candidate := retryGraph(closeFunc(func() error { candidateClosed.Add(1); return nil }))
	m, err := NewManager(current)
	if err != nil {
		t.Fatal(err)
	}

	buildStarted, releaseBuild := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-releaseBuild:
		default:
			close(releaseBuild)
		}
	}()
	type replaceResult struct {
		published bool
		err       error
	}
	replaced := make(chan replaceResult, 1)
	go func() {
		published, err := m.Replace(func() (*Graph, error) {
			close(buildStarted)
			<-releaseBuild
			return candidate, nil
		}, nil)
		replaced <- replaceResult{published, err}
	}()
	<-buildStarted

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	closed := make(chan error, 1)
	go func() { closed <- m.CloseContext(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		retired := m.retired
		m.mu.Unlock()
		if retired {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("manager did not retire while replacement was blocked")
		}
		runtime.Gosched()
	}
	cancel()
	select {
	case err := <-closed:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("CloseContext = %v, want Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CloseContext still blocked after cancellation")
	}
	if err := m.WithGraph(func(*Graph) error { return nil }); !errors.Is(err, dylib.ErrClosed) {
		t.Fatalf("WithGraph after retirement = %v, want ErrClosed", err)
	}
	if currentClosed.Load() != 0 || candidateClosed.Load() != 0 {
		t.Fatal("closed a graph before the replacement finished")
	}

	close(releaseBuild)
	result := <-replaced
	if result.published || !errors.Is(result.err, dylib.ErrClosed) {
		t.Fatalf("Replace = (%v, %v), want (false, ErrClosed)", result.published, result.err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if currentClosed.Load() != 1 || candidateClosed.Load() != 1 {
		t.Fatalf("close counts current=%d candidate=%d, want one each", currentClosed.Load(), candidateClosed.Load())
	}
}

func TestLazyCloseContextDuringBuildAndScope(t *testing.T) {
	if (*Lazy)(nil).ActiveScopes() != 0 || (*LazySymbol)(nil).ActiveScopes() != 0 {
		t.Fatal("nil ActiveScopes != 0")
	}
	if err := (*Lazy)(nil).CloseContext(nil); err == nil {
		t.Fatal("expected nil context error")
	}
	if err := (*LazySymbol)(nil).CloseContext(nil); err == nil {
		t.Fatal("expected nil context error for LazySymbol")
	}

	// Case 1: CloseContext times out repeatedly while builder is running, then succeeds on retry.
	var closed atomic.Int32
	buildStarted, buildRelease := make(chan struct{}), make(chan struct{})
	g := retryGraph(closeFunc(func() error { closed.Add(1); return nil }))
	l, err := NewLazy(func() (*Graph, error) {
		close(buildStarted)
		<-buildRelease
		return g, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	useDone := make(chan error, 1)
	go func() {
		useDone <- l.WithGraph(func(*Graph) error { return nil })
	}()
	<-buildStarted

	for attempt := 1; attempt <= 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		err := l.CloseContext(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("build attempt %d: got %v, want DeadlineExceeded", attempt, err)
		}
	}
	close(buildRelease)
	if err := <-useDone; !errors.Is(err, dylib.ErrClosed) {
		t.Fatalf("in-flight WithGraph after retirement = %v, want ErrClosed", err)
	}
	if err := l.CloseContext(context.Background()); err != nil {
		t.Fatalf("final CloseContext after build: %v", err)
	}
	if closed.Load() != 1 {
		t.Fatalf("graph closed %d times, want 1", closed.Load())
	}

	// Case 2: CloseContext times out while a scope is active, reporting ActiveScopes.
	var closed2 atomic.Int32
	g2 := retryGraph(closeFunc(func() error { closed2.Add(1); return nil }))
	l2, err := NewLazy(func() (*Graph, error) { return g2, nil })
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	scopeDone := make(chan error, 1)
	go func() {
		scopeDone <- l2.WithGraph(func(*Graph) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	if l2.ActiveScopes() != 1 {
		t.Fatalf("Lazy ActiveScopes = %d, want 1", l2.ActiveScopes())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	err = l2.CloseContext(ctx)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("scope CloseContext = %v, want DeadlineExceeded", err)
	}
	close(release)
	if err := <-scopeDone; err != nil {
		t.Fatalf("WithGraph: %v", err)
	}
	if err := l2.CloseContext(context.Background()); err != nil {
		t.Fatalf("final l2 CloseContext: %v", err)
	}
	if closed2.Load() != 1 {
		t.Fatalf("g2 closed %d times, want 1", closed2.Load())
	}
}
