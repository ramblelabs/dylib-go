// The leaf uses the overlapping ranges emitted by LLVM's former nested SEH
// directives. Encode those records explicitly so assemblers with only
// .seh_splitchained (which emits disjoint ranges) compile the same fixture.
.text
.globl unwind_overlap_root
.def unwind_overlap_root; .scl 2; .type 32; .endef
.seh_proc unwind_overlap_root
unwind_overlap_root:
    subq $40, %rsp
    .seh_stackalloc 40
    .seh_endprologue
    callq unwind_overlap_leaf
    nop
    addq $40, %rsp
    retq
.seh_endproc

.p2align 4
unwind_overlap_leaf:
    subq $56, %rsp
.Lprimary_body:
    nop
.Lrbx_before:
    movq %rbx, 40(%rsp)
.Lrbx_body:
    nop
.Lrsi_before:
    movq %rsi, 48(%rsp)
.Lrsi_body:
    nop
    callq capture_raw_frames
    nop // Do not let epilogue recognition bypass the chain.
    movq 48(%rsp), %rsi
.Lresume_rbx:
    movq 40(%rsp), %rbx
.Lresume_primary:
    nop // Exercise the resumed primary independently of its epilogue.
    addq $56, %rsp
    retq
.Lleaf_end:

.p2align 4
.globl unwind_overlap_probe
.def unwind_overlap_probe; .scl 2; .type 32; .endef
.seh_proc unwind_overlap_probe
unwind_overlap_probe:
    subq $40, %rsp
    .seh_stackalloc 40
    .seh_endprologue
    movl %ecx, %eax
    leaq .Lprobe_points(%rip), %rcx
    movq (%rcx,%rax,8), %rcx
    movl %eax, %edx
    callq verify_chain_context
    nop
    addq $40, %rsp
    retq
.seh_endproc

.macro runtime_function start, end, info
    .rva \start, \end, \info
.endm

.section .xdata,"dr"
.p2align 2
.Lprimary_unwind:
    // Version 1, one UWOP_ALLOC_SMALL for 56 bytes.
    .byte 1, .Lprimary_body-unwind_overlap_leaf, 1, 0
    .byte .Lprimary_body-unwind_overlap_leaf, 0x62, 0, 0
.Lrbx_unwind:
    // Version 1, CHAININFO, UWOP_SAVE_NONVOL for RBX at RSP+40.
    .byte 0x21, .Lrbx_body-.Lrbx_before, 2, 0
    .byte .Lrbx_body-.Lrbx_before, 0x34
    .short 40/8
    runtime_function unwind_overlap_leaf, .Lleaf_end, .Lprimary_unwind
.Lrsi_unwind:
    // Version 1, CHAININFO, UWOP_SAVE_NONVOL for RSI at RSP+48.
    .byte 0x21, .Lrsi_body-.Lrsi_before, 2, 0
    .byte .Lrsi_body-.Lrsi_before, 0x64
    .short 48/8
    runtime_function .Lrbx_before, .Lresume_primary, .Lrbx_unwind

.section .pdata,"dr"
.p2align 2
    runtime_function unwind_overlap_leaf, .Lleaf_end, .Lprimary_unwind
    runtime_function .Lrbx_before, .Lresume_primary, .Lrbx_unwind
    runtime_function .Lrsi_before, .Lresume_rbx, .Lrsi_unwind

.section .rdata,"dr"
.p2align 3
.Lprobe_points:
    .quad unwind_overlap_leaf
    .quad .Lprimary_body
    .quad .Lrbx_before
    .quad .Lrbx_body
    .quad .Lrsi_body
    .quad .Lresume_rbx
    .quad .Lresume_primary
