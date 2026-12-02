package clang

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestFirstProbeErrorPrefersRootCause(t *testing.T) {
	if err := firstProbeError(nil, nil, nil); err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
	root := errors.New("probe failed")
	second := errors.New("second failed")
	canceled := fmt.Errorf("clang: %w", context.Canceled)
	if err := firstProbeError(canceled, errTypedefABI, canceled); !errors.Is(err, errTypedefABI) {
		t.Fatalf("got %v, want errTypedefABI over sibling cancellation", err)
	}
	if err := firstProbeError(root, second, nil); !errors.Is(err, root) {
		t.Fatalf("got %v, want deterministic first error", err)
	}
	if err := firstProbeError(nil, canceled, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled when no other error exists", err)
	}
}

func TestPostLayoutProbesMergedAndConcurrent(t *testing.T) {
	compiler := typedefCompilerTool(t)
	source := `
typedef unsigned long long aligned16_u64 __attribute__((aligned(16)));
typedef int aligned1_i32 __attribute__((aligned(1)));
struct BitTypedefRecord {
    aligned16_u64 a : 8;
    aligned1_i32 b : 8;
    unsigned int c;
};
typedef struct BitTypedefRecord AlignedAlias __attribute__((aligned(16)));
struct BitTypedefRecord combine_bits(struct BitTypedefRecord v, AlignedAlias *p);
`
	header := headerFile(t, source)

	targets := []string{
		"x86_64-unknown-linux-gnu",
		"aarch64-unknown-linux-gnu",
		"arm64-apple-macosx11",
		"i686-pc-windows-msvc",
	}
	for _, triple := range targets {
		t.Run(triple, func(t *testing.T) {
			flags := []string{"-ffreestanding"}
			parsed, err := Parse(context.Background(), header, Options{
				Compiler:  compiler,
				Target:    triple,
				Flags:     flags,
				Functions: []string{"combine_bits"},
			})
			if triple == "x86_64-unknown-linux-gnu" && errors.Is(err, errTypedefABI) {
				// Older Clang versions fail the SysV typedef ABI probe. The
				// concurrent pipeline must return that error even if siblings
				// are canceled. Check the same capability in isolation.
				probeFlags := append([]string{"--target=" + triple}, flags...)
				if probeErr := runTypedefABIProbe(context.Background(), compiler, probeFlags); !errors.Is(probeErr, errTypedefABI) {
					t.Fatalf("isolated typedef ABI probe = %v, merged parse = %v", probeErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse(%s): %v", triple, err)
			}
			if len(parsed.Records) != 1 {
				t.Fatalf("expected 1 record, got %d", len(parsed.Records))
			}
			rec := parsed.Records[0]
			if len(rec.Bitfields) != 2 {
				t.Fatalf("expected 2 bitfields, got %d", len(rec.Bitfields))
			}
			for _, bf := range rec.Bitfields {
				if len(bf.Mask) == 0 {
					t.Fatalf("missing bitfield mask for %s", triple)
				}
			}
			if len(rec.TypedefAlignments) != 1 || rec.TypedefAlignments[0].Name != "AlignedAlias" {
				t.Fatalf("missing record typedef alignment: %+v", rec.TypedefAlignments)
			}
			arm64Src, arm64Idx := parsed.prepareBitfieldArgumentProbe()
			win386Src, win386Idx, _ := parsed.prepareWin386RecordABIProbe()
			typedefSrc, typedefPairs := parsed.prepareRecordTypedefABIProbe()
			if len(typedefPairs) == 0 || typedefSrc == "" {
				t.Fatalf("expected record typedef probe for %s", triple)
			}
			if triple == "aarch64-unknown-linux-gnu" && (len(arm64Idx) == 0 || !strings.Contains(arm64Src, "dylib_record_0_argument")) {
				t.Fatalf("expected Linux ARM64 bitfield argument probe to merge with record typedef probe")
			}
			if triple == "i686-pc-windows-msvc" && (len(win386Idx) == 0 || !strings.Contains(win386Src, "dylib_record_0_argument")) {
				t.Fatalf("expected Windows i386 record ABI probe to merge with record typedef probe")
			}
			if triple == "x86_64-unknown-linux-gnu" && !parsed.needsTypedefABIProbe() {
				t.Fatalf("expected SysV AMD64 typedef ABI probe")
			}
		})
	}
}
