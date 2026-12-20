package native

import (
	"fmt"
	"sort"

	"github.com/jossecurity/joss/pkg/ir"
)

const (
	// The preceding bytes contain fixed runtime data and task context slots.
	nativeGlobalDataStart uint32 = 0x900
	nativeGlobalDataEnd   uint32 = dataFixedSize
)

// assignNativeGlobalOffsets reserves deterministic pointer-sized slots in the
// standalone runtime data segment after the fixed OS/runtime fields.
func assignNativeGlobalOffsets(program *ir.Program) error {
	if program == nil || len(program.Globals) == 0 {
		return nil
	}
	names := make([]string, 0, len(program.Globals))
	for name, global := range program.Globals {
		if offset, ok := nativeTaskGlobalOffset(name); ok {
			global.DataOffset = offset
			continue
		}
		names = append(names, name)
	}
	if nativeGlobalDataStart+uint32(len(names))*8 > nativeGlobalDataEnd {
		return fmt.Errorf("native backend: %d global values exceed reserved data capacity", len(names))
	}
	sort.Strings(names)
	for index, name := range names {
		program.Globals[name].DataOffset = nativeGlobalDataStart + uint32(index)*8
	}
	return nil
}

func nativeGlobalOffset(program *ir.Program, name string) (uint32, bool) {
	if program == nil {
		return 0, false
	}
	global, ok := program.Globals[name]
	if !ok || global == nil {
		return 0, false
	}
	if offset, taskLocal := nativeTaskGlobalOffset(name); taskLocal {
		return offset, global.DataOffset == offset
	}
	if global.DataOffset < nativeGlobalDataStart || global.DataOffset+8 > nativeGlobalDataEnd {
		return 0, false
	}
	return global.DataOffset, true
}

func nativeTaskGlobalOffset(name string) (uint32, bool) {
	switch name {
	case "JossDbState::$scope":
		return dataOffDatabaseScope, true
	case "JossRequestMetrics::$active":
		return dataOffRequestMetrics, true
	case "JossHTTPContext::$request":
		return dataOffRequestParams, true
	case "JossHTTPContext::$session":
		return dataOffActiveSession, true
	case "JossSessionRuntimeState::$flash":
		return dataOffHTTPFlash, true
	case "JossSessionRuntimeState::$lastError":
		return dataOffHTTPSessionError, true
	case "JossSessionRuntimeState::$activeCsrf":
		return dataOffHTTPCSRF, true
	case "JossArena::$activeDepth":
		return dataOffArenaScopeDepth, true
	default:
		return 0, false
	}
}
