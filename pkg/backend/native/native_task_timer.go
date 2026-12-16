package native

const (
	nanosPerSecond   = 1_000_000_000
	nanosPerMilli    = 1_000_000
	windowsWaitLimit = 0xFFFFFFFE // INFINITE is reserved by WaitForSingleObject.
	clockMonotonic   = 1
)

func (b *MachineCodeBuilder) emitTaskTimerEntry() {
	name, platform := "joss_timer_wait", "__joss_timer_platform"
	if b.usesAsync {
		b.defineLabel(name)
		b.emitMovRAXData(dataOffGCWorkerFuture)
		b.emitX64Form("Test", x64RAX, x64RAX)
		fallback := "." + platform + "_entry"
		b.emitJeLabel(fallback)
		b.emitJmpLabel("fn___joss_task_delay")
		name = fallback
	}
	b.emitNativeWaitSafepointArgs(name, platform, 4)
}

func (b *ARM64Builder) emitTaskTimerEntry() {
	name, platform := "joss_timer_wait", "__joss_timer_platform"
	if b.usesAsync {
		b.defineLabel(name)
		b.emitLoadDataAddr(regX4, dataOffGCWorkerFuture)
		b.emitLdr(regX4, regX4, 0)
		b.emitCmp(regX4, regXZR)
		fallback := "." + platform + "_entry"
		b.emitBranchCond(condEQ, fallback)
		b.emitBranch("fn___joss_task_delay")
		name = fallback
	}
	b.emitNativeWaitSafepointArgs(name, platform, 4)
}
