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

// emitNativeIntrinsics emits the standalone x86_64 native implementations of:
// - fn_Auth_* (guest, check, user, id, enabledSocialProviders)
// - fn_Turnstile_siteKey
// - Disk-backed Markdown::readFile
func (b *MachineCodeBuilder) emitNativeIntrinsics() {
	if b.hasRelocTarget("__joss_grandb_get_tables", "fn___joss_db_get_table", "fn___joss_db_set_table", "fn___joss_db_is_connected", "fn___joss_db_query", "fn___joss_db_execute") {
		// __joss_grandb_get_tables() -> rax = tablesMap
		b.defineLabel("__joss_grandb_get_tables")
		b.emitX64Register("Push", x64RBP)
		b.emitX64Form("Mov", x64RBP, x64RSP)
		b.emitX64Form("SubtractSmall", x64RSP, 32)
		b.emitMovRAXData(dataOffGranDBTables)
		b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
		b.emitJneLabel(".gdb_tables_ok")
		b.emitCallLabel("joss_map_new")
		b.emitMovDataRAX(dataOffGranDBTables)

		// Pre-populate tables if seed data was provided at build time
		if len(b.seedTables) > 0 {
			b.emitCallLabel("__joss_grandb_seed_tables")
		}

		b.defineLabel(".gdb_tables_ok")
		b.emitMovRAXData(dataOffGranDBTables)
		b.emitX64Form("Mov", x64RSP, x64RBP)
		b.emitX64Register("Pop", x64RBP)
		b.emitX64Form("Return")

		// __joss_db_get_table(rcx = tableName) -> rax = rowsArr
		b.defineLabel("fn___joss_db_get_table")
		b.emitX64Register("Push", x64RBP)
		b.emitX64Form("Mov", x64RBP, x64RSP)              // push rbp; mov rbp, rsp
		b.emitX64Register("Push", x64R12, x64R13, x64R14) // push r12, r13, r14
		b.emitX64Form("SubtractSmall", x64RSP, 40)        // sub rsp, 40 (16-byte aligned)
		b.emitX64Form("Mov", x64R12, x64RCX)              // mov r12, rcx (tableName)
		b.emitCallLabel("__joss_grandb_get_tables")
		b.emitX64Form("Mov", x64R13, x64RAX)  // mov r13, rax (tablesMap)
		b.emitX64Form("Mov", x64RCX, x64R13)  // mov rcx, r13
		b.emitX64Form("Mov", x64RDX, x64R12)  // mov rdx, r12
		b.emitCallLabel("joss_map_get_i64")   // rax = rowsArr
		b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
		b.emitJneLabel(".get_tbl_done")
		b.emitX64MoveInt(x64RCX, 16) // mov ecx, 16
		b.emitCallLabel("joss_arr_new")
		b.emitX64Form("Mov", x64R14, x64RAX) // mov r14, rax (newArr)
		b.emitX64Form("Mov", x64RCX, x64R13) // mov rcx, r13 (tablesMap)
		b.emitX64Form("Mov", x64RDX, x64R12) // mov rdx, r12 (tableName)
		b.emitX64Form("Mov", x64R8, x64R14)  // mov r8, r14  (newArr)
		b.emitCallLabel("joss_map_set_i64")
		b.emitX64Form("Mov", x64RAX, x64R14) // mov rax, r14
		b.defineLabel(".get_tbl_done")
		b.emitX64Form("AddSmall", x64RSP, 40)            // add rsp, 40
		b.emitX64Register("Pop", x64R14, x64R13, x64R12) // pop r14, r13, r12
		b.emitX64Register("Pop", x64RBP)
		b.emitX64Form("Return")

		// __joss_db_set_table(rcx = tableName, rdx = rowsArr) -> rax = 1
		b.defineLabel("fn___joss_db_set_table")
		b.emitX64Register("Push", x64RBP)
		b.emitX64Form("Mov", x64RBP, x64RSP)              // push rbp; mov rbp, rsp
		b.emitX64Register("Push", x64R12, x64R13, x64R14) // push r12, r13, r14
		b.emitX64Form("SubtractSmall", x64RSP, 40)        // sub rsp, 40
		b.emitX64Form("Mov", x64R12, x64RCX)              // mov r12, rcx (tableName)
		b.emitX64Form("Mov", x64R14, x64RDX)              // mov r14, rdx (rowsArr)
		b.emitCallLabel("__joss_grandb_get_tables")
		b.emitX64Form("Mov", x64RCX, x64RAX) // mov rcx, rax (tablesMap)
		b.emitX64Form("Mov", x64RDX, x64R12) // mov rdx, r12 (tableName)
		b.emitX64Form("Mov", x64R8, x64R14)  // mov r8, r14  (rowsArr)
		b.emitCallLabel("joss_map_set_i64")
		b.emitX64MoveInt(x64RAX, 1) // mov eax, 1
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Register("Pop", x64R14, x64R13, x64R12, x64RBP)
		b.emitX64Form("Return")

		// Keep each JIT fallback separate. A program opening SQLite explicitly
		// may retain the query/execute functions while pruning is_connected.
		if b.isJITMode && !hasProgramFunction(b.prog, "__joss_db_is_connected") {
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

		if b.isJITMode && !hasProgramFunction(b.prog, "__joss_db_query") && b.hasRelocTarget("fn___joss_db_query") {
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

		if b.isJITMode && !hasProgramFunction(b.prog, "__joss_db_execute") && b.hasRelocTarget("fn___joss_db_execute") {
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

		// __joss_grandb_seed_tables: Populates dataOffGranDBTables with build-time seeded data
		if len(b.seedTables) > 0 {
			b.defineLabel("__joss_grandb_seed_tables")
			b.emitX64Register("Push", x64RBP)
			b.emitX64Form("Mov", x64RBP, x64RSP)                              // push rbp; mov rbp, rsp
			b.emitX64Register("Push", x64RBX, x64R12, x64R13, x64R14, x64R15) // push rbx, r12, r13, r14, r15
			b.emitX64Form("SubtractSmall", x64RSP, 40)                        // sub rsp, 40

			b.emitMovRAXData(dataOffGranDBTables)
			b.emitX64Form("Mov", x64R12, x64RAX) // mov r12, rax (tablesMap)

			// Iterate over each seeded table
			for tblName, rows := range b.seedTables {
				// Create array for table rows: joss_arr_new(initialCap)
				capVal := len(rows)
				if capVal < 16 {
					capVal = 16
				}
				b.emitX64MoveInt(x64RCX, uint32(capVal)) // mov ecx, capVal
				b.emitCallLabel("joss_arr_new")
				b.emitX64Form("Mov", x64R13, x64RAX) // mov r13, rax (rowsArr)

				// Register table in tablesMap: joss_map_set_i64(tablesMap, tblName, rowsArr)
				b.emitX64Form("Mov", x64RCX, x64R12) // mov rcx, r12 (tablesMap)
				b.emitLeaRDXString(tblName)          // mov rdx, tblName
				b.emitX64Form("Mov", x64R8, x64R13)  // mov r8, r13  (rowsArr)
				b.emitCallLabel("joss_map_set_i64")

				// Populate rows
				for _, row := range rows {
					b.emitCallLabel("joss_map_new")
					b.emitX64Form("Mov", x64R14, x64RAX) // mov r14, rax (rowMap)

					for colName, colVal := range row {
						b.emitX64Form("Mov", x64RCX, x64R14) // mov rcx, r14 (rowMap)
						b.emitLeaRDXString(colName)          // mov rdx, colName
						b.emitLeaR8String(colVal)            // mov r8, colVal
						b.emitCallLabel("joss_map_set_i64")
					}

					// Append rowMap to rowsArr: joss_arr_push_i64(rowsArr, rowMap)
					b.emitX64Form("Mov", x64RCX, x64R13) // mov rcx, r13 (rowsArr)
					b.emitX64Form("Mov", x64RDX, x64R14) // mov rdx, r14 (rowMap)
					b.emitCallLabel("joss_arr_push_i64")
				}
			}

			b.emitX64Form("AddSmall", x64RSP, 40)                            // add rsp, 40
			b.emitX64Register("Pop", x64R15, x64R14, x64R13, x64R12, x64RBX) // pop r15, r14, r13, r12, rbx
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
