package native

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strconv"

	"github.com/jossecurity/joss/pkg/ir"
)

const (
	jossWireReqMagic  = "JNB1"
	jossWireRespMagic = "JBC1"
	jossWireVersion   = 1
)

// JossBackendReloc represents a serialized relocation from the Joss native linker.
type JossBackendReloc struct {
	Offset uint32
	Kind   uint32
	Target string
	Addend int64
}

// JossBackendImport represents a serialized dynamic import resolved or emitted by Joss.
type JossBackendImport struct {
	Library        string
	Symbol         string
	DataSlotOffset uint32
}

// JossBackendImageResult is the structured output decoded from JBC1 wire bytes.
type JossBackendImageResult struct {
	Format          string
	TextRVA         uint32
	RODataRVA       uint32
	DataRVA         uint32
	DataSize        uint32
	PageAlign       uint32
	Text            []byte
	ROData          []byte
	DataOffsets     map[string]uint32
	RODataOffsets   map[string]uint32
	Relocs          []JossBackendReloc
	Imports         []JossBackendImport
	ExecutableBytes []byte
}

func writeWireString(buf *bytes.Buffer, s string) {
	_ = binary.Write(buf, binary.LittleEndian, uint32(len(s)))
	buf.WriteString(s)
}

func encodeWireOperand(buf *bytes.Buffer, val ir.Value) error {
	if val == nil {
		buf.WriteByte(0)
		writeWireString(buf, "null")
		return nil
	}
	valType := val.Type().String()
	switch v := val.(type) {
	case *ir.ConstNull:
		buf.WriteByte(0)
		writeWireString(buf, valType)
	case *ir.ConstInt:
		buf.WriteByte(1)
		writeWireString(buf, valType)
		_ = binary.Write(buf, binary.LittleEndian, v.Val)
	case *ir.ConstBool:
		buf.WriteByte(2)
		writeWireString(buf, valType)
		if v.Val {
			buf.WriteByte(1)
		} else {
			buf.WriteByte(0)
		}
	case *ir.ConstFloat:
		buf.WriteByte(3)
		writeWireString(buf, valType)
		_ = binary.Write(buf, binary.LittleEndian, math.Float64bits(v.Val))
	case *ir.ConstString:
		buf.WriteByte(4)
		writeWireString(buf, valType)
		writeWireString(buf, v.Val)
	case *ir.TempValue:
		buf.WriteByte(5)
		writeWireString(buf, valType)
		writeWireString(buf, v.String())
	case *ir.ParamValue:
		buf.WriteByte(6)
		writeWireString(buf, valType)
		_ = binary.Write(buf, binary.LittleEndian, uint32(v.Index))
		writeWireString(buf, v.Name)
	case *ir.GlobalValue:
		buf.WriteByte(7)
		writeWireString(buf, valType)
		writeWireString(buf, v.Name)
	default:
		return fmt.Errorf("JOSS-WIRE-005: operando IR no serializable: %T", val)
	}
	return nil
}

