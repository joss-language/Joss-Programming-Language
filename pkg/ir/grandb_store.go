package ir

import (
	"fmt"
	"maps"
	"sort"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

const grandbStoreSource = "<std/database/grandb_store.joss>"

var grandbStoreLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	for name, kind := range map[string]typesystem.Kind{
		"is_map":           typesystem.Bool,
		"is_array":         typesystem.Bool,
		"array_key_exists": typesystem.Bool,
	} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
	}
	return prepareEmbeddedLibrary("grandb store", map[string]bool{grandbStoreSource: true}, env)
})

var grandbMapType = PtrType(StructType("map", nil))

func synthesizeGranDBSeedTables(seedTables map[string][]map[string]string) (*Function, error) {
	fn := NewFunction("__joss_grandb_seed_tables", grandbMapType)
	fn.SourceFile = grandbStoreSource
	tables := fn.NewTemp(grandbMapType, "tables")

	tableNames := make([]string, 0, len(seedTables))
	for tblName := range seedTables {
		tableNames = append(tableNames, tblName)
	}
	sort.Strings(tableNames)

	tablePairs := make([][2]Value, 0, len(tableNames))
	for tblIdx, tblName := range tableNames {
		rows := seedTables[tblName]
		rowVals := make([]Value, 0, len(rows))
		for rowIdx, row := range rows {
			colNames := make([]string, 0, len(row))
			for colName := range row {
				colNames = append(colNames, colName)
			}
			sort.Strings(colNames)
			colPairs := make([][2]Value, 0, len(colNames))
			for _, colName := range colNames {
				colPairs = append(colPairs, [2]Value{NewConstString(colName), NewConstString(row[colName])})
			}
			rowTemp := fn.NewTemp(grandbMapType, fmt.Sprintf("seed_row_%d_%d", tblIdx, rowIdx))
			fn.EntryBlock.AddInstruction(&NewMapInst{Dest: rowTemp, Pairs: colPairs})
			rowVals = append(rowVals, rowTemp)
		}
		rowsTemp := fn.NewTemp(ArrayType(grandbMapType), fmt.Sprintf("seed_tbl_%d", tblIdx))
		fn.EntryBlock.AddInstruction(&NewArrayInst{Dest: rowsTemp, ElemType: grandbMapType, Elements: rowVals})
		tablePairs = append(tablePairs, [2]Value{NewConstString(tblName), rowsTemp})
	}
	fn.EntryBlock.AddInstruction(&NewMapInst{Dest: tables, Pairs: tablePairs})
	fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: tables})

	checkProg := NewProgram("grandb_seed")
	checkProg.AddFunction(fn)
	if err := NewVerifier().Verify(checkProg); err != nil {
		return nil, fmt.Errorf("invalid GranDB seed IR: %w", err)
	}
	return fn, nil
}

