package native

import "fmt"

// RIP-relative memory operations and calls use the same checked fields as
// jumps. Dynamic ELF imports keep their separate loader metadata.
func (b *MachineCodeBuilder) ripReference(op string, reg uint32, r machineReloc) {
	b.invalidateRegCache()
	r.reference = b.registers.reference(&b.text, "amd64."+op, reg)
	if r.reference == nil {
		return
	}
	r.patchOffset = b.text.Len() - 4
	b.relocs = append(b.relocs, r)
}

func (b *MachineCodeBuilder) elfImport(symbol string) {
	b.invalidateRegCache()
	if b.registers.reference(&b.text, "amd64.import", 0) == nil {
		return
	}
	b.elfRelocs = append(b.elfRelocs, ELFRelocPatch{TextOffset: uint32(b.text.Len() - 4), Symbol: symbol})
}

func (b *MachineCodeBuilder) branch(op string, variant uint32, label string) {
	b.invalidateRegCache()
	b.emitPlannedBranch("amd64."+op, variant, label)
}

func (b *MachineCodeBuilder) emitCallLabel(target string) { b.branch("call", 0, target) }
func (b *MachineCodeBuilder) emitJmpLabel(target string)  { b.branch("jump", 0, target) }
func (b *MachineCodeBuilder) emitJeLabel(target string)   { b.branch("condition", condEQ, target) }
func (b *MachineCodeBuilder) emitJneLabel(target string)  { b.branch("condition", condNE, target) }
func (b *MachineCodeBuilder) emitJlLabel(target string)   { b.branch("condition", condLT, target) }
func (b *MachineCodeBuilder) emitJbLabel(target string)   { b.branch("condition", condCC, target) }
func (b *MachineCodeBuilder) emitJgeLabel(target string)  { b.branch("condition", condGE, target) }
func (b *MachineCodeBuilder) emitJaeLabel(target string)  { b.branch("condition", condCS, target) }
func (b *MachineCodeBuilder) emitJaLabel(target string)   { b.branch("condition", condHI, target) }
func (b *MachineCodeBuilder) emitJleLabel(target string)  { b.branch("condition", condLE, target) }
func (b *MachineCodeBuilder) emitJgLabel(target string)   { b.branch("condition", condGT, target) }
func (b *MachineCodeBuilder) emitJnsLabel(target string)  { b.branch("condition", condPL, target) }

func (b *MachineCodeBuilder) emitLeaRAXLabel(target string) {
	b.asmListing.WriteString(fmt.Sprintf("    lea rax, [rip + %s]\n", target))
	b.ripReference("address", 0, machineReloc{kind: relocTextLabel, targetLabel: target})
}

func (b *MachineCodeBuilder) emitLeaRAXString(s string) {
	off := b.internString(s)
	b.asmListing.WriteString(fmt.Sprintf("    lea rax, [rip + str_%d] ; %q\n", off, s))
	b.ripReference("address", 0, machineReloc{kind: relocROData, targetOff: off})
}

func (b *MachineCodeBuilder) emitLeaRCXString(s string) {
	off := b.internString(s)
	b.asmListing.WriteString(fmt.Sprintf("    lea rcx, [rip + str_%d] ; %q\n", off, s))
	b.ripReference("address", 1, machineReloc{kind: relocROData, targetOff: off})
}

func (b *MachineCodeBuilder) emitLeaRCXLabel(target string) {
	b.asmListing.WriteString(fmt.Sprintf("    lea rcx, [rip + %s]\n", target))
	b.ripReference("address", 1, machineReloc{kind: relocTextLabel, targetLabel: target})
}

func (b *MachineCodeBuilder) emitLeaRDXString(s string) {
	off := b.internString(s)
	b.asmListing.WriteString(fmt.Sprintf("    lea rdx, [rip + str_%d] ; %q\n", off, s))
	b.ripReference("address", 2, machineReloc{kind: relocROData, targetOff: off})
}

func (b *MachineCodeBuilder) emitLeaRDXLabel(target string) {
	b.asmListing.WriteString(fmt.Sprintf("    lea rdx, [rip + %s]\n", target))
	b.ripReference("address", 2, machineReloc{kind: relocTextLabel, targetLabel: target})
}

