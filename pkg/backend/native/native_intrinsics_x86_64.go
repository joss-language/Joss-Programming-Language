package native

import (
	"fmt"
)

const (
	dataOffGranDBTables uint32 = 0x0680
	dataOffLastFileSize uint32 = 0x06B0
)

func (b *MachineCodeBuilder) emitMovRDXData(dataOff uint32) {
	if b.usesAsync && nativeThreadData(dataOff) {
		b.emitThreadDataAddress(2, dataOff)
		b.invalidateRegCache()
		b.registers.write(&b.text, "amd64.LoadBase", 2, 2)
		return
	}
	b.asmListing.WriteString(fmt.Sprintf("    mov rdx, [rip + data_%x]\n", dataOff))
	b.ripReference("load", 2, machineReloc{kind: relocData, targetOff: dataOff})
}

// emitNativeIntrinsics emits thin JIT DB host bridge thunks when compiled without
// pure-Joss DB owners and explicit panics for unimplemented Auth/Turnstile stubs.
func (b *MachineCodeBuilder) emitNativeIntrinsics() {
	if b.isJITMode && b.hasRelocTarget("fn___joss_db_is_connected", "fn___joss_db_query", "fn___joss_db_execute") {
		if !hasProgramFunction(b.prog, "__joss_db_is_connected") && b.hasRelocTarget("fn___joss_db_is_connected") {
			// __joss_db_is_connected() -> rax = 1 if connected, 0 if not
			b.defineLabel("fn___joss_db_is_connected")
			b.emitX64Register("Push", x64RBP)
			b.emitX64Form("Mov", x64RBP, x64RSP)       // push rbp; mov rbp, rsp
			b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
			b.emitLeaRCXString("__joss_db_is_connected")
			b.emitCallIAT(IATGetProcAddress + 1)
			b.emitX64Form("AddSmall", x64RSP, 40) // add rsp, 40
			b.emitX64Register("Pop", x64RBP)
			b.emitX64Form("Return") // pop rbp; ret
		}

		if !hasProgramFunction(b.prog, "__joss_db_query") && b.hasRelocTarget("fn___joss_db_query") {
			// __joss_db_query(rcx = sql, rdx = bindings) -> rax = arrPtr
			b.defineLabel("fn___joss_db_query")
			b.emitX64Register("Push", x64RBP)
			b.emitX64Form("Mov", x64RBP, x64RSP)       // push rbp; mov rbp, rsp
			b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
			b.emitX64Form("Mov", x64R8, x64RDX)        // mov r8, rdx  (bindings)
			b.emitX64Form("Mov", x64RDX, x64RCX)       // mov rdx, rcx (sql)
			b.emitLeaRCXString("__joss_db_query")
			b.emitCallIAT(IATGetProcAddress + 1)
			b.emitX64Form("AddSmall", x64RSP, 40) // add rsp, 40
			b.emitX64Register("Pop", x64RBP)
			b.emitX64Form("Return") // pop rbp; ret
		}

		if !hasProgramFunction(b.prog, "__joss_db_execute") && b.hasRelocTarget("fn___joss_db_execute") {
			// __joss_db_execute(rcx = sql, rdx = bindings) -> rax = count
			b.defineLabel("fn___joss_db_execute")
			b.emitX64Register("Push", x64RBP)
			b.emitX64Form("Mov", x64RBP, x64RSP)       // push rbp; mov rbp, rsp
			b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
			b.emitX64Form("Mov", x64R8, x64RDX)        // mov r8, rdx  (bindings)
			b.emitX64Form("Mov", x64RDX, x64RCX)       // mov rdx, rcx (sql)
			b.emitLeaRCXString("__joss_db_execute")
			b.emitCallIAT(IATGetProcAddress + 1)
			b.emitX64Form("AddSmall", x64RSP, 40) // add rsp, 40
			b.emitX64Register("Pop", x64RBP)
			b.emitX64Form("Return") // pop rbp; ret
		}
	}

	// Auth & Turnstile must be implemented in Joss; never emit silent fake-success/fake-key stubs.
	for _, name := range []string{"Auth_guest", "Auth_check", "Auth_user", "Auth_id", "Auth_logout", "Turnstile_siteKey"} {
		lbl := "fn_" + name
		if !hasProgramFunction(b.prog, name) && b.hasRelocTarget(lbl) {
			b.defineLabel(lbl)
			b.emitLeaRCXString("unimplemented native product service: " + name)
			b.emitJmpLabel("joss_panic")
		}
	}
	if !hasProgramFunction(b.prog, "Auth_enabledSocialProviders") && b.hasRelocTarget("fn_Auth_enabledSocialProviders") {
		b.defineLabel("fn_Auth_enabledSocialProviders")
		b.emitLeaRCXString("unimplemented native product service: Auth_enabledSocialProviders")
		b.emitJmpLabel("joss_panic")
	}

}