// LinkGranDBStore binds __joss_db_get_table and __joss_db_set_table to the
// pure-Joss store in std/database/grandb_store.joss and lowers build-time seed
// tables into verified target-independent IR.
func LinkGranDBStore(prog *Program, seedTables map[string][]map[string]string) (*Program, error) {
	if prog == nil || prog.Functions == nil {
		return nil, fmt.Errorf("missing GranDB program")
	}
	for _, symbol := range []string{"__joss_db_get_table", "__joss_db_set_table", "__joss_grandb_ensure_store", "__joss_grandb_seed_tables"} {
		if prog.Functions[symbol] != nil || prog.Functions["fn_"+symbol] != nil {
			return nil, fmt.Errorf("reserved GranDB symbol %s", symbol)
		}
	}
	prepared, err := grandbStoreLibrary()
	if err != nil {
		return nil, err
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[grandbStoreSource] = true
	for _, name := range []string{"__joss_grandb_store_get", "__joss_grandb_store_set", "__joss_grandb_ensure_store", "__joss_grandb_seed_tables"} {
		graph.LiveFunctions[name] = true
	}
	library, err := LowerAndVerify(prepared, "grandb_store", graph)
	if err != nil {
		return nil, err
	}
	getFn := library.Functions["__joss_grandb_store_get"]
	setFn := library.Functions["__joss_grandb_store_set"]
	ensureFn := library.Functions["__joss_grandb_ensure_store"]
	seedFn := library.Functions["__joss_grandb_seed_tables"]
	if getFn == nil || getFn.SourceFile != grandbStoreSource || len(getFn.Params) != 1 || !getFn.Params[0].Type().Equal(TypeString) || getFn.ReturnType.Kind != TypeKindArray {
		return nil, fmt.Errorf("invalid Joss GranDB get ABI")
	}
	if setFn == nil || setFn.SourceFile != grandbStoreSource || len(setFn.Params) != 2 || !setFn.Params[0].Type().Equal(TypeString) || setFn.Params[1].Type().Kind != TypeKindArray || !setFn.ReturnType.Equal(TypeBool) {
		return nil, fmt.Errorf("invalid Joss GranDB set ABI")
	}
	if ensureFn == nil || seedFn == nil {
		return nil, fmt.Errorf("incomplete Joss GranDB store library")
	}

	linked := *prog
	linked.Functions = maps.Clone(prog.Functions)
	if prog.Globals != nil {
		linked.Globals = maps.Clone(prog.Globals)
	} else {
		linked.Globals = make(map[string]*GlobalVar)
	}
	for name, g := range library.Globals {
		if g == nil {
			continue
		}
		if existing := linked.Globals[name]; existing != nil {
			if !existing.Type.Equal(g.Type) {
				return nil, fmt.Errorf("GranDB global conflict: %s", name)
			}
			continue
		}
		copiedGlobal := *g
		linked.Globals[name] = &copiedGlobal
	}

	if len(seedTables) > 0 {
		seedFn, err = synthesizeGranDBSeedTables(seedTables)
		if err != nil {
			return nil, err
		}
	}

	getCopy := *getFn
	getCopy.Name = "__joss_db_get_table"
	setCopy := *setFn
	setCopy.Name = "__joss_db_set_table"
	linked.Functions["__joss_db_get_table"] = &getCopy
	linked.Functions["__joss_db_set_table"] = &setCopy
	linked.Functions["__joss_grandb_ensure_store"] = ensureFn
	linked.Functions["__joss_grandb_seed_tables"] = seedFn
	return &linked, nil
}

// EmitGranDBStore publishes GranDB store owners to nativeinventory bindings.
func EmitGranDBStore(prog *Program, label func(string), emit func(*Function) error) error {
	if prog == nil || prog.Functions == nil {
		return fmt.Errorf("missing GranDB program")
	}
	for _, symbol := range []string{"__joss_db_get_table", "__joss_db_set_table"} {
		if prog.Functions[symbol] != nil || prog.Functions["fn_"+symbol] != nil {
			return fmt.Errorf("reserved GranDB symbol %s", symbol)
		}
	}
	prepared, err := grandbStoreLibrary()
	if err != nil {
		return err
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[grandbStoreSource] = true
	for _, name := range []string{"__joss_grandb_store_get", "__joss_grandb_store_set", "__joss_grandb_ensure_store", "__joss_grandb_seed_tables"} {
		graph.LiveFunctions[name] = true
	}
	library, err := LowerAndVerify(prepared, "grandb_store", graph)
	if err != nil {
		return err
	}
	getFn := library.Functions["__joss_grandb_store_get"]
	setFn := library.Functions["__joss_grandb_store_set"]
	ensureFn := library.Functions["__joss_grandb_ensure_store"]
	seedFn := library.Functions["__joss_grandb_seed_tables"]
	if getFn == nil || setFn == nil || ensureFn == nil || seedFn == nil {
		return fmt.Errorf("incomplete Joss GranDB store library")
	}
	label("fn___joss_db_get_table")
	if err := emit(getFn); err != nil {
		return err
	}
	label("fn___joss_db_set_table")
	if err := emit(setFn); err != nil {
		return err
	}
	if err := emit(ensureFn); err != nil {
		return err
	}
	return emit(seedFn)
}
