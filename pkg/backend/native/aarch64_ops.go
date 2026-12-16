package native

import (
	"fmt"
	"strings"

	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// Helper methods for emitting primitive AArch64 machine code instructions (32-bit little-endian),
// branches, memory addresses, and system calls.

// RET: ret {xn} (por defecto X30)
func (b *ARM64Builder) emitRet(rn uint32) {
	b.registers.write(&b.text, "arm64.Ret", rn)
	if rn == regX30 {
		b.asmListing.WriteString("    ret\n")
	} else {
		b.asmListing.WriteString(fmt.Sprintf("    ret x%d\n", rn))
	}
}

func (b *ARM64Builder) emitBranch(label string) { b.emitPlannedBranch("arm64.jump", 0, label) }
func (b *ARM64Builder) emitCall(label string)   { b.emitPlannedBranch("arm64.call", 0, label) }
func (b *ARM64Builder) emitBranchCond(cond uint32, label string) {
	b.emitPlannedBranch("arm64.condition", cond, label)
}
func (b *ARM64Builder) emitBranchZero(reg uint32, label string) {
	b.emitPlannedBranch("arm64.zero", reg, label)
}

func (b *ARM64Builder) emitProlog(frameSize int32) {
	b.registers.frame(&b.text, &b.asmListing, "arm64", b.target.OS, int64(frameSize), false)
}

func (b *ARM64Builder) emitEpilog(frameSize int32) {
	b.registers.frame(&b.text, &b.asmListing, "arm64", b.target.OS, int64(frameSize), true)
}

// MOV xd, xm (ORR xd, xzr, xm)
func (b *ARM64Builder) emitMovReg(xd, xm uint32) {
	if xd == xm {
		return
	}
	b.registers.write(&b.text, "arm64.MovReg", xd, xm)
	b.asmListing.WriteString(fmt.Sprintf("    mov x%d, x%d\n", xd, xm))
}

// Trace one logical load even when the Joss plan uses several lanes.
func (b *ARM64Builder) emitLoadImm64(xd uint32, val uint64) {
	b.registers.constant(&b.text, "arm64", xd, val, leaf.Integer)
	b.asmListing.WriteString(fmt.Sprintf("    mov x%d, #%#x\n", xd, val))
}

// ADD xd, xn, xm
func (b *ARM64Builder) emitAdd(xd, xn, xm uint32) {
	b.registers.write(&b.text, "arm64.Add", xd, xn, xm)
	b.asmListing.WriteString(fmt.Sprintf("    add x%d, x%d, x%d\n", xd, xn, xm))
}

// AND wd, wn, wm
func (b *ARM64Builder) emitAndW(wd, wn, wm uint32) {
	b.registers.write(&b.text, "arm64.AndW", wd, wn, wm)
	b.asmListing.WriteString(fmt.Sprintf("    and w%d, w%d, w%d\n", wd, wn, wm))
}

// SUB xd, xn, xm
func (b *ARM64Builder) emitSub(xd, xn, xm uint32) {
	b.registers.write(&b.text, "arm64.Sub", xd, xn, xm)
	b.asmListing.WriteString(fmt.Sprintf("    sub x%d, x%d, x%d\n", xd, xn, xm))
}

// MUL xd, xn, xm
func (b *ARM64Builder) emitMul(xd, xn, xm uint32) {
	b.registers.write(&b.text, "arm64.Mul", xd, xn, xm)
	b.asmListing.WriteString(fmt.Sprintf("    mul x%d, x%d, x%d\n", xd, xn, xm))
}

// SDIV xd, xn, xm
func (b *ARM64Builder) emitSDiv(xd, xn, xm uint32) {
	b.registers.write(&b.text, "arm64.SDiv", xd, xn, xm)
	b.asmListing.WriteString(fmt.Sprintf("    sdiv x%d, x%d, x%d\n", xd, xn, xm))
}

// UDIV xd, xn, xm
func (b *ARM64Builder) emitUDiv(xd, xn, xm uint32) {
	b.registers.write(&b.text, "arm64.UDiv", xd, xn, xm)
	b.asmListing.WriteString(fmt.Sprintf("    udiv x%d, x%d, x%d\n", xd, xn, xm))
}

// CMP xn, xm
func (b *ARM64Builder) emitCmp(xn, xm uint32) {
	b.registers.write(&b.text, "arm64.Cmp", xn, xm)
	b.asmListing.WriteString(fmt.Sprintf("    cmp x%d, x%d\n", xn, xm))
}

// ADD xd, xn, #imm12
func (b *ARM64Builder) emitAddImm(xd, xn uint32, imm uint32) {
	b.registers.write(&b.text, "arm64.AddImm", xd, xn, imm)
	b.asmListing.WriteString(fmt.Sprintf("    add x%d, x%d, #%d\n", xd, xn, imm))
}

// SUB xd, xn, #imm12
func (b *ARM64Builder) emitSubImm(xd, xn uint32, imm uint32) {
	b.registers.write(&b.text, "arm64.SubImm", xd, xn, imm)
	b.asmListing.WriteString(fmt.Sprintf("    sub x%d, x%d, #%d\n", xd, xn, imm))
}

// CMP xn, #imm12 (SUBS xzr, xn, #imm12)
func (b *ARM64Builder) emitCmpImm(xn uint32, imm uint32) {
	b.registers.selectForm(&b.text, "arm64.CmpImm", int64(xn), int64(imm))
	b.asmListing.WriteString(fmt.Sprintf("    cmp x%d, #%d\n", xn, imm))
}

// LDR xd, [xn, #pimm]
func (b *ARM64Builder) emitLdr(xd, xn uint32, pimm uint32) {
	b.registers.selectForm(&b.text, "arm64.Ldr", int64(xd), int64(xn), int64(pimm))
	b.asmListing.WriteString(fmt.Sprintf("    ldr x%d, [x%d, #%d]\n", xd, xn, pimm))
}

// structDisplacement keeps the base in X0 and materializes large offsets
// before the scaled 12-bit load/store encoding can truncate them.
func (b *ARM64Builder) structDisplacement(offset int32) uint32 {
	if offset <= 4095*8 {
		return uint32(offset)
	}
	b.emitLoadImm64(regX1, uint64(offset))
	b.emitAdd(regX0, regX0, regX1)
	return 0
}

// STR xd, [xn, #pimm]
func (b *ARM64Builder) emitStr(xd, xn uint32, pimm uint32) {
	b.registers.selectForm(&b.text, "arm64.Str", int64(xd), int64(xn), int64(pimm))
	b.asmListing.WriteString(fmt.Sprintf("    str x%d, [x%d, #%d]\n", xd, xn, pimm))
}

// LDRB wd, [xn, #pimm]
func (b *ARM64Builder) emitLdrb(wd, xn uint32, pimm uint32) {
	b.registers.write(&b.text, "arm64.Ldrb", wd, xn, pimm)
	b.asmListing.WriteString(fmt.Sprintf("    ldrb w%d, [x%d, #%d]\n", wd, xn, pimm))
}

// STRB wd, [xn, #pimm]
func (b *ARM64Builder) emitStrb(wd, xn uint32, pimm uint32) {
	b.registers.write(&b.text, "arm64.Strb", wd, xn, pimm)
	b.asmListing.WriteString(fmt.Sprintf("    strb w%d, [x%d, #%d]\n", wd, xn, pimm))
}

// LSLV xd, xn, xm (logical shift left variable)
func (b *ARM64Builder) emitLslv(xd, xn, xm uint32) {
	b.registers.write(&b.text, "arm64.Lslv", xd, xn, xm)
	b.asmListing.WriteString(fmt.Sprintf("    lsl x%d, x%d, x%d\n", xd, xn, xm))
}

// BR xn (unconditional branch to register)
func (b *ARM64Builder) emitBr(rn uint32) {
	b.registers.write(&b.text, "arm64.Br", rn)
	b.asmListing.WriteString(fmt.Sprintf("    br x%d\n", rn))
}

// FMOV dd, xn (general-purpose 64-bit register to FP double register)
func (b *ARM64Builder) emitFmovFromGen(dd, xn uint32) {
	b.registers.write(&b.text, "arm64.FmovFromGen", dd, xn)
	b.asmListing.WriteString(fmt.Sprintf("    fmov d%d, x%d\n", dd, xn))
}

// FMOV xd, dn (FP double register to general-purpose 64-bit register)
func (b *ARM64Builder) emitFmovToGen(xd, dn uint32) {
	b.registers.write(&b.text, "arm64.FmovToGen", xd, dn)
	b.asmListing.WriteString(fmt.Sprintf("    fmov x%d, d%d\n", xd, dn))
}

// FCMP dn, dm
func (b *ARM64Builder) emitFcmp(dn, dm uint32) {
	b.registers.write(&b.text, "arm64.Fcmp", dn, dm)
	b.asmListing.WriteString(fmt.Sprintf("    fcmp d%d, d%d\n", dn, dm))
}

// Syscall en AArch64
func (b *ARM64Builder) emitSyscall() {
	if b.target.OS == "darwin" {
		b.registers.write(&b.text, "arm64.Svc", 128)
		b.asmListing.WriteString("    svc #0x80 ; Darwin syscall\n")
	} else {
		b.registers.write(&b.text, "arm64.Svc", 0)
		b.asmListing.WriteString("    svc #0 ; Linux AArch64 syscall\n")
	}
}

func (b *ARM64Builder) emitLoadStringAddr(xd uint32, s string) {
	strOff := b.internString(s)
	strLabel := fmt.Sprintf("str_%d", strOff)
	b.relocs = append(b.relocs, machineReloc{
		kind:        relocROData,
		patchOffset: b.text.Len(),
		targetLabel: strLabel,
		targetOff:   strOff,
	})
	b.registers.address(&b.text, xd)
	b.asmListing.WriteString(fmt.Sprintf("    adr_rodata x%d, %s ; \"%s\"\n", xd, strLabel, strings.ReplaceAll(s, "\n", "\\n")))
}

func (b *ARM64Builder) emitLoadDataAddr(xd uint32, dataOff uint32) {
	if b.usesAsync && nativeThreadData(dataOff) {
		b.emitThreadDataAddress(xd, dataOff)
		return
	}
	b.relocs = append(b.relocs, machineReloc{
		kind:        relocData,
		patchOffset: b.text.Len(),
		targetOff:   dataOff,
	})
	b.registers.address(&b.text, xd)
	b.asmListing.WriteString(fmt.Sprintf("    adr_data x%d, data_0x%x\n", xd, dataOff))
}

func (b *ARM64Builder) emitLoadCodeAddr(xd uint32, label string) {
	b.relocs = append(b.relocs, machineReloc{
		kind:        relocTextLabel,
		patchOffset: b.text.Len(),
		targetLabel: label,
	})
	b.registers.address(&b.text, xd)
	b.asmListing.WriteString(fmt.Sprintf("    adr_code x%d, %s\n", xd, label))
}
