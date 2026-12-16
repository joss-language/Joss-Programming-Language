package native

// The callback reads a task cancellation flag on a foreign stack. It must
// neither allocate nor enter the runtime.
func (b *MachineCodeBuilder) emitTaskCancelCallback() {
	if !b.programUsesAny("joss_task_cancel_address", "joss_atomic_i32_load_callback") {
		return
	}
	b.defineLabel("joss_task_cancel_address")
	if b.usesAsync && b.programUsesAny("fn_cancel") {
		b.emitMovRAXData(dataOffGCWorkerFuture)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".task_cancel_address_return")
		b.emitX64Form("Add64Imm8", x64RAX, uint32(futureCancelOffset))
	} else {
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	}
	b.defineLabel(".task_cancel_address_return")
	b.emitX64Form("Return")
	b.defineLabel("joss_atomic_i32_load_callback")
	b.emitLeaRAXLabel("__joss_atomic_i32_load_callback")
	b.emitX64Form("Return")
	b.defineLabel("__joss_atomic_i32_load_callback")
	if b.target.OS == "windows" {
		b.emitX64Form("ReadRegister32", x64RAX, x64RCX)
		b.emitX64Form("Return") // mov eax,[rcx]; ret
	} else {
		b.emitX64Form("ReadRegister32", x64RAX, x64RDI)
		b.emitX64Form("Return") // mov eax,[rdi]; ret
	}
}

func (b *ARM64Builder) emitTaskCancelCallback() {
	if !b.programUsesAny("joss_task_cancel_address", "joss_atomic_i32_load_callback") {
		return
	}
	b.defineLabel("joss_task_cancel_address")
	if b.usesAsync && b.programUsesAny("fn_cancel") {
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
	b.registers.write(&b.text, "arm64.LdarW", regX0, regX0) // ldar w0,[x0]
	b.emitRet(regX30)
}
