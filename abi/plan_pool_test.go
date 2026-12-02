package abi

import (
	"errors"
	"sync"
	"testing"
)

func TestPlanPoolValidationAndClosedState(t *testing.T) {
	var nilPool *PlanPool
	if nilPool.Size() != 0 {
		t.Fatalf("nil pool Size = %d, want 0", nilPool.Size())
	}
	if err := nilPool.Close(); err != nil {
		t.Fatalf("nil pool Close: %v", err)
	}
	if _, err := nilPool.Prepare(Signature{Result: I32}); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("nil pool Prepare: got %v, want ErrPoolClosed", err)
	}

	pool := NewPlanPool()
	if _, err := pool.Prepare(Signature{Result: Type(255)}); err == nil {
		t.Fatal("expected validation error for invalid signature")
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := pool.Prepare(Signature{Result: I32}); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("closed pool Prepare: got %v, want ErrPoolClosed", err)
	}
}

func TestPlanPoolPhysicalSharingAndConcurrency(t *testing.T) {
	if !Available() {
		pool := NewPlanPool()
		defer pool.Close()
		if _, err := pool.Prepare(Signature{Result: I32, Args: []Type{I32, I32}}); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("unavailable backend Prepare: got %v, want ErrUnavailable", err)
		}
		return
	}

	pool := NewPlanPool()
	defer pool.Close()

	// Two logically distinct signatures with identical physical ABIShape.
	pairA := TypeDesc{Type: Struct, RecordID: "PairA", Fields: []Field{{Name: "a", Type: TypeDesc{Type: I32}}, {Name: "b", Type: TypeDesc{Type: I32}}}}
	pairB := TypeDesc{Type: Struct, RecordID: "PairB", Fields: []Field{{Name: "x", Type: TypeDesc{Type: I32}}, {Name: "y", Type: TypeDesc{Type: I32}}}}
	sigA := Signature{Result: Struct, ResultType: &pairA, Args: []Type{Struct, Pointer}, ArgTypes: []TypeDesc{pairA, {Type: Pointer, Elem: &pairA}}}
	sigB := Signature{Result: Struct, ResultType: &pairB, Args: []Type{Struct, Pointer}, ArgTypes: []TypeDesc{pairB, {Type: Pointer}}, Convention: CDecl}

	const workers = 8
	plans := make([]*CallPlan, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sig := sigA
			if idx%2 == 1 {
				sig = sigB
			}
			plans[idx], errs[idx] = pool.Prepare(sig)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d Prepare: %v", i, err)
		}
	}
	if pool.Size() != 1 {
		t.Fatalf("pool.Size() = %d, want 1 shared physical prototype", pool.Size())
	}

	// Verify every checked-out plan shares the exact same underlying sharedCallBackend.
	firstBackend := plans[0].backend.(*sharedCallBackend)
	for i := 1; i < workers; i++ {
		got, ok := plans[i].backend.(*sharedCallBackend)
		if !ok || got != firstBackend {
			t.Fatalf("worker %d got distinct physical backend", i)
		}
	}

	// Close the pool BEFORE closing checked-out plans; plans stay alive until their own Close.
	if err := pool.Close(); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}
	if pool.Size() != 0 {
		t.Fatalf("pool.Size() after Close = %d, want 0", pool.Size())
	}
	firstBackend.mu.Lock()
	refs := firstBackend.refs
	firstBackend.mu.Unlock()
	if refs != workers {
		t.Fatalf("remaining shared refs after pool.Close = %d, want %d", refs, workers)
	}

	for _, plan := range plans {
		if err := plan.Close(); err != nil {
			t.Fatalf("plan.Close: %v", err)
		}
	}
	firstBackend.mu.Lock()
	refs = firstBackend.refs
	backend := firstBackend.backend
	firstBackend.mu.Unlock()
	if refs != 0 || backend != nil {
		t.Fatalf("expected physical backend released: refs=%d backend=%v", refs, backend)
	}
}
