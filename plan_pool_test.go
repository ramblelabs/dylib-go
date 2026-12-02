package dylib

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ramblelabs/dylib-go/abi"
)

func TestSessionBindWithSharedPlanPool(t *testing.T) {
	needNative(t)
	if !abi.Available() {
		t.Skip("dynamic binding requires -tags libffi")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "pool.c")
	code := `#include <stdint.h>
struct Pair { int32_t a; int32_t b; };
int32_t add_i32(int32_t a, int32_t b) { return a + b; }
struct Pair swap_pair(struct Pair p) { struct Pair out = {p.b, p.a}; return out; }
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	obj := compile(t, src, filepath.Join(dir, "pool.o"))

	pool := abi.NewPlanPool()
	defer pool.Close()

	pairA := abi.TypeDesc{Type: abi.Struct, RecordID: "PairA", Fields: []abi.Field{{Name: "a", Type: abi.TypeDesc{Type: abi.I32}}, {Name: "b", Type: abi.TypeDesc{Type: abi.I32}}}}
	pairB := abi.TypeDesc{Type: abi.Struct, RecordID: "PairB", Fields: []abi.Field{{Name: "x", Type: abi.TypeDesc{Type: abi.I32}}, {Name: "y", Type: abi.TypeDesc{Type: abi.I32}}}}

	// Session 1 binds both signatures, runs native calls, and closes.
	s1 := New(Options{PlanPool: pool})
	if err := s1.Load(obj); err != nil {
		t.Fatal(err)
	}
	f1Add, err := s1.Bind("add_i32", abi.Signature{Result: abi.I32, Args: []abi.Type{abi.I32, abi.I32}})
	if err != nil {
		t.Fatal(err)
	}
	f1Swap, err := s1.Bind("swap_pair", abi.Signature{Result: abi.Struct, ResultType: &pairA, Args: []abi.Type{abi.Struct}, ArgTypes: []abi.TypeDesc{pairA}})
	if err != nil {
		t.Fatal(err)
	}
	if pool.Size() != 2 {
		t.Fatalf("pool.Size() after s1 = %d, want 2", pool.Size())
	}
	v, err := f1Add.Call(abi.Int32(20), abi.Int32(22))
	if err != nil || int32(v.Bits) != 42 {
		t.Fatalf("s1 add_i32: %+v, %v", v, err)
	}
	inA, err := abi.StructValue(pairA, abi.Int32(10), abi.Int32(32))
	if err != nil {
		t.Fatal(err)
	}
	outA, err := f1Swap.Call(inA)
	if err != nil || outA.Aggregate == nil || len(outA.Aggregate.Fields) != 2 || int32(outA.Aggregate.Fields[0].Bits) != 32 || int32(outA.Aggregate.Fields[1].Bits) != 10 {
		t.Fatalf("s1 swap_pair: %+v, %v", outA, err)
	}
	if err := s1.Close(); err != nil {
		t.Fatalf("s1.Close: %v", err)
	}
	// Closing Session 1 leaves pooled prototypes warm for subsequent sessions.
	if pool.Size() != 2 {
		t.Fatalf("pool.Size() after s1.Close = %d, want 2", pool.Size())
	}

	// Session 2 reuses the same physical prototypes with renamed struct metadata.
	s2 := New(Options{PlanPool: pool})
	defer s2.Close()
	if err := s2.Load(obj); err != nil {
		t.Fatal(err)
	}
	f2Swap, err := s2.Bind("swap_pair", abi.Signature{Result: abi.Struct, ResultType: &pairB, Args: []abi.Type{abi.Struct}, ArgTypes: []abi.TypeDesc{pairB}})
	if err != nil {
		t.Fatal(err)
	}
	if pool.Size() != 2 {
		t.Fatalf("pool.Size() after s2 compatible bind = %d, want 2", pool.Size())
	}

	// Close the pool while Session 2 is still active; Session 2's bound function stays usable.
	if err := pool.Close(); err != nil {
		t.Fatalf("pool.Close: %v", err)
	}
	inB, err := abi.StructValue(pairB, abi.Int32(7), abi.Int32(35))
	if err != nil {
		t.Fatal(err)
	}
	outB, err := f2Swap.Call(inB)
	if err != nil || outB.Aggregate == nil || int32(outB.Aggregate.Fields[0].Bits) != 35 || int32(outB.Aggregate.Fields[1].Bits) != 7 {
		t.Fatalf("s2 swap_pair after pool.Close: %+v, %v", outB, err)
	}
	// Binding a new uncached shape against a closed pool returns abi.ErrPoolClosed.
	if _, err := s2.Bind("add_i32", abi.Signature{Result: abi.I32, Args: []abi.Type{abi.I32, abi.I32}}); !errors.Is(err, abi.ErrPoolClosed) {
		t.Fatalf("Bind against closed pool: got %v, want ErrPoolClosed", err)
	}
}
