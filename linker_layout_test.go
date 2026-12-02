package dylib

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	examplecall "github.com/ramblelabs/dylib-go/examples/call"
	"github.com/ramblelabs/dylib-go/internal/native"
)

func TestSegmentPackingCompactnessAndWXSeparation(t *testing.T) {
	if !native.Available() {
		t.Skip("native memory mapping requires cgo or llgo")
	}
	page := uint64(os.Getpagesize())
	const count = 4096 // On 16 KiB pages, 1 page/section would exceed maxImage (64 MiB).
	o := &object{
		info:     Info{Name: "packed.o", Format: "ELF", Kind: "object", Arch: runtime.GOARCH, OS: runtime.GOOS, Bits: 64},
		sections: make([]*section, 1+count*3),
	}
	if runtime.GOARCH == "386" {
		o.info.Bits = 32
	}
	for i := 0; i < count; i++ {
		align := uint64(1) << uint(i%6) // 1, 2, 4, 8, 16, 32
		ro := &section{name: fmt.Sprintf(".rodata.%d", i), data: []byte{byte(i), 1, 2, 3}, size: 4, align: align}
		rx := &section{name: fmt.Sprintf(".text.%d", i), data: []byte{0x90, 0x90, 0x90, 0xc3}, size: 4, align: align, exec: true}
		rw := &section{name: fmt.Sprintf(".data.%d", i), data: []byte{4, 5, 6, byte(i)}, size: 4, align: align, write: true}
		o.sections[1+i*3] = ro
		o.sections[1+i*3+1] = rx
		o.sections[1+i*3+2] = rw
	}
	im, err := newImage([]*object{o}, map[string]definition{}, func(string) uintptr { return 0 }, nil, false, false, nil)
	if err != nil {
		t.Fatalf("newImage packed %d*3 sections: %v", count, err)
	}
	defer func() {
		if err := im.close(); err != nil {
			t.Fatalf("image close: %v", err)
		}
	}()
	if len(im.segments) != 3 {
		t.Fatalf("expected 3 W^X segments (RO/RX/RW), got %d: %+v", len(im.segments), im.segments)
	}
	if uint64(len(im.mem)) >= 4<<20 {
		t.Fatalf("packed image unexpectedly large: %d bytes", len(im.mem))
	}
	// Verify W^X page separation between segments, alignment, and distinct one-past-the-end addresses.
	seenPages := make(map[uint64]uint8) // page index -> 1:RO, 2:RX, 3:RW
	byClass := [3][]*section{}
	for _, s := range o.sections[1:] {
		if s.offset%s.align != 0 {
			t.Fatalf("section %s offset %#x not aligned to %d", s.name, s.offset, s.align)
		}
		var class uint8 = 1
		if s.exec {
			class = 2
		} else if s.write {
			class = 3
		}
		byClass[class-1] = append(byClass[class-1], s)
		firstPage := s.offset / page
		lastPage := (s.offset + s.size - 1) / page
		for p := firstPage; p <= lastPage; p++ {
			if prev, ok := seenPages[p]; ok && prev != class {
				t.Fatalf("W^X violation: page %d shared by class %d and %d", p, prev, class)
			}
			seenPages[p] = class
		}
	}
	for class, list := range byClass {
		for i := 1; i < len(list); i++ {
			prevEnd := list[i-1].offset + list[i-1].size
			if list[i].offset <= prevEnd {
				t.Fatalf("class %d: section %d start %#x aliases or precedes previous end %#x", class, i, list[i].offset, prevEnd)
			}
		}
	}
}

func TestNativeFunctionDataSectionsPacked(t *testing.T) {
	needNative(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "many.c")
	var code string
	code += "#include <stdint.h>\n"
	for i := 0; i < 64; i++ {
		code += fmt.Sprintf("static const int32_t k%d = %d;\n", i, i+1)
		code += fmt.Sprintf("static int32_t g%d = %d;\n", i, i)
		code += fmt.Sprintf("int32_t fn_%d(int32_t x) { g%d += k%d; return x + g%d; }\n", i, i, i, i)
	}
	code += "int32_t sum_all(int32_t a, int32_t b) {\n int32_t acc = a + b;\n"
	for i := 0; i < 64; i++ {
		code += fmt.Sprintf(" acc += fn_%d(0);\n", i)
	}
	code += " return acc;\n}\n"
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	obj := compile(t, src, filepath.Join(dir, "many.o"), "-ffunction-sections", "-fdata-sections")
	s := New(Options{})
	defer s.Close()
	if err := s.Load(obj); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := s.Link("sum_all"); err != nil {
		t.Fatalf("Link: %v", err)
	}
	sym, err := s.Resolve("sum_all")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want := int32(10 + 20)
	for i := 0; i < 64; i++ {
		want += int32(i + (i + 1))
	}
	var got int32
	if err := sym.WithAddress(func(addr uintptr) error {
		var err error
		got, err = examplecall.Int32(addr, 10, 20)
		return err
	}); err != nil {
		t.Fatalf("call: %v", err)
	}
	if got != want {
		t.Fatalf("sum_all(10, 20) = %d, want %d", got, want)
	}
}

