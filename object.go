// Package dylib loads native object files, archives and shared libraries.
// Parsing and relocation are implemented in Go. Native calls use a small C ABI
// bridge, which can also be compiled by llgo.
package dylib

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ramblelabs/dylib-go/peinfo"
)

// Info describes a file without loading or executing it. Unsupported lists features
// that prevent direct object linking in this implementation, not parser errors.
type Info struct {
	Name        string          `json:"name"`
	Format      string          `json:"format"`
	Kind        string          `json:"kind"`
	Arch        string          `json:"arch,omitempty"`
	OS          string          `json:"os,omitempty"`
	CPUSubtype  uint32          `json:"cpu_subtype,omitempty"`
	Bits        int             `json:"bits,omitempty"`
	Thin        bool            `json:"thin,omitempty"`
	Symbols     []SymbolInfo    `json:"symbols,omitempty"`
	Imports     []ImportInfo    `json:"imports,omitempty"`
	Members     []Info          `json:"members,omitempty"`
	Unsupported []string        `json:"unsupported,omitempty"`
	PEImports   *peinfo.Imports `json:"pe_imports,omitempty"`
}

type SymbolInfo struct {
	Name    string `json:"name"`
	Defined bool   `json:"defined"`
	Weak    bool   `json:"weak,omitempty"`
}

// ImportInfo describes a decoded COFF import without opening its DLL.
type ImportInfo struct {
	DLL     string `json:"dll"`
	Symbol  string `json:"symbol"`         // Normalized public linker name.
	Name    string `json:"name,omitempty"` // DLL export name, absent for ordinals.
	Ordinal uint16 `json:"ordinal,omitempty"`
	Kind    string `json:"kind"`            // code, data, or const.
	Delay   bool   `json:"delay,omitempty"` // Requires an explicit delay-import mode.
}

// Inspect reads metadata only; it can inspect foreign targets on any host.
// Thin archives also read their referenced external files.
func Inspect(path string) (Info, error) {
	b, err := readFile(path)
	if err != nil {
		return Info{}, err
	}
	f, err := parse(path, b)
	if err != nil {
		return Info{}, err
	}
	if f.info.Format == "PE" {
		imports, err := peinfo.Inspect(b)
		if err != nil {
			return Info{}, fmt.Errorf("%s: %w", path, err)
		}
		f.info.PEImports = &imports
	}
	return f.info, nil
}

// InspectBytes reads metadata from an in-memory object, archive, universal
// container, or PE/ELF/Mach-O shared image without reading from disk. Thin
// archives are rejected because their external members require a file path.
func InspectBytes(name string, data []byte) (Info, error) {
	if name == "" || strings.IndexByte(name, 0) >= 0 {
		return Info{}, fmt.Errorf("invalid input name")
	}
	if len(data) > maxFile {
		return Info{}, fmt.Errorf("%s: file too large", name)
	}
	f, err := parseBytes(name, data)
	if err != nil {
		return Info{}, err
	}
	if f.info.Format == "PE" {
		imports, err := peinfo.Inspect(data)
		if err != nil {
			return Info{}, fmt.Errorf("%s: %w", name, err)
		}
		f.info.PEImports = &imports
	}
	return f.info, nil
}

const maxFile = 256 << 20
const maxImage = 64 << 20

func readFile(path string) ([]byte, error) { return readFileLimit(path, maxFile) }

func readFileLimit(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() < 0 || st.Size() > limit {
		return nil, fmt.Errorf("%s: expected regular file of at most %d bytes", path, limit)
	}
	b := make([]byte, st.Size()+1)
	n, err := io.ReadFull(f, b)
	if err == nil {
		if int64(n) > limit {
			return nil, fmt.Errorf("%s: expected regular file of at most %d bytes", path, limit)
		}
		rest, restErr := io.ReadAll(io.LimitReader(f, limit-int64(n)+1))
		if restErr != nil {
			return nil, restErr
		}
		b = append(b, rest...)
		if int64(len(b)) > limit {
			return nil, fmt.Errorf("%s: expected regular file of at most %d bytes", path, limit)
		}
		return b, nil
	}
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return b[:n], nil
	}
	return nil, err
}

type file struct {
	info    Info
	obj     *object
	members []*file
	slices  []*file // Universal Mach-O alternatives, separate from ar members.
}
type object struct {
	info                    Info
	inputOrder, memberOrder int        // Original session/file order, independent of archive extraction.
	directory               string     // Search origin for DLL dependencies of staged imports.
	timestamp               uint32     // COFF header time stamp, used by NEWEST COMDAT selection.
	originalBase            uint64     // Mach-O's preferred __TEXT address; usually zero in objects.
	sections                []*section // Original section indices (zero reserved).
	symbols                 []symbol   // Original symbol table indices.
	relocs                  []relocation
	groups                  []sectionGroup
	machoAtoms              []machoCoalescedAtom // Proven weak subsections; immutable across link attempts.
	coffImportGroup         []*object            // A validated cross-object directory is selected atomically.
}

