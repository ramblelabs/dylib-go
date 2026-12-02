// Package clang extracts explicit C declarations with an optional external Clang
// compiler. It does not infer signatures from object symbols or link runtimes.
package clang

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/ramblelabs/dylib-go/abi"
	"github.com/ramblelabs/dylib-go/compiler/internal/clangcmd"
)

// Options selects a C compiler, target, preprocessing flags and explicit names.
// Target defaults to the qualified native host target. Flags must match those
// used to build the exports, and Compiler must follow the producer calling ABI;
// use Target rather than a target override in Flags.
type Options struct {
	Compiler  string // Clang executable, default clang; never a shell command.
	Target    string
	Flags     []string
	Functions []string
	// NominalRecords preserves the canonical C record spelling in RecordID.
	// Distinct declarations can then share logical fields without conflating
	// native layouts. The default retains structural descriptor compatibility.
	NominalRecords bool
}

type Target struct {
	Triple      string
	OS, Arch    string
	PointerSize int
}

// CheckHost checks the complete target identity and native pointer width. It
// validates the target only; each call backend must also validate its own types.
func (t Target) CheckHost() error {
	target, err := parseTarget(t.Triple, t.PointerSize)
	if err != nil || target != t || t.OS != runtime.GOOS || t.Arch != runtime.GOARCH || t.PointerSize != strconv.IntSize/8 {
		return fmt.Errorf("clang: declaration target does not match %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return nil
}

// Declaration describes a C name, the loader's object symbol spelling and a
// fixed signature or variadic prefix. It does not establish that an image exports
// the symbol, or describe native pointer ownership.
type Declaration struct {
	Name, Symbol string
	Signature    abi.Signature
	// FunctionPointers records prototypes for native addresses, not registrations.
	FunctionPointers []FunctionPointer
}

type Header struct {
	Target    Target
	Functions []Declaration
	Records   []Record
}

// Lookup returns an independent declaration snapshot, including its signature.
func (h *Header) Lookup(name string) (Declaration, error) {
	if h != nil {
		if err := h.validateDescriptions(); err != nil {
			return Declaration{}, err
		}
		for _, function := range h.Functions {
			if function.Name == name {
				return function.clone(), nil
			}
		}
	}
	return Declaration{}, fmt.Errorf("clang: no declaration for %q", name)
}

// ForHost rejects foreign targets and compiler/backend record layout mismatches
// before returning a call declaration. Record checks require the native backend.
// The loaded export must still match the header and preprocessing flags.
func (h *Header) ForHost(name string) (Declaration, error) {
	if h == nil {
		return Declaration{}, fmt.Errorf("clang: nil header")
	}
	if err := h.Target.CheckHost(); err != nil {
		return Declaration{}, err
	}
	declaration, err := h.Lookup(name)
	if err != nil {
		return Declaration{}, err
	}
	if declaration.Signature.Convention == abi.VectorCall {
		return Declaration{}, fmt.Errorf("clang: vectorcall requires CgoSource for Go or llgo")
	}
	if declaration.Signature.Convention == abi.ThisCall && declaration.Signature.Result == abi.Struct {
		return Declaration{}, fmt.Errorf("clang: thiscall struct results require CgoSource")
	}
	if err := h.validateHostRecords(declaration.Signature); err != nil {
		return Declaration{}, err
	}
	if err := h.validateHostFunctionPointers(declaration.FunctionPointers); err != nil {
		return Declaration{}, err
	}
	return declaration, nil
}

// WithTail adds concrete variadic argument descriptors to a declaration prefix.
// Ordinary declarations reject tails. abi.Prepare performs C default promotions.
func (d Declaration) WithTail(types ...abi.Type) (Declaration, error) {
	if err := (&Header{Functions: []Declaration{d}}).validateDescriptions(); err != nil {
		return Declaration{}, err
	}
	d = d.clone()
	if !d.Signature.Variadic || len(d.Signature.Args) != d.Signature.FixedArgs {
		return Declaration{}, fmt.Errorf("clang: expected an unexpanded variadic prefix")
	}
	d.Signature.Args = append(d.Signature.Args, types...)
	if len(d.Signature.ArgTypes) != 0 {
		for _, typ := range types {
			d.Signature.ArgTypes = append(d.Signature.ArgTypes, abi.TypeDesc{Type: typ})
		}
	}
	if err := d.Signature.Validate(); err != nil {
		return Declaration{}, err
	}
	return d, nil
}

const maxHeaderSize = 16 << 20
const maxASTSize = 32 << 20
const maxDiagnostics = clangcmd.DiagnosticsLimit
const maxFunctions = 256

// Parse asks Clang to preprocess a C17 header and evaluate primitive size probes.
// It extracts only requested external prototypes, supported scalars/typedefs/enums,
// ordinary and explicitly packed records, array members, pointers and
// function-pointer prototypes. Record layouts are compiler evaluated; ForHost
// checks the native backend before calls. Packed records require CgoSource for
// Go or llgo. Named integral/Boolean bitfields use compiler byte-mask probes;
// unnamed/zero-width fields retain their declaration positions. These also
// require CgoSource. Numeric/type-based member alignment and omitted GNU aligned
// arguments are compiler evaluated and preserved by CgoSource, including explicit
// packing on ordinary named members. Enums use compiler-confirmed compatible
// integer types; attributed
// enum alignment must match the native integer. Global default packing,
// pragma-packed records and
// bitfields use C bridges, including over-aligned pragma members, allocation
// units, zero-width boundaries and nested values.
// Scalar/enum/native-address typedef alignment preserves raised/lowered requests
// and alias chains through C bridges, including fixed-array leaves. Whole-array
// aliases preserve independent alignment at each nested array layer. GNU AMD64
// records require compiler-probed Clang 19-compatible SysV lowering. Aligned
// scalar/enum typedef bitfields use observed allocation units and argument
// alignment. Aligned record aliases retain separate canonical-body metadata.
// Plain Darwin ARM64 unnamed bitfields use compiler-measured byte facades.
// Unions, other attributed
// records/fields/typedefs, inline/static
// functions and unsupported calling conventions are rejected. Headers and their includes
// must stay stable during parsing, along with response/configuration files;
// Clang reads them at their original paths.
func Parse(ctx context.Context, path string, opts Options) (*Header, error) {
	if ctx == nil {
		return nil, fmt.Errorf("clang: nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	opts.Functions = append([]string(nil), opts.Functions...)
	if len(opts.Functions) == 0 || len(opts.Functions) > maxFunctions {
		return nil, fmt.Errorf("clang: request 1-%d explicit function names", maxFunctions)
	}
	seen := make(map[string]bool)
	for _, name := range opts.Functions {
		if !cIdentifier(name) || seen[name] {
			return nil, fmt.Errorf("clang: invalid or duplicate function name %q", name)
		}
		seen[name] = true
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	stat, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() > maxHeaderSize {
		return nil, fmt.Errorf("clang: expected regular header of at most %d bytes", maxHeaderSize)
	}
	compiler := opts.Compiler
	if compiler == "" {
		compiler = "clang"
	}
	compiler, err = exec.LookPath(compiler)
	if err != nil {
		return nil, err
	}
	target := opts.Target
	if target == "" {
		target = nativeTriple()
		if target == "" {
			return nil, fmt.Errorf("clang: unqualified host; specify a target for inspection")
		}
	}
	flags := append(append([]string(nil), opts.Flags...), "--target="+target)
	triple, err := runCompiler(ctx, compiler, append(append([]string(nil), flags...), "-dumpmachine"), "", 4096)
	if err != nil {
		return nil, err
	}
	args := append(flags, "-x", "c", "-std=c17", "-include", path, "-Xclang", "-ast-dump=json", "-fsyntax-only", "-")
	data, err := runCompiler(ctx, compiler, args, functionProbes(opts.Functions), maxASTSize)
	if err != nil {
		return nil, err
	}
	var fields map[recordField]recordFieldProbe
	var packings map[string]uint64
	var defaultPacking *uint64
	var header *Header
	for {
		header, err = decodeNominalDeclarations(data, string(triple), opts.Functions, fields, opts.NominalRecords, recordPackingPolicy{defaultCap: defaultPacking, pragmas: packings})
		if errors.Is(err, errDefaultPacking) && defaultPacking == nil {
			packing, probeErr := compilerDefaultPacking(ctx, compiler, path, flags)
			if probeErr != nil {
				return nil, probeErr
			}
			defaultPacking = &packing
			continue
		}
		if errors.Is(err, errRecordPacking) && packings == nil {
			probes, keys, probeErr := recordPackingProbes(data)
			if probeErr != nil {
				return nil, probeErr
			}
			packingArgs := append(append([]string(nil), flags...), "-x", "c", "-std=c17", "-include", path, "-fno-color-diagnostics", "-Xclang", "-ast-dump", "-fsyntax-only", "-")
			text, probeErr := runCompiler(ctx, compiler, packingArgs, probes, maxASTSize)
			if probeErr != nil {
				return nil, probeErr
			}
			packings, probeErr = decodePackingProbes(text, keys)
			if probeErr != nil {
				return nil, probeErr
			}
			continue
		}
		if (errors.Is(err, errRecordFieldTypes) || errors.Is(err, errEnumTypes)) && fields == nil {
			enums, probeErr := enumProbes(data)
			if probeErr != nil {
				return nil, probeErr
			}
			probes, keys, probeErr := recordFieldProbes(data)
			if probeErr != nil {
				return nil, probeErr
			}
			data, err = runCompiler(ctx, compiler, args, functionProbes(opts.Functions)+enums+probes, maxASTSize)
			if err != nil {
				return nil, err
			}
			fields, err = decodeFieldProbes(data, keys)
			if err != nil {
				return nil, err
			}
			continue
		}
		break
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(header.Records) != 0 {
		data, err := runCompiler(ctx, compiler, args, header.recordProbes(), maxASTSize)
		if err != nil {
			return nil, err
		}
		if err := header.decodeRecordLayouts(data); err != nil {
			return nil, err
		}
		if err := header.probePostLayout(ctx, compiler, path, flags); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return header, nil
}

func nativeTriple() string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64", "386": "i686"}[runtime.GOARCH]
	if arch == "" {
		return ""
	}
	switch runtime.GOOS {
	case "linux":
		return arch + "-unknown-linux-gnu"
	case "windows":
		return arch + "-pc-windows-msvc"
	case "darwin":
		if runtime.GOARCH == "386" {
			return ""
		}
		if arch == "aarch64" {
			arch = "arm64"
		}
		return arch + "-apple-macosx11"
	}
	return ""
}

func cIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(i != 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