// EncodeJossBackendRequest serializes a verified *ir.Program and build target into a versioned JNB1 packet.
func EncodeJossBackendRequest(prog *ir.Program, target Target, sinkMode string, guiMode bool) ([]byte, error) {
	if prog == nil {
		return nil, fmt.Errorf("JOSS-WIRE-006: programa IR nulo")
	}
	if sinkMode != "aot" && sinkMode != "jit" {
		return nil, fmt.Errorf("JOSS-WIRE-003: sinkMode inválido: %q", sinkMode)
	}
	var buf bytes.Buffer
	buf.WriteString(jossWireReqMagic)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(jossWireVersion))
	writeWireString(&buf, target.OS)
	writeWireString(&buf, target.Arch)
	writeWireString(&buf, sinkMode)
	if guiMode {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}

	gNames := make([]string, 0, len(prog.Globals))
	for gn := range prog.Globals {
		gNames = append(gNames, gn)
	}
	sort.Strings(gNames)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(gNames)))
	for _, gn := range gNames {
		g := prog.Globals[gn]
		writeWireString(&buf, g.Name)
		writeWireString(&buf, g.Type.String())
	}

	fNames := make([]string, 0, len(prog.Functions))
	for fn := range prog.Functions {
		fNames = append(fNames, fn)
	}
	sort.Strings(fNames)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fNames)))
	for _, fName := range fNames {
		fn := prog.Functions[fName]
		writeWireString(&buf, fn.Name)
		retType := fn.ReturnType.String()
		if retType == "" {
			retType = "void"
		}
		writeWireString(&buf, retType)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fn.Params)))
		for _, p := range fn.Params {
			_ = binary.Write(&buf, binary.LittleEndian, uint32(p.Index))
			writeWireString(&buf, p.Name)
			writeWireString(&buf, p.ValueType.String())
		}

		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(fn.Blocks)))
		for _, blk := range fn.Blocks {
			writeWireString(&buf, blk.Label)
			wireInsts := make([]ir.Instruction, 0, len(blk.Instructions))
			for _, rawInst := range blk.Instructions {
				switch concrete := rawInst.(type) {
				case *ir.CastInst, *ir.BoxValueInst, *ir.UnboxValueInst:
					if lowered, err := selectWordInstruction(rawInst); err == nil && lowered != nil {
						wireInsts = append(wireInsts, lowered)
					} else {
						wireInsts = append(wireInsts, rawInst)
					}
				case *ir.NewObjectInst:
					wireInsts = append(wireInsts, selectObjectAllocation(prog, concrete))
				case *ir.NewArrayInst, *ir.NewMapInst, *ir.ArrayGetInst, *ir.ArraySetInst, *ir.MapGetInst, *ir.MapSetInst, *ir.MapDeleteInst:
					if err := emitCollectionCalls(rawInst, func(c ir.Instruction) error {
						wireInsts = append(wireInsts, c)
						return nil
					}); err != nil {
						return nil, err
					}
				default:
					wireInsts = append(wireInsts, rawInst)
				}
			}
			_ = binary.Write(&buf, binary.LittleEndian, uint32(len(wireInsts)))
			for _, inst := range wireInsts {
				op := string(inst.Opcode())
				dest := ""
				destType := ""
				if res := inst.Result(); res != nil {
					dest = res.String()
					destType = res.Type().String()
				}
				callee := ""
				extra := ""
				args := inst.Operands()
				switch concrete := inst.(type) {
				case *ir.CallInst:
					op = "call"
					callee = concrete.Callee
				case *ir.CallBuiltinInst:
					op = "call_builtin"
					callee = concrete.BuiltinID
				case *ir.CallRuntimeInst:
					op = "call_runtime"
					callee = concrete.Func
				case *ir.CallIndirectInst:
					op = "call_indirect"
				case *ir.CallHostServiceInst:
					op = "call"
					callee = jossHostServiceFunctionName(prog, concrete.ClassName, concrete.MethodName)
					args = hostServiceArguments(concrete)
				case *ir.CallPrimitiveMethodInst:
					op = "call_primitive"
					callee = concrete.MethodName
					if concrete.Recv != nil {
						extra = concrete.Recv.Type().String()
					}
				case *ir.GlobalLoadInst:
					callee = concrete.GlobalName
				case *ir.GlobalStoreInst:
					callee = concrete.GlobalName
				case *ir.ExternCallInst:
					callee = concrete.Symbol
					extra = concrete.LibraryPath
				case *ir.NewObjectInst:
					callee = concrete.ClassName
				case *ir.LoadFieldInst:
					if fixedOffset, call := selectField(prog, concrete.Obj, concrete.FieldName, concrete.Dest, nil); call != nil {
						op = "call_runtime"
						callee = call.Func
						args = call.Args
					} else {
						extra = strconv.Itoa(int(fixedOffset))
					}
				case *ir.StoreFieldInst:
					if fixedOffset, call := selectField(prog, concrete.Obj, concrete.FieldName, nil, concrete.Val); call != nil {
						op = "call_runtime"
						callee = call.Func
						args = call.Args
					} else {
						extra = strconv.Itoa(int(fixedOffset))
					}
				case *ir.CastInst:
					extra = concrete.TargetType.String()
				}
				writeWireString(&buf, op)
				writeWireString(&buf, dest)
				writeWireString(&buf, destType)
				writeWireString(&buf, callee)
				writeWireString(&buf, extra)
				_ = binary.Write(&buf, binary.LittleEndian, uint32(len(args)))
				for _, a := range args {
					if err := encodeWireOperand(&buf, a); err != nil {
						return nil, err
					}
				}
			}

			if blk.Terminator == nil {
				writeWireString(&buf, "unreachable")
				_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
				_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
			} else {
				writeWireString(&buf, string(blk.Terminator.Opcode()))
				tOps := blk.Terminator.Operands()
				_ = binary.Write(&buf, binary.LittleEndian, uint32(len(tOps)))
				for _, to := range tOps {
					if err := encodeWireOperand(&buf, to); err != nil {
						return nil, err
					}
				}
				succs := blk.Terminator.Successors()
				_ = binary.Write(&buf, binary.LittleEndian, uint32(len(succs)))
				for _, s := range succs {
					lbl := ""
					if s != nil {
						lbl = s.Label
					}
					writeWireString(&buf, lbl)
				}
			}
		}
	}
	return buf.Bytes(), nil
}

type wireByteReader struct {
	data []byte
	pos  int
}