// ELF COMDAT groups and COFF COMDAT sections share selection and discard rules.
// COFF association is an original section index within the same object.
type sectionGroup struct {
	key       string
	local     bool // A static COFF leader has object scope, never a global key.
	sections  []int
	selection uint8 // COFF selections 1..7; ELF COMDAT uses ANY=2.
	parent    int
}
type section struct {
	name                  string
	data                  []byte
	size, align, original uint64
	tail                  uint64 // Zero native padding, e.g. an ELF frame terminator.
	exec, write           bool
	offset                uint64 // Assigned only in the private image built by Link.
	lifecycle             lifecycleKind
	priority              uint32
	legacyLifecycle       bool   // ELF .ctors/.dtors: reverse entries and -1 sentinels.
	initOffsets           bool   // Mach-O linker-resolved uint32 image-relative entries.
	startup               bool   // Executable ELF .init/.fini fragment, joined before invocation.
	nativeTLS             uint32 // ELF template data (1)/zero fill (2), or Mach-O thread data (0x11), zero fill (0x12), TLV descriptors (0x13), or COFF template data (0x100).
}

// section: 0 undefined, -1 absolute, -2 common, -3 ignored/debug, -4 DLL import,
// -5 forwarding definition.
type symbol struct {
	name               string
	section            int
	value, size, align uint64
	global, weak       bool
	tls                bool // ELF STT_TLS; its value is a template offset, never a process address.
	alias              *weakAlias
	forward            *symbolForward
	imported           *coffImportSymbol
}

// A forwarding definition owns its name but takes the address of its target.
// Unlike a COFF weak fallback, it cannot be overridden by an external address.
type symbolForward struct {
	target  int
	offset  uint64
	storage bool // Public Mach-O alias of a bounded atom, rather than N_INDR.
}

// COFF weak externals reference a fallback by original symbol-table index.
type weakAlias struct {
	target int
	search uint32 // NOLIBRARY=1, LIBRARY=2, ALIAS=3.
}
type relocation struct {
	section  int
	offset   uint64
	typ      uint32
	symbol   int
	addend   int64
	width    int
	pcrel    bool
	local    bool // Mach-O section ordinal instead of symbol-table index.
	implicit bool // ELF REL takes its addend from the relocated word.
	pair     int  // Mach-O subtractor: minuend; -1 otherwise.

	targetOffset uint64 // Mach-O atom offset applied before GOT/indirect binding.
}

func parse(name string, b []byte) (*file, error)      { return parseInput(name, b, true) }
func parseBytes(name string, b []byte) (*file, error) { return parseInput(name, b, false) }

func parseInput(name string, b []byte, allowThin bool) (*file, error) {
	if len(b) > maxFile {
		return nil, fmt.Errorf("%s: file too large", name)
	}
	var f *file
	var err error
	switch {
	case bytes.HasPrefix(b, []byte("!<arch>\n")):
		f, err = parseArchive(name, b)
	case bytes.HasPrefix(b, []byte("!<thin>\n")):
		if !allowThin {
			err = fmt.Errorf("thin archives require a file path; use Load or Inspect")
		} else {
			f, err = parseThinArchive(name, b)
		}
	case bytes.HasPrefix(b, []byte("\x7fELF")):
		f, err = parseELF(name, b)
	case len(b) >= 4 && (binary.LittleEndian.Uint32(b) == 0xfeedfacf || binary.LittleEndian.Uint32(b) == 0xfeedface || binary.BigEndian.Uint32(b) == 0xfeedfacf || binary.BigEndian.Uint32(b) == 0xfeedface):
		f, err = parseMachO(name, b)
	case len(b) >= 4 && (binary.BigEndian.Uint32(b) == 0xcafebabe || binary.BigEndian.Uint32(b) == 0xcafebabf):
		f, err = parseUniversal(name, b)
	case bytes.HasPrefix(b, []byte("MZ")) || len(b) >= 20 && (binary.LittleEndian.Uint16(b) == 0x8664 || binary.LittleEndian.Uint16(b) == 0xaa64 || binary.LittleEndian.Uint16(b) == 0x14c):
		f, err = parseCOFF(name, b)
	case len(b) >= 4 && binary.LittleEndian.Uint32(b) == 0xffff0000:
		if len(b) >= 6 && binary.LittleEndian.Uint16(b[4:]) == 0 {
			f, err = parseCOFFImport(name, b)
		} else {
			f, err = parseCOFF(name, b)
		}
	case bytes.HasPrefix(b, []byte("BC\xc0\xde")) || bytes.HasPrefix(b, []byte{0xde, 0xc0, 0x17, 0x0b}):
		err = fmt.Errorf("LLVM bitcode: compile to a native object with clang -c first")
	default:
		err = fmt.Errorf("unsupported file format (OMF, Go gc archives, Wasm and raw IR are not native objects)")
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return f, nil
}

func finish(o *object) *file {
	for _, s := range o.symbols {
		if s.global && s.name != "" {
			o.info.Symbols = append(o.info.Symbols, SymbolInfo{s.name, s.section != 0 && s.section != -3, s.weak})
		}
	}
	return &file{info: o.info, obj: o}
}

func (o *object) unsupported(s string) { o.info.Unsupported = append(o.info.Unsupported, s) }

func validSection(s *section) error {
	if s.size > maxImage || s.align > maxImage || s.align != 0 && s.align&(s.align-1) != 0 {
		return fmt.Errorf("section %s: invalid size/alignment", s.name)
	}
	if uint64(len(s.data)) > s.size {
		return fmt.Errorf("section %s: data exceeds size", s.name)
	}
	if s.exec && s.write {
		return fmt.Errorf("section %s requests writable executable memory", s.name)
	}
	return nil
}
