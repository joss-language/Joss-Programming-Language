package ir

import (
	"fmt"
	"strings"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
)

const managedLeafSource = "<std/mem/managed_leaf.joss>"
const pagesSource = "<std/mem/pages.joss>"
const managedHeapSource = "<std/mem/managed_heap.joss>"
const channelOwnerSource = "<std/mem/channel_owner.joss>"
const futureStartSource = "<std/mem/future_start.joss>"
const schedulerEventsSource = "<std/mem/scheduler_events.joss>"
const managedObjectSource = "<std/mem/managed_object.joss>"
const managedStringSource = "<std/mem/managed_string.joss>"
const managedBoxSource = "<std/mem/box.joss>"
const managedClosureSource = "<std/mem/managed_closure.joss>"
const managedMapSource = "<std/mem/managed_map.joss>"
const managedArraySource = "<std/mem/managed_array.joss>"

// Collection instructions need the same runtime even for clients that supply
// verified IR directly. Keep its immutable declarations apart from user IR.
var managedCollectionLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareByteLibrary("managed collections", managedArraySource, managedMapSource, managedClosureSource, managedBoxSource, managedStringSource, managedObjectSource, managedLeafSource, pagesSource, managedHeapSource, schedulerEventsSource, channelOwnerSource, futureStartSource)
})

// EmitManagedCollections validates every reserved name and ABI before publishing
// any labels. Each compilation owns the lowered functions it emits.
func EmitManagedCollections(prog *Program, referenced func(...string) bool, label func(string), emit func(*Function) error) error {
	return EmitManagedRuntime(prog, referenced, label, emit, nil)
}

