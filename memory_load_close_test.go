package dylib

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	examplecall "github.com/ramblelabs/dylib-go/examples/call"
)

func TestInspectBytesAndLoadBytesValidation(t *testing.T) {
	if _, err := InspectBytes("", []byte{1, 2, 3}); err == nil {
		t.Fatal("expected error for empty name")
	}
	if _, err := InspectBytes("bad\x00name.o", []byte{1, 2, 3}); err == nil {
		t.Fatal("expected error for NUL in name")
	}
	thin := []byte("!<thin>\n/etc/passwd/    0           0     0     644     1         `\n")
	if _, err := InspectBytes("mem.a", thin); err == nil || !strings.Contains(err.Error(), "thin archives require a file path") {
		t.Fatalf("InspectBytes thin archive: got %v", err)
	}
	s := New(Options{})
	defer s.Close()
	if err := s.LoadBytes("", []byte{1, 2, 3}); err == nil {
		t.Fatal("expected LoadBytes empty name error")
	}
	if err := s.LoadBytes("bad\x00.o", []byte{1, 2, 3}); err == nil {
		t.Fatal("expected LoadBytes NUL name error")
	}
	if err := s.LoadBytes("mem.a", thin); err == nil || !strings.Contains(err.Error(), "thin archives require a file path") {
		t.Fatalf("LoadBytes thin archive: got %v", err)
	}
	// Regular archive with COFF short import or foreign ELF object can be inspected in-memory.
	dir := t.TempDir()
	src := filepath.Join(dir, "add.c")
	if err := os.WriteFile(src, []byte("#include <stdint.h>\nint32_t add(int32_t a, int32_t b) { return a + b; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	elfObj := compile(t, src, filepath.Join(dir, "add_elf.o"), "--target=x86_64-unknown-linux-gnu", "-ffreestanding")
	elfBytes, err := os.ReadFile(elfObj)
	if err != nil {
		t.Fatal(err)
	}
	info, err := InspectBytes("inmem/add_elf.o", elfBytes)
	if err != nil {
		t.Fatalf("InspectBytes ELF: %v", err)
	}
	if info.Format != "ELF" || info.Kind != "object" || info.Arch != "amd64" || info.Name != "inmem/add_elf.o" {
		t.Fatalf("unexpected InspectBytes info: %+v", info)
	}
}

func TestNativeLoadBytesIsolationAndRetry(t *testing.T) {
	needNative(t)
	dir := t.TempDir()
	aSrc := filepath.Join(dir, "a.c")
	bSrc := filepath.Join(dir, "b.c")
	if err := os.WriteFile(aSrc, []byte("#include <stdint.h>\nextern int32_t helper(int32_t);\nint32_t entry(int32_t a, int32_t b) { return helper(a) + b; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bSrc, []byte("#include <stdint.h>\nint32_t helper(int32_t x) { return x * 2; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	aPath := compile(t, aSrc, filepath.Join(dir, "a.o"))
	bPath := compile(t, bSrc, filepath.Join(dir, "b.o"))
	aBytes, err := os.ReadFile(aPath)
	if err != nil {
		t.Fatal(err)
	}
	bBytes, err := os.ReadFile(bPath)
	if err != nil {
		t.Fatal(err)
	}
	// Remove on-disk files to prove LoadBytes does not read the filesystem.
	_ = os.Remove(aPath)
	_ = os.Remove(bPath)

	s := New(Options{})
	defer s.Close()
	if err := s.LoadBytes("mem/a.o", aBytes); err != nil {
		t.Fatalf("LoadBytes a: %v", err)
	}
	// Overwrite caller buffer immediately; session must retain its own copy.
	for i := range aBytes {
		aBytes[i] = 0xff
	}
	// First Link fails due to missing helper; session stays mutable for retry.
	if err := s.Link("entry"); err == nil {
		t.Fatal("expected unresolved helper error before loading b.o")
	}
	if err := s.LoadBytes("mem/b.o", bBytes); err != nil {
		t.Fatalf("LoadBytes b: %v", err)
	}
	for i := range bBytes {
		bBytes[i] = 0
	}
	sym, err := s.Resolve("entry")
	if err != nil {
		t.Fatalf("Resolve entry: %v", err)
	}
	var got int32
	if err := sym.WithAddress(func(addr uintptr) error {
		var err error
		got, err = examplecall.Int32(addr, 15, 12)
		return err
	}); err != nil {
		t.Fatalf("call: %v", err)
	}
	if got != 42 {
		t.Fatalf("entry(15, 12) = %d, want 42", got)
	}
	if err := s.LoadBytes("late.o", []byte{0}); !errors.Is(err, ErrLinked) {
		t.Fatalf("LoadBytes after Link: got %v, want ErrLinked", err)
	}
}

func TestSessionCloseContextAndActiveCalls(t *testing.T) {
	needNative(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "add.c")
	if err := os.WriteFile(src, []byte("#include <stdint.h>\nint32_t add(int32_t a, int32_t b) { return a + b; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	obj := compile(t, src, filepath.Join(dir, "add.o"))
	s := New(Options{})
	defer s.Close()
	if err := s.Load(obj); err != nil {
		t.Fatal(err)
	}
	sym, err := s.Resolve("add")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.ActiveCalls(); got != 0 {
		t.Fatalf("ActiveCalls before lease = %d, want 0", got)
	}
	if err := s.CloseContext(nil); err == nil {
		t.Fatal("expected error for nil context")
	}

	// Already-canceled context does not retire an open session.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.CloseContext(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("CloseContext(canceled) = %v, want context.Canceled", err)
	}
	if err := sym.WithAddress(func(addr uintptr) error {
		v, err := examplecall.Int32(addr, 20, 22)
		if err != nil || v != 42 {
			t.Fatalf("call after pre-canceled CloseContext: %d, %v", v, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("session unexpectedly retired after pre-canceled CloseContext: %v", err)
	}

	// Hold an active lease while CloseContext times out.
	lease, err := sym.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if got := s.ActiveCalls(); got != 1 {
		t.Fatalf("ActiveCalls with lease = %d, want 1", got)
	}
	ctx, timeoutCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer timeoutCancel()
	if err := s.CloseContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CloseContext with active lease = %v, want DeadlineExceeded", err)
	}
	// Session is now retired (rejects new uses) while existing lease still works.
	if err := sym.WithAddress(func(uintptr) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Fatalf("new WithAddress after timed-out CloseContext: got %v, want ErrClosed", err)
	}
	if err := lease.WithAddress(func(addr uintptr) error {
		v, err := examplecall.Int32(addr, 19, 23)
		if err != nil || v != 42 {
			t.Fatalf("active lease call: %d, %v", v, err)
		}
		return nil
	}); err != nil {
		t.Fatalf("active lease should stay usable until released: %v", err)
	}
	if err := lease.Close(); err != nil {
		t.Fatalf("lease.Close: %v", err)
	}
	if got := s.ActiveCalls(); got != 0 {
		t.Fatalf("ActiveCalls after lease release = %d, want 0", got)
	}
	// Retry CloseContext now completes full teardown and unmaps the image.
	if err := s.CloseContext(context.Background()); err != nil {
		t.Fatalf("final CloseContext: %v", err)
	}
	if s.image != nil || s.failedImage != nil {
		t.Fatal("expected image to be released after final CloseContext")
	}
	if err := s.CloseContext(context.Background()); err != nil {
		t.Fatalf("idempotent CloseContext: %v", err)
	}
}

func TestSessionCloseContextConcurrentWaiter(t *testing.T) {
	needNative(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "add.c")
	if err := os.WriteFile(src, []byte("#include <stdint.h>\nint32_t add(int32_t a, int32_t b) { return a + b; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	obj := compile(t, src, filepath.Join(dir, "add.o"))
	s := New(Options{})
	defer s.Close()
	if err := s.Load(obj); err != nil {
		t.Fatal(err)
	}
	sym, err := s.Resolve("add")
	if err != nil {
		t.Fatal(err)
	}
	lease, err := sym.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()

	// Goroutine 1 starts blocking Close() while lease is held.
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- s.Close()
	}()
	// Wait until session is retired by Close().
	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := sym.WithAddress(func(uintptr) error { return nil }); errors.Is(err, ErrClosed) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Close did not retire session in time")
		}
		time.Sleep(time.Millisecond)
	}

	// Goroutine 2 joins via CloseContext with a short timeout and returns DeadlineExceeded.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := s.CloseContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("concurrent CloseContext = %v, want DeadlineExceeded", err)
	}

	// Releasing the lease unblocks the primary Close().
	if err := lease.Close(); err != nil {
		t.Fatalf("lease.Close: %v", err)
	}
	if err := <-closeDone; err != nil {
		t.Fatalf("primary Close: %v", err)
	}
}

func TestSessionCloseContextRetryDuringInitialization(t *testing.T) {
	s := New(Options{})
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		s.mu.Lock()
		defer s.mu.Unlock()
		_ = s.duringInitialization(nil, func() error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	defer func() {
		close(release)
		<-finished
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	for attempt := 1; attempt <= 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		err := s.CloseContext(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || s.ActiveCalls() != 1 {
			t.Fatalf("attempt %d with active initialization: got %v, want deadline exceeded", attempt, err)
		}
	}
}
