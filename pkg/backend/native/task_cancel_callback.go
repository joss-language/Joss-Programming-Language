package native

// The callback reads a task cancellation flag on a foreign stack. It must
// neither allocate nor enter the runtime.
func (b *MachineCodeBuilder) emitTaskCancelCallback() {
	if !b.programUsesAny("joss_task_cancel_address", "joss_atomic_i32_load_callback") {
		return
	}
	b.defineLabel("joss_task_cancel_address")
	if b.usesAsync && b.programUsesAny("cancel") {
		b.emitMovRAXData(dataOffGCWorkerFuture)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".task_cancel_address_return")
		b.emitBytes(0x48, 0x83, 0xC0, futureCancelOffset)
	} else {
		b.emitBytes(0x31, 0xC0)
	}
	b.defineLabel(".task_cancel_address_return")
	b.emitBytes(0xC3)
	b.defineLabel("joss_atomic_i32_load_callback")
	b.emitLeaRAXLabel("__joss_atomic_i32_load_callback")
	b.emitBytes(0xC3)
	b.defineLabel("__joss_atomic_i32_load_callback")
	if b.target.OS == "windows" {
		b.emitBytes(0x8B, 0x01, 0xC3) // mov eax,[rcx]; ret
	} else {
		b.emitBytes(0x8B, 0x07, 0xC3) // mov eax,[rdi]; ret
	}
}

func (b *ARM64Builder) emitTaskCancelCallback() {
	if !programUsesAny(b.prog, "joss_task_cancel_address", "joss_atomic_i32_load_callback") {
		return
	}
	b.defineLabel("joss_task_cancel_address")
	if b.usesAsync && programUsesAny(b.prog, "cancel") {
		b.emitLoadDataAddr(regX0, dataOffGCWorkerFuture)
		b.emitLdr(regX0, regX0, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_task_cancel_address_return")
		b.emitAddImm(regX0, regX0, futureCancelOffset)
	} else {
		b.emitMovReg(regX0, regXZR)
	}
	b.defineLabel(".arm_task_cancel_address_return")
	b.emitRet(regX30)
	b.defineLabel("joss_atomic_i32_load_callback")
	b.emitLoadCodeAddr(regX0, "__joss_atomic_i32_load_callback")
	b.emitRet(regX30)
	b.defineLabel("__joss_atomic_i32_load_callback")
	b.emitInst(0x88DFFC00) // ldar w0,[x0]
	b.emitRet(regX30)
}