// EmitManagedRuntime keeps publication state across late runtime linkage.
// Panic reporting, for example, needs string length even if the user IR
// never touches a string. Resolve its dependencies without emitting twice.
func EmitManagedRuntime(prog *Program, referenced func(...string) bool, label func(string), emit func(*Function) error, late func() error) error {
	prepared, err := managedCollectionLibrary()
	if err != nil {
		return err
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[managedArraySource] = true
	graph.LiveFiles[managedMapSource] = true
	graph.LiveFiles[managedClosureSource] = true
	graph.LiveFiles[managedBoxSource] = true
	graph.LiveFiles[managedStringSource] = true
	graph.LiveFiles[managedObjectSource] = true
	graph.LiveFiles[managedLeafSource] = true
	graph.LiveFiles[managedHeapSource] = true
	graph.LiveFiles[pagesSource] = true
	graph.LiveFiles[schedulerEventsSource] = true
	graph.LiveFiles[channelOwnerSource] = true
	graph.LiveFiles[futureStartSource] = true
	entries := []struct {
		name    string
		aliases []string
		args    int
		result  Type
	}{
		{"__joss_managed_heap_sweep", nil, 2, TypeI64},
		{"__joss_managed_heap_release", nil, 1, TypeI64},
		{"__joss_managed_heap_link", nil, 4, TypeVoid},
		{"__joss_managed_request_take", nil, 2, TypeI64},
		{"__joss_managed_heap_promote", nil, 3, TypeVoid},
		{"__joss_managed_heap_allocate", nil, 4, TypeI64},
		{"__joss_request_publish", nil, 1, TypeVoid},
		{"__joss_future_start", nil, 3, TypeI64},
		{"__joss_future_cancelled", nil, 0, TypeVoid},
		{"__joss_channel_share", nil, 4, TypeBool},
		{"__joss_channel_validate", []string{"joss_channel_is_valid"}, 1, TypeBool},
		{"__joss_iterator_tag", nil, 2, TypeBool},
		{"__joss_generator_validate", []string{"joss_generator_is_valid"}, 1, TypeBool},
		{"__joss_sched_event_pool", nil, 2, TypeI64},
		{"__joss_managed_arena_sync", nil, 2, TypeI64},
		{"__joss_managed_arena_switch", nil, 3, TypeVoid},
		{"__joss_managed_arena_used", nil, 3, TypeI64},
		{"__joss_managed_arena_begin", nil, 4, TypeI64},
		{"__joss_managed_arena_pause", nil, 3, TypeI64},
		{"__joss_managed_arena_resume", nil, 4, TypeVoid},
		{"__joss_managed_arena_scope_begin", nil, 4, TypeI64},
		{"__joss_managed_arena_detach", nil, 4, TypeVoid},
		{"__joss_managed_arena_finish", nil, 2, TypeI64},
		{"__joss_managed_arena_scope_end", nil, 4, TypeVoid},
		{"__joss_managed_arena_scope_destroy", nil, 4, TypeVoid},
		{"__joss_managed_arena_reset", nil, 2, TypeVoid},
		{"__joss_managed_arena_allocate", nil, 4, TypeI64},
		{"__joss_managed_leaf_bytes", []string{"__joss_socket_alloc_receive_buffer", "__joss_alloc_leaf_text", "__joss_alloc_leaf_bytes"}, 1, TypeI64},
		{"__joss_bytes_new", []string{"joss_bytes_new"}, 2, TypeI64},
		{"__joss_mutex_new", []string{"fn_Mutex_new"}, 0, TypeI64},
		{"__joss_parse_statm_pages", nil, 2, TypeI64},
		{"__joss_managed_object_receiver", nil, 1, TypeI64},
		{"__joss_managed_object_exception", []string{"joss_exception_receiver"}, 1, TypeI64},
		{"__joss_managed_object_throw", []string{"joss_exception_box"}, 2, TypeI64},
		{"__joss_managed_object_slot", nil, 2, TypeI64},
		{"__joss_managed_object_read", []string{"joss_obj_resolved_read"}, 3, TypeI64},
		{"__joss_managed_object_read_text", []string{"joss_obj_resolved_read_text"}, 3, TypeI64},
		{"__joss_managed_object_write", []string{"joss_obj_resolved_write"}, 4, TypeVoid},
		{"__joss_managed_object_new", []string{"joss_obj_new"}, 2, TypeI64},
		{"__joss_managed_object_find", nil, 2, TypeI64},
		{"__joss_managed_object_get", []string{"joss_obj_get_field_i64", "joss_map_get_i64"}, 2, TypeI64},
		{"__joss_managed_object_text", []string{"joss_obj_get_field_str", "joss_map_get_str"}, 2, TypeI64},
		{"__joss_managed_object_set", []string{"joss_obj_set_field_i64", "joss_obj_set_field_str", "joss_map_set_i64", "joss_map_set_str"}, 3, TypeVoid},
		{"__joss_managed_string_byte", []string{"fn___joss_byte_string"}, 1, TypeI64},
		{"__joss_managed_string_binary_length", []string{"fn___joss_binary_length"}, 1, TypeI64},
		{"__joss_managed_string_header", nil, 1, TypeI64},
		{"__joss_managed_string_word_equal", []string{"joss_word_equal"}, 2, TypeBool},
		{"__joss_managed_string_binary", nil, 1, TypeBool},
		{"__joss_managed_string_length", []string{"__joss_rt_strlen"}, 1, TypeI64},
		{"__joss_managed_string_data", nil, 1, TypeI64},
		{"__joss_managed_string_copy", nil, 3, TypeVoid},
		{"__joss_managed_string_concat", []string{"joss_str_concat", "fn_str_concat"}, 2, TypeI64},
		{"__joss_managed_string_append_int", []string{"joss_str_concat_i64"}, 2, TypeI64},
		{"__joss_managed_string_compare", []string{"__joss_rt_strcmp"}, 2, TypeI64},
		{"__joss_box_value", []string{"joss_box_value"}, 2, TypeI64},
		{"__joss_managed_closure_alloc", []string{"joss_closure_alloc"}, 2, TypeI64},
		{"__joss_managed_closure_prepare", []string{"joss_closure_prepare_call"}, 2, TypeI64},
		{"__joss_managed_map_new", []string{"joss_map_new"}, 0, TypeI64},
		{"__joss_managed_map_compare", nil, 2, TypeI64},
		{"__joss_managed_map_len", nil, 1, TypeI64},
		{"__joss_managed_map_length", []string{"fn_count", "fn_len", "joss_arr_len", "fn_joss_map_len", "joss_map_len"}, 1, TypeI64},
		{"__joss_managed_map_hash", nil, 1, TypeI64},
		{"__joss_managed_map_hash_find", nil, 3, TypeI64},
		{"__joss_managed_map_hash_insert_slot", nil, 4, TypeVoid},
		{"__joss_managed_map_hash_slot_of", nil, 3, TypeI64},
		{"__joss_managed_map_find", nil, 3, TypeI64},
		{"__joss_managed_map_reserve", nil, 2, TypeI64},
		{"__joss_managed_map_key_at", []string{"fn_joss_map_key_at", "joss_map_key_at"}, 2, TypeI64},
		{"__joss_managed_map_val_at", []string{"fn_joss_map_val_at", "joss_map_val_at"}, 2, TypeI64},
		{"__joss_managed_map_set", nil, 3, TypeVoid},
		{"__joss_managed_map_get", nil, 2, TypeI64},
		{"__joss_managed_map_has", []string{"fn_array_key_exists"}, 2, TypeI64},
		{"__joss_managed_map_delete", []string{"joss_map_delete_i64"}, 2, TypeVoid},
		{"__joss_managed_array_read_int", []string{"joss_arr_read_int"}, 2, TypeI64},
		{"__joss_managed_array_write_int", []string{"joss_arr_write_int"}, 3, TypeVoid},
		{"__joss_managed_array_get", []string{"joss_arr_get"}, 4, TypeI64},
		{"__joss_managed_array_set", []string{"joss_arr_set"}, 4, TypeVoid},
		{"__joss_managed_array_new", []string{"joss_arr_new"}, 1, TypeI64},
		{"__joss_managed_array_reserve", []string{"__joss_arr_ensure_cap"}, 2, TypeVoid},
		{"__joss_managed_array_push", []string{"fn_append", "fn_array_push", "joss_arr_push_i64", "joss_arr_push_str"}, 2, TypeI64},
		{"__joss_managed_array_last", []string{"fn_array_pop"}, 1, TypeI64},
	}
	reserved := map[string]bool{"__joss_gc_alloc": true, "__joss_active_arena": true, "__joss_managed_alloc": true, "joss_raw_byte": true, "joss_unbox_value": true}
	for _, name := range []string{"joss_future_reserve", "joss_future_rollback", "__joss_sched_spawn", "__joss_sched_start_worker", "__joss_sched_wake_one", "joss_sched_event_lock", "joss_sched_event_unlock", "joss_future_cancel_store", "joss_future_cancel_release",
		"joss_native_worker_capacity", "joss_worker_capacity_publish", "joss_worker_active_cpus"} {
		reserved[name] = true
	}
	reserved["__joss_os_alloc_pages"] = true
	reserved["__joss_os_free_pages"] = true
	for _, entry := range entries {
		graph.LiveFunctions[entry.name] = true
		reserved[entry.name] = true
		for _, alias := range entry.aliases {
			reserved[alias] = true
		}
	}
	for name := range prog.Functions {
		if reserved[name] || reserved["fn_"+name] || reserved[strings.TrimPrefix(name, "fn_")] {
			return fmt.Errorf("reserved collection symbol %s", name)
		}
	}
	lib, err := LowerAndVerify(prepared, "managed_array", graph)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		f := lib.Functions[entry.name]
		source := managedArraySource
		if strings.HasPrefix(entry.name, "__joss_managed_heap_") || entry.name == "__joss_managed_request_take" || strings.HasPrefix(entry.name, "__joss_managed_arena_") {
			source = managedHeapSource
		} else if entry.name == "__joss_future_start" || entry.name == "__joss_future_cancelled" {
			source = futureStartSource
		} else if entry.name == "__joss_sched_event_pool" {
			source = schedulerEventsSource
		} else if entry.name == "__joss_request_publish" || entry.name == "__joss_channel_share" || entry.name == "__joss_channel_validate" || entry.name == "__joss_iterator_tag" || entry.name == "__joss_generator_validate" {
			source = channelOwnerSource
		} else if entry.name == "__joss_managed_leaf_bytes" || entry.name == "__joss_bytes_new" || entry.name == "__joss_mutex_new" || entry.name == "__joss_parse_statm_pages" {
			source = managedLeafSource
		} else if strings.HasPrefix(entry.name, "__joss_managed_object_") {
			source = managedObjectSource
		} else if strings.HasPrefix(entry.name, "__joss_managed_map_") {
			source = managedMapSource
		} else if strings.HasPrefix(entry.name, "__joss_managed_closure_") {
			source = managedClosureSource
		} else if entry.name == "__joss_box_value" {
			source = managedBoxSource
		} else if strings.HasPrefix(entry.name, "__joss_managed_string_") {
			source = managedStringSource
		}
		if f == nil || f.SourceFile != source || len(f.Params) != entry.args || !f.ReturnType.Equal(entry.result) {
			return fmt.Errorf("invalid collection owner %s", entry.name)
		}
		for _, p := range f.Params {
			if !p.Type().Equal(TypeI64) {
				return fmt.Errorf("invalid collection argument %s", entry.name)
			}
		}
	}
	// An emitted owner may reference an earlier entry. Follow the resulting
	// relocations until every reachable owner has been published exactly once.
	emitted := make(map[string]bool)
	for {
		before := len(emitted)
		for _, entry := range entries {
			if emitted[entry.name] || !(referenced(entry.name, "fn_"+entry.name) || referenced(entry.aliases...)) {
				continue
			}
			for _, alias := range entry.aliases {
				label(alias)
			}
			if err := emit(lib.Functions[entry.name]); err != nil {
				return err
			}
			emitted[entry.name] = true
		}
		if len(emitted) == before {
			if late != nil {
				if err := late(); err != nil {
					return err
				}
				late = nil
				continue
			}
			return nil
		}
	}
}

