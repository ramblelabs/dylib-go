package dylib

// AAELF64 gives an unresolved weak reference S=P for relative relocations,
// S=0 for absolute ones. This session has no dynamically preemptible PLT.
func (im *image) elfARM64Weak(o *object, r relocation, b []byte, place uintptr) (uintptr, bool, error) {
	switch r.typ {
	case elfARM64Prel64, elfARM64Prel32, elfARM64Prel16,
		elfARM64LDPrelLo19, elfARM64ADRPrelLo21, elfARM64ADRPrelPGHi21, elfARM64ADRPrelPGHi21NC,
		elfARM64TstBr14, elfARM64CondBr19, elfARM64Jump26, elfARM64Call26,
		elfARM64MOVWPrelG0, elfARM64MOVWPrelG0NC, elfARM64MOVWPrelG1, elfARM64MOVWPrelG1NC, elfARM64MOVWPrelG2, elfARM64MOVWPrelG2NC, elfARM64MOVWPrelG3,
		elfARM64PLT32:
	default:
		return 0, false, nil // GOT slots still hold the absolute target zero.
	}
	d, err := im.resolveDefinition(o, r.symbol)
	if err != nil {
		return 0, false, err
	}
	if s := d.sym(); s.section != 0 || !s.weak {
		return 0, false, nil // A selected SHN_ABS zero is a definition.
	}
	if r.typ == elfARM64Jump26 || r.typ == elfARM64Call26 {
		if err := armELFBranchInstruction(b, r.typ, place); err != nil {
			return 0, false, err
		}
		// GNU ld replaces unresolved weak calls/jumps with NOP, including
		// nonzero addends. A NOP also leaves the caller's LR intact.
		le.PutUint32(b, 0xd503201f)
		return 0, true, nil
	}
	return place, false, nil
}
