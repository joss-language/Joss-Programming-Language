package nativeleaf

import "fmt"

type TempOperand uint8

const (
	rejectTemp TempOperand = iota
	FrameLoad
	RegisterValue
	FrameAddress
)

type operandTable [8]TempOperand

func parseOperands(lines *[]string) (operandTable, error) {
	var table operandTable
	if len(*lines) < len(table)+1 || (*lines)[0] != "operands-v1" {
		return table, fmt.Errorf("missing operand selection table")
	}
	for index, entry := range (*lines)[1 : len(table)+1] {
		switch entry {
		case "reject":
			table[index] = rejectTemp
		case "load":
			table[index] = FrameLoad
		case "register":
			table[index] = RegisterValue
		case "address":
			table[index] = FrameAddress
		default:
			return table, fmt.Errorf("unknown operand selection %q", entry)
		}
		action := table[index]
		if (action == FrameLoad || action == FrameAddress) && index&1 == 0 || action == RegisterValue && index&2 == 0 || action == FrameAddress && index&4 == 0 || index&4 != 0 && (action == FrameLoad || action == RegisterValue) {
			return table, fmt.Errorf("operand plan %d cannot use %s", index, entry)
		}
	}
	*lines = (*lines)[len(table)+1:]
	return table, nil
}

// SelectTemp uses the dimensions emitted by the seed driver, in order.
func SelectTemp(address, assigned, slot bool) (TempOperand, error) {
	catalog, err := load()
	if err != nil {
		return rejectTemp, err
	}
	index := 0
	if address {
		index |= 4
	}
	if assigned {
		index |= 2
	}
	if slot {
		index |= 1
	}
	action := catalog.operands[index]
	if action == rejectTemp {
		return action, fmt.Errorf("missing temporary slot (address=%t, assigned=%t)", address, assigned)
	}
	return action, nil
}