// Managed array calls pass raw words. A string projection uses a valid empty
// string for absent entries. Other projections preserve the zero sentinel.
func managedIndexFlag(key Value) Value {
	if key.Type().Kind == TypeKindMixed {
		return NewConstInt(1, TypeI64)
	}
	return NewConstInt(0, TypeI64)
}

func intArrayIndex(array, index Value) bool {
	t := array.Type()
	return t.Kind == TypeKindArray && t.Elem != nil && t.Elem.Equal(TypeI64) && index.Type().Equal(TypeI64)
}

func (i *ArrayGetInst) ManagedCall() (string, []Value) {
	if i.Dest.Type().Equal(TypeI64) && intArrayIndex(i.Array, i.Index) {
		return "joss_arr_read_int", []Value{i.Array, i.Index}
	}
	var missing Value = NewConstInt(0, TypeI64)
	if i.Dest.Type().Kind == TypeKindString {
		missing = NewConstString("")
	}
	return "joss_arr_get", []Value{i.Array, i.Index, managedIndexFlag(i.Index), missing}
}

func (i *ArraySetInst) ManagedCall() (string, []Value) {
	if i.Val.Type().Equal(TypeI64) && intArrayIndex(i.Array, i.Index) {
		return "joss_arr_write_int", []Value{i.Array, i.Index, i.Val}
	}
	return "joss_arr_set", []Value{i.Array, i.Index, i.Val, managedIndexFlag(i.Index)}
}