func TestSegmentPackingPageBoundary(t *testing.T) {
	needNative(t)
	page := uint64(os.Getpagesize())
	// Put RW first in the input so the RO-to-RW boundary is introduced by
	// grouping, and use exact page sizes so rounding alone leaves no gap.
	rw := &section{name: "data", size: 16, align: 16, write: true}
	ro := &section{name: "rodata", size: page, align: 16}
	o := &object{
		info:     Info{Name: "boundary.o", Format: "Mach-O", Kind: "object", Arch: runtime.GOARCH, OS: runtime.GOOS},
		sections: []*section{nil, rw, ro},
	}
	im, err := newImage([]*object{o}, nil, nil, nil, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer im.close()
	if end := ro.offset + ro.size; rw.offset <= end {
		t.Fatalf("RW start %#x overlaps RO one-past-end %#x", rw.offset, end)
	}
}

func TestSegmentPackingCommonBoundary(t *testing.T) {
	needNative(t)
	page := uint64(os.Getpagesize())
	rw := &section{name: "data", size: page, align: 16, write: true}
	o := &object{
		info:     Info{Name: "common_boundary.o", Format: "Mach-O", Kind: "object", Arch: runtime.GOARCH, OS: runtime.GOOS, Bits: 64},
		sections: []*section{nil, rw},
		symbols: []symbol{
			{name: "rw_end", section: 1, value: page, global: true},
			{name: "common_a", section: -2, size: 8, align: 8, global: true},
			{name: "common_b", section: -2, size: 16, align: 0, global: true},
		},
	}
	if runtime.GOARCH == "386" {
		o.info.Bits = 32
	}
	defs, err := definitions([]*object{o})
	if err != nil {
		t.Fatal(err)
	}
	im, err := newImage([]*object{o}, defs, func(string) uintptr { return 0 }, nil, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer im.close()
	end := rw.offset + rw.size
	a, ok := im.common["common_a"]
	if !ok {
		t.Fatal("missing common_a allocation")
	}
	if a.offset <= end {
		t.Fatalf("first common offset %#x overlaps RW one-past-end %#x", a.offset, end)
	}
	if a.offset%8 != 0 {
		t.Fatalf("common_a offset %#x not aligned to 8", a.offset)
	}
	rwEndAddr, err := im.lookup("rw_end")
	if err != nil {
		t.Fatal(err)
	}
	commonAddr, err := im.lookup("common_a")
	if err != nil {
		t.Fatal(err)
	}
	if commonAddr <= rwEndAddr {
		t.Fatalf("common_a address %#x overlaps rw_end %#x", commonAddr, rwEndAddr)
	}
}

func TestSelectObjectsArchiveFirstProviderWins(t *testing.T) {
	hostFormat := map[string]string{"darwin": "Mach-O", "linux": "ELF", "windows": "COFF"}[runtime.GOOS]
	if hostFormat == "" {
		t.Skip("unsupported host")
	}
	bits := 64
	if runtime.GOARCH == "386" {
		bits = 32
	}
	makeObj := func(name, def, ref string) *file {
		o := &object{
			info:     Info{Name: name, Format: hostFormat, Kind: "object", Arch: runtime.GOARCH, OS: runtime.GOOS, Bits: bits},
			sections: []*section{nil, {name: ".text", size: 4, align: 4, exec: true, data: make([]byte, 4)}},
			symbols:  []symbol{{name: def, section: 1, global: true}},
		}
		if ref != "" {
			o.symbols = append(o.symbols, symbol{name: ref, section: 0, global: true})
			o.relocs = []relocation{{section: 1, offset: 0, typ: 1, symbol: 1, pair: -1}}
		}
		return &file{info: o.info, obj: o}
	}
	archive := &file{
		info: Info{Name: "lib.a", Format: "ar", Kind: "archive"},
		members: []*file{
			makeObj("first.o", "shared", "leaf"),
			makeObj("second.o", "shared", "unused_dep"),
			makeObj("leaf.o", "leaf", ""),
			makeObj("unused.o", "unused_sym", ""),
		},
	}
	s := New(Options{})
	s.files = []*file{archive}
	selected, err := s.selectObjects([]string{"shared"})
	if err != nil {
		t.Fatalf("selectObjects: %v", err)
	}
	if len(selected) != 2 || selected[0].info.Name != "first.o" || selected[1].info.Name != "leaf.o" {
		names := make([]string, len(selected))
		for i, o := range selected {
			names[i] = o.info.Name
		}
		t.Fatalf("selected = %v, want [first.o leaf.o]", names)
	}
}

func BenchmarkSelectObjectsLargeArchive(b *testing.B) {
	hostFormat := map[string]string{"darwin": "Mach-O", "linux": "ELF", "windows": "COFF"}[runtime.GOOS]
	if hostFormat == "" {
		b.Skip("unsupported host")
	}
	bits := 64
	if runtime.GOARCH == "386" {
		bits = 32
	}
	const total = 500
	const chain = 40
	members := make([]*file, 0, total)
	for i := 0; i < total; i++ {
		o := &object{
			info:     Info{Name: fmt.Sprintf("m%d.o", i), Format: hostFormat, Kind: "object", Arch: runtime.GOARCH, OS: runtime.GOOS, Bits: bits},
			sections: []*section{nil, {name: ".text", size: 4, align: 4, exec: true, data: make([]byte, 4)}},
			symbols:  []symbol{{name: fmt.Sprintf("sym_%d", i), section: 1, global: true}},
		}
		if i > 0 && i < chain {
			o.symbols = append(o.symbols, symbol{name: fmt.Sprintf("sym_%d", i-1), section: 0, global: true})
			o.relocs = []relocation{{section: 1, offset: 0, typ: 1, symbol: 1, pair: -1}}
		}
		members = append(members, &file{info: o.info, obj: o})
	}
	archive := &file{info: Info{Name: "big.a", Format: "ar", Kind: "archive"}, members: members}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := New(Options{})
		s.files = []*file{archive}
		selected, err := s.selectObjects([]string{fmt.Sprintf("sym_%d", chain-1)})
		if err != nil || len(selected) != chain {
			b.Fatalf("selectObjects: len=%d err=%v", len(selected), err)
		}
	}
}
