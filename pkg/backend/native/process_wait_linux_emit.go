package native

// File and process waits share eventfd2, the Future registration lock and
// the GC-aware poll adapter. Keep a single copy when both clients are used.
func (b *MachineCodeBuilder) emitLinuxProcessEvents() {
	b.defineLabel("joss_process_close")
	b.emitStreamSyscall(3, 0)
	b.emitX64Form("Return")
	b.emitLinuxFileProcessEvents()
}

func (b *MachineCodeBuilder) emitLinuxFileProcessEvents() {
	if _, emitted := b.labels[".linux_file_process_events"]; emitted {
		return
	}
	b.defineLabel(".linux_file_process_events")
	ring := b.programUsesAny("joss_file_ring_slot")
	process := usesLinuxProcessCancellation(b.target, b.prog)
	if ring {
		b.defineLabel("joss_file_ring_event")
	}
	if process {
		b.defineLabel("joss_process_eventfd")
	}
	b.emitX64Pair32("Xor32", x64RDI, x64RDI)
	b.emitX64MoveInt(x64RSI, linuxEventFDFlags) // initial count = 0
	b.emitStreamSyscall(290, 0)                 // eventfd2
	b.emitX64Form("Return")

	if ring {
		b.defineLabel("joss_file_ring_register")
	}
	if process {
		b.defineLabel("joss_process_register")
	}
	b.emitFileProcessRegistration()
	if ring {
		b.defineLabel("joss_file_ring_poll")
	}
	if process {
		b.defineLabel("joss_process_poll")
	}
	b.emitMovX64(1, 7)
	b.emitJmpLabel("__joss_io_poll")
	b.emitLinuxIOPoll()
}

func (b *ARM64Builder) emitLinuxProcessEvents() {
	b.defineLabel("joss_process_close")
	b.emitStreamSyscall(57, 0)
	b.emitRet(regX30)
	b.emitLinuxFileProcessEvents()
}

func (b *ARM64Builder) emitLinuxFileProcessEvents() {
	if _, emitted := b.labels[".linux_file_process_events"]; emitted {
		return
	}
	b.defineLabel(".linux_file_process_events")
	ring := b.programUsesAny("joss_file_ring_slot")
	process := usesLinuxProcessCancellation(b.target, b.prog)
	if ring {
		b.defineLabel("joss_file_ring_event")
	}
	if process {
		b.defineLabel("joss_process_eventfd")
	}
	b.emitMovReg(regX0, regXZR)
	b.emitLoadImm64(regX1, linuxEventFDFlags)
	b.emitStreamSyscall(19, 0) // eventfd2
	b.emitRet(regX30)

	if ring {
		b.defineLabel("joss_file_ring_register")
	}
	if process {
		b.defineLabel("joss_process_register")
	}
	b.emitFileProcessRegistration()
	if ring {
		b.defineLabel("joss_file_ring_poll")
	}
	if process {
		b.defineLabel("joss_process_poll")
	}
	b.emitBranch("__joss_io_poll")
	b.emitLinuxIOPoll()
}
