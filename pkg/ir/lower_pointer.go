package ir

// Native LoadInst and StoreInst transfer one 64-bit word, even for narrow
// scalar slots. Check the actual address used by this access, without reusing
// a successful check across calls, mutations or owner changes. This checks
// the address shape only. Ownership and extent are separate obligations.
func (l *Lowerer) guardWordAddress(ptr Value, line int) {
	l.guardAddressRange(ptr, line, 0)
}

// For a fixed layout the last byte must also fit the managed address range.
// Raw pointers may refer to OS storage outside the managed range.
func (l *Lowerer) guardAddressRange(ptr Value, line int, size uint32) {
	fn := l.currentFn
	low := fn.NewTemp(TypeI64, "address_low")
	aligned := fn.NewTemp(TypeBool, "address_aligned")
	valid := fn.NewTemp(TypeBool, "address_positive")
	ok := fn.NewTemp(TypeBool, "address_ok")
	l.currBlock.AddInstruction(&BinaryInst{Dest: low, Op: OpAnd, Left: ptr, Right: NewConstInt(7, TypeI64)})
	l.currBlock.AddInstruction(&CompareInst{Dest: aligned, Op: OpCmpEq, Left: low, Right: NewConstInt(0, TypeI64)})
	l.currBlock.AddInstruction(&CompareInst{Dest: valid, Op: OpCmpGe, Left: ptr, Right: NewConstInt(4096, TypeI64)})
	l.currBlock.AddInstruction(&BinaryInst{Dest: ok, Op: OpAnd, Left: valid, Right: aligned})
	if size > 0 {
		fits := fn.NewTemp(TypeBool, "layout_fits")
		l.currBlock.AddInstruction(&CompareInst{Dest: fits, Op: OpCmpLe, Left: ptr, Right: NewConstInt((1<<48)-int64(size), TypeI64)})
		validRange := fn.NewTemp(TypeBool, "layout_ok")
		l.currBlock.AddInstruction(&BinaryInst{Dest: validRange, Op: OpAnd, Left: ok, Right: fits})
		ok = validRange
	}
	fail := fn.NewBlock("invalid_address")
	pass := fn.NewBlock("word_access")
	l.currBlock.SetTerminator(&BranchTerminator{Cond: ok, TrueBlock: pass, FalseBlock: fail})
	fail.AddInstruction(&ThrowInst{Val: NewConstString("Invalid or unaligned native word address"), SourceLine: line})
	fail.SetTerminator(&UnreachableTerminator{})
	l.currBlock = pass
}
