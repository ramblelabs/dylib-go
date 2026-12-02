package dylib

import (
	"debug/elf"
	"debug/macho"
)

// Named relocation type constants for ELF (x86-64, i386, AArch64), Mach-O
// (x86-64, arm64), and COFF (AMD64, i386, ARM64). Keeping these centralized
// avoids repeating raw numeric literals across width checks and dispatch tables.
const (
	// ELF x86-64 relocations.
	elfX64None         = uint32(elf.R_X86_64_NONE)
	elfX64Abs64        = uint32(elf.R_X86_64_64)
	elfX64PC32         = uint32(elf.R_X86_64_PC32)
	elfX64GOT32        = uint32(elf.R_X86_64_GOT32)
	elfX64PLT32        = uint32(elf.R_X86_64_PLT32)
	elfX64GOTPCREL     = uint32(elf.R_X86_64_GOTPCREL)
	elfX64Abs32        = uint32(elf.R_X86_64_32)
	elfX64Abs32S       = uint32(elf.R_X86_64_32S)
	elfX64Abs16        = uint32(elf.R_X86_64_16)
	elfX64PC16         = uint32(elf.R_X86_64_PC16)
	elfX64Abs8         = uint32(elf.R_X86_64_8)
	elfX64PC8          = uint32(elf.R_X86_64_PC8)
	elfX64DTPOFF64     = uint32(elf.R_X86_64_DTPOFF64)
	elfX64PC64         = uint32(elf.R_X86_64_PC64)
	elfX64GOTOFF64     = uint32(elf.R_X86_64_GOTOFF64)
	elfX64GOTPC32      = uint32(elf.R_X86_64_GOTPC32)
	elfX64GOT64        = uint32(elf.R_X86_64_GOT64)
	elfX64GOTPCREL64   = uint32(elf.R_X86_64_GOTPCREL64)
	elfX64GOTPC64      = uint32(elf.R_X86_64_GOTPC64)
	elfX64GOTPLT64     = uint32(elf.R_X86_64_GOTPLT64)
	elfX64PLTOFF64     = uint32(elf.R_X86_64_PLTOFF64)
	elfX64GOTPCRELX    = uint32(elf.R_X86_64_GOTPCRELX)
	elfX64RexGOTPCRELX = uint32(elf.R_X86_64_REX_GOTPCRELX)

	// ELF i386 relocations.
	elf386None   = uint32(elf.R_386_NONE)
	elf386Abs32  = uint32(elf.R_386_32)
	elf386PC32   = uint32(elf.R_386_PC32)
	elf386GOT32  = uint32(elf.R_386_GOT32)
	elf386PLT32  = uint32(elf.R_386_PLT32)
	elf386GOTOFF = uint32(elf.R_386_GOTOFF)
	elf386GOTPC  = uint32(elf.R_386_GOTPC)
	elf386Abs16  = uint32(elf.R_386_16)
	elf386PC16   = uint32(elf.R_386_PC16)
	elf386Abs8   = uint32(elf.R_386_8)
	elf386PC8    = uint32(elf.R_386_PC8)
	elf386GOT32X = uint32(43) // R_386_GOT32X

	// ELF AArch64 relocations.
	elfARM64None             = uint32(elf.R_AARCH64_NONE)
	elfARM64Null             = uint32(elf.R_AARCH64_NULL)
	elfARM64Abs64            = uint32(elf.R_AARCH64_ABS64)
	elfARM64Abs32            = uint32(elf.R_AARCH64_ABS32)
	elfARM64Abs16            = uint32(elf.R_AARCH64_ABS16)
	elfARM64Prel64           = uint32(elf.R_AARCH64_PREL64)
	elfARM64Prel32           = uint32(elf.R_AARCH64_PREL32)
	elfARM64Prel16           = uint32(elf.R_AARCH64_PREL16)
	elfARM64MOVWUAbsG0       = uint32(elf.R_AARCH64_MOVW_UABS_G0)
	elfARM64MOVWUAbsG0NC     = uint32(elf.R_AARCH64_MOVW_UABS_G0_NC)
	elfARM64MOVWUAbsG1       = uint32(elf.R_AARCH64_MOVW_UABS_G1)
	elfARM64MOVWUAbsG1NC     = uint32(elf.R_AARCH64_MOVW_UABS_G1_NC)
	elfARM64MOVWUAbsG2       = uint32(elf.R_AARCH64_MOVW_UABS_G2)
	elfARM64MOVWUAbsG2NC     = uint32(elf.R_AARCH64_MOVW_UABS_G2_NC)
	elfARM64MOVWUAbsG3       = uint32(elf.R_AARCH64_MOVW_UABS_G3)
	elfARM64MOVWSAbsG0       = uint32(elf.R_AARCH64_MOVW_SABS_G0)
	elfARM64MOVWSAbsG1       = uint32(elf.R_AARCH64_MOVW_SABS_G1)
	elfARM64MOVWSAbsG2       = uint32(elf.R_AARCH64_MOVW_SABS_G2)
	elfARM64LDPrelLo19       = uint32(elf.R_AARCH64_LD_PREL_LO19)
	elfARM64ADRPrelLo21      = uint32(elf.R_AARCH64_ADR_PREL_LO21)
	elfARM64ADRPrelPGHi21    = uint32(elf.R_AARCH64_ADR_PREL_PG_HI21)
	elfARM64ADRPrelPGHi21NC  = uint32(elf.R_AARCH64_ADR_PREL_PG_HI21_NC)
	elfARM64AddAbsLo12NC     = uint32(elf.R_AARCH64_ADD_ABS_LO12_NC)
	elfARM64LDST8AbsLo12NC   = uint32(elf.R_AARCH64_LDST8_ABS_LO12_NC)
	elfARM64TstBr14          = uint32(elf.R_AARCH64_TSTBR14)
	elfARM64CondBr19         = uint32(elf.R_AARCH64_CONDBR19)
	elfARM64Jump26           = uint32(elf.R_AARCH64_JUMP26)
	elfARM64Call26           = uint32(elf.R_AARCH64_CALL26)
	elfARM64LDST16AbsLo12NC  = uint32(elf.R_AARCH64_LDST16_ABS_LO12_NC)
	elfARM64LDST32AbsLo12NC  = uint32(elf.R_AARCH64_LDST32_ABS_LO12_NC)
	elfARM64LDST64AbsLo12NC  = uint32(elf.R_AARCH64_LDST64_ABS_LO12_NC)
	elfARM64MOVWPrelG0       = uint32(287) // R_AARCH64_MOVW_PREL_G0
	elfARM64MOVWPrelG0NC     = uint32(288) // R_AARCH64_MOVW_PREL_G0_NC
	elfARM64MOVWPrelG1       = uint32(289) // R_AARCH64_MOVW_PREL_G1
	elfARM64MOVWPrelG1NC     = uint32(290) // R_AARCH64_MOVW_PREL_G1_NC
	elfARM64MOVWPrelG2       = uint32(291) // R_AARCH64_MOVW_PREL_G2
	elfARM64MOVWPrelG2NC     = uint32(292) // R_AARCH64_MOVW_PREL_G2_NC
	elfARM64MOVWPrelG3       = uint32(293) // R_AARCH64_MOVW_PREL_G3
	elfARM64LDST128AbsLo12NC = uint32(elf.R_AARCH64_LDST128_ABS_LO12_NC)
	elfARM64MOVWGOTOffG0     = uint32(300) // R_AARCH64_MOVW_GOTOFF_G0
	elfARM64MOVWGOTOffG0NC   = uint32(301) // R_AARCH64_MOVW_GOTOFF_G0_NC
	elfARM64MOVWGOTOffG1     = uint32(302) // R_AARCH64_MOVW_GOTOFF_G1
	elfARM64MOVWGOTOffG1NC   = uint32(303) // R_AARCH64_MOVW_GOTOFF_G1_NC
	elfARM64MOVWGOTOffG2     = uint32(304) // R_AARCH64_MOVW_GOTOFF_G2
	elfARM64MOVWGOTOffG2NC   = uint32(305) // R_AARCH64_MOVW_GOTOFF_G2_NC
	elfARM64MOVWGOTOffG3     = uint32(306) // R_AARCH64_MOVW_GOTOFF_G3
	elfARM64GOTRel64         = uint32(307) // R_AARCH64_GOTREL64
	elfARM64GOTRel32         = uint32(308) // R_AARCH64_GOTREL32
	elfARM64GOTLDPrel19      = uint32(elf.R_AARCH64_GOT_LD_PREL19)
	elfARM64LD64GOTOffLo15   = uint32(elf.R_AARCH64_LD64_GOTOFF_LO15)
	elfARM64ADRGOTPage       = uint32(elf.R_AARCH64_ADR_GOT_PAGE)
	elfARM64LD64GOTLo12NC    = uint32(elf.R_AARCH64_LD64_GOT_LO12_NC)
	elfARM64LD64GOTPageLo15  = uint32(elf.R_AARCH64_LD64_GOTPAGE_LO15)
	elfARM64PLT32            = uint32(314) // R_AARCH64_PLT32
	elfARM64GOTPCREL32       = uint32(315) // R_AARCH64_GOTPCREL32

	// Mach-O x86-64 relocations.
	machoX64Unsigned = uint32(macho.X86_64_RELOC_UNSIGNED)
	machoX64Signed   = uint32(macho.X86_64_RELOC_SIGNED)
	machoX64Branch   = uint32(macho.X86_64_RELOC_BRANCH)
	machoX64GOTLoad  = uint32(macho.X86_64_RELOC_GOT_LOAD)
	machoX64GOT      = uint32(macho.X86_64_RELOC_GOT)
	machoX64Signed1  = uint32(macho.X86_64_RELOC_SIGNED_1)
	machoX64Signed2  = uint32(macho.X86_64_RELOC_SIGNED_2)
	machoX64Signed4  = uint32(macho.X86_64_RELOC_SIGNED_4)

	// Mach-O ARM64 relocations.
	machoARM64Unsigned       = uint32(macho.ARM64_RELOC_UNSIGNED)
	machoARM64Branch26       = uint32(macho.ARM64_RELOC_BRANCH26)
	machoARM64Page21         = uint32(macho.ARM64_RELOC_PAGE21)
	machoARM64PageOff12      = uint32(macho.ARM64_RELOC_PAGEOFF12)
	machoARM64GOTLoadPage21  = uint32(macho.ARM64_RELOC_GOT_LOAD_PAGE21)
	machoARM64GOTLoadPageOff = uint32(macho.ARM64_RELOC_GOT_LOAD_PAGEOFF12)
	machoARM64PointerToGOT   = uint32(macho.ARM64_RELOC_POINTER_TO_GOT)

	// COFF AMD64 relocations (IMAGE_REL_AMD64_*).
	coffAMD64Absolute = uint32(0)
	coffAMD64Addr64   = uint32(1)
	coffAMD64Addr32   = uint32(2)
	coffAMD64Addr32NB = uint32(3)
	coffAMD64Rel32    = uint32(4)
	coffAMD64Rel32_1  = uint32(5)
	coffAMD64Rel32_2  = uint32(6)
	coffAMD64Rel32_3  = uint32(7)
	coffAMD64Rel32_4  = uint32(8)
	coffAMD64Rel32_5  = uint32(9)
	coffAMD64Section  = uint32(10)
	coffAMD64SecRel   = uint32(11)

	// COFF i386 relocations (IMAGE_REL_I386_*).
	coff386Absolute = uint32(0)
	coff386Dir32    = uint32(6)
	coff386Dir32NB  = uint32(7)
	coff386Section  = uint32(10)
	coff386SecRel   = uint32(11)
	coff386Rel32    = uint32(20)

	// COFF ARM64 relocations (IMAGE_REL_ARM64_*).
	coffARM64Absolute      = uint32(0)
	coffARM64Addr32        = uint32(1)
	coffARM64Addr32NB      = uint32(2)
	coffARM64Branch26      = uint32(3)
	coffARM64PageBaseRel21 = uint32(4)
	coffARM64Rel21         = uint32(5)
	coffARM64PageOff12A    = uint32(6)
	coffARM64PageOff12L    = uint32(7)
	coffARM64SecRel        = uint32(8)
	coffARM64SecRelLow12A  = uint32(9)
	coffARM64SecRelHigh12A = uint32(10)
	coffARM64SecRelLow12L  = uint32(11)
	coffARM64Section       = uint32(13)
	coffARM64Addr64        = uint32(14)
	coffARM64Branch19      = uint32(15)
	coffARM64Branch14      = uint32(16)
	coffARM64Rel32         = uint32(17)
)
