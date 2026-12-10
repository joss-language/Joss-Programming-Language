package native

// The callback receives the cancellation flag of the task calling SQLite.
// It runs on SQLite's stack and must neither allocate nor call into SQLite.
func (b *MachineCodeBuilder) emitSQLiteProgressCallback() {
	if !b.programUsesAny("joss_sqlite_cancel_context", "joss_sqlite_progress_callback") {
		return
	}
	b.defineLabel("joss_sqlite_cancel_context")
	if b.usesAsync && b.programUsesAny("cancel") {
		b.emitMovRAXData(dataOffGCWorkerFuture)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".sqlite_cancel_context_return")
		b.emitBytes(0x48, 0x83, 0xC0, futureCancelOffset)
	} else {
		b.emitBytes(0x31, 0xC0)
	}
	b.defineLabel(".sqlite_cancel_context_return")
	b.emitBytes(0xC3)
	b.defineLabel("joss_sqlite_progress_callback")
	b.emitLeaRAXLabel("__joss_sqlite_progress_callback")
	b.emitBytes(0xC3)
	b.defineLabel("__joss_sqlite_progress_callback")
	if b.target.OS == "windows" {
		b.emitBytes(0x8B, 0x01, 0xC3) // mov eax,[rcx]; ret
	} else {
		b.emitBytes(0x8B, 0x07, 0xC3) // mov eax,[rdi]; ret
	}
}

func (b *ARM64Builder) emitSQLiteProgressCallback() {
	if !programUsesAny(b.prog, "joss_sqlite_cancel_context", "joss_sqlite_progress_callback") {
		return
	}
	b.defineLabel("joss_sqlite_cancel_context")
	if b.usesAsync && programUsesAny(b.prog, "cancel") {
		b.emitLoadDataAddr(regX0, dataOffGCWorkerFuture)
		b.emitLdr(regX0, regX0, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_sqlite_cancel_context_return")
		b.emitAddImm(regX0, regX0, futureCancelOffset)
	} else {
		b.emitMovReg(regX0, regXZR)
	}
	b.defineLabel(".arm_sqlite_cancel_context_return")
	b.emitRet(regX30)
	b.defineLabel("joss_sqlite_progress_callback")
	b.emitLoadCodeAddr(regX0, "__joss_sqlite_progress_callback")
	b.emitRet(regX30)
	b.defineLabel("__joss_sqlite_progress_callback")
	b.emitInst(0x88DFFC00) // ldar w0,[x0]
	b.emitRet(regX30)
}
