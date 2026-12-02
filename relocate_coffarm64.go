package dylib

import "fmt"

func (im *image) relocCOFFARM64(r relocation, b []byte, s, p uintptr) error {
	if r.typ >= coffARM64Branch26 && r.typ <= coffARM64PageOff12L || r.typ == coffARM64Branch19 || r.typ == coffARM64Branch14 {
		if err := armInstructionPlace(p); err != nil {
			return err
		}
	}
	if r.typ == coffARM64Addr64 {
		le.PutUint64(b, uint64(s)+le.Uint64(b))
		return nil
	}
	ins := le.Uint32(b)
	switch r.typ {
	case coffARM64Addr32:
		return unsigned32(b, int64(s)+int64(ins))
	case coffARM64Addr32NB:
		return unsigned32(b, int64(s)-int64(im.base)+int64(ins))
	case coffARM64Branch26:
		return im.armBranch(b, uintptr(int64(s)+signExtend(ins&0x3ffffff, 26)*4), p)
	case coffARM64PageBaseRel21, coffARM64Rel21:
		add := signExtend(((ins>>29)&3)|((ins>>5)&0x7ffff)<<2, 21)
		target := uintptr(int64(s) + add)
		if r.typ == coffARM64PageBaseRel21 {
			// COFF stores this existing immediate as a byte addend, unlike
			// Mach-O's encoded page displacement. Match the COFF convention.
			return armPage(b, target, p)
		}
		return armADR(b, target, p)
	case coffARM64PageOff12A, coffARM64PageOff12L:
		scale, err := armOffsetScale(ins)
		if err != nil {
			return err
		}
		if r.typ == coffARM64PageOff12A && !armAddImmediate(ins) || r.typ == coffARM64PageOff12L && ins&0x3b000000 != 0x39000000 {
			return fmt.Errorf("COFF page offset relocation has the wrong opcode")
		}
		return armPageOff(b, s+uintptr(((ins>>10)&0xfff)<<scale), scale)
	case coffARM64Branch19, coffARM64Branch14:
		bits := uint(19)
		if r.typ == coffARM64Branch14 {
			bits = 14
		}
		mask := uint32((1<<bits)-1) << 5
		return armConditionalBranch(b, uintptr(int64(s)+signExtend((ins&mask)>>5, bits)*4), p, bits)
	case coffARM64Rel32:
		return signed32(b, int64(s)-int64(p)-4+int64(int32(ins)))
	default:
		return fmt.Errorf("unsupported ARM64 COFF relocation %d", r.typ)
	}
}
