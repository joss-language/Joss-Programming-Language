package native

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// Resolve a Joss rule against this program before preparing any arguments.
func (b *nativeImage) callTarget(scope, name string, args []ir.Value) (leaf.CallTarget, error) {
	if name == "" {
		return leaf.CallTarget{}, fmt.Errorf("missing %s call target", scope)
	}
	operand := "any"
	if len(args) > 0 {
		t := args[0].Type()
		switch {
		case t.Kind == ir.TypeKindString:
			operand = "string"
		case t.Kind == ir.TypeKindF64:
			operand = "float"
		case len(args) == 1 && t.Kind == ir.TypeKindBool:
			operand = "bool"
		case len(args) == 1 && t.IsInteger():
			operand = "integer"
		case t.IsInteger() || t.Kind == ir.TypeKindBool:
			operand = "ordinal-extra"
		}
	}
	route, ok, err := leaf.LookupCall(scope, name, operand)
	if err != nil {
		return leaf.CallTarget{}, err
	}
	if ok && (route.Owner == "" || hasProgramFunction(b.prog, route.Owner)) {
		if strings.HasPrefix(route.Label, "joss_print_") && len(args) != 1 {
			return leaf.CallTarget{}, fmt.Errorf("expected one operand for %s, got %d", name, len(args))
		}
		return route, nil
	}
	if strings.HasPrefix(name, "fn_") {
		return leaf.CallTarget{Label: name}, nil
	}
	switch scope {
	case "direct":
		if !hasProgramFunction(b.prog, name) && (strings.HasPrefix(name, "joss_") || strings.HasPrefix(name, "__joss_rt_")) {
			return leaf.CallTarget{Label: name}, nil
		}
	case "runtime":
		if !hasProgramFunction(b.prog, name) {
			if strings.HasPrefix(name, "joss_") {
				return leaf.CallTarget{Label: name}, nil
			}
			return leaf.CallTarget{Label: "joss_" + name}, nil
		}
	case "builtin":
	default:
		return leaf.CallTarget{}, fmt.Errorf("invalid call scope %q", scope)
	}
	return leaf.CallTarget{Label: "fn_" + name}, nil
}

// The two adapters only bind the result register and frame representation.
// Load the raw word even for floats. The Joss recipe owns the conversion.
func (b *MachineCodeBuilder) emitInlineScalar(layout *fnFrameLayout, op string, val ir.Value, dest *ir.TempValue) {
	b.emitLoadValToRAX(layout, val)
	if op != "copy" {
		b.registers.arithmetic(&b.text, "amd64."+op, 0)
		b.invalidateRegCache()
	}
	if dest != nil {
		b.emitStoreTempFromRAX(layout, dest)
	}
}

func (b *ARM64Builder) emitInlineScalar(layout *arm64FrameLayout, op string, val ir.Value, dest *ir.TempValue) {
	b.emitLoadValToReg(layout, regX0, val)
	if op != "copy" {
		b.registers.arithmetic(&b.text, "arm64."+op, 0)
	}
	if dest != nil {
		b.emitStoreTempReg(layout, regX0, dest)
	}
}
