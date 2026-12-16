package native

// These private std/sys symbols use the platform C calling convention, but
// resolve directly to emitted code. Ownership and resize policy live in Joss.
func (b *MachineCodeBuilder) emitRawMemoryPrimitives() {
	b.defineLabel("joss_raw_map")
	if b.target.OS != "windows" {
		b.emitMovX64(1, 7)
	}
	b.emitJmpLabel("__joss_os_alloc_pages")

	b.defineLabel("joss_raw_unmap")
	abi := "windows"
	if b.target.OS != "windows" {
		abi = "sysv"
		b.emitMovX64(1, 7)
		b.emitMovX64(2, 6)
	}
	b.emitJmpLabel("__joss_os_free_pages")

	b.invalidateRegCache()
	b.defineLabel("joss_raw_zero")
	b.registers.block(&b.text, "amd64."+abi+".zero")
	b.defineLabel("joss_raw_copy")
	b.registers.block(&b.text, "amd64."+abi+".copy")
}

func (b *ARM64Builder) emitRawMemoryPrimitives() {
	b.defineLabel("joss_raw_map")
	b.emitBranch("__joss_os_alloc_pages")
	b.defineLabel("joss_raw_unmap")
	b.emitBranch("__joss_os_free_pages")

	b.defineLabel("joss_raw_zero")
	b.registers.block(&b.text, "arm64.zero")
	b.defineLabel("joss_raw_copy")
	b.registers.block(&b.text, "arm64.copy")
}
