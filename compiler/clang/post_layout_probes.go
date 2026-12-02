package clang

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// probePostLayout executes independent post-layout compiler checks in a single
// bounded parallel wave and merges header-dependent LLVM IR ABI probes into one
// compiler invocation. All probe inputs are built synchronously before spawning
// workers, and results/errors are applied in deterministic order afterward.
func (h *Header) probePostLayout(ctx context.Context, compiler, path string, flags []string) error {
	bitfieldSource, err := h.buildBitfieldProbeSource()
	if err != nil {
		return err
	}
	needTypedefABI := h.needsTypedefABIProbe()
	arm64Source, arm64Indexes := h.prepareBitfieldArgumentProbe()
	win386Source, win386Indexes, registerResults := h.prepareWin386RecordABIProbe()
	recordTypedefSource, typedefPairs := h.prepareRecordTypedefABIProbe()

	var irSource strings.Builder
	irSource.WriteString(arm64Source)
	irSource.WriteString(win386Source)
	irSource.WriteString(recordTypedefSource)

	needBitfields := bitfieldSource != ""
	needCombinedIR := irSource.Len() != 0

	active := 0
	if needBitfields {
		active++
	}
	if needTypedefABI {
		active++
	}
	if needCombinedIR {
		active++
	}
	if active == 0 {
		return ctx.Err()
	}

	var (
		bitfieldSyms  bitfieldSymbols
		bitfieldErr   error
		typedefABIErr error
		irData        []byte
		irErr         error
	)

	targetOS := h.Target.OS
	runCombinedIR := func(runCtx context.Context) ([]byte, error) {
		args := append(append([]string(nil), flags...), "-x", "c", "-std=c17", "-include", path, "-O0", "-S", "-emit-llvm", "-o", "-", "-")
		return runCompiler(runCtx, compiler, args, irSource.String(), maxASTSize)
	}

	if active == 1 {
		switch {
		case needBitfields:
			bitfieldSyms, bitfieldErr = compileBitfieldProbe(ctx, compiler, path, flags, bitfieldSource, targetOS)
		case needTypedefABI:
			typedefABIErr = runTypedefABIProbe(ctx, compiler, flags)
		case needCombinedIR:
			irData, irErr = runCombinedIR(ctx)
		}
	} else {
		probeCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		var wg sync.WaitGroup
		if needBitfields {
			wg.Add(1)
			go func() {
				defer wg.Done()
				bitfieldSyms, bitfieldErr = compileBitfieldProbe(probeCtx, compiler, path, flags, bitfieldSource, targetOS)
				if bitfieldErr != nil {
					cancel()
				}
			}()
		}
		if needTypedefABI {
			wg.Add(1)
			go func() {
				defer wg.Done()
				typedefABIErr = runTypedefABIProbe(probeCtx, compiler, flags)
				if typedefABIErr != nil {
					cancel()
				}
			}()
		}
		if needCombinedIR {
			wg.Add(1)
			go func() {
				defer wg.Done()
				irData, irErr = runCombinedIR(probeCtx)
				if irErr != nil {
					cancel()
				}
			}()
		}
		wg.Wait()
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := firstProbeError(bitfieldErr, typedefABIErr, irErr); err != nil {
		return err
	}
	if needBitfields {
		if err := h.applyBitfieldSymbols(bitfieldSyms); err != nil {
			return err
		}
	}
	if needCombinedIR {
		ir := string(irData)
		if len(arm64Indexes) != 0 {
			if err := h.applyBitfieldArgumentProbe(ir, arm64Indexes); err != nil {
				return err
			}
		}
		if len(win386Indexes) != 0 {
			if err := h.applyWin386RecordABIProbe(ir, win386Indexes, registerResults); err != nil {
				return err
			}
		}
		if len(typedefPairs) != 0 {
			if err := applyRecordTypedefABIProbe(ir, typedefPairs); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

// firstProbeError reports the first non-cancellation failure in deterministic
// order so sibling probe cancellations never hide the root cause.
func firstProbeError(errs ...error) error {
	for _, err := range errs {
		if err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
