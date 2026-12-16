package native

import (
	"bytes"
	"fmt"
	"io"

	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// Both publishers check the first encoding error before linking the image.
type registerWriter struct{ err error }

func (w *registerWriter) write(out *bytes.Buffer, name string, args ...uint32) {
	if w.err != nil {
		return
	}
	data, n, err := leaf.Registers(name, args...)
	if err != nil {
		w.err = err
		return
	}
	_, w.err = out.Write(data[:n])
}

func (w *registerWriter) block(out *bytes.Buffer, name string) {
	if w.err != nil {
		return
	}
	data, err := leaf.Block(name)
	if err != nil {
		w.err = err
		return
	}
	_, w.err = out.WriteString(data)
}

func (w *registerWriter) selectForm(out *bytes.Buffer, name string, args ...int64) {
	if w.err != nil {
		return
	}
	data, n, err := leaf.Select(name, args...)
	if err != nil {
		w.err = err
		return
	}
	_, w.err = out.Write(data[:n])
}

// A frame is fully checked before it can enter the executable image.
func (w *registerWriter) frame(out *bytes.Buffer, listing io.Writer, cpu, platform string, requested int64, exit bool) uint32 {
	if w.err != nil {
		return 0
	}
	data, n, size, err := leaf.Frame(cpu, requested, exit)
	if err != nil {
		w.err = err
		return 0
	}
	if !exit {
		w.walk(out, cpu, platform, size, true)
		if w.err != nil {
			return 0
		}
	}
	_, w.err = out.Write(data[:n])
	phase := "entry"
	if exit {
		phase = "exit"
	}
	fmt.Fprintf(listing, "    ; Joss frame %s %s size=%d bytes=%d\n", cpu, phase, size, n)
	return size
}

func (w *registerWriter) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// Restore in reverse order. The same ABI that allocated the slots describes
// both directions, including the sign and unit of each displacement.
func (w *registerWriter) saved(out *bytes.Buffer, abi leaf.StackABI, alloc *RegAllocResult, restore bool) {
	if alloc == nil || w.err != nil {
		return
	}
	for i := range alloc.UsedCalleeSaved {
		j := i
		if restore {
			j = len(alloc.UsedCalleeSaved) - 1 - i
		}
		data, n, err := abi.SavedRegister(alloc.UsedCalleeSaved[j], alloc.firstSaveSlot+j, restore)
		if err != nil {
			w.fail(err)
			return
		}
		if _, err := out.Write(data[:n]); err != nil {
			w.fail(err)
			return
		}
	}
}

func (w *registerWriter) frameAccess(out *bytes.Buffer, abi leaf.StackABI, reg, base uint32, disp int32, load bool) {
	if w.err != nil {
		return
	}
	data, n, err := abi.FrameAccess(reg, base, disp, load)
	if err != nil {
		w.fail(err)
		return
	}
	_, w.err = out.Write(data[:n])
}

func (w *registerWriter) walk(out *bytes.Buffer, cpu, platform string, size uint32, entry bool) {
	if w.err != nil {
		return
	}
	data, err := leaf.StackWalk(cpu, platform, size, entry)
	if err != nil {
		w.fail(err)
		return
	}
	if len(data) > 0 {
		_, w.err = out.Write(data)
	}
}

func (w *registerWriter) localAddress(out *bytes.Buffer, reg uint32, offset int32) {
	if w.err != nil {
		return
	}
	data, n, err := leaf.ARM64LocalAddress(reg, offset)
	if err != nil {
		w.fail(err)
		return
	}
	_, w.err = out.Write(data[:n])
}

func (w *registerWriter) address(out *bytes.Buffer, reg uint32) {
	if w.err != nil {
		return
	}
	slot, err := leaf.AddressPlaceholder(reg)
	if err != nil {
		w.err = err
		return
	}
	_, w.err = out.Write(slot[:])
}

func (w *registerWriter) constant(out *bytes.Buffer, cpu string, reg uint32, value uint64, mode leaf.ConstantMode) {
	if w.err != nil {
		return
	}
	data, n, err := leaf.Constant(cpu, reg, value, mode)
	if err != nil {
		w.err = err
		return
	}
	_, w.err = out.Write(data[:n])
}

func (w *registerWriter) reference(out *bytes.Buffer, op string, variant uint32) *leaf.ReferencePlan {
	if w.err != nil {
		return nil
	}
	plan, err := leaf.Reference(op, variant)
	if err != nil {
		w.err = err
		return nil
	}
	_, w.err = out.WriteString(plan.Text())
	return plan
}

func (w *registerWriter) arithmetic(out *bytes.Buffer, name string, value int64) {
	if w.err != nil {
		return
	}
	data, n, err := leaf.Arithmetic(name, value)
	if err != nil {
		w.err = err
		return
	}
	_, w.err = out.Write(data[:n])
}

func (w *registerWriter) tryImmediate(out *bytes.Buffer, op string, value int64) bool {
	if w.err != nil {
		return false
	}
	data, n, matched, err := leaf.TryImmediate(op, value)
	if err != nil {
		w.err = err
		return false
	}
	if !matched {
		return false
	}
	_, w.err = out.Write(data[:n])
	return w.err == nil
}

// The same Joss frame forms handle register and stack parameters on both CPUs.
func (w *registerWriter) parameters(out *bytes.Buffer, abi leaf.StackABI, frame uint32, fn *ir.Function, offsets map[string]int32) error {
	for i, param := range fn.Params {
		arg, slot, err := abi.Parameter(i, frame)
		if err != nil {
			return err
		}
		if arg.Stack {
			w.frameAccess(out, abi, arg.Reg, abi.FrameBase(), arg.Offset, true)
		}
		w.frameAccess(out, abi, arg.Reg, abi.FrameBase(), slot, false)
		if w.err != nil {
			return w.err
		}
		offsets[cleanName(param.Name)] = slot
		offsets[param.Name] = slot
	}
	return w.err
}

func (w *registerWriter) closure(out *bytes.Buffer, abi *leaf.StackABI, invoke bool, count int) {
	if w.err != nil {
		return
	}
	data, n, err := abi.ClosureStep(invoke, count)
	if err != nil {
		w.fail(err)
		return
	}
	_, w.err = out.Write(data[:n])
}

func (w *registerWriter) prepareClosure(out *bytes.Buffer, abi *leaf.StackABI, call func(string)) {
	if w.err != nil {
		return
	}
	data, n, err := abi.ClosureOutput()
	if err != nil {
		w.fail(err)
		return
	}
	if _, err = out.Write(data[:n]); err != nil {
		w.fail(err)
		return
	}
	call("joss_closure_prepare_call")
	w.closure(out, abi, false, 0)
}

func (w *registerWriter) invokeWorker(out *bytes.Buffer, cpu string, call func(string)) {
	if w.err != nil {
		return
	}
	abi, err := leaf.Stack(cpu)
	if err != nil {
		w.fail(err)
		return
	}
	w.prepareClosure(out, &abi, call)
	w.closure(out, &abi, true, 0)
}

func (w *registerWriter) callArea(out *bytes.Buffer, abi *leaf.StackABI, size uint32, restore bool) {
	if w.err != nil || size == 0 {
		return
	}
	data, n, err := abi.CallArea(size, restore)
	if err != nil {
		w.fail(err)
		return
	}
	_, w.err = out.Write(data[:n])
}

// Both CPUs consume the same sequence of verified argument transfers.
// Frame-relative loads stay in the target adapter, including its caches.
func (w *registerWriter) prepareInternalCall(out *bytes.Buffer, abi *leaf.StackABI, cpu, platform string, args []ir.Value, indirect bool, load func(uint32, ir.Value)) uint32 {
	if w.err != nil {
		return 0
	}
	plan, err := abi.PlanCall(len(args))
	if err != nil {
		w.fail(err)
		return 0
	}
	if plan.StackBytes != 0 {
		w.walk(out, cpu, platform, plan.StackBytes, false)
		w.callArea(out, abi, plan.StackBytes, false)
	}
	for arg := range plan.Arguments {
		if w.err != nil {
			return 0
		}
		if !arg.Zero {
			load(arg.Reg, args[arg.Index])
		}
		if arg.Zero || arg.Stack {
			data, n, err := plan.Transfer(arg)
			if err != nil {
				w.fail(err)
				return 0
			}
			if w.err != nil {
				return 0
			}
			_, w.err = out.Write(data[:n])
		}
	}
	if w.err != nil {
		return 0
	}
	if indirect {
		w.closure(out, abi, true, len(args))
	} else {
		data, n, err := plan.DirectCall()
		if err != nil {
			w.fail(err)
			return 0
		}
		if n != 0 {
			_, w.err = out.Write(data[:n])
		}
	}
	return plan.StackBytes
}