func (b *MachineCodeBuilder) emitLeaR8String(s string) {
	off := b.internString(s)
	b.asmListing.WriteString(fmt.Sprintf("    lea r8, [rip + str_%d] ; %q\n", off, s))
	b.ripReference("address", 8, machineReloc{kind: relocROData, targetOff: off})
}

func (b *MachineCodeBuilder) emitLeaR8Label(target string) {
	b.asmListing.WriteString(fmt.Sprintf("    lea r8, [rip + %s]\n", target))
	b.ripReference("address", 8, machineReloc{kind: relocTextLabel, targetLabel: target})
}

func (b *MachineCodeBuilder) emitMovRAXData(dataOff uint32) {
	if b.usesAsync && nativeThreadData(dataOff) {
		b.emitThreadDataAddress(0, dataOff)
		b.invalidateRegCache()
		b.registers.write(&b.text, "amd64.LoadBase", 0, 0)
		return
	}
	b.asmListing.WriteString(fmt.Sprintf("    mov rax, [rip + data_0x%x]\n", dataOff))
	b.ripReference("load", 0, machineReloc{kind: relocData, targetOff: dataOff})
}

func (b *MachineCodeBuilder) emitMovRCXData(dataOff uint32) {
	if b.usesAsync && nativeThreadData(dataOff) {
		b.emitThreadDataAddress(1, dataOff)
		b.invalidateRegCache()
		b.registers.write(&b.text, "amd64.LoadBase", 1, 1)
		return
	}
	b.asmListing.WriteString(fmt.Sprintf("    mov rcx, [rip + data_0x%x]\n", dataOff))
	b.ripReference("load", 1, machineReloc{kind: relocData, targetOff: dataOff})
}

func (b *MachineCodeBuilder) emitMovDataRAX(dataOff uint32) {
	if b.usesAsync && nativeThreadData(dataOff) {
		b.emitThreadDataStore(0, dataOff)
		return
	}
	b.asmListing.WriteString(fmt.Sprintf("    mov [rip + data_0x%x], rax\n", dataOff))
	b.ripReference("store", 0, machineReloc{kind: relocData, targetOff: dataOff})
}

func (b *MachineCodeBuilder) emitMovDataRCX(dataOff uint32) {
	if b.usesAsync && nativeThreadData(dataOff) {
		b.emitThreadDataStore(1, dataOff)
		return
	}
	b.asmListing.WriteString(fmt.Sprintf("    mov [rip + data_0x%x], rcx\n", dataOff))
	b.ripReference("store", 1, machineReloc{kind: relocData, targetOff: dataOff})
}

func (b *MachineCodeBuilder) emitMovDataRDX(dataOff uint32) {
	if b.usesAsync && nativeThreadData(dataOff) {
		b.emitThreadDataStore(2, dataOff)
		return
	}
	b.asmListing.WriteString(fmt.Sprintf("    mov [rip + data_0x%x], rdx\n", dataOff))
	b.ripReference("store", 2, machineReloc{kind: relocData, targetOff: dataOff})
}

func (b *MachineCodeBuilder) emitLeaRDXData(dataOff uint32) {
	if b.usesAsync && nativeThreadData(dataOff) {
		b.emitThreadDataAddress(2, dataOff)
		return
	}
	b.asmListing.WriteString(fmt.Sprintf("    lea rdx, [rip + data_0x%x]\n", dataOff))
	b.ripReference("address", 2, machineReloc{kind: relocData, targetOff: dataOff})
}

func (b *MachineCodeBuilder) emitCallIAT(slot WinImportSlot) {
	b.asmListing.WriteString(fmt.Sprintf("    call [rip + iat_%d]\n", slot))
	b.ripReference("import", 0, machineReloc{kind: relocIAT, iatSlot: slot})
}

func (b *MachineCodeBuilder) emitLeaRDIString(s string) {
	off := b.internString(s)
	b.asmListing.WriteString(fmt.Sprintf("    lea rdi, [rip + str_%d] ; %q\n", off, s))
	b.ripReference("address", 7, machineReloc{kind: relocROData, targetOff: off})
}

func (b *MachineCodeBuilder) emitLeaRSIString(s string) {
	off := b.internString(s)
	b.asmListing.WriteString(fmt.Sprintf("    lea rsi, [rip + str_%d] ; %q\n", off, s))
	b.ripReference("address", 6, machineReloc{kind: relocROData, targetOff: off})
}
