package dylib

import (
	"os"
	"path/filepath"
	"testing"
)

func FuzzInspectBytes(f *testing.F) {
	// Seed magic headers for every container/object format plus malformed edge cases.
	f.Add([]byte{})
	f.Add([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0})
	f.Add([]byte{0x7f, 'E', 'L', 'F', 1, 1, 1, 0})
	f.Add([]byte{0xcf, 0xfa, 0xed, 0xfe, 0x0c, 0x00, 0x00, 0x01})
	f.Add([]byte{0xce, 0xfa, 0xed, 0xfe, 0x07, 0x00, 0x00, 0x00})
	f.Add([]byte{0xca, 0xfe, 0xba, 0xbe, 0x00, 0x00, 0x00, 0x01})
	f.Add([]byte{0xca, 0xfe, 0xba, 0xbf, 0x00, 0x00, 0x00, 0x01})
	f.Add([]byte("!<arch>\n"))
	f.Add([]byte("!<thin>\n"))
	f.Add([]byte{0x64, 0x86, 0x00, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	f.Add([]byte{0x64, 0xaa, 0x00, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	f.Add([]byte{0x4c, 0x01, 0x00, 0x00, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	f.Add([]byte{0x00, 0x00, 0xff, 0xff, 0x00, 0x00, 0x64, 0x86}) // COFF short import header
	f.Add([]byte{0x00, 0x00, 0xff, 0xff, 0x02, 0x00, 0x64, 0x86}) // COFF bigobj header
	f.Add([]byte("MZ\x90\x00"))
	f.Add([]byte("BC\xc0\xde"))

	// Seed real committed COFF import archives from testdata.
	if matches, err := filepath.Glob(filepath.Join("testdata", "coffimports", "*.a")); err == nil {
		for _, path := range matches {
			if data, err := os.ReadFile(path); err == nil && len(data) <= 256<<10 {
				f.Add(data)
			}
		}
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			return
		}
		_, err := InspectBytes("fuzz.bin", data)
		if err != nil {
			return
		}
		parsed, err := parseBytes("fuzz.bin", data)
		if err != nil || parsed == nil {
			return
		}
		var objs []*object
		if parsed.obj != nil {
			objs = append(objs, parsed.obj)
		}
		for _, member := range parsed.members {
			if member != nil && member.obj != nil {
				objs = append(objs, member.obj)
			}
		}
		if len(objs) == 0 {
			return
		}
		selected, err := coalesceObjects(objs)
		if err != nil {
			return
		}
		_, _ = definitions(selected)
		_, _ = weakAliases(selected)
		for _, o := range selected {
			_, _ = references(o)
		}
	})
}

func FuzzValidateFrameRecords(f *testing.F) {
	// Seed minimal CIE + FDE + terminator shapes.
	f.Add([]byte{0, 0, 0, 0}, uint8(0))
	f.Add([]byte{
		0x10, 0, 0, 0, // CIE length 16
		0, 0, 0, 0, // CIE id = 0
		1,           // version 1
		'z', 'R', 0, // augmentation
		1, 0x78, 30, // code align, data align, return reg
		1, 0x1b, // augmentation data len=1, sdata4|pcrel
		0, 0, 0, // padding
		0, 0, 0, 0, // terminator
	}, uint8(1))
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0}, uint8(2))

	f.Fuzz(func(t *testing.T, data []byte, mode uint8) {
		if len(data) > 64<<10 {
			return
		}
		buf := make([]byte, len(data))
		copy(buf, data)
		im := &image{
			base:        0x100000,
			mem:         buf,
			pointerSize: 8,
			objects: []*object{{
				info:     Info{Name: "fuzz.o", Format: "ELF", Arch: "amd64", Bits: 64},
				sections: []*section{nil, {name: ".text", exec: true, offset: 0, size: 0x1000}},
			}},
		}
		if mode&1 != 0 {
			im.pointerSize = 4
		}
		policy := framePolicy{
			pcRelative:       mode&2 != 0,
			language:         mode&4 != 0,
			arm64RASigning:   mode&8 != 0,
			canonicalizeBKey: mode&16 != 0,
		}
		_, _ = im.validateFrameRecords(buf, 0, policy)
	})
}
