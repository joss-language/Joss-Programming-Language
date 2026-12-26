package ir

// Native LoadInst and StoreInst transfer one 64-bit word, even for narrow
// scalar slots. Check the actual address used by this access, without reusing
// a successful check across calls, mutations or owner changes. This checks
// the address shape only. Ownership and extent are separate obligations.
func (l *Lowerer) guardWordAddress(ptr Value, line int) {
	l.guardAddressRange(ptr, line, 0)
}

// guardTypedPointer validates a pointer access using the struct allocation size
// when the element type refers to a known layout.
func (l *Lowerer) guardTypedPointer(ptr Value, elemType Type, line int) {
	if elemType.Kind == TypeKindStruct && l.prog != nil {
		if layout := l.prog.ClassLayouts[elemType.Name]; layout != nil && layout.AllocSize > 0 {
			l.guardAddressRange(ptr, line, layout.AllocSize)
			return
		}
	}
	l.guardAddressRange(ptr, line, 0)
}

// For a fixed layout the last byte must also fit the managed address range.
// Raw pointers may refer to OS storage outside the managed range.
func (l *Lowerer) guardAddressRange(ptr Value, line int, size uint32) {
	fn := l.currentFn

	valid := fn.NewTemp(TypeBool, "address_positive")
	l.currBlock.AddInstruction(&CompareInst{Dest: valid, Op: OpCmpGe, Left: ptr, Right: NewConstInt(4096, TypeI64)})
	nullFail := fn.NewBlock("null_pointer_deref")
	nonnull := fn.NewBlock("nonnull_pointer")
	l.currBlock.SetTerminator(&BranchTerminator{Cond: valid, TrueBlock: nonnull, FalseBlock: nullFail})
	nullFail.AddInstruction(&ThrowInst{Val: NewConstString("JOSS-MEM-011: null pointer dereference (Invalid or unaligned native word address)"), SourceLine: line})
	nullFail.SetTerminator(&UnreachableTerminator{})

	low := fn.NewTemp(TypeI64, "address_low")
	aligned := fn.NewTemp(TypeBool, "address_aligned")
	nonnull.AddInstruction(&BinaryInst{Dest: low, Op: OpAnd, Left: ptr, Right: NewConstInt(7, TypeI64)})
	nonnull.AddInstruction(&CompareInst{Dest: aligned, Op: OpCmpEq, Left: low, Right: NewConstInt(0, TypeI64)})
	ok := aligned
	if size > 0 {
		fits := fn.NewTemp(TypeBool, "layout_fits")
		nonnull.AddInstruction(&CompareInst{Dest: fits, Op: OpCmpLe, Left: ptr, Right: NewConstInt((1<<48)-int64(size), TypeI64)})
		validRange := fn.NewTemp(TypeBool, "layout_ok")
		nonnull.AddInstruction(&BinaryInst{Dest: validRange, Op: OpAnd, Left: aligned, Right: fits})
		ok = validRange
	}
	alignFail := fn.NewBlock("unaligned_pointer_deref")
	pass := fn.NewBlock("word_access")
	nonnull.SetTerminator(&BranchTerminator{Cond: ok, TrueBlock: pass, FalseBlock: alignFail})
	alignFail.AddInstruction(&ThrowInst{Val: NewConstString("JOSS-MEM-011: unaligned pointer dereference (Invalid or unaligned native word address)"), SourceLine: line})
	alignFail.SetTerminator(&UnreachableTerminator{})
	l.currBlock = pass
}