func (r *wireByteReader) readBytes(n int) ([]byte, error) {
	if n < 0 || r.pos+n > len(r.data) {
		return nil, fmt.Errorf("JOSS-WIRE-007: respuesta JBC1 truncada en offset %d", r.pos)
	}
	out := r.data[r.pos : r.pos+n]
	r.pos += n
	return out, nil
}

func (r *wireByteReader) u8() (byte, error) {
	b, err := r.readBytes(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

func (r *wireByteReader) u32() (uint32, error) {
	b, err := r.readBytes(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}

func (r *wireByteReader) i64() (int64, error) {
	b, err := r.readBytes(8)
	if err != nil {
		return 0, err
	}
	return int64(binary.LittleEndian.Uint64(b)), nil
}

func (r *wireByteReader) str() (string, error) {
	n, err := r.u32()
	if err != nil {
		return "", err
	}
	b, err := r.readBytes(int(n))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// DecodeJossBackendResponse parses a versioned JBC1 payload emitted by Joss NativeBackendDriver.
func DecodeJossBackendResponse(raw []byte) (*JossBackendImageResult, error) {
	r := &wireByteReader{data: raw}
	magic, err := r.readBytes(4)
	if err != nil {
		return nil, err
	}
	if string(magic) != jossWireRespMagic {
		return nil, fmt.Errorf("JOSS-WIRE-008: firma JBC1 inválida %q", string(magic))
	}
	ver, err := r.u32()
	if err != nil {
		return nil, err
	}
	if ver != jossWireVersion {
		return nil, fmt.Errorf("JOSS-WIRE-008: versión JBC1 no soportada %d", ver)
	}
	status, err := r.u8()
	if err != nil {
		return nil, err
	}
	if status != 0 {
		msg, err := r.str()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%s", msg)
	}

	res := &JossBackendImageResult{
		DataOffsets:   make(map[string]uint32),
		RODataOffsets: make(map[string]uint32),
	}
	if res.Format, err = r.str(); err != nil {
		return nil, err
	}
	if res.TextRVA, err = r.u32(); err != nil {
		return nil, err
	}
	if res.RODataRVA, err = r.u32(); err != nil {
		return nil, err
	}
	if res.DataRVA, err = r.u32(); err != nil {
		return nil, err
	}
	if res.DataSize, err = r.u32(); err != nil {
		return nil, err
	}
	if res.PageAlign, err = r.u32(); err != nil {
		return nil, err
	}

	textLen, err := r.u32()
	if err != nil {
		return nil, err
	}
	tb, err := r.readBytes(int(textLen))
	if err != nil {
		return nil, err
	}
	res.Text = append([]byte(nil), tb...)

	roLen, err := r.u32()
	if err != nil {
		return nil, err
	}
	rb, err := r.readBytes(int(roLen))
	if err != nil {
		return nil, err
	}
	res.ROData = append([]byte(nil), rb...)

	numDataOff, err := r.u32()
	if err != nil {
		return nil, err
	}
	for i := uint32(0); i < numDataOff; i++ {
		k, err := r.str()
		if err != nil {
			return nil, err
		}
		v, err := r.u32()
		if err != nil {
			return nil, err
		}
		res.DataOffsets[k] = v
	}

	numROOff, err := r.u32()
	if err != nil {
		return nil, err
	}
	for i := uint32(0); i < numROOff; i++ {
		k, err := r.str()
		if err != nil {
			return nil, err
		}
		v, err := r.u32()
		if err != nil {
			return nil, err
		}
		res.RODataOffsets[k] = v
	}

	numRelocs, err := r.u32()
	if err != nil {
		return nil, err
	}
	res.Relocs = make([]JossBackendReloc, numRelocs)
	for i := uint32(0); i < numRelocs; i++ {
		off, err := r.u32()
		if err != nil {
			return nil, err
		}
		kind, err := r.u32()
		if err != nil {
			return nil, err
		}
		target, err := r.str()
		if err != nil {
			return nil, err
		}
		addend, err := r.i64()
		if err != nil {
			return nil, err
		}
		res.Relocs[i] = JossBackendReloc{Offset: off, Kind: kind, Target: target, Addend: addend}
	}

	numImports, err := r.u32()
	if err != nil {
		return nil, err
	}
	res.Imports = make([]JossBackendImport, numImports)
	for i := uint32(0); i < numImports; i++ {
		lib, err := r.str()
		if err != nil {
			return nil, err
		}
		sym, err := r.str()
		if err != nil {
			return nil, err
		}
		slot, err := r.u32()
		if err != nil {
			return nil, err
		}
		res.Imports[i] = JossBackendImport{Library: lib, Symbol: sym, DataSlotOffset: slot}
	}

	exeLen, err := r.u32()
	if err != nil {
		return nil, err
	}
	eb, err := r.readBytes(int(exeLen))
	if err != nil {
		return nil, err
	}
	res.ExecutableBytes = append([]byte(nil), eb...)
	return res, nil
}
