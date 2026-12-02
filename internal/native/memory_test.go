//go:build darwin || linux || windows

package native

import (
	"os"
	"testing"
)

func TestProtectRejectsWritableExecutable(t *testing.T) {
	mem, err := Alloc(os.Getpagesize())
	if err != nil {
		t.Fatalf("Alloc: %v", err)
	}
	defer func() {
		if err := Free(mem); err != nil {
			t.Errorf("Free: %v", err)
		}
	}()
	if err := Protect(mem, true, true); err == nil {
		t.Fatalf("expected Protect(exec=true, write=true) to fail")
	}
	if err := Protect(mem, false, false); err != nil {
		t.Fatalf("Protect read-only: %v", err)
	}
	if err := Protect(mem, true, false); err != nil {
		t.Fatalf("Protect read-exec: %v", err)
	}
	if err := Protect(nil, false, false); err != nil {
		t.Fatalf("Protect empty slice: %v", err)
	}
	if err := Free(nil); err != nil {
		t.Fatalf("Free empty slice: %v", err)
	}
}
