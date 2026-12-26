package ir

import (
	"encoding/hex"
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

// Lowerer es el compilador que transforma un PreparedProgram del analizador semántico en Joss Native IR.
type pendingVirtualMethod struct {
	className string
	method    *parser.MethodStatement
}

type Lowerer struct {
	hasLoopGC                      bool
	pendingLoopGC                  []loopGCCheck
	encryptedEnvironment           []byte
	unusedTables                   map[string]*GlobalStoreInst
	hasMiddlewareRegistration      bool
	prep                           *analyzer.PreparedProgram
	reachGraph                     *analyzer.ReachabilityGraph
	runtimeRoots                   []string
	currentFn                      *Function
	currBlock                      *BasicBlock
	prog                           *Program
	varLocals                      map[string]Value // Mapea variables a sus punteros locales (alloca)
	catchBindings                  map[Value]bool
	futureReceivers                map[*Type]Type
	externDecls                    map[string]externDecl
	viewDataParam                  Value // Parámetro $__data activo al compilar vistas .joss.html a IR
	loopStack                      []loopContext
	tryCatchCount                  int
	closureCounter                 int
	foreachCounter                 int
	OptLevel                       int
	disableComplexityOptimizations bool
	disableAutoDP                  bool
	activeClosureCaptured          map[string]bool
	activeClosureEnv               Value
	pendingVirtualMethods          []pendingVirtualMethod
	currentFnStmts                 []parser.Statement
	deferred                       deferState
	currentUnitPath                string
}

type externDecl struct {
	Symbol      string
	RetType     Type
	ArgTypes    []Type
	LibraryPath string
	CallingConv string
}

type loopContext struct {
	continueBlock *BasicBlock
	breakBlock    *BasicBlock
}

func NewLowerer(prep *analyzer.PreparedProgram, reachGraph *analyzer.ReachabilityGraph) *Lowerer {
	if reachGraph == nil && prep != nil {
		ep := ""
		if len(prep.Units) > 0 {
			ep = prep.Units[0].Path
		}
		reachGraph = analyzer.BuildReachabilityGraph(prep, analyzer.ReachabilityOptions{
			Entrypoint: ep,
		})
	}
	return &Lowerer{
		prep:        prep,
		reachGraph:  reachGraph,
		varLocals:   make(map[string]Value),
		externDecls: make(map[string]externDecl),
		loopStack:   make([]loopContext, 0),
		OptLevel:    1, // Por defecto habilitar optimizaciones IR canónicas
	}
}

// LowerProgram compila el programa semántico validado a Joss Native IR.
func (l *Lowerer) LowerProgram(name string) (*Program, error) {
	if l.prep == nil {
		return nil, fmt.Errorf("lowerer: PreparedProgram es nil")
	}

	l.prog = NewProgram(name)
	for _, unit := range l.prep.Units {
		if unit.Path == "<std/mem/diagnostics.joss>" && unit.Authority.Matches(unit.Path, unit.Program) {
			l.hasLoopGC = true
			break
		}
	}

	// Registrar layouts de clases antes de procesar métodos
	if err := l.buildAllClassLayouts(); err != nil {
		return nil, err
	}
	l.registerStaticClassProperties()

	// Pre-pasada: registrar todos los bloques extern antes de bajar funciones/clases
	// para que las llamadas extern cross-file (p.ej. std/net -> std/sys/win32) se resuelvan siempre.
	for _, unit := range l.prep.Units {
		if unit.Program == nil {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			if extStmt, ok := stmt.(*parser.ExternLibraryStatement); ok {
				if err := l.registerExternLibrary(unit, extStmt); err != nil {
					return nil, err
				}
			}
		}
	}

	// Procesar unidades fuente
	for _, unit := range l.prep.Units {
		// Si hay reachability graph, validar si el archivo es alcanzable
		if l.reachGraph != nil && !l.reachGraph.IsFileReachable(unit.Path) {
			continue
		}

		if unit.Program == nil {
			continue
		}
		l.currentUnitPath = unit.Path

		// Primera pasada: recolectar y compilar funciones/métodos declarados a nivel superior
		for _, stmt := range unit.Program.Statements {
			switch s := stmt.(type) {
			case *parser.MethodStatement:
				fnName := s.Name.Value
				if l.reachGraph != nil && !l.reachGraph.IsFunctionReachable(fnName) {
					continue
				}
				if err := l.lowerMethod(s); err != nil {
					return nil, err
				}
			case *parser.InitStatement:
				mName := "main"
				if s.Name != nil && s.Name.Value != "" {
					mName = s.Name.Value
				}
				synthMethod := &parser.MethodStatement{
					Token:      s.Token,
					Name:       &parser.Identifier{Value: mName},
					Parameters: s.Parameters,
					Body:       s.Body,
					ReturnType: parser.Token{Literal: "int"},
				}
				if err := l.lowerMethod(synthMethod); err != nil {
					return nil, err
				}
			case *parser.ClassStatement:
				if l.reachGraph != nil && !l.reachGraph.IsClassReachable(s.Name.Value) {
					continue
				}
				if s.Body != nil {
					for _, member := range s.Body.Statements {
						if m, ok := member.(*parser.MethodStatement); ok {
							if m.IsAbstract || m.Body == nil {
								continue
							}
							qualifiedName := s.Name.Value + "::" + m.Name.Value
							isModelCB := l.isModelClass(s.Name.Value) && isModelCallbackMethodName(m.Name.Value, len(m.Parameters))
							if !isModelCB && l.reachGraph != nil && !l.reachGraph.IsMethodReachable(s.Name.Value, m.Name.Value) && !l.reachGraph.IsFunctionReachable(qualifiedName) && !l.reachGraph.IsFunctionReachable(m.Name.Value) {
								continue
							}
							if err := l.lowerClassMethod(s.Name.Value, m); err != nil {
								return nil, err
							}
						} else if initStmt, ok := member.(*parser.InitStatement); ok {
							mName := "Init"
							if initStmt.Name != nil && initStmt.Name.Value != "" {
								mName = initStmt.Name.Value
							}
							synthMethod := &parser.MethodStatement{
								Token:      initStmt.Token,
								Name:       &parser.Identifier{Value: mName},
								Parameters: initStmt.Parameters,
								Body:       initStmt.Body,
								ReturnType: parser.Token{Literal: "void"},
							}
							if s.Name.Value == "Main" && (mName == "main" || mName == "Init") {
								if l.prog.Functions["main"] == nil {
									synthMethod.Name.Value = "main"
									synthMethod.ReturnType.Literal = "int"
									if err := l.lowerMethod(synthMethod); err != nil {
										return nil, err
									}
									continue
								}
							}
							if err := l.lowerClassMethod(s.Name.Value, synthMethod); err != nil {
								return nil, err
							}
						}
					}
				}
			case *parser.ExternLibraryStatement:
				if err := l.registerExternLibrary(unit, s); err != nil {
					return nil, err
				}
			case *parser.InterfaceStatement, *parser.EnumStatement:
				// Contratos nominales validados por frontend
				continue
			}
		}
	}

	// Si hay entrypoint principal con statements a nivel superior (script o main), sintetizar main()
	entryUnit := l.prep.Entrypoint()
	if entryUnit != nil {
		hasTopLevelStmts := false
		for _, stmt := range entryUnit.Statements {
			hasTopLevelStmts = executableTopLevel(stmt)
			if hasTopLevelStmts {
				break
			}
		}

		if hasTopLevelStmts && l.prog.Functions["main"] == nil {
			// The stdlib is lowered after the entry unit, so currentUnitPath may
			// point at the last reachable stdlib file here. Restore the canonical
			// entry path before synthesizing main so runtime traces name user code.
			if len(l.prep.Units) > 0 {
				l.currentUnitPath = l.prep.Units[0].Path
			}
			if err := l.synthesizeMainFunction(entryUnit.Statements); err != nil {
				return nil, err
			}
		}
	}

	if err := l.lowerProjectViewsAndRoutes(); err != nil {
		return nil, err
	}
	l.emitModelMetadataRegistrations()
	if err := l.flushPendingVirtualMethods(); err != nil {
		return nil, err
	}
	if err := l.lowerStaticPropertyInitializer(); err != nil {
		return nil, err
	}
	l.lowerGenericCollectionBuiltins()
	l.lowerRequestSessionContext()
	l.lowerRequestSEOContext()
	l.lowerJossHostServiceCalls()
	if l.OptLevel > 0 && !l.disableAutoDP {
		l.lowerAutoDP()
	}
	l.insertLoopGCPolls()
	if err := l.lowerMissingReachableStdlibCalls(); err != nil {
		return nil, err
	}
	// Prune dead functions for every execution mode. Restricting this to HTTP
	// projects left unrelated standard-library methods in CLI IR and could pull
	// in unavailable platform services (for example DB calls beside pure toSql).
	l.injectRuntimeShutdownCalls()
	l.PruneUnreachableFunctions()
	// Warm the shared configuration before any request arena or worker starts.
	// A static initializer may have already triggered this idempotent hook.
	if init := l.prog.Functions["JossEnvironment_initialize"]; init != nil && init.SourceFile == "<std/system/environment.joss>" {
		if main := l.prog.Functions["main"]; main != nil {
			main.EntryBlock.Instructions = append([]Instruction{&CallInst{Callee: init.Name}}, main.EntryBlock.Instructions...)
		}
	}

	if err := verifyAndOptimize(l.prog, l.OptLevel > 0, !l.disableComplexityOptimizations); err != nil {
		return nil, err
	}

	return l.prog, nil
}

// injectRuntimeShutdownCalls makes process-lifetime cleanup part of canonical
// IR, so LLVM and both direct machine-code backends share the same semantics.
// The hook is optional and is retained only by reachable stdlib subsystems.
func (l *Lowerer) injectRuntimeShutdownCalls() {
	if l.prog == nil || l.prog.Functions["__joss_runtime_shutdown"] == nil {
		return
	}
	mainFn := l.prog.Functions["main"]
	if mainFn == nil {
		return
	}
	for _, block := range mainFn.Blocks {
		if _, ok := block.Terminator.(*ReturnTerminator); !ok {
			continue
		}
		alreadyPresent := false
		if n := len(block.Instructions); n > 0 {
			if call, ok := block.Instructions[n-1].(*CallInst); ok && call.Callee == "__joss_runtime_shutdown" {
				alreadyPresent = true
			}
		}
		if !alreadyPresent {
			block.AddInstruction(&CallInst{Callee: "__joss_runtime_shutdown"})
		}
	}
}

func (l *Lowerer) registerExternLibrary(unit analyzer.SourceUnit, stmt *parser.ExternLibraryStatement) error {
	if stmt == nil {
		return nil
	}
	if stmt.LibraryPath != "" && l.prog != nil {
		l.prog.AddExternLibrary(stmt.LibraryPath)
	}
	for _, fn := range stmt.Functions {
		if fn == nil || fn.Name == nil {
			continue
		}
		symbol, err := externExportName(unit, stmt, fn)
		if err != nil {
			return err
		}
		retType := l.mapType(fn.ReturnType.Literal)
		argTypes := make([]Type, 0, len(fn.Parameters))
		for _, p := range fn.Parameters {
			argTypes = append(argTypes, l.mapType(p.Type.Literal))
		}
		callingConv := strings.TrimSpace(stmt.ABI)
		if callingConv == "" {
			callingConv = "C"
		}
		l.externDecls[fn.Name.Value] = externDecl{
			Symbol:      symbol,
			RetType:     retType,
			ArgTypes:    argTypes,
			LibraryPath: stmt.LibraryPath,
			CallingConv: callingConv,
		}
	}
	return nil
}

func executableTopLevel(stmt parser.Statement) bool {
	switch stmt.(type) {
	case *parser.MethodStatement, *parser.ClassStatement, *parser.InterfaceStatement, *parser.EnumStatement, *parser.InitStatement, *parser.ExternLibraryStatement:
		return false
	}
	return true
}

func (l *Lowerer) synthesizeMainFunction(stmts []parser.Statement) error {
	mainFn := NewFunction("main", TypeI64)
	if l.currentUnitPath != "" {
		mainFn.SourceFile = l.currentUnitPath
	} else {
		mainFn.SourceFile = "main.joss"
	}
	mainFn.SourceLine = 1
	l.currentFn = mainFn
	l.currBlock = mainFn.EntryBlock
	l.varLocals = make(map[string]Value)
	savedStmts := l.currentFnStmts
	savedDeferred := l.deferred
	l.currentFnStmts = stmts
	l.deferred = deferState{}
	defer func() {
		l.currentFnStmts = savedStmts
		l.deferred = savedDeferred
	}()

	var executable []parser.Statement
	for _, stmt := range stmts {
		if !executableTopLevel(stmt) {
			continue
		}
		executable = append(executable, stmt)
	}
	if err := l.lowerStatements(executable, nil); err != nil {
		return err
	}

	// Si el bloque actual no tiene terminador, añadir return 0.
	if l.currBlock.Terminator == nil {
		retVal := NewConstInt(0, TypeI64)
		l.currBlock.SetTerminator(&ReturnTerminator{Val: retVal})
	}

	if err := l.finishDefers(); err != nil {
		return err
	}
	l.prog.AddFunction(mainFn)
	return nil
}

func (l *Lowerer) lowerMethod(stmt *parser.MethodStatement) error {
	retType := l.inferMethodReturnType(stmt)
	fn := NewFunction(stmt.Name.Value, retType)
	if stmt.Visibility == "private" {
		fn.Attributes["visibility"] = stmt.Visibility
	}
	fn.SourceFile = l.currentUnitPath
	fn.SourceLine = stmt.Token.Line
	l.currentFn = fn
	l.currBlock = fn.EntryBlock
	l.varLocals = make(map[string]Value)
	savedStmts := l.currentFnStmts
	savedDeferred := l.deferred
	if stmt.Body != nil {
		l.currentFnStmts = stmt.Body.Statements
	} else {
		l.currentFnStmts = nil
	}
	l.deferred = deferState{}
	defer func() {
		l.currentFnStmts = savedStmts
		l.deferred = savedDeferred
	}()

	// Parámetros formales
	for _, param := range stmt.Parameters {
		paramType := l.mapType(param.Type.Literal)
		l.bindParameter(param, paramType)
		fn.DefaultArgs = append(fn.DefaultArgs, l.lowerConstantDefault(param.DefaultValue, paramType))
	}

	if stmt.Body != nil {
		if err := l.lowerCallableBody(stmt.Body, stmt.Parameters, false); err != nil {
			return err
		}
	}

	// Si el bloque de salida no tiene terminador
	if l.currBlock.Terminator == nil {
		if retType.Kind == TypeKindVoid {
			l.currBlock.SetTerminator(&ReturnTerminator{})
		} else if retType.Kind == TypeKindString {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstString("")})
		} else if retType.Kind == TypeKindPtr || retType.Kind == TypeKindStruct || retType.Kind == TypeKindArray {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstNull(retType)})
		} else {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, retType)})
		}
	}

	if err := l.finishDefers(); err != nil {
		return err
	}
	l.prog.AddFunction(fn)
	return nil
}

func (l *Lowerer) lowerClassMethod(className string, stmt *parser.MethodStatement) error {
	mName := className + "_" + stmt.Name.Value
	retType := l.inferMethodReturnType(stmt)
	fn := NewFunction(mName, retType)
	fn.SourceFile = l.currentUnitPath
	fn.SourceLine = stmt.Token.Line
	l.currentFn = fn
	l.currBlock = fn.EntryBlock
	l.varLocals = make(map[string]Value)
	savedStmts := l.currentFnStmts
	savedDeferred := l.deferred
	if stmt.Body != nil {
		l.currentFnStmts = stmt.Body.Statements
	} else {
		l.currentFnStmts = nil
	}
	l.deferred = deferState{}
	defer func() {
		l.currentFnStmts = savedStmts
		l.deferred = savedDeferred
	}()

	if !stmt.IsStatic {
		thisType := PtrType(StructType(className, nil))
		thisVal := fn.AddParam("this", thisType)
		fn.DefaultArgs = append(fn.DefaultArgs, nil)
		ptrTemp := fn.NewTemp(PtrType(thisType), "this_ptr")
		l.currBlock.AddInstruction(&AllocaInst{Dest: ptrTemp, AllocType: thisType})
		l.currBlock.AddInstruction(&StoreInst{Val: thisVal, Ptr: ptrTemp})
		l.varLocals["this"] = ptrTemp
	}

	for pIdx, param := range stmt.Parameters {
		paramType := l.mapType(param.Type.Literal)
		if pIdx == 0 && l.isModelClass(className) && strings.HasPrefix(stmt.Name.Value, "scope") {
			paramType = PtrType(StructType(className, nil))
		}
		l.bindParameter(param, paramType)
		fn.DefaultArgs = append(fn.DefaultArgs, l.lowerConstantDefault(param.DefaultValue, paramType))
	}

	if stmt.Body != nil {
		if err := l.lowerCallableBody(stmt.Body, stmt.Parameters, false); err != nil {
			return err
		}
	}

	if l.currBlock.Terminator == nil {
		if retType.Kind == TypeKindVoid {
			l.currBlock.SetTerminator(&ReturnTerminator{})
		} else if retType.Kind == TypeKindString {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstString("")})
		} else if retType.Kind == TypeKindPtr || retType.Kind == TypeKindStruct || retType.Kind == TypeKindArray {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstNull(retType)})
		} else {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, retType)})
		}
	}

	if err := l.finishDefers(); err != nil {
		return err
	}
	l.prog.AddFunction(fn)
	return nil
}

func (l *Lowerer) registerStaticClassProperties() {
	if l.prep == nil || l.prep.Units == nil {
		return
	}
	for _, unit := range l.prep.Units {
		if unit.Program == nil {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			class, ok := stmt.(*parser.ClassStatement)
			if !ok || class.Name == nil || class.Body == nil {
				continue
			}
			for _, member := range class.Body.Statements {
				field, ok := member.(*parser.LetStatement)
				if !ok || !field.IsStatic || field.Name == nil {
					continue
				}
				name := staticPropertyGlobalName(class.Name.Value, field.Name.Value)
				l.prog.AddGlobal(name, l.mapType(field.Token.Literal), nil, field.IsConst)
			}
		}
	}
}

func (l *Lowerer) lowerStaticPropertyInitializer() error {
	if l.prep == nil || l.prog == nil || len(l.prog.Globals) == 0 {
		return nil
	}
	fn := NewFunction("__joss_init_static_globals", TypeVoid)
	l.currentFn = fn
	l.currBlock = fn.EntryBlock
	l.varLocals = make(map[string]Value)
	initialized := make(map[string]bool)
	l.unusedTables = make(map[string]*GlobalStoreInst)
	// The authenticated package must be available before any application
	// initializer can observe configuration or run side effects. Initialize
	// the embedded runtime (including the SHA tables) first.
	units := l.prep.Units
	boundary := -1
	if len(l.encryptedEnvironment) > 0 {
		boot := l.prog.Functions["__joss_environment_boot"]
		if boot == nil || boot.SourceFile != "<std/system/environment.joss>" || len(boot.Params) != 1 || !boot.Params[0].Type().Equal(TypeString) || !boot.ReturnType.Equal(TypeVoid) {
			return fmt.Errorf("missing env.enc startup owner")
		}
		units = make([]analyzer.SourceUnit, 0, len(l.prep.Units))
		for _, unit := range l.prep.Units {
			if unit.Authority.Matches(unit.Path, unit.Program) && strings.HasPrefix(unit.Path, "<std/") {
				units = append(units, unit)
			}
		}
		boundary = len(units)
		for _, unit := range l.prep.Units {
			if !unit.Authority.Matches(unit.Path, unit.Program) || !strings.HasPrefix(unit.Path, "<std/") {
				units = append(units, unit)
			}
		}
	}
	for index := 0; index <= len(units); index++ {
		if index == boundary {
			l.currBlock.AddInstruction(&CallInst{Callee: "__joss_environment_boot", Args: []Value{NewConstString(hex.EncodeToString(l.encryptedEnvironment))}})
		}
		if index == len(units) {
			break
		}
		unit := units[index]
		if unit.Program == nil {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			class, ok := stmt.(*parser.ClassStatement)
			if !ok || class.Name == nil || class.Body == nil {
				continue
			}
			for _, member := range class.Body.Statements {
				field, ok := member.(*parser.LetStatement)
				if !ok || !field.IsStatic || field.Name == nil {
					continue
				}
				globalName := staticPropertyGlobalName(class.Name.Value, field.Name.Value)
				if l.prog.Globals[globalName] == nil {
					continue
				}
				initialized[globalName] = true
				var value Value
				if field.Value != nil {
					lowered, err := l.lowerExpression(field.Value)
					if err != nil {
						return fmt.Errorf("lowerer: static initializer %s: %w", globalName, err)
					}
					value = lowered
				} else if l.prog.Globals[globalName].Type.Kind == TypeKindPtr && l.prog.Globals[globalName].Type.Elem != nil && l.prog.Globals[globalName].Type.Elem.Name == "map" {
					mapValue := l.currentFn.NewTemp(l.prog.Globals[globalName].Type, "static_map")
					l.currBlock.AddInstruction(&NewMapInst{Dest: mapValue})
					value = mapValue
				} else {
					value = NewConstNull(l.prog.Globals[globalName].Type)
				}
				if l.prog.Globals[globalName].Type.Kind == TypeKindDecimal {
					value = l.boxIfMixed(value, TypeDecimal)
				}
				store := &GlobalStoreInst{GlobalName: globalName, Val: value}
				l.currBlock.AddInstruction(store)
				// Only embedded literal tables can be omitted. Application initializers
				// and expressions with observable effects always run.
				if _, literal := field.Value.(*parser.ArrayLiteral); literal && unit.Authority.Matches(unit.Path, unit.Program) && strings.HasPrefix(unit.Path, "<std/") {
					l.unusedTables[globalName] = store
				}
			}
		}
	}
	for globalName, global := range l.prog.Globals {
		if initialized[globalName] {
			continue
		}
		var value Value
		if global.Type.Kind == TypeKindPtr && global.Type.Elem != nil && global.Type.Elem.Name == "map" {
			mapValue := l.currentFn.NewTemp(global.Type, "static_map")
			l.currBlock.AddInstruction(&NewMapInst{Dest: mapValue})
			value = mapValue
		} else {
			value = NewConstNull(global.Type)
		}
		l.currBlock.AddInstruction(&GlobalStoreInst{GlobalName: globalName, Val: value})
	}
	if l.currBlock.Terminator == nil {
		l.currBlock.SetTerminator(&ReturnTerminator{})
	}
	l.prog.AddFunction(fn)
	return nil
}

func staticPropertyGlobalName(className, propertyName string) string {
	return className + "::$" + strings.TrimPrefix(propertyName, "$")
}

func (l *Lowerer) ensureStaticPropertyGlobal(className, propertyName string) *GlobalVar {
	if l.prog == nil || l.prep == nil {
		return nil
	}
	globalName := staticPropertyGlobalName(className, propertyName)
	if global := l.prog.Globals[globalName]; global != nil {
		return global
	}
	class, exists := l.prep.Environment.Classes[className]
	if !exists {
		return nil
	}
	field, exists := class.Fields[propertyName]
	if !exists {
		return nil
	}
	return l.prog.AddGlobal(globalName, l.mapTypeSystemType(field.Type), nil, field.Constant)
}

func (l *Lowerer) lowerStatement(stmt parser.Statement) error {
	switch s := stmt.(type) {
	case *parser.UnsafeBlockStatement:
		if s.Body != nil {
			return l.lowerStatement(s.Body)
		}
		return nil
	case *parser.RegionStatement:
		return l.lowerRegion(s)
	case *parser.LetStatement:
		valType := l.mapType(s.Token.Literal)
		var val Value
		if s.Value != nil {
			v, err := l.lowerExpression(s.Value)
			if err != nil {
				return err
			}
			val = v
		}
		if valType.Kind == TypeKindUnknown {
			if s.Value != nil {
				valType = l.inferNodeType(s.Value)
				if val != nil && val.Type().Kind != TypeKindI64 && val.Type().Kind != TypeKindUnknown {
					valType = val.Type()
				}
			} else {
				valType = TypeI64
			}
		}
		declTok := strings.TrimSpace(s.Token.Literal)
		if (declTok == "var" || declTok == "let" || declTok == "") && valType.Kind != TypeKindMixed && s.Name != nil {
			if l.isVarReassignedIncompatible(cleanVarName(s.Name.Value), valType, l.currentFnStmts) {
				valType = TypeMixed
			}
		}
		if val == nil {
			val = NewConstInt(0, valType)
		}
		ptrTemp := l.currentFn.NewTemp(PtrType(valType), s.Name.Value+"_ptr")
		l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: ptrTemp, AllocType: valType})
		val = l.boxIfMixed(val, valType)
		val = l.unboxIfTyped(val, valType)
		if valType.Kind == TypeKindPtr && val.Type().Kind != TypeKindPtr {
			casted := l.currentFn.NewTemp(valType, s.Name.Value+"_rawptr")
			l.currBlock.AddInstruction(&CastInst{Dest: casted, Val: val, TargetType: valType})
			val = casted
		}
		l.currBlock.AddInstruction(&StoreInst{Val: val, Ptr: ptrTemp})
		l.varLocals[cleanVarName(s.Name.Value)] = ptrTemp
		return nil

	case *parser.MultiLetStatement:
		valType := l.mapType(s.TypeToken.Literal)
		for _, decl := range s.Declarations {
			ptrTemp := l.currentFn.NewTemp(PtrType(valType), decl.Name.Value+"_ptr")
			l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: ptrTemp, AllocType: valType})

			var val Value
			if decl.Value != nil {
				v, err := l.lowerExpression(decl.Value)
				if err != nil {
					return err
				}
				val = v
			} else {
				val = NewConstInt(0, valType)
			}
			val = l.boxIfMixed(val, valType)
			val = l.unboxIfTyped(val, valType)
			if valType.Kind == TypeKindPtr && val.Type().Kind != TypeKindPtr {
				casted := l.currentFn.NewTemp(valType, decl.Name.Value+"_rawptr")
				l.currBlock.AddInstruction(&CastInst{Dest: casted, Val: val, TargetType: valType})
				val = casted
			}
			l.currBlock.AddInstruction(&StoreInst{Val: val, Ptr: ptrTemp})
			l.varLocals[cleanVarName(decl.Name.Value)] = ptrTemp
		}
		return nil

	case *parser.DeferStatement:
		l.lowerDefer(s.Body)
		return nil

	case *parser.ExpressionStatement:
		if s.Token.Type == parser.GO {
			return l.lowerGoDetachedStatement(s)
		}
		if l.OptLevel > 0 {
			if ternary, ok := s.Expression.(*parser.TernaryExpression); ok {
				return l.lowerTernaryStatement(ternary)
			}
		}
		_, err := l.lowerExpression(s.Expression)
		return err

	case *parser.ReturnStatement:
		if l.OptLevel > 0 && s.ReturnValue != nil {
			if ternary, ok := s.ReturnValue.(*parser.TernaryExpression); ok && ternary.True != nil && ternary.False != nil {
				return l.lowerReturnTernary(ternary)
			}
		}
		var retVal Value
		if s.ReturnValue != nil {
			v, err := l.lowerExpression(s.ReturnValue)
			if err != nil {
				return err
			}
			retVal = v
		}
		if l.currentFn.ReturnType.Kind == TypeKindVoid {
			retVal = nil
		} else if retVal == nil || retVal.Type().Kind == TypeKindVoid {
			if l.currentFn.ReturnType.Kind == TypeKindString {
				retVal = NewConstString("")
			} else if l.currentFn.ReturnType.Kind == TypeKindPtr || l.currentFn.ReturnType.Kind == TypeKindStruct || l.currentFn.ReturnType.Kind == TypeKindArray {
				retVal = NewConstNull(l.currentFn.ReturnType)
			} else {
				retVal = NewConstInt(0, l.currentFn.ReturnType)
			}
		} else {
			retVal = l.boxIfMixed(retVal, l.currentFn.ReturnType)
			retVal = l.unboxIfTyped(retVal, l.currentFn.ReturnType)
		}
		l.currBlock.SetTerminator(&ReturnTerminator{Val: retVal})
		// Crear un bloque inalcanzable temporal para sentencias muertas posteriores
		unreachBlock := l.currentFn.NewBlock("dead")
		l.currBlock = unreachBlock
		return nil

	case *parser.GuardStatement:
		// guard ($cond) else { ... }
		condVal, err := l.lowerExpression(s.Condition)
		if err != nil {
			return err
		}
		condVal = l.ensureBoolCond(condVal)

		guardPassBlock := l.currentFn.NewBlock("guard_pass")
		guardFailBlock := l.currentFn.NewBlock("guard_fail")

		// Si la condición es verdadera, pasa al guardPassBlock; si es falsa, ejecuta el bloque else
		l.currBlock.SetTerminator(&BranchTerminator{
			Cond:       condVal,
			TrueBlock:  guardPassBlock,
			FalseBlock: guardFailBlock,
		})

		// Guard fail block (debe contener return, break, throw, etc.)
		l.currBlock = guardFailBlock
		if err := l.lowerBlock(s.Body); err != nil {
			return err
		}
		if l.currBlock.Terminator == nil {
			l.currBlock.SetTerminator(&UnreachableTerminator{})
		}

		// Continuar en guardPassBlock
		l.currBlock = guardPassBlock
		return nil

	case *parser.WhileStatement:
		loopStart := len(l.currentFn.Blocks)
		condBlock := l.currentFn.NewBlock("while_cond")
		bodyBlock := l.currentFn.NewBlock("while_body")
		afterBlock := l.currentFn.NewBlock("while_exit")

		l.currBlock.SetTerminator(&JumpTerminator{Target: condBlock})

		// Evaluar condición
		l.currBlock = condBlock
		condVal, err := l.lowerExpression(s.Condition)
		if err != nil {
			return err
		}
		condVal = l.ensureBoolCond(condVal)
		l.currBlock.SetTerminator(&BranchTerminator{
			Cond:       condVal,
			TrueBlock:  bodyBlock,
			FalseBlock: afterBlock,
		})

		// Cuerpo
		l.loopStack = append(l.loopStack, loopContext{continueBlock: condBlock, breakBlock: afterBlock})
		l.currBlock = bodyBlock
		if err := l.lowerBlock(s.Body); err != nil {
			return err
		}
		l.loopStack = l.loopStack[:len(l.loopStack)-1]

		if l.currBlock.Terminator == nil {
			if strings.HasPrefix(l.currBlock.Label, "dead") {
				l.currBlock.SetTerminator(&UnreachableTerminator{})
			} else {
				l.currBlock.SetTerminator(&JumpTerminator{Target: condBlock})
			}
		}

		l.recordLoopGC(condBlock, afterBlock, loopStart)
		l.currBlock = afterBlock
		return nil

	case *parser.DoWhileStatement:
		loopStart := len(l.currentFn.Blocks)
		bodyBlock := l.currentFn.NewBlock("dowhile_body")
		condBlock := l.currentFn.NewBlock("dowhile_cond")
		afterBlock := l.currentFn.NewBlock("dowhile_exit")

		l.currBlock.SetTerminator(&JumpTerminator{Target: bodyBlock})

		l.loopStack = append(l.loopStack, loopContext{continueBlock: condBlock, breakBlock: afterBlock})
		l.currBlock = bodyBlock
		if err := l.lowerBlock(s.Body); err != nil {
			return err
		}
		l.loopStack = l.loopStack[:len(l.loopStack)-1]

		if l.currBlock.Terminator == nil {
			if strings.HasPrefix(l.currBlock.Label, "dead") {
				l.currBlock.SetTerminator(&UnreachableTerminator{})
			} else {
				l.currBlock.SetTerminator(&JumpTerminator{Target: condBlock})
			}
		}

		// Evaluar condición
		l.currBlock = condBlock
		condVal, err := l.lowerExpression(s.Condition)
		if err != nil {
			return err
		}
		condVal = l.ensureBoolCond(condVal)
		l.currBlock.SetTerminator(&BranchTerminator{
			Cond:       condVal,
			TrueBlock:  bodyBlock,
			FalseBlock: afterBlock,
		})

		l.recordLoopGC(condBlock, afterBlock, loopStart)
		l.currBlock = afterBlock
		return nil

	case *parser.ForeachStatement:
		return l.lowerForeach(s)
	case *parser.SelectStatement:
		return l.lowerChannelSelect(s)

	case *parser.DestructureStatement:
		rhsVal, err := l.lowerExpression(s.Value)
		if err != nil {
			return err
		}
		for idx, ident := range s.Names {
			if ident == nil {
				continue
			}
			vName := cleanVarName(ident.Value)
			ptr, exists := l.varLocals[vName]
			if !exists {
				newPtr := l.currentFn.NewTemp(PtrType(TypeI64), vName+"_ptr")
				l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: newPtr, AllocType: TypeI64})
				l.varLocals[vName] = newPtr
				ptr = newPtr
			}
			elemTemp := l.currentFn.NewTemp(TypeI64, vName+"_elem")
			l.currBlock.AddInstruction(&ArrayGetInst{
				Dest:  elemTemp,
				Array: rhsVal,
				Index: NewConstInt(int64(idx), TypeI64),
			})
			l.currBlock.AddInstruction(&StoreInst{Val: elemTemp, Ptr: ptr})
		}
		return nil

	case *parser.BreakStatement:
		if len(l.loopStack) == 0 {
			return fmt.Errorf("lowerer: 'break' fuera de bucle")
		}
		target := l.loopStack[len(l.loopStack)-1].breakBlock
		l.currBlock.SetTerminator(&JumpTerminator{Target: target})
		deadBlock := l.currentFn.NewBlock("dead")
		l.currBlock = deadBlock
		return nil

	case *parser.ContinueStatement:
		if len(l.loopStack) == 0 {
			return fmt.Errorf("lowerer: 'continue' fuera de bucle")
		}
		target := l.loopStack[len(l.loopStack)-1].continueBlock
		l.currBlock.SetTerminator(&JumpTerminator{Target: target})
		deadBlock := l.currentFn.NewBlock("dead")
		l.currBlock = deadBlock
		return nil

	case *parser.EchoStatement:
		val, err := l.lowerExpression(s.Value)
		if err != nil {
			return err
		}
		if val.Type().Kind == TypeKindDecimal {
			val = l.emitDecimalCall("format", TypeString, val)
		}
		l.prog.RequireRuntime("print")
		if val.Type().Kind == TypeKindString {
			l.currBlock.AddInstruction(&CallRuntimeInst{Func: "print_string", Args: []Value{val}})
		} else if val.Type().Kind == TypeKindBool {
			l.currBlock.AddInstruction(&CallRuntimeInst{Func: "print_bool", Args: []Value{val}})
		} else if val.Type().Kind == TypeKindPtr && val.Type().Elem != nil && val.Type().Elem.Kind == TypeKindVoid {
			l.currBlock.AddInstruction(&CallRuntimeInst{Func: "print_string", Args: []Value{NewConstString("null")}})
		} else if val.Type().Kind == TypeKindMixed {
			l.currBlock.AddInstruction(&CallRuntimeInst{Func: "print_mixed", Args: []Value{val}})
		} else if val.Type().Kind == TypeKindF64 || val.Type().Kind == TypeKindF32 {
			l.currBlock.AddInstruction(&CallRuntimeInst{Func: "print_f64", Args: []Value{val}})
		} else {
			l.currBlock.AddInstruction(&CallRuntimeInst{Func: "print_i64", Args: []Value{val}})
		}
		return nil

	case *parser.ClassStatement, *parser.InterfaceStatement, *parser.EnumStatement, *parser.InitStatement:
		return nil

	case *parser.ThrowStatement:
		var throwVal Value
		if s.Value != nil {
			v, err := l.lowerExpression(s.Value)
			if err != nil {
				return err
			}
			throwVal = l.boxIfMixed(v, TypeMixed)
			if throwVal.Type().Kind == TypeKindMixed {
				l.prog.RequireRuntime("mixed_throw")
			}
		} else {
			throwVal = NewConstString("exception")
		}
		l.currBlock.AddInstruction(&ThrowInst{Val: throwVal, SourceLine: s.Token.Line})
		l.currBlock.SetTerminator(&UnreachableTerminator{})
		deadBlock := l.currentFn.NewBlock("dead")
		l.currBlock = deadBlock
		return nil

	case *parser.TryCatchStatement:
		return l.lowerTryCatch(s)

	case *parser.BlockStatement:
		return l.lowerBlock(s)

	default:
		return &UnsupportedCapabilityError{
			Feature: describeUnsupportedStatement(stmt),
		}
	}
}

func (l *Lowerer) ensureBoolCond(val Value) Value {
	if val == nil {
		return NewConstBool(false)
	}
	if _, ok := val.(*ConstNull); ok {
		return NewConstBool(false)
	}
	typ := val.Type()
	switch typ.Kind {
	case TypeKindBool:
		return val
	case TypeKindDecimal:
		return l.emitDecimalCall("truthy", TypeBool, val)
	}
	dest := l.currentFn.NewTemp(TypeBool, "truthy")
	// Preserve the value's type until truth conversion. In particular, integers
	// are never storage addresses, and both signs of floating zero are false.
	var zero Value
	switch {
	case typ.IsInteger():
		zero = NewConstInt(0, typ)
	case typ.Kind == TypeKindF64:
		zero = NewConstFloat(0, typ)
	case typ.Kind == TypeKindArray, typ.Kind == TypeKindPtr && typ.Elem != nil && typ.Elem.Name == "map", typ.Kind == TypeKindString && l.prog != nil && l.prog.Functions["__joss_view_size"] != nil:
		length := l.currentFn.NewTemp(TypeI64, "length")
		args := []Value{val}
		switch typ.Kind {
		case TypeKindArray:
			l.currBlock.AddInstruction(&CallBuiltinInst{Dest: length, BuiltinID: "count", Args: args})
		case TypeKindPtr:
			l.currBlock.AddInstruction(&CallInst{Dest: length, Callee: "joss_map_len", Args: args})
		case TypeKindString:
			l.currBlock.AddInstruction(&CallInst{Dest: length, Callee: "__joss_view_size", Args: args})
		}
		val, zero = length, NewConstInt(0, TypeI64)
	}
	if zero != nil {
		l.currBlock.AddInstruction(&CompareInst{Dest: dest, Op: OpCmpNe, Left: val, Right: zero})
		return dest
	}
	l.currBlock.AddInstruction(&CallRuntimeInst{
		Dest: dest,
		Func: "is_truthy",
		Args: []Value{val},
	})
	return dest
}

func (l *Lowerer) assignIdentifier(ident *parser.Identifier, val Value) {
	varName := cleanVarName(ident.Value)
	if ptr, ok := l.varLocals[varName]; ok {
		storeVal := val
		if ptr.Type().Kind == TypeKindPtr && ptr.Type().Elem != nil {
			storeVal = l.boxIfMixed(val, *ptr.Type().Elem)
			storeVal = l.unboxIfTyped(storeVal, *ptr.Type().Elem)
		}
		l.currBlock.AddInstruction(&StoreInst{Val: storeVal, Ptr: ptr})
		l.writeCapture(varName, storeVal)
		return
	}
	allocType := val.Type()
	if allocType.Kind == TypeKindVoid || allocType.Kind == TypeKindUnknown {
		allocType = TypeI64
	}
	ptrTemp := l.currentFn.NewTemp(PtrType(allocType), varName+"_ptr")
	l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: ptrTemp, AllocType: allocType})
	l.currBlock.AddInstruction(&StoreInst{Val: val, Ptr: ptrTemp})
	l.varLocals[varName] = ptrTemp
}

func (l *Lowerer) lowerForeach(s *parser.ForeachStatement) error {
	iterVal, err := l.lowerExpression(s.Iterable)
	if err != nil {
		return err
	}

	if l.usesGenerators() && (iterVal.Type().Kind == TypeKindMixed || iterVal.Type().Equal(generatorType())) {
		return l.lowerGeneratorForeach(s, iterVal)
	}
	return l.lowerForeachValue(s, iterVal, nil)
}

func (l *Lowerer) lowerForeachValue(s *parser.ForeachStatement, iterVal, isGenerator Value) error {
	feID := l.foreachCounter
	l.foreachCounter++

	isMap := iterVal.Type().Kind == TypeKindPtr && iterVal.Type().Elem != nil && iterVal.Type().Elem.Name == "map"
	isDynamic := !isMap && iterVal.Type().Kind != TypeKindArray

	idxPtr := l.currentFn.NewTemp(PtrType(TypeI64), fmt.Sprintf("fe_idx_%d_ptr", feID))
	l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: idxPtr, AllocType: TypeI64})
	l.currBlock.AddInstruction(&StoreInst{Val: NewConstInt(0, TypeI64), Ptr: idxPtr})

	var lenTemp Value
	var isMapRt Value
	var isChannel Value
	if isDynamic {
		var lengthReady *BasicBlock
		kind := typesystem.Unknown
		if l.prep != nil && l.prep.Facts != nil {
			if inferred, ok := l.prep.Facts.InferredTypes[s.Iterable]; ok {
				kind = inferred.Kind
			}
		}
		mayBeChannel := kind == typesystem.Channel || kind == typesystem.Mixed || kind == typesystem.Unknown || kind == typesystem.Union
		if _, available := l.resolveFunction("__joss_channel_next"); available && mayBeChannel {
			channel := l.currentFn.NewTemp(TypeBool, "foreach_is_channel")
			l.currBlock.AddInstruction(&CallInst{Dest: channel, Callee: "__joss_channel_iterable", Args: []Value{iterVal}})
			isChannel = channel
			lengthReady = l.newDetachedBlock("foreach_length_ready_")
		}
		iterator := isChannel
		if isGenerator != nil {
			if isChannel != nil {
				stream := l.currentFn.NewTemp(TypeBool, "foreach_is_stream")
				l.currBlock.AddInstruction(&BinaryInst{Dest: stream, Op: OpOr, Left: isChannel, Right: isGenerator})
				iterator = stream
			} else {
				iterator = isGenerator
				lengthReady = l.newDetachedBlock("foreach_length_ready_")
			}
		}
		isMapRtTemp := l.currentFn.NewTemp(TypeBool, fmt.Sprintf("fe_ismap_%d", feID))
		isMapRt = isMapRtTemp
		l.currBlock.AddInstruction(&CallRuntimeInst{
			Dest: isMapRtTemp,
			Func: "is_map",
			Args: []Value{iterVal},
		})
		lenPtr := l.currentFn.NewTemp(PtrType(TypeI64), fmt.Sprintf("fe_len_%d_ptr", feID))
		l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: lenPtr, AllocType: TypeI64})
		if lengthReady != nil {
			l.currBlock.AddInstruction(&StoreInst{Val: NewConstInt(0, TypeI64), Ptr: lenPtr})
			collection := l.currentFn.NewBlock("foreach_collection_length_")
			l.currBlock.SetTerminator(&BranchTerminator{Cond: iterator, TrueBlock: lengthReady, FalseBlock: collection})
			l.currBlock = collection
		}

		lenMapBlock := l.currentFn.NewBlock(fmt.Sprintf("foreach_len_map_%d_", feID))
		lenArrBlock := l.newDetachedBlock(fmt.Sprintf("foreach_len_arr_%d_", feID))
		lenMergeBlock := l.newDetachedBlock(fmt.Sprintf("foreach_len_merge_%d_", feID))

		l.currBlock.SetTerminator(&BranchTerminator{
			Cond:       isMapRt,
			TrueBlock:  lenMapBlock,
			FalseBlock: lenArrBlock,
		})

		l.currBlock = lenMapBlock
		mLen := l.currentFn.NewTemp(TypeI64, fmt.Sprintf("fe_mlen_%d", feID))
		l.currBlock.AddInstruction(&CallInst{
			Dest:   mLen,
			Callee: "joss_map_len",
			Args:   []Value{iterVal},
		})
		l.currBlock.AddInstruction(&StoreInst{Val: mLen, Ptr: lenPtr})
		l.currBlock.SetTerminator(&JumpTerminator{Target: lenMergeBlock})

		l.currentFn.Blocks = append(l.currentFn.Blocks, lenArrBlock)
		l.currBlock = lenArrBlock
		aLen := l.currentFn.NewTemp(TypeI64, fmt.Sprintf("fe_alen_%d", feID))
		l.currBlock.AddInstruction(&CallBuiltinInst{
			Dest:      aLen,
			BuiltinID: "count",
			Args:      []Value{iterVal},
		})
		l.currBlock.AddInstruction(&StoreInst{Val: aLen, Ptr: lenPtr})
		l.currBlock.SetTerminator(&JumpTerminator{Target: lenMergeBlock})

		l.currentFn.Blocks = append(l.currentFn.Blocks, lenMergeBlock)
		l.currBlock = lenMergeBlock
		if lengthReady != nil {
			l.currBlock.SetTerminator(&JumpTerminator{Target: lengthReady})
			l.currentFn.Blocks = append(l.currentFn.Blocks, lengthReady)
			l.currBlock = lengthReady
		}
		lt := l.currentFn.NewTemp(TypeI64, fmt.Sprintf("fe_len_%d", feID))
		l.currBlock.AddInstruction(&LoadInst{Dest: lt, Ptr: lenPtr})
		lenTemp = lt
	} else {
		lt := l.currentFn.NewTemp(TypeI64, fmt.Sprintf("fe_len_%d", feID))
		if isMap {
			l.currBlock.AddInstruction(&CallInst{Dest: lt, Callee: "joss_map_len", Args: []Value{iterVal}})
		} else {
			l.currBlock.AddInstruction(&CallBuiltinInst{Dest: lt, BuiltinID: "count", Args: []Value{iterVal}})
		}
		lenTemp = lt
	}

	elemType := TypeMixed
	if iterVal.Type().Kind == TypeKindArray && iterVal.Type().Elem != nil {
		elemType = *iterVal.Type().Elem
	} else if isMap && iterVal.Type().Elem != nil && len(iterVal.Type().Elem.Fields) > 0 {
		elemType = iterVal.Type().Elem.Fields[0]
	} else if l.prep != nil && l.prep.Facts != nil {
		if t, ok := l.prep.Facts.InferredTypes[s.Iterable]; ok && t.Element != nil && t.Element.Kind != typesystem.Unknown {
			elemType = l.mapTypeSystemType(*t.Element)
		}
	}

	valName := cleanVarName(s.Value)
	valPtr, ok := l.varLocals[valName]
	if !ok {
		newValPtr := l.currentFn.NewTemp(PtrType(elemType), valName+"_ptr")
		l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: newValPtr, AllocType: elemType})
		l.varLocals[valName] = newValPtr
		valPtr = newValPtr
	}
	targetElemType := valPtr.Type().ElemType()

	var keyPtr Value
	keyType := TypeI64
	if isMap {
		keyType = TypeString
	} else if isDynamic {
		keyType = TypeMixed
	}
	if s.Key != "" {
		keyName := cleanVarName(s.Key)
		kp, exists := l.varLocals[keyName]
		if !exists || !kp.Type().ElemType().Equal(keyType) {
			newKeyPtr := l.currentFn.NewTemp(PtrType(keyType), keyName+"_ptr")
			l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: newKeyPtr, AllocType: keyType})
			l.varLocals[keyName] = newKeyPtr
			kp = newKeyPtr
		}
		keyPtr = kp
	}

	loopStart := len(l.currentFn.Blocks)
	condBlock := l.currentFn.NewBlock(fmt.Sprintf("foreach_cond_%d_", feID))
	bodyBlock := l.currentFn.NewBlock(fmt.Sprintf("foreach_body_%d_", feID))
	stepBlock := l.newDetachedBlock(fmt.Sprintf("foreach_step_%d_", feID))
	afterBlock := l.newDetachedBlock(fmt.Sprintf("foreach_exit_%d_", feID))

	l.currBlock.SetTerminator(&JumpTerminator{Target: condBlock})

	// Condición: idx < len
	l.currBlock = condBlock
	curIdx := l.currentFn.NewTemp(TypeI64, fmt.Sprintf("fe_idx_%d", feID))
	l.currBlock.AddInstruction(&LoadInst{Dest: curIdx, Ptr: idxPtr})
	var channelBody *BasicBlock
	if isChannel != nil || isGenerator != nil {
		channelBody = l.newDetachedBlock("foreach_iteration_")
	}
	if isGenerator != nil {
		l.lowerGeneratorStep(isGenerator, iterVal, valPtr, keyPtr, channelBody, afterBlock)
	}
	if isChannel != nil {
		l.lowerForeachChannel(isChannel, iterVal, curIdx, valPtr, keyPtr, channelBody, afterBlock)
	}
	cmpTemp := l.currentFn.NewTemp(TypeBool, fmt.Sprintf("fe_cmp_%d", feID))
	l.currBlock.AddInstruction(&CompareInst{
		Op:    OpCmpLt,
		Dest:  cmpTemp,
		Left:  curIdx,
		Right: lenTemp,
	})
	l.currBlock.SetTerminator(&BranchTerminator{
		Cond:       cmpTemp,
		TrueBlock:  bodyBlock,
		FalseBlock: afterBlock,
	})

	// Cuerpo
	l.currBlock = bodyBlock
	bodyIdx := l.currentFn.NewTemp(TypeI64, fmt.Sprintf("fe_bidx_%d", feID))
	l.currBlock.AddInstruction(&LoadInst{Dest: bodyIdx, Ptr: idxPtr})

	if isDynamic {
		bodyMapBlock := l.currentFn.NewBlock(fmt.Sprintf("foreach_bmap_%d_", feID))
		bodyArrBlock := l.newDetachedBlock(fmt.Sprintf("foreach_barr_%d_", feID))
		bodyContBlock := l.newDetachedBlock(fmt.Sprintf("foreach_bcont_%d_", feID))

		l.currBlock.SetTerminator(&BranchTerminator{
			Cond:       isMapRt,
			TrueBlock:  bodyMapBlock,
			FalseBlock: bodyArrBlock,
		})

		l.currBlock = bodyMapBlock
		if keyPtr != nil {
			kVal := l.currentFn.NewTemp(TypeString, fmt.Sprintf("fe_mkey_%d", feID))
			l.currBlock.AddInstruction(&CallInst{
				Dest:   kVal,
				Callee: "joss_map_key_at",
				Args:   []Value{iterVal, bodyIdx},
			})
			targetKeyType := keyPtr.Type().ElemType()
			storeKey := Value(kVal)
			if isScalarBoxedKind(targetKeyType.Kind) {
				storeKey = l.unboxIfTyped(l.boxIfMixed(kVal, TypeMixed), targetKeyType)
			}
			l.currBlock.AddInstruction(&StoreInst{Val: storeKey, Ptr: keyPtr})
		}
		mVal := l.currentFn.NewTemp(TypeMixed, fmt.Sprintf("fe_mval_%d", feID))
		l.currBlock.AddInstruction(&CallInst{
			Dest:   mVal,
			Callee: "joss_map_val_at",
			Args:   []Value{iterVal, bodyIdx},
		})
		storeMVal := l.boxIfMixed(mVal, targetElemType)
		storeMVal = l.unboxIfTyped(storeMVal, targetElemType)
		l.currBlock.AddInstruction(&StoreInst{Val: storeMVal, Ptr: valPtr})
		l.currBlock.SetTerminator(&JumpTerminator{Target: bodyContBlock})

		l.currentFn.Blocks = append(l.currentFn.Blocks, bodyArrBlock)
		l.currBlock = bodyArrBlock
		if keyPtr != nil {
			targetKeyType := keyPtr.Type().ElemType()
			storeKey := l.boxIfMixed(bodyIdx, targetKeyType)
			storeKey = l.unboxIfTyped(storeKey, targetKeyType)
			l.currBlock.AddInstruction(&StoreInst{Val: storeKey, Ptr: keyPtr})
		}
		aVal := l.currentFn.NewTemp(TypeMixed, fmt.Sprintf("fe_aval_%d", feID))
		l.currBlock.AddInstruction(&ArrayGetInst{
			Dest:  aVal,
			Array: iterVal,
			Index: bodyIdx,
		})
		storeAVal := l.boxIfMixed(aVal, targetElemType)
		storeAVal = l.unboxIfTyped(storeAVal, targetElemType)
		l.currBlock.AddInstruction(&StoreInst{Val: storeAVal, Ptr: valPtr})
		l.currBlock.SetTerminator(&JumpTerminator{Target: bodyContBlock})

		l.currentFn.Blocks = append(l.currentFn.Blocks, bodyContBlock)
		l.currBlock = bodyContBlock
	} else {
		if keyPtr != nil {
			if isMap {
				kVal := l.currentFn.NewTemp(TypeString, fmt.Sprintf("fe_mkey_%d", feID))
				l.currBlock.AddInstruction(&CallInst{
					Dest:   kVal,
					Callee: "joss_map_key_at",
					Args:   []Value{iterVal, bodyIdx},
				})
				l.currBlock.AddInstruction(&StoreInst{Val: kVal, Ptr: keyPtr})
			} else {
				targetKeyType := keyPtr.Type().ElemType()
				storeKey := l.boxIfMixed(bodyIdx, targetKeyType)
				storeKey = l.unboxIfTyped(storeKey, targetKeyType)
				l.currBlock.AddInstruction(&StoreInst{Val: storeKey, Ptr: keyPtr})
			}
		}
		valTempType := elemType
		if isMap && isScalarBoxedKind(elemType.Kind) {
			valTempType = TypeMixed
		}
		elemVal := l.currentFn.NewTemp(valTempType, fmt.Sprintf("fe_elem_%d", feID))
		if isMap {
			l.currBlock.AddInstruction(&CallInst{
				Dest:   elemVal,
				Callee: "joss_map_val_at",
				Args:   []Value{iterVal, bodyIdx},
			})
		} else {
			l.currBlock.AddInstruction(&ArrayGetInst{
				Dest:  elemVal,
				Array: iterVal,
				Index: bodyIdx,
			})
		}
		storeVal := l.boxIfMixed(elemVal, targetElemType)
		storeVal = l.unboxIfTyped(storeVal, targetElemType)
		l.currBlock.AddInstruction(&StoreInst{Val: storeVal, Ptr: valPtr})
	}

	if channelBody != nil {
		l.currBlock.SetTerminator(&JumpTerminator{Target: channelBody})
		l.currentFn.Blocks = append(l.currentFn.Blocks, channelBody)
		l.currBlock = channelBody
	}
	l.loopStack = append(l.loopStack, loopContext{continueBlock: stepBlock, breakBlock: afterBlock})
	if err := l.lowerBlock(s.Body); err != nil {
		return err
	}
	l.loopStack = l.loopStack[:len(l.loopStack)-1]

	if l.currBlock.Terminator == nil {
		if strings.HasPrefix(l.currBlock.Label, "dead") {
			l.currBlock.SetTerminator(&UnreachableTerminator{})
		} else {
			l.currBlock.SetTerminator(&JumpTerminator{Target: stepBlock})
		}
	}

	// Step: idx = idx + 1
	l.currentFn.Blocks = append(l.currentFn.Blocks, stepBlock)
	l.currBlock = stepBlock
	stepIdx := l.currentFn.NewTemp(TypeI64, fmt.Sprintf("fe_sidx_%d", feID))
	l.currBlock.AddInstruction(&LoadInst{Dest: stepIdx, Ptr: idxPtr})
	nextIdx := l.currentFn.NewTemp(TypeI64, fmt.Sprintf("fe_nidx_%d", feID))
	l.currBlock.AddInstruction(&BinaryInst{
		Op:    OpAdd,
		Dest:  nextIdx,
		Left:  stepIdx,
		Right: NewConstInt(1, TypeI64),
	})
	l.currBlock.AddInstruction(&StoreInst{Val: nextIdx, Ptr: idxPtr})
	l.currBlock.SetTerminator(&JumpTerminator{Target: condBlock})

	l.recordLoopGC(condBlock, afterBlock, loopStart)
	l.currentFn.Blocks = append(l.currentFn.Blocks, afterBlock)
	l.currBlock = afterBlock
	return nil
}

func (l *Lowerer) lowerForeachChannel(isChannel, iterable, index, valuePtr, keyPtr Value, body, exit *BasicBlock) {
	receive := l.currentFn.NewBlock("foreach_channel_receive_")
	bind := l.currentFn.NewBlock("foreach_channel_bind_")
	collection := l.newDetachedBlock("foreach_collection_condition_")
	l.currBlock.SetTerminator(&BranchTerminator{Cond: isChannel, TrueBlock: receive, FalseBlock: collection})
	entryType := PtrType(StructType("JossChannelEntry", nil))
	entry := l.currentFn.NewTemp(entryType, "foreach_channel_entry")
	receive.AddInstruction(&CallInst{Dest: entry, Callee: "__joss_channel_next", Args: []Value{iterable}})
	available := l.currentFn.NewTemp(TypeBool, "foreach_channel_available")
	receive.AddInstruction(&CompareInst{Op: OpCmpNe, Dest: available, Left: entry, Right: NewConstNull(entryType)})
	receive.SetTerminator(&BranchTerminator{Cond: available, TrueBlock: bind, FalseBlock: exit})
	l.currBlock = bind
	value := l.currentFn.NewTemp(TypeMixed, "foreach_channel_value")
	bind.AddInstruction(&LoadFieldInst{Dest: value, Obj: entry, FieldName: "value"})
	bind.AddInstruction(&StoreInst{Val: l.unboxIfTyped(value, valuePtr.Type().ElemType()), Ptr: valuePtr})
	if keyPtr != nil {
		key := l.boxIfMixed(index, keyPtr.Type().ElemType())
		bind.AddInstruction(&StoreInst{Val: l.unboxIfTyped(key, keyPtr.Type().ElemType()), Ptr: keyPtr})
	}
	bind.SetTerminator(&JumpTerminator{Target: body})
	l.currentFn.Blocks = append(l.currentFn.Blocks, collection)
	l.currBlock = collection
}

func (l *Lowerer) lowerTryCatch(s *parser.TryCatchStatement) error {
	tcID := l.tryCatchCount
	l.tryCatchCount++

	savedBlock := l.currBlock

	// 1. Lower try block
	startTryIdx := len(l.currentFn.Blocks)
	tryBlock := l.currentFn.NewBlock(fmt.Sprintf("try_%d", tcID))
	l.currBlock = tryBlock

	if err := l.lowerBlock(s.TryBlock); err != nil {
		return err
	}
	tryBlocks := l.finishTryCatchRegion(startTryIdx, fmt.Sprintf("try_exit_%d", tcID))
	l.currentFn.Blocks = l.currentFn.Blocks[:startTryIdx]

	// 2. Setup catch variable
	catchVarName := cleanVarName(s.CatchVar)
	if catchVarName == "" {
		catchVarName = "e"
	}
	catchType := TypeMixed
	ptrTemp := l.currentFn.NewTemp(PtrType(catchType), catchVarName+"_ptr")
	l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: ptrTemp, AllocType: catchType})
	// The handler shadows the outer binding only while lowering its body.
	outer, existed := l.varLocals[catchVarName]
	l.varLocals[catchVarName] = ptrTemp
	if l.catchBindings == nil {
		l.catchBindings = make(map[Value]bool)
	}
	l.catchBindings[ptrTemp] = true
	defer func() {
		delete(l.catchBindings, ptrTemp)
		if existed {
			l.varLocals[catchVarName] = outer
		} else {
			delete(l.varLocals, catchVarName)
		}
	}()

	// 3. Lower catch block
	startCatchIdx := len(l.currentFn.Blocks)
	catchBlock := l.currentFn.NewBlock(fmt.Sprintf("catch_%d", tcID))
	l.currBlock = catchBlock

	if err := l.lowerBlock(s.CatchBlock); err != nil {
		return err
	}
	catchBlocks := l.finishTryCatchRegion(startCatchIdx, fmt.Sprintf("catch_exit_%d", tcID))
	l.currentFn.Blocks = l.currentFn.Blocks[:startCatchIdx]

	// 4. Restore current block and add TryCatchInst
	l.currBlock = savedBlock
	l.currBlock.AddInstruction(&TryCatchInst{
		ID:          tcID,
		TryBlocks:   tryBlocks,
		CatchVar:    catchVarName,
		CatchVarPtr: ptrTemp,
		CatchBlocks: catchBlocks,
	})

	// Check if both paths terminated with returns
	tryTerminates := false
	if len(tryBlocks) > 0 && tryBlocks[len(tryBlocks)-1].Terminator != nil {
		if _, ok := tryBlocks[len(tryBlocks)-1].Terminator.(*ReturnTerminator); ok {
			tryTerminates = true
		}
	}
	catchTerminates := false
	if len(catchBlocks) > 0 && catchBlocks[len(catchBlocks)-1].Terminator != nil {
		if _, ok := catchBlocks[len(catchBlocks)-1].Terminator.(*ReturnTerminator); ok {
			catchTerminates = true
		}
	}

	if tryTerminates && catchTerminates {
		l.currBlock.SetTerminator(&UnreachableTerminator{})
		deadBlock := l.currentFn.NewBlock("dead")
		l.currBlock = deadBlock
	}

	return nil
}

func (l *Lowerer) finishTryCatchRegion(start int, exitLabel string) []*BasicBlock {
	// Each backend emits the region's normal continuation after its last
	// block. A guard can add its failure block after the still-open path.
	last := l.currentFn.Blocks[len(l.currentFn.Blocks)-1]
	if l.currBlock.Terminator == nil && l.currBlock != last {
		exit := l.currentFn.NewBlock(exitLabel)
		l.currBlock.SetTerminator(&JumpTerminator{Target: exit})
	}
	return cleanTryCatchBlocks(append([]*BasicBlock(nil), l.currentFn.Blocks[start:]...))
}

func (l *Lowerer) lowerBlock(block *parser.BlockStatement) error {
	if block == nil {
		return nil
	}
	return l.lowerStatements(block.Statements, nil)
}

func (l *Lowerer) lowerTernaryStatement(e *parser.TernaryExpression) error {
	condVal, err := l.lowerExpression(e.Condition)
	if err != nil {
		return err
	}
	condVal = l.ensureBoolCond(condVal)

	trueBlock := l.currentFn.NewBlock("ternary_true")
	mergeBlock := l.newDetachedBlock("ternary_merge")

	isNullFalse := false
	if e.False == nil {
		isNullFalse = true
	} else if _, ok := e.False.(*parser.NullLiteral); ok {
		isNullFalse = true
	}

	if isNullFalse {
		l.currBlock.SetTerminator(&BranchTerminator{
			Cond:       condVal,
			TrueBlock:  trueBlock,
			FalseBlock: mergeBlock,
		})

		l.currBlock = trueBlock
		if e.True != nil {
			if _, err := l.lowerExpression(e.True); err != nil {
				return err
			}
		}
		if l.currBlock.Terminator == nil {
			if strings.HasPrefix(l.currBlock.Label, "dead") {
				l.currBlock.SetTerminator(&UnreachableTerminator{})
			} else {
				l.currBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})
			}
		}
		l.currentFn.Blocks = append(l.currentFn.Blocks, mergeBlock)
		l.currBlock = mergeBlock
		return nil
	}

	falseBlock := l.newDetachedBlock("ternary_false")
	l.currBlock.SetTerminator(&BranchTerminator{
		Cond:       condVal,
		TrueBlock:  trueBlock,
		FalseBlock: falseBlock,
	})

	mergeReachable := false
	l.currBlock = trueBlock
	if e.True != nil {
		if _, err := l.lowerExpression(e.True); err != nil {
			return err
		}
	}
	if l.currBlock.Terminator == nil {
		if strings.HasPrefix(l.currBlock.Label, "dead") {
			l.currBlock.SetTerminator(&UnreachableTerminator{})
		} else {
			l.currBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})
			mergeReachable = true
		}
	}

	l.currentFn.Blocks = append(l.currentFn.Blocks, falseBlock)
	l.currBlock = falseBlock
	if e.False != nil {
		if _, err := l.lowerExpression(e.False); err != nil {
			return err
		}
	}
	if l.currBlock.Terminator == nil {
		if strings.HasPrefix(l.currBlock.Label, "dead") {
			l.currBlock.SetTerminator(&UnreachableTerminator{})
		} else {
			l.currBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})
			mergeReachable = true
		}
	}

	if !mergeReachable {
		l.currBlock = l.currentFn.NewBlock("dead")
		return nil
	}
	l.currentFn.Blocks = append(l.currentFn.Blocks, mergeBlock)
	l.currBlock = mergeBlock
	return nil
}

func (l *Lowerer) lowerReturnTernary(e *parser.TernaryExpression) error {
	condVal, err := l.lowerExpression(e.Condition)
	if err != nil {
		return err
	}
	condVal = l.ensureBoolCond(condVal)

	trueBlock := l.currentFn.NewBlock("ret_true")
	falseBlock := l.currentFn.NewBlock("ret_false")
	l.currBlock.SetTerminator(&BranchTerminator{
		Cond:       condVal,
		TrueBlock:  trueBlock,
		FalseBlock: falseBlock,
	})

	l.currBlock = trueBlock
	trueVal, err := l.lowerExpression(e.True)
	if err != nil {
		return err
	}
	if l.currBlock.Terminator == nil {
		trueVal = l.boxIfMixed(trueVal, l.currentFn.ReturnType)
		trueVal = l.unboxIfTyped(trueVal, l.currentFn.ReturnType)
		l.currBlock.SetTerminator(&ReturnTerminator{Val: trueVal})
	}

	l.currBlock = falseBlock
	falseVal, err := l.lowerExpression(e.False)
	if err != nil {
		return err
	}
	if l.currBlock.Terminator == nil {
		falseVal = l.boxIfMixed(falseVal, l.currentFn.ReturnType)
		falseVal = l.unboxIfTyped(falseVal, l.currentFn.ReturnType)
		l.currBlock.SetTerminator(&ReturnTerminator{Val: falseVal})
	}

	l.currBlock = l.currentFn.NewBlock("dead")
	return nil
}

// isset checks existence. A binding or element may itself hold null, zero
// or false. Reuse the ordinary short-circuit path for multiple lookups.
func (l *Lowerer) lowerIsset(e *parser.IssetExpression) (Value, error) {
	if len(e.Arguments) == 0 {
		return NewConstBool(false), nil
	}
	if len(e.Arguments) > 1 {
		return l.lowerExpression(&parser.InfixExpression{
			Operator: "&&",
			Left:     &parser.IssetExpression{Token: e.Token, Arguments: e.Arguments[:1]},
			Right:    &parser.IssetExpression{Token: e.Token, Arguments: e.Arguments[1:]},
		})
	}
	hasKey := func(container, key Value) Value {
		found := l.currentFn.NewTemp(TypeI64, "key_present")
		l.currBlock.AddInstruction(&CallBuiltinInst{Dest: found, BuiltinID: "array_key_exists", Args: []Value{key, container}})
		return l.ensureBoolCond(found)
	}
	switch arg := e.Arguments[0].(type) {
	case *parser.Identifier:
		name := cleanVarName(arg.Value)
		_, bound := l.varLocals[name]
		if !bound && l.viewDataParam != nil {
			return hasKey(l.viewDataParam, NewConstString(name)), nil
		}
		return NewConstBool(bound), nil
	case *parser.IndexExpression:
		if id, ok := arg.Left.(*parser.Identifier); ok && l.viewDataParam == nil {
			if _, bound := l.varLocals[cleanVarName(id.Value)]; !bound {
				return NewConstBool(false), nil
			}
		}
		container, err := l.lowerExpression(arg.Left)
		if err != nil {
			return nil, err
		}
		key, err := l.lowerExpression(arg.Index)
		if err != nil {
			return nil, err
		}
		found := l.currentFn.NewTemp(TypeBool, "index_present")
		l.currBlock.AddInstruction(&CallInst{Dest: found, Callee: "__joss_index_present", Args: []Value{l.boxIfMixed(container, TypeMixed), l.boxIfMixed(key, TypeMixed)}})
		return found, nil
	}
	val, err := l.lowerExpression(e.Arguments[0])
	if err != nil {
		return nil, err
	}
	return l.ensureBoolCond(val), nil
}

func (l *Lowerer) lowerExpression(expr parser.Expression) (Value, error) {
	if expr == nil {
		return NewConstInt(0, TypeI64), nil
	}
	switch e := expr.(type) {
	case *parser.IntegerLiteral:
		return NewConstInt(e.Value, TypeI64), nil

	case *parser.FloatLiteral:
		return NewConstFloat(e.Value, TypeF64), nil

	case *parser.DecimalLiteral:
		return l.emitDecimalCall("literal", TypeDecimal,
			NewConstString(e.Value.Coefficient().String()),
			NewConstInt(-int64(e.Value.Exponent()), TypeI64)), nil

	case *parser.Boolean:
		return NewConstBool(e.Value), nil

	case *parser.StringLiteral:
		return NewConstString(e.Value), nil

	case *parser.NullLiteral:
		return NewConstNull(PtrType(TypeVoid)), nil

	case *parser.Identifier:
		varName := cleanVarName(e.Value)
		if varName == "JOSS_VERSION" {
			return NewConstString(std.CompilerVersion()), nil
		}
		if ptr, ok := l.varLocals[varName]; ok {
			dest := l.currentFn.NewTemp(ptr.Type().ElemType(), varName)
			l.currBlock.AddInstruction(&LoadInst{Dest: dest, Ptr: ptr})
			return dest, nil
		}
		if l.viewDataParam != nil {
			resType := TypeString
			switch varName {
			case "page", "total", "current_page", "last_page", "total_pages", "docs_count", "packages_count", "posts_count", "products_count", "is_active_value":
				resType = TypeI64
			case "auth_check", "auth_guest":
				resType = TypeBool
			}
			if resType.Kind != TypeKindString {
				raw := l.currentFn.NewTemp(TypeMixed, "vdata_raw_"+varName)
				l.currBlock.AddInstruction(&MapGetInst{
					Dest: raw,
					Map:  l.viewDataParam,
					Key:  NewConstString(varName),
				})
				if resType.Kind == TypeKindBool {
					// View data stores boxed scalars. A boxed false still has a nonzero address.
					return l.unboxIfTyped(raw, resType), nil
				}
				dest := l.currentFn.NewTemp(TypeI64, "vdata_"+varName)
				l.currBlock.AddInstruction(&CallBuiltinInst{
					Dest:      dest,
					BuiltinID: "intval",
					Args:      []Value{raw},
				})
				return dest, nil
			}
			dest := l.currentFn.NewTemp(resType, "vdata_"+varName)
			l.currBlock.AddInstruction(&MapGetInst{
				Dest: dest,
				Map:  l.viewDataParam,
				Key:  NewConstString(varName),
			})
			return dest, nil
		}
		// Si es un identificador no declarado localmente (p.ej. constante global, clase o captura implícita),
		// reservar un slot local inicializado en 0 en el EntryBlock para mantener la validez SSA.
		inferred := l.inferNodeType(e)
		if inferred.Kind == TypeKindUnknown || inferred.Kind == TypeKindVoid {
			inferred = TypeI64
		}
		ptr := l.currentFn.NewTemp(PtrType(inferred), varName+"_ptr")
		l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: ptr, AllocType: inferred})
		l.varLocals[varName] = ptr
		dest := l.currentFn.NewTemp(inferred, varName)
		l.currBlock.AddInstruction(&LoadInst{Dest: dest, Ptr: ptr})
		return dest, nil

	case *parser.InfixExpression:
		if e.Operator == "|>" {
			if callExpr, ok := e.Right.(*parser.CallExpression); ok {
				args := make([]parser.Expression, 0, len(callExpr.Arguments)+1)
				args = append(args, e.Left)
				args = append(args, callExpr.Arguments...)
				synth := &parser.CallExpression{
					Token:     callExpr.Token,
					Function:  callExpr.Function,
					Arguments: args,
				}
				return l.lowerExpression(synth)
			}
			synth := &parser.CallExpression{
				Token:     e.Token,
				Function:  e.Right,
				Arguments: []parser.Expression{e.Left},
			}
			return l.lowerExpression(synth)
		}
		if e.Operator == "??" {
			left, err := l.lowerExpression(e.Left)
			if err != nil {
				return nil, err
			}
			if isScalarBoxedKind(left.Type().Kind) {
				return left, nil
			}
			cond := l.currentFn.NewTemp(TypeBool, "not_null")
			l.currBlock.AddInstruction(&CallRuntimeInst{
				Dest: cond,
				Func: "joss_is_not_null",
				Args: []Value{left},
			})
			trueBlock := l.currentFn.NewBlock("coal_keep")
			falseBlock := l.newDetachedBlock("coal_fallback")
			mergeBlock := l.newDetachedBlock("coal_merge")

			l.currBlock.SetTerminator(&BranchTerminator{
				Cond:       cond,
				TrueBlock:  trueBlock,
				FalseBlock: falseBlock,
			})

			l.currentFn.Blocks = append(l.currentFn.Blocks, falseBlock)
			l.currBlock = falseBlock
			right, err := l.lowerExpression(e.Right)
			if err != nil {
				return nil, err
			}
			falseEndBlock := l.currBlock

			resType := left.Type()
			if resType.Kind == TypeKindMixed && l.prep != nil && l.prep.Facts != nil {
				if inferred := l.prep.Facts.InferredTypes[e.Left]; inferred.Kind == typesystem.Union {
					resType = l.inferNodeType(e)
				}
			}
			if resType.Kind == TypeKindPtr && resType.Elem != nil && resType.Elem.Kind == TypeKindVoid {
				if l.prep != nil && l.prep.Facts != nil {
					if inferred, ok := l.prep.Facts.InferredTypes[e]; ok && inferred.Kind != typesystem.Unknown && inferred.Kind != typesystem.Union {
						mapped := l.mapTypeSystemType(inferred)
						if mapped.Kind != TypeKindUnknown && mapped.Kind != TypeKindVoid {
							resType = mapped
						}
					}
				}
				if resType.Kind == TypeKindPtr && resType.Elem != nil && resType.Elem.Kind == TypeKindVoid {
					resType = right.Type()
				}
			}
			if resType.Kind == TypeKindUnknown || resType.Kind == TypeKindUnion {
				resType = right.Type()
			}
			// Null coalescing may combine two concrete types. Keep the value
			// boxed instead of allocating a slot for only the left arm.
			rightIsNull := right.Type().Kind == TypeKindPtr && right.Type().Elem != nil && right.Type().Elem.Kind == TypeKindVoid
			if !rightIsNull && resType.Kind != TypeKindMixed && !resType.Equal(right.Type()) {
				resType = TypeMixed
			}

			resPtr := l.currentFn.NewTemp(PtrType(resType), "coal_ptr")
			l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: resPtr, AllocType: resType})

			l.currBlock = trueBlock
			keepVal := l.boxIfMixed(left, resType)
			keepVal = l.unboxIfTyped(keepVal, resType)
			if _, isConstNull := left.(*ConstNull); isConstNull && !(resType.Kind == TypeKindPtr && resType.Elem != nil && resType.Elem.Kind == TypeKindVoid) {
				if resType.Kind == TypeKindString {
					keepVal = NewConstString("")
				} else if isScalarBoxedKind(resType.Kind) {
					keepVal = NewConstInt(0, resType)
				} else {
					keepVal = NewConstNull(resType)
				}
			}
			trueBlock.AddInstruction(&StoreInst{Val: keepVal, Ptr: resPtr})
			trueBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})

			if falseEndBlock.Terminator == nil {
				if strings.HasPrefix(falseEndBlock.Label, "dead") {
					falseEndBlock.SetTerminator(&UnreachableTerminator{})
				} else {
					l.currBlock = falseEndBlock
					storeRight := l.boxIfMixed(right, resType)
					storeRight = l.unboxIfTyped(storeRight, resType)
					falseEndBlock.AddInstruction(&StoreInst{Val: storeRight, Ptr: resPtr})
					falseEndBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})
				}
			}

			l.currentFn.Blocks = append(l.currentFn.Blocks, mergeBlock)
			l.currBlock = mergeBlock
			resTemp := l.currentFn.NewTemp(resType, "coal_res")
			l.currBlock.AddInstruction(&LoadInst{Dest: resTemp, Ptr: resPtr})
			return resTemp, nil
		}

		if e.Operator == "&&" || e.Operator == "and" {
			left, err := l.lowerExpression(e.Left)
			if err != nil {
				return nil, err
			}
			cond := l.ensureBoolCond(left)
			rightBlock := l.currentFn.NewBlock("and_right")
			mergeBlock := l.newDetachedBlock("and_merge")

			resPtr := l.currentFn.NewTemp(PtrType(TypeBool), "and_ptr")
			l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: resPtr, AllocType: TypeBool})
			l.currBlock.AddInstruction(&StoreInst{Val: NewConstBool(false), Ptr: resPtr})

			l.currBlock.SetTerminator(&BranchTerminator{
				Cond:       cond,
				TrueBlock:  rightBlock,
				FalseBlock: mergeBlock,
			})

			l.currBlock = rightBlock
			right, err := l.lowerExpression(e.Right)
			if err != nil {
				return nil, err
			}
			rCond := l.ensureBoolCond(right)
			if l.currBlock.Terminator == nil {
				if strings.HasPrefix(l.currBlock.Label, "dead") {
					l.currBlock.SetTerminator(&UnreachableTerminator{})
				} else {
					l.currBlock.AddInstruction(&StoreInst{Val: rCond, Ptr: resPtr})
					l.currBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})
				}
			}

			l.currentFn.Blocks = append(l.currentFn.Blocks, mergeBlock)
			l.currBlock = mergeBlock
			resTemp := l.currentFn.NewTemp(TypeBool, "and_res")
			l.currBlock.AddInstruction(&LoadInst{Dest: resTemp, Ptr: resPtr})
			return resTemp, nil
		}

		if e.Operator == "||" || e.Operator == "or" {
			left, err := l.lowerExpression(e.Left)
			if err != nil {
				return nil, err
			}
			cond := l.ensureBoolCond(left)
			rightBlock := l.currentFn.NewBlock("or_right")
			mergeBlock := l.newDetachedBlock("or_merge")

			resPtr := l.currentFn.NewTemp(PtrType(TypeBool), "or_ptr")
			l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: resPtr, AllocType: TypeBool})
			l.currBlock.AddInstruction(&StoreInst{Val: NewConstBool(true), Ptr: resPtr})

			l.currBlock.SetTerminator(&BranchTerminator{
				Cond:       cond,
				TrueBlock:  mergeBlock,
				FalseBlock: rightBlock,
			})

			l.currBlock = rightBlock
			right, err := l.lowerExpression(e.Right)
			if err != nil {
				return nil, err
			}
			rCond := l.ensureBoolCond(right)
			if l.currBlock.Terminator == nil {
				if strings.HasPrefix(l.currBlock.Label, "dead") {
					l.currBlock.SetTerminator(&UnreachableTerminator{})
				} else {
					l.currBlock.AddInstruction(&StoreInst{Val: rCond, Ptr: resPtr})
					l.currBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})
				}
			}

			l.currentFn.Blocks = append(l.currentFn.Blocks, mergeBlock)
			l.currBlock = mergeBlock
			resTemp := l.currentFn.NewTemp(TypeBool, "or_res")
			l.currBlock.AddInstruction(&LoadInst{Dest: resTemp, Ptr: resPtr})
			return resTemp, nil
		}

		left, err := l.lowerExpression(e.Left)
		if err != nil {
			return nil, err
		}
		right, err := l.lowerExpression(e.Right)
		if err != nil {
			return nil, err
		}

		if e.Operator == "." || (e.Operator == "+" && (left.Type().Kind == TypeKindString || right.Type().Kind == TypeKindString)) {
			if left.Type().Kind == TypeKindString && right.Type().Kind == TypeKindI64 {
				dest := l.currentFn.NewTemp(TypeString, "strcat_i64")
				l.currBlock.AddInstruction(&CallRuntimeInst{
					Dest: dest,
					Func: "str_concat_i64",
					Args: []Value{left, right},
				})
				return dest, nil
			}
			l.prog.RequireRuntime("str_concat")
			if left.Type().Kind == TypeKindDecimal {
				left = l.emitDecimalCall("format", TypeString, left)
			}
			if right.Type().Kind == TypeKindDecimal {
				right = l.emitDecimalCall("format", TypeString, right)
			}
			if left.Type().Kind != TypeKindString {
				convLeft := l.currentFn.NewTemp(TypeString, "tostr_l")
				l.currBlock.AddInstruction(&CallRuntimeInst{
					Dest: convLeft,
					Func: stringFormatter(left.Type()),
					Args: []Value{left},
				})
				left = convLeft
			}
			if right.Type().Kind != TypeKindString {
				convRight := l.currentFn.NewTemp(TypeString, "tostr_r")
				l.currBlock.AddInstruction(&CallRuntimeInst{
					Dest: convRight,
					Func: stringFormatter(right.Type()),
					Args: []Value{right},
				})
				right = convRight
			}
			dest := l.currentFn.NewTemp(TypeString, "strcat")
			l.currBlock.AddInstruction(&CallRuntimeInst{
				Dest: dest,
				Func: "str_concat",
				Args: []Value{left, right},
			})
			return dest, nil
		}

		// Typed map reads retain their tags for null and identity tests. For
		// ordering, compare scalar payloads instead of their storage addresses.
		switch e.Operator {
		case "<", "<=", ">", ">=", "<=>":
			if left.Type().Kind == TypeKindMixed && right.Type().Kind == TypeKindMixed && l.prep != nil && l.prep.Facts != nil {
				lt := l.prep.Facts.InferredTypes[e.Left]
				rt := l.prep.Facts.InferredTypes[e.Right]
				if lt.Kind == rt.Kind && (lt.Kind == typesystem.Int || lt.Kind == typesystem.Float) {
					target := l.mapTypeSystemType(lt)
					left = l.unboxIfTyped(left, target)
					right = l.unboxIfTyped(right, target)
				}
			}
		}
		strictWithMixed := (e.Operator == "===" || e.Operator == "!==") &&
			(left.Type().Kind == TypeKindMixed || right.Type().Kind == TypeKindMixed)
		if !strictWithMixed && (left.Type().Kind == TypeKindDecimal || right.Type().Kind == TypeKindDecimal) {
			return l.lowerDecimalInfix(e.Operator, left, right)
		}
		if l.reachGraph.HasCapability(analyzer.CapDecimal) && decimalCanBeMixed(e.Operator, left.Type(), right.Type()) {
			return l.lowerMixedDecimalInfix(e.Operator, left, right)
		}
		return l.lowerPlainInfix(e.Operator, left, right)

	case *parser.PrefixExpression:
		right, err := l.lowerExpression(e.Right)
		if err != nil {
			return nil, err
		}
		if e.Operator == "!" {
			right = l.ensureBoolCond(right)
			dest := l.currentFn.NewTemp(TypeBool, "not")
			l.currBlock.AddInstruction(&UnaryInst{Op: OpNot, Dest: dest, Val: right})
			return dest, nil
		}
		if right.Type().Kind == TypeKindDecimal {
			switch e.Operator {
			case "-":
				return l.emitDecimalCall("negate", TypeDecimal, right), nil
			case "+":
				return right, nil
			default:
				return nil, fmt.Errorf("unsupported decimal prefix operator %s", e.Operator)
			}
		}
		right = l.unboxIfMixed(right)
		switch e.Operator {
		case "-":
			dest := l.currentFn.NewTemp(right.Type(), "neg")
			l.currBlock.AddInstruction(&UnaryInst{Op: OpNeg, Dest: dest, Val: right})
			return dest, nil
		case "+":
			return right, nil
		case "~":
			dest := l.currentFn.NewTemp(TypeI64, "bnot")
			l.currBlock.AddInstruction(&BinaryInst{Op: OpXor, Dest: dest, Left: right, Right: NewConstInt(-1, TypeI64)})
			return dest, nil
		case "++", "--":
			op := OpAdd
			if e.Operator == "--" {
				op = OpSub
			}
			dest := l.currentFn.NewTemp(TypeI64, "preinc")
			l.currBlock.AddInstruction(&BinaryInst{Op: op, Dest: dest, Left: right, Right: NewConstInt(1, TypeI64)})
			if ident, ok := e.Right.(*parser.Identifier); ok {
				varName := cleanVarName(ident.Value)
				if ptr, exists := l.varLocals[varName]; exists {
					l.currBlock.AddInstruction(&StoreInst{Val: dest, Ptr: ptr})
					l.writeCapture(varName, dest)
				}
			}
			return dest, nil
		default:
			return right, nil
		}

	case *parser.PostfixExpression:
		origVal, err := l.lowerExpression(e.Left)
		if err != nil {
			return nil, err
		}
		origVal = l.unboxIfMixed(origVal)
		op := OpAdd
		if e.Operator == "--" {
			op = OpSub
		}
		newVal := l.currentFn.NewTemp(TypeI64, "postinc")
		l.currBlock.AddInstruction(&BinaryInst{
			Op:    op,
			Dest:  newVal,
			Left:  origVal,
			Right: NewConstInt(1, TypeI64),
		})
		if ident, ok := e.Left.(*parser.Identifier); ok {
			varName := cleanVarName(ident.Value)
			if ptr, exists := l.varLocals[varName]; exists {
				l.currBlock.AddInstruction(&StoreInst{Val: newVal, Ptr: ptr})
				l.writeCapture(varName, newVal)
			}
		} else if member, ok := e.Left.(*parser.MemberExpression); ok {
			if member.Token.Type == parser.DOUBLE_COLON {
				if ident, named := member.Left.(*parser.Identifier); named {
					if global := l.ensureStaticPropertyGlobal(ident.Value, member.Property.Value); global != nil {
						value := l.unboxIfTyped(l.boxIfMixed(newVal, global.Type), global.Type)
						l.currBlock.AddInstruction(&GlobalStoreInst{GlobalName: global.Name, Val: value})
						return origVal, nil
					}
				}
				return nil, fmt.Errorf("lowering: invalid static postfix target %s", member.String())
			}
			objVal, err := l.lowerExpression(member.Left)
			if err != nil {
				return nil, err
			}
			l.currBlock.AddInstruction(&StoreFieldInst{Val: newVal, Obj: objVal, FieldName: member.Property.Value})
		}
		return origVal, nil

	case *parser.BlockExpression:
		if err := l.lowerBlock(e.Block); err != nil {
			return nil, err
		}
		return NewConstInt(0, TypeI64), nil

	case *parser.YieldExpression:
		return l.lowerYield(e)
	case *parser.FunctionLiteral:
		return l.lowerFunctionLiteral(e, TypeUnknown, true)

	case *parser.IssetExpression:
		return l.lowerIsset(e)

	case *parser.EmptyExpression:
		val, err := l.lowerExpression(e.Argument)
		if err != nil {
			return nil, err
		}
		truth := l.ensureBoolCond(val)
		dest := l.currentFn.NewTemp(TypeBool, "is_empty")
		l.currBlock.AddInstruction(&UnaryInst{Op: OpNot, Dest: dest, Val: truth})
		return dest, nil

	case *parser.IsExpression:
		val, err := l.lowerExpression(e.Left)
		if err != nil {
			return nil, err
		}
		if e.TargetType.Literal == "decimal" {
			return l.lowerIsDecimal(val), nil
		}
		return l.ensureBoolCond(val), nil

	case *parser.MatchExpression:
		return l.lowerMatchExpression(e)

	case *parser.SpreadExpression:
		return l.lowerExpression(e.Expression)

	case *parser.NamedArgument:
		return l.lowerExpression(e.Value)

	case *parser.ReferenceExpression:
		return nil, fmt.Errorf("lowering: ref is only valid as a call argument")
	case *parser.MoveExpression:
		value, err := l.lowerExpression(e.Target)
		if err == nil {
			l.disarmMovedOwner(e)
		}
		return value, err
	case *parser.AddrOfExpression:
		if ident, ok := e.Target.(*parser.Identifier); ok {
			if ptr, exists := l.varLocals[cleanVarName(ident.Value)]; exists {
				return ptr, nil
			}
		}
		return nil, fmt.Errorf("address-of requires a local storage slot at line %d", e.Token.Line)
	case *parser.DerefExpression:
		ptrVal, err := l.lowerExpression(e.Target)
		if err != nil {
			return nil, err
		}
		elemT := TypeI64
		if ptrVal.Type().Kind == TypeKindPtr && ptrVal.Type().Elem != nil {
			elemT = *ptrVal.Type().Elem
		}
		l.guardTypedPointer(ptrVal, elemT, e.Token.Line)
		dest := l.currentFn.NewTemp(elemT, "deref")
		l.currBlock.AddInstruction(&LoadInst{Dest: dest, Ptr: ptrVal})
		return dest, nil
	case *parser.SizeOfExpression:
		if layout := l.prog.ClassLayouts[e.Target]; layout != nil && layout.IsStruct {
			return NewConstInt(int64(layout.AllocSize), TypeI64), nil
		}
		return NewConstInt(typesystem.Parse(e.Target).ScalarLayoutBytes(), TypeI64), nil
	case *parser.AlignOfExpression:
		return NewConstInt(typesystem.Parse(e.Target).ScalarLayoutBytes(), TypeI64), nil

	case *parser.TernaryExpression:
		condVal, err := l.lowerExpression(e.Condition)
		if err != nil {
			return nil, err
		}
		condVal = l.ensureBoolCond(condVal)

		trueBlock := l.currentFn.NewBlock("ternary_true")
		falseBlock := l.newDetachedBlock("ternary_false")
		mergeBlock := l.newDetachedBlock("ternary_merge")

		l.currBlock.SetTerminator(&BranchTerminator{
			Cond:       condVal,
			TrueBlock:  trueBlock,
			FalseBlock: falseBlock,
		})

		// Rama verdadera
		l.currBlock = trueBlock
		var trueVal Value = condVal
		if e.True != nil {
			tv, err := l.lowerExpression(e.True)
			if err != nil {
				return nil, err
			}
			trueVal = tv
		}
		trueEndBlock := l.currBlock
		trueDead := strings.HasPrefix(trueEndBlock.Label, "dead")

		// Rama falsa
		l.currentFn.Blocks = append(l.currentFn.Blocks, falseBlock)
		l.currBlock = falseBlock
		var falseVal Value
		if e.False != nil {
			fv, err := l.lowerExpression(e.False)
			if err != nil {
				return nil, err
			}
			falseVal = fv
		}
		falseEndBlock := l.currBlock
		falseDead := strings.HasPrefix(falseEndBlock.Label, "dead")

		resType := trueVal.Type()
		if trueDead && !falseDead && falseVal != nil {
			resType = falseVal.Type()
		} else if !trueDead && !falseDead && falseVal != nil && resType.Kind != falseVal.Type().Kind {
			// Both live arms must agree on a representation before the merge.
			resType = TypeMixed
		}
		if falseVal == nil {
			if resType.Kind == TypeKindString {
				falseVal = NewConstString("")
			} else if resType.Kind == TypeKindPtr || resType.Kind == TypeKindStruct || resType.Kind == TypeKindArray {
				falseVal = NewConstNull(resType)
			} else {
				falseVal = NewConstInt(0, resType)
			}
		}

		resPtr := l.currentFn.NewTemp(PtrType(resType), "ternary_ptr")
		l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: resPtr, AllocType: resType})

		mergeReachable := false
		if trueEndBlock.Terminator == nil {
			if trueDead {
				trueEndBlock.SetTerminator(&UnreachableTerminator{})
			} else {
				l.currBlock = trueEndBlock
				storeT := l.boxIfMixed(trueVal, resType)
				storeT = l.unboxIfTyped(storeT, resType)
				trueEndBlock.AddInstruction(&StoreInst{Val: storeT, Ptr: resPtr})
				trueEndBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})
				mergeReachable = true
			}
		}

		if falseEndBlock.Terminator == nil {
			if falseDead {
				falseEndBlock.SetTerminator(&UnreachableTerminator{})
			} else {
				l.currBlock = falseEndBlock
				storeF := l.boxIfMixed(falseVal, resType)
				storeF = l.unboxIfTyped(storeF, resType)
				falseEndBlock.AddInstruction(&StoreInst{Val: storeF, Ptr: resPtr})
				falseEndBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})
				mergeReachable = true
			}
		}

		if !mergeReachable {
			l.currBlock = l.currentFn.NewBlock("dead")
			return NewConstInt(0, resType), nil
		}

		// Merge (después de bajar trueBlock y falseBlock)
		l.currentFn.Blocks = append(l.currentFn.Blocks, mergeBlock)
		l.currBlock = mergeBlock
		resTemp := l.currentFn.NewTemp(resType, "ternary_res")
		l.currBlock.AddInstruction(&LoadInst{Dest: resTemp, Ptr: resPtr})
		return resTemp, nil

	case *parser.NewExpression:
		className := e.Class.Value
		className = standardOwnerClass(className)
		if l.isModelClass(className) {
			objType := PtrType(StructType(className, nil))
			objTemp := l.currentFn.NewTemp(objType, "model_obj")
			l.currBlock.AddInstruction(&CallInst{
				Dest:   objTemp,
				Callee: "fn_Model_newInstance",
				Args:   []Value{NewConstString(className)},
			})
			if ctor := l.prog.Functions[className+"_Init"]; ctor != nil {
				_, _, source, _ := l.resolveClassMethod(className, "Init")
				ctorArgs, err := l.lowerConstructorArguments(objTemp, e.Arguments, source, ctor)
				if err != nil {
					return nil, err
				}
				l.currBlock.AddInstruction(&CallInst{Callee: ctor.Name, Args: ctorArgs})
			}
			return objTemp, nil
		}
		objType := PtrType(StructType(className, nil))
		objTemp := l.currentFn.NewTemp(objType, "obj")
		l.currBlock.AddInstruction(&NewObjectInst{
			Dest:      objTemp,
			ClassName: className,
		})

		if className == "Process" {
			ctorArgs := []Value{objTemp}
			for _, arg := range e.Arguments {
				v, err := l.lowerExpression(arg)
				if err != nil {
					return nil, err
				}
				ctorArgs = append(ctorArgs, v)
			}
			l.currBlock.AddInstruction(&CallHostServiceInst{
				ClassName:  "Process",
				MethodName: "constructor",
				Recv:       objTemp,
				Args:       ctorArgs,
			})
			return objTemp, nil
		}

		// Inicializar propiedades por defecto de la jerarquía y detectar constructor propio
		hierarchy := l.collectClassHierarchy(className)
		hasCtor := false
		ctorName := ""
		var ctorNode *parser.MethodStatement
		if l.prog.Functions[className+"_Init"] != nil {
			hasCtor = true
			ctorName = className + "_Init"
		} else if l.prog.Functions[className+"_constructor"] != nil {
			hasCtor = true
			ctorName = className + "_constructor"
		}

		inheritsGranDB := false
		explicitTableName := ""
		for _, cs := range hierarchy {
			if cs == nil || cs.Name == nil {
				continue
			}
			if cs.Name.Value == "GranDB" || cs.Name.Value == "Model" {
				inheritsGranDB = true
			}
			if cs.Body == nil {
				continue
			}
			isOwnClass := cs.Name.Value == className
			for _, member := range cs.Body.Statements {
				switch m := member.(type) {
				case *parser.LetStatement:
					if m.IsStatic || m.Name == nil {
						continue
					}
					fName := cleanVarName(m.Name.Value)
					if isOwnClass && (fName == "tabla" || fName == "tableName") {
						if sl, ok := m.Value.(*parser.StringLiteral); ok && sl.Value != "" {
							explicitTableName = sl.Value
						}
					}
					if m.Value != nil {
						val, err := l.lowerExpression(m.Value)
						if err == nil && !isZeroInitConstant(val) {
							if m.Token.Literal != "" {
								fType := l.mapType(m.Token.Literal)
								val = l.boxIfMixed(val, fType)
								val = l.unboxIfTyped(val, fType)
							}
							l.currBlock.AddInstruction(&StoreFieldInst{
								Val:       val,
								Obj:       objTemp,
								FieldName: fName,
							})
						}
					}
				case *parser.MultiLetStatement:
					if m.IsStatic {
						continue
					}
					for _, d := range m.Declarations {
						if d.Name == nil || d.Value == nil {
							continue
						}
						fName := cleanVarName(d.Name.Value)
						val, err := l.lowerExpression(d.Value)
						if err == nil && !isZeroInitConstant(val) {
							if m.TypeToken.Literal != "" {
								fType := l.mapType(m.TypeToken.Literal)
								val = l.boxIfMixed(val, fType)
								val = l.unboxIfTyped(val, fType)
							}
							l.currBlock.AddInstruction(&StoreFieldInst{
								Val:       val,
								Obj:       objTemp,
								FieldName: fName,
							})
						}
					}
				case *parser.InitStatement:
					initName := "Init"
					if m.Name != nil && m.Name.Value != "" {
						initName = m.Name.Value
					}
					if isOwnClass && (!hasCtor || ctorName == className+"_"+initName) {
						hasCtor = true
						ctorName = className + "_" + initName
						ctorNode = &parser.MethodStatement{
							Token:      m.Token,
							Name:       &parser.Identifier{Value: initName},
							Parameters: m.Parameters,
							Body:       m.Body,
							ReturnType: parser.Token{Literal: "void"},
						}
					}
				case *parser.MethodStatement:
					if isOwnClass && (m.Name.Value == "Init" || m.Name.Value == "constructor") && (!hasCtor || ctorName == className+"_"+m.Name.Value) {
						hasCtor = true
						ctorName = className + "_" + m.Name.Value
						ctorNode = m
					}
				}
			}
		}

		if hasCtor && ctorName != "" && l.prog.Functions[ctorName] == nil && ctorNode != nil {
			savedFn := l.currentFn
			savedBlock := l.currBlock
			savedLocals := l.varLocals
			savedLoops := l.loopStack
			savedStmts := l.currentFnStmts
			savedDeferred := l.deferred
			l.loopStack = nil
			if err := l.lowerClassMethod(className, ctorNode); err != nil {
				return nil, err
			}
			l.currentFn = savedFn
			l.currBlock = savedBlock
			l.varLocals = savedLocals
			l.loopStack = savedLoops
			l.currentFnStmts = savedStmts
			l.deferred = savedDeferred
		}

		if inheritsGranDB && className != "GranDB" && className != "Model" {
			inferredTable := explicitTableName
			if inferredTable == "" {
				inferredTable = strings.ToLower(pluralizeIRClassName(className))
			}
			if inferredTable != "" {
				l.currBlock.AddInstruction(&StoreFieldInst{
					Val:       NewConstString(inferredTable),
					Obj:       objTemp,
					FieldName: "tableName",
				})
			}
		}

		if hasCtor {
			ctorArgs, err := l.lowerConstructorArguments(objTemp, e.Arguments, ctorNode, l.prog.Functions[ctorName])
			if err != nil {
				return nil, err
			}
			l.currBlock.AddInstruction(&CallInst{Callee: ctorName, Args: ctorArgs})
		}

		return objTemp, nil

	case *parser.MemberExpression:
		if e.Token.Type == parser.DOUBLE_COLON {
			if identLeft, ok := e.Left.(*parser.Identifier); ok {
				if global := l.ensureStaticPropertyGlobal(identLeft.Value, e.Property.Value); global != nil {
					globalName := staticPropertyGlobalName(identLeft.Value, e.Property.Value)
					resTemp := l.currentFn.NewTemp(global.Type, "static_prop")
					l.currBlock.AddInstruction(&GlobalLoadInst{Dest: resTemp, GlobalName: globalName})
					return resTemp, nil
				}
				// Acceso estático a constante de clase o caso de enum: Class::CONST / Enum::CASE
				return NewConstString(identLeft.Value + "::" + e.Property.Value), nil
			}
		}
		objVal, err := l.lowerExpression(e.Left)
		if err != nil {
			return nil, err
		}
		propName := e.Property.Value
		if l.isModelType(objVal.Type()) {
			resTemp := l.currentFn.NewTemp(TypeMixed, "model_attr")
			l.currBlock.AddInstruction(&CallInst{
				Dest:   resTemp,
				Callee: "fn_Model_getAttr",
				Args:   []Value{objVal, NewConstString(propName)},
			})
			return resTemp, nil
		}
		fieldType := l.inferNodeType(e)
		resolvedClassProp := false
		if (fieldType.Kind == TypeKindI64 || fieldType.Kind == TypeKindUnion || fieldType.Kind == TypeKindUnknown) && objVal.Type().Kind == TypeKindPtr && objVal.Type().Elem != nil && objVal.Type().Elem.Name != "map" {
			if resolvedPropType, ok := l.lookupClassPropertyType(objVal.Type().Elem.Name, propName); ok {
				fieldType = resolvedPropType
				resolvedClassProp = true
			}
		}
		if fieldType.Kind == TypeKindI64 && !resolvedClassProp {
			isExplicitInt := false
			if l.prep != nil && l.prep.Facts != nil {
				if t, ok := l.prep.Facts.InferredTypes[e]; ok && t.Kind == typesystem.Int {
					isExplicitInt = true
				}
			}
			if !isExplicitInt {
				fieldType = TypeMixed
			}
		}
		resTemp := l.currentFn.NewTemp(fieldType, "prop")
		l.currBlock.AddInstruction(&LoadFieldInst{
			Dest:      resTemp,
			Obj:       objVal,
			FieldName: propName,
		})
		return resTemp, nil

	case *parser.ArrayLiteral:
		elemType := TypeMixed
		if len(e.Elements) > 0 {
			elemType = TypeI64
		}
		mixedElems := false
		elements := make([]Value, len(e.Elements))
		for idx, el := range e.Elements {
			v, err := l.lowerExpression(el)
			if err != nil {
				return nil, err
			}
			elements[idx] = v
			if idx == 0 {
				elemType = v.Type()
			} else if !mixedElems && v.Type().Kind != elemType.Kind {
				if (elemType.IsInteger() && v.Type().IsInteger()) || (elemType.IsFloat() && v.Type().IsFloat()) {
					continue
				}
				mixedElems = true
				elemType = TypeMixed
			}
		}
		if elemType.Kind == TypeKindMixed {
			for idx := range elements {
				elements[idx] = l.boxIfMixed(elements[idx], TypeMixed)
			}
		}
		arrTemp := l.currentFn.NewTemp(ArrayType(elemType), "arr")
		l.currBlock.AddInstruction(&NewArrayInst{
			Dest:     arrTemp,
			ElemType: elemType,
			Elements: elements,
		})
		return arrTemp, nil

	case *parser.MapLiteral:
		orderedKeys := make([]parser.Expression, 0, len(e.Pairs))
		for k := range e.Pairs {
			orderedKeys = append(orderedKeys, k)
		}
		sort.Slice(orderedKeys, func(i, j int) bool {
			return orderedKeys[i].String() < orderedKeys[j].String()
		})
		pairs := make([][2]Value, 0, len(orderedKeys))
		valType := TypeMixed
		for _, k := range orderedKeys {
			v := e.Pairs[k]
			kVal, err := l.lowerExpression(k)
			if err != nil {
				return nil, err
			}
			vVal, err := l.lowerExpression(v)
			if err != nil {
				return nil, err
			}
			if len(pairs) == 0 {
				valType = vVal.Type()
			} else if valType.Kind != vVal.Type().Kind {
				valType = TypeMixed
			}
			pairs = append(pairs, [2]Value{kVal, vVal})
		}
		for idx := range pairs {
			if isScalarBoxedKind(pairs[idx][1].Type().Kind) {
				pairs[idx][1] = l.boxIfMixed(pairs[idx][1], TypeMixed)
				valType = TypeMixed
			}
		}
		mapTemp := l.currentFn.NewTemp(PtrType(StructType("map", []Type{valType})), "map")
		l.currBlock.AddInstruction(&NewMapInst{
			Dest:  mapTemp,
			Pairs: pairs,
		})
		return mapTemp, nil

	case *parser.IndexExpression:
		container, err := l.lowerExpression(e.Left)
		if err != nil {
			return nil, err
		}
		idxVal, err := l.lowerExpression(e.Index)
		if err != nil {
			return nil, err
		}
		resType := l.inferNodeType(e)
		if l.prep != nil && l.prep.Facts != nil {
			if t := l.prep.Facts.InferredTypes[e.Left].AsSlice(); t.Kind == typesystem.Slice {
				cls := t.SliceClass()
				if cls == "" {
					return nil, fmt.Errorf("unsupported slice element for %s", t.String())
				}
				dest := l.currentFn.NewTemp(resType, "slice_read")
				l.currBlock.AddInstruction(&CallInst{Dest: dest, Callee: cls + "_get", Args: []Value{container, idxVal}})
				return dest, nil
			}
		}
		isDecimal := resType.Kind == TypeKindDecimal
		if isDecimal {
			// Collections use the tagged representation even after a typed read.
			// Check the tag before treating a value from storage as a decimal.
			resType = TypeMixed
		}
		isMapContainer := container.Type().Kind == TypeKindPtr && container.Type().Elem != nil && container.Type().Elem.Name == "map"
		if idxVal.Type().Kind == TypeKindString || isMapContainer {
			if isScalarBoxedKind(resType.Kind) {
				resType = TypeMixed
			}
			resTemp := l.currentFn.NewTemp(resType, "elem")
			l.currBlock.AddInstruction(&MapGetInst{
				Dest: resTemp,
				Map:  container,
				Key:  idxVal,
			})
			if isDecimal {
				return l.unboxIfTyped(resTemp, TypeDecimal), nil
			}
			return resTemp, nil
		}
		if container.Type().Kind == TypeKindArray && container.Type().Elem != nil && l.isModelType(*container.Type().Elem) {
			resType = *container.Type().Elem
		} else if resType.Kind == TypeKindI64 {
			if container.Type().Kind == TypeKindArray && container.Type().Elem != nil {
				resType = *container.Type().Elem
			} else if container.Type().Kind == TypeKindMixed {
				resType = TypeMixed
			}
		}
		idxVal = l.unboxIfMixed(idxVal)
		resTemp := l.currentFn.NewTemp(resType, "elem")
		l.currBlock.AddInstruction(&ArrayGetInst{
			Dest:  resTemp,
			Array: container,
			Index: idxVal,
		})
		if isDecimal {
			return l.unboxIfTyped(resTemp, TypeDecimal), nil
		}
		return resTemp, nil

	case *parser.CallExpression:
		calleeName := ""
		var receiverObj Value
		var resolvedMethodStmt *parser.MethodStatement
		var indirectCallee Value

		if member, ok := e.Function.(*parser.MemberExpression); ok {
			if identLeft, ok := member.Left.(*parser.Identifier); ok && member.Property != nil {
				// Podría ser estático Class::method o $obj->method
				if ptr, ok := l.varLocals[cleanVarName(identLeft.Value)]; ok {
					dest := l.currentFn.NewTemp(ptr.Type().ElemType(), cleanVarName(identLeft.Value))
					l.currBlock.AddInstruction(&LoadInst{Dest: dest, Ptr: ptr})
					receiverObj = dest
					calleeName = member.Property.Value
					if l.catchBindings[ptr] && (calleeName == "getMessage" || calleeName == "getCode") {
						receiverObj = l.unboxIfTyped(dest, PtrType(StructType("JossException", nil)))
					}
				} else {
					if l.isModelClass(identLeft.Value) {
						if _, _, _, found := l.resolveClassMethod(identLeft.Value, member.Property.Value); !found {
							if res, handled, err := l.lowerModelStaticCall(identLeft.Value, member.Property.Value, e.Arguments); handled {
								return res, err
							}
						}
					}
					calleeName = identLeft.Value + "_" + member.Property.Value
					if targetFn, _, mStmt, found := l.resolveClassMethod(identLeft.Value, member.Property.Value); found {
						calleeName = targetFn
						resolvedMethodStmt = mStmt
					}
				}
			} else {
				recv, err := l.lowerExpression(member.Left)
				if err != nil {
					return nil, err
				}
				receiverObj = recv
				calleeName = member.Property.Value
			}
			if receiverObj != nil && receiverObj.Type().Kind == TypeKindPtr && receiverObj.Type().Elem != nil {
				clsName := receiverObj.Type().Elem.Name
				if clsName != "" && clsName != "map" {
					if targetFn, _, mStmt, found := l.resolveClassMethod(clsName, member.Property.Value); found {
						calleeName = targetFn
						resolvedMethodStmt = mStmt
					} else if l.isModelType(receiverObj.Type()) {
						if res, handled, err := l.lowerModelInstanceCall(receiverObj, member.Property.Value, e.Arguments); handled {
							return res, err
						}
						calleeName = clsName + "_" + member.Property.Value
					} else {
						calleeName = clsName + "_" + member.Property.Value
					}
				}
			}
		} else if ident, ok := e.Function.(*parser.Identifier); ok {
			calleeName = ident.Value
		} else if fnLit, ok := e.Function.(*parser.FunctionLiteral); ok {
			fnVal, err := l.lowerFunctionLiteral(fnLit, TypeUnknown, false)
			if err != nil {
				return nil, err
			}
			if cfp, ok := fnVal.(*ConstFnPtr); ok {
				calleeName = cfp.FnName
			} else if cs, ok := fnVal.(*ConstString); ok {
				calleeName = cs.Val
			} else {
				indirectCallee = fnVal
			}
		} else {
			fnVal, err := l.lowerExpression(e.Function)
			if err != nil {
				return nil, err
			}
			indirectCallee = fnVal
		}

		if indirectCallee != nil {
			args, err := l.lowerArguments(e.Arguments, false)
			if err != nil {
				return nil, err
			}
			retType := TypeMixed
			resolvedIndirectRet := false
			if l.prep != nil && l.prep.Facts != nil {
				if resolved, ok := l.prep.Facts.ResolvedCalls[e]; ok && resolved.ReturnType.Kind != typesystem.Unknown {
					retType = l.mapTypeSystemType(resolved.ReturnType)
					resolvedIndirectRet = true
				}
				if !resolvedIndirectRet {
					if inferred, ok := l.prep.Facts.InferredTypes[e]; ok && inferred.Kind != typesystem.Unknown {
						retType = l.mapTypeSystemType(inferred)
						resolvedIndirectRet = true
					}
				}
			}
			if !resolvedIndirectRet && indirectCallee.Type().Kind == TypeKindFunc && indirectCallee.Type().Return != nil && indirectCallee.Type().Return.Kind != TypeKindUnknown {
				retType = *indirectCallee.Type().Return
			}
			var dest *TempValue
			if retType.Kind != TypeKindVoid {
				dest = l.currentFn.NewTemp(retType, "call_ret")
			}
			l.currBlock.AddInstruction(&CallIndirectInst{
				Dest:      dest,
				CalleeVal: indirectCallee,
				Args:      args,
			})
			if dest != nil {
				return dest, nil
			}
			return NewConstInt(0, TypeVoid), nil
		}

		if l.prep != nil && l.prep.Facts != nil {
			if resolved, ok := l.prep.Facts.ResolvedCalls[e]; ok {
				if resolved.Kind == analyzer.CallKindMethod {
					if lastColons := strings.LastIndex(resolved.TargetID, "::"); lastColons != -1 {
						prefix := resolved.TargetID[:lastColons]
						className := prefix[strings.LastIndex(prefix, ":")+1:]
						methodName := resolved.TargetID[lastColons+2:]
						if targetFn, _, mStmt, found := l.resolveClassMethod(className, methodName); found {
							calleeName = targetFn
							resolvedMethodStmt = mStmt
						} else {
							calleeName = className + "_" + methodName
						}
					}
				}
			}
		}

		if receiverObj != nil && resolvedMethodStmt == nil && len(e.Arguments) == 0 {
			if result, ok := l.lowerGeneratorMethod(receiverObj, calleeName); ok {
				return result, nil
			}
		}
		if receiverObj != nil && calleeName == "GranDB_table" {
			if targetFn, _, mStmt, found := l.resolveClassMethod("GranDB", "setTable"); found {
				calleeName = targetFn
				resolvedMethodStmt = mStmt
			}
		}
		if receiverObj != nil && calleeName == "query" {
			if targetFn, _, mStmt, found := l.resolveClassMethod("GranDB", "query"); found {
				calleeName = targetFn
				resolvedMethodStmt = mStmt
			}
		}

		// Static Session access belongs to the active request. The instance
		// methods with the same names operate on an explicit Session object.
		requestSession := false
		if member, ok := e.Function.(*parser.MemberExpression); ok && receiverObj == nil {
			if id, ok := member.Left.(*parser.Identifier); ok && id.Value == "Session" {
				switch calleeName {
				case "Session_get", "Session_put", "Session_has", "Session_forget":
					requestSession = true
				}
			}
		}
		// Source plugin facades may expose an instance method through Class::method.
		// Their IR signatures still carry a concrete receiver in slot zero.
		if !requestSession && receiverObj == nil && resolvedMethodStmt != nil && !resolvedMethodStmt.IsStatic {
			if member, ok := e.Function.(*parser.MemberExpression); ok {
				if class, ok := member.Left.(*parser.Identifier); ok && !strings.HasPrefix(class.Value, "$") {
					receiver, err := l.lowerExpression(&parser.NewExpression{Class: class, Token: class.Token})
					if err != nil {
						return nil, err
					}
					receiverObj = receiver
				}
			}
		}
		if receiverObj == nil && resolvedMethodStmt == nil && calleeName == "Router_registerMiddleware" {
			return l.lowerMiddlewareRegistration(e)
		}
		if receiverObj == nil && calleeName == "Response_stream" && len(e.Arguments) == 1 {
			if cb, ok := e.Arguments[0].(*parser.FunctionLiteral); ok && len(cb.Parameters) == 1 {
				callback, err := l.lowerClosureWithReceiver(cb, TypeUnknown, true, "JossResponseEvents")
				if err != nil {
					return nil, err
				}
				result := l.currentFn.NewTemp(l.mapType("WebResponse"), "event_response")
				l.currBlock.AddInstruction(&CallInst{Dest: result, Callee: "__joss_response_events", Args: []Value{callback}})
				return result, nil
			}
		}
		var args []Value
		if receiverObj != nil && (resolvedMethodStmt == nil || !resolvedMethodStmt.IsStatic) {
			args = append(args, receiverObj)
		}
		var goMovedSlots []Value
		if e.Token.Type == parser.GO && len(e.Arguments) == 1 {
			if fn, ok := e.Arguments[0].(*parser.FunctionLiteral); ok {
				goMovedSlots = l.collectGoMovedOwnerSlots(fn)
			}
		}
		provided, err := l.lowerArguments(e.Arguments, calleeName == "async" && receiverObj == nil)
		if err != nil {
			return nil, err
		}
		args = append(args, provided...)
		// Plugin bodies may lack call facts. Resolve an identifier once, and
		// never use a global declaration to supply a member's ABI or defaults.
		_, globalCall := e.Function.(*parser.Identifier)
		var sourceFunction *parser.MethodStatement
		if globalCall {
			sourceFunction, _ = l.resolveFunction(calleeName)
		}
		_, local := l.varLocals[cleanVarName(calleeName)]
		builtinCandidate := globalCall && sourceFunction == nil && !local
		// strtotime can return a mixed value. The native date owners take an
		// integer timestamp, so preserve the value rather than the box address.
		if builtinCandidate && (calleeName == "date" || calleeName == "gmdate") && len(args) == 2 {
			args[1] = l.unboxIfMixed(args[1])
		}
		if builtinCandidate && len(args) == 1 && args[0].Type().Kind == TypeKindDecimal {
			switch calleeName {
			case "strval", "to_string":
				return l.emitDecimalCall("format", TypeString, args[0]), nil
			case "is_decimal", "is_numeric":
				return NewConstBool(true), nil
			case "is_float", "is_double", "is_integer", "is_int", "is_string":
				return NewConstBool(false), nil
			case "boolval":
				return l.emitDecimalCall("truthy", TypeBool, args[0]), nil
			case "intval":
				return l.emitDecimalCall("to_int", TypeI64, args[0]), nil
			case "floatval", "doubleval":
				return l.emitDecimalCall("to_float_bits", TypeF64, args[0]), nil
			}
		}
		if builtinCandidate && len(args) == 1 && (calleeName == "floatval" || calleeName == "doubleval") &&
			args[0].Type().Kind == TypeKindMixed {
			return l.convertMixedFloat(args[0]), nil
		}
		if builtinCandidate && len(args) == 1 && calleeName == "is_decimal" {
			return l.lowerIsDecimal(args[0]), nil
		}
		if builtinCandidate && len(args) == 1 && calleeName == "sum" {
			arrayType := args[0].Type()
			if arrayType.Kind == TypeKindArray && arrayType.Elem != nil {
				var helper string
				resultType := TypeMixed
				switch {
				case arrayType.Elem.IsInteger():
					helper, resultType = "__joss_sum_int", TypeI64
				case arrayType.Elem.Kind == TypeKindF64:
					helper = "__joss_sum_float"
				case arrayType.Elem.Kind == TypeKindDecimal:
					helper = "__joss_sum_decimal"
				}
				if helper != "" {
					result := l.currentFn.NewTemp(resultType, "sum")
					l.currBlock.AddInstruction(&CallInst{Dest: result, Callee: helper, Args: args})
					return result, nil
				}
			}
		}
		if builtinCandidate && len(args) == 1 && calleeName == "boolval" {
			return l.ensureBoolCond(args[0]), nil
		}

		// Auto-fill default arguments when fewer arguments were provided than callee declared
		if resolvedMethodStmt != nil {
			expectedParams := resolvedMethodStmt.Parameters
			startIdx := len(args)
			if receiverObj != nil && !resolvedMethodStmt.IsStatic {
				startIdx = len(args) - 1
			}
			for pIdx := startIdx; pIdx < len(expectedParams); pIdx++ {
				param := expectedParams[pIdx]
				if param.DefaultValue != nil {
					defVal, err := l.lowerExpression(param.DefaultValue)
					if err == nil && defVal != nil {
						args = append(args, defVal)
						continue
					}
				}
				args = append(args, NewConstNull(PtrType(TypeVoid)))
			}
		} else if fnStmt := sourceFunction; fnStmt != nil {
			for pIdx := len(args); pIdx < len(fnStmt.Parameters); pIdx++ {
				param := fnStmt.Parameters[pIdx]
				if param.DefaultValue != nil {
					defVal, err := l.lowerExpression(param.DefaultValue)
					if err == nil && defVal != nil {
						args = append(args, defVal)
						continue
					}
				}
				args = append(args, NewConstNull(PtrType(TypeVoid)))
			}
		}
		// GranDB::select accepts both strings and arrays for interpreter
		// semantics. At statically typed call sites, lower directly to the
		// corresponding Pure Joss helper so native modes do not need a runtime
		// mixed-value type tag just to choose between those two forms.
		if calleeName == "GranDB_select" && len(args) > 1 {
			switch args[1].Type().Kind {
			case TypeKindString:
				calleeName = "GranDB_selectString"
			case TypeKindArray:
				calleeName = "GranDB_selectArray"
			}
		}

		if (calleeName == "GranDB_table" || calleeName == "table") && len(args) == 2 {
			calleeName = "GranDB_table"
			args = []Value{args[1]}
		}
		if calleeName == "View_render" {
			calleeName = "view"
		}
		if (calleeName == "env" || calleeName == "request" || calleeName == "Request_input" || calleeName == "Session_get" || calleeName == "gmdate" || calleeName == "date") && len(args) == 1 {
			if calleeName == "env" {
				args = append(args, NewConstString(""))
			} else if calleeName == "Session_get" || calleeName == "Request_input" || calleeName == "request" {
				args = append(args, NewConstNull(PtrType(TypeVoid)))
			} else {
				args = append(args, NewConstInt(0, TypeI64))
			}
		} else if calleeName == "response" {
			if len(args) == 1 {
				args = append(args, NewConstInt(200, TypeI64), NewConstString(""))
			} else if len(args) == 2 {
				args = append(args, NewConstString(""))
			}
		}

		// Determinar tipo de retorno usando AnalysisFacts o resolución de método en jerarquía
		retType := TypeI64
		var isBuiltin, isHost, isPrimitive, directlyResolved, knownReturn bool
		var targetID string

		if l.prep != nil && l.prep.Facts != nil {
			if resolved, ok := l.prep.Facts.ResolvedCalls[e]; ok {
				retType = l.mapTypeSystemType(resolved.ReturnType)
				knownReturn = resolved.ReturnType.Kind != typesystem.Unknown
				targetID = resolved.TargetID
				directlyResolved = resolved.Kind != analyzer.CallKindClosure
				if resolved.Kind == analyzer.CallKindBuiltin {
					isBuiltin = true
				} else if resolved.Kind == analyzer.CallKindPrimitive {
					isPrimitive = true
				} else if resolved.Kind == analyzer.CallKindNativeStatic {
					isHost = true
				}
			}
		}
		// A nominal receiver recovered at await may have no member call fact:
		// the public await signature is mixed. Use the same native method table
		// as the analyzer so the Joss host-service owner remains reachable.
		if !directlyResolved && resolvedMethodStmt == nil && receiverObj != nil && l.prep != nil {
			recv := receiverObj.Type()
			if member, ok := e.Function.(*parser.MemberExpression); ok && member.Property != nil &&
				recv.Kind == TypeKindPtr && recv.Elem != nil && recv.Elem.Kind == TypeKindStruct {
				className, method := recv.Elem.Name, member.Property.Value
				if signature, found := l.prep.Environment.Classes[className].Methods[method]; found && signature.File == "" {
					isHost, directlyResolved = true, true
					targetID = className + "::" + method
					retType = l.mapTypeSystemType(signature.ReturnType)
				}
			}
		}
		// Keep numeric conversion built-ins typed even for standalone AOT probes.
		if builtinCandidate && calleeName == "decimal" {
			if len(args) == 0 {
				return l.promoteDecimal(NewConstInt(0, TypeI64)), nil
			}
			value := args[0]
			switch value.Type().Kind {
			case TypeKindDecimal:
				return value, nil
			case TypeKindString:
				return l.emitDecimalCall("parse", TypeDecimal, value), nil
			case TypeKindF64:
				bits := l.currentFn.NewTemp(TypeI64, "float_bits")
				l.currBlock.AddInstruction(&MoveInst{Dest: bits, Src: value})
				return l.emitDecimalCall("from_float_bits", TypeDecimal, bits), nil
			case TypeKindBool:
				return l.emitDecimalCall("from_bool", TypeDecimal, value), nil
			case TypeKindMixed:
				return l.convertMixedDecimal(value), nil
			default:
				if _, isNull := value.(*ConstNull); isNull {
					return l.promoteDecimal(NewConstInt(0, TypeI64)), nil
				}
				if value.Type().IsInteger() {
					return l.promoteDecimal(value), nil
				}
				return nil, fmt.Errorf("decimal conversion from %s is not implemented", value.Type())
			}
		} else if builtinCandidate && (calleeName == "floatval" || calleeName == "doubleval") {
			retType = TypeF64
			isBuiltin = true
			targetID = calleeName
		}
		if !directlyResolved && !isBuiltin && !isHost && !isPrimitive && (retType.Kind == TypeKindI64 || retType.Kind == TypeKindMixed) {
			if ident, ok := e.Function.(*parser.Identifier); ok {
				if ptr, ok := l.varLocals[cleanVarName(ident.Value)]; ok {
					elemT := ptr.Type().ElemType()
					if elemT.Kind == TypeKindFunc && elemT.Return != nil && elemT.Return.Kind != TypeKindUnknown {
						retType = *elemT.Return
					} else if l.prep != nil && l.prep.Facts != nil {
						if inferred, ok := l.prep.Facts.InferredTypes[e]; ok && inferred.Kind != typesystem.Unknown {
							retType = l.mapTypeSystemType(inferred)
						} else if elemT.Kind == TypeKindMixed {
							retType = TypeMixed
						}
					} else if elemT.Kind == TypeKindMixed {
						retType = TypeMixed
					}
				}
			}
		}
		source := resolvedMethodStmt
		if source == nil {
			source = sourceFunction
		}
		if source != nil && !isBuiltin && !isHost && !isPrimitive && (!knownReturn || l.generatorBody(source.Body)) {
			retType = l.inferMethodReturnType(source)
		}
		if requestSession {
			isHost = true
			isBuiltin = false
			isPrimitive = false
			targetID = "Session::" + strings.TrimPrefix(calleeName, "Session_")
		}

		if member, ok := e.Function.(*parser.MemberExpression); ok && member.Property != nil && receiverObj != nil && len(e.Arguments) == 0 {
			mName := member.Property.Value
			if (mName == "wait" || mName == "cancel") && receiverObj.Type().Kind == TypeKindPtr && receiverObj.Type().Elem != nil {
				futureType, knownFuture := l.futureReceivers[receiverObj.Type().Elem]
				if receiverObj.Type().Elem.Name == "Future" || knownFuture {
					if mName == "wait" {
						candidate := receiverObj
						waitRetType := TypeMixed
						if knownFuture {
							waitRetType = futureType
						} else {
							checked := l.currentFn.NewTemp(PtrType(StructType("Future", nil)), "checked_future")
							l.currBlock.AddInstruction(&CallRuntimeInst{Dest: checked, Func: "fn___joss_future_checked", Args: []Value{l.boxIfMixed(candidate, TypeMixed)}})
							candidate = checked
						}
						dest := l.currentFn.NewTemp(waitRetType, "call_ret")
						l.currBlock.AddInstruction(&CallBuiltinInst{Dest: dest, BuiltinID: "await", Args: []Value{candidate}})
						return dest, nil
					}
					l.currBlock.AddInstruction(&CallBuiltinInst{BuiltinID: "cancel", Args: []Value{receiverObj}})
					return NewConstInt(0, TypeVoid), nil
				}
			}
		}

		isBlueprintCall := false
		if member, ok := e.Function.(*parser.MemberExpression); ok && member.Property != nil && receiverObj != nil {
			mName := member.Property.Value
			if isBlueprintMethod(mName) {
				recvT := receiverObj.Type()
				isBPStatic := recvT.Kind == TypeKindPtr && recvT.Elem != nil && recvT.Elem.Name == "Blueprint"
				isDynamicBP := (recvT.Kind == TypeKindMixed || recvT.Kind == TypeKindI64 ||
					(recvT.Kind == TypeKindPtr && recvT.Elem != nil && recvT.Elem.Kind == TypeKindVoid)) &&
					calleeName == mName && l.prog.Functions[calleeName] == nil
				if isBPStatic || isDynamicBP {
					isBlueprintCall = true
					isHost = true
					isBuiltin = false
					isPrimitive = false
					targetID = "Blueprint::" + mName
					calleeName = "Blueprint_" + mName
					retType = PtrType(StructType("Blueprint", nil))
					switch mName {
					case "id":
						if len(args) == 1 {
							args = append(args, NewConstString("id"))
						}
					case "string", "char":
						if len(args) == 2 {
							args = append(args, NewConstInt(255, TypeI64))
						}
					case "decimal":
						if len(args) == 2 {
							args = append(args, NewConstInt(10, TypeI64), NewConstInt(2, TypeI64))
						} else if len(args) == 3 {
							args = append(args, NewConstInt(2, TypeI64))
						}
					case "index", "uniqueIndex", "foreign":
						if len(args) == 1 {
							args = append(args, NewConstInt(0, TypeI64), NewConstString(""))
						} else if len(args) == 2 {
							args = append(args, NewConstString(""))
						}
					case "dropIndex", "dropForeign":
						if len(args) == 1 {
							args = append(args, NewConstString(""))
						}
					case "unique":
						if len(args) == 1 {
							args = append(args, NewConstInt(0, TypeI64))
						}
					case "default":
						if len(args) >= 2 {
							args[1] = l.boxIfMixed(args[1], TypeMixed)
						}
					}
				}
			}
		}

		// A WebSocket is the public facade of the per-connection Joss owner.
		// Static services (publish, subscriberCount) keep their normal binding.
		if receiverObj != nil && len(args) > 0 && args[0] == receiverObj {
			receiverType := receiverObj.Type()
			typed := receiverType.Kind == TypeKindPtr && receiverType.Elem != nil && receiverType.Elem.Name == "WebSocket"
			if typed || receiverType.Kind == TypeKindMixed {
				method := strings.TrimPrefix(calleeName, "WebSocket_")
				target := ""
				switch method {
				case "onMessage":
					target = "joss_ws_obj_on_message"
				case "onClose":
					target = "joss_ws_obj_on_close"
				case "subscribe":
					target = "joss_ws_obj_subscribe"
				case "unsubscribe":
					target = "joss_ws_obj_unsubscribe"
				case "send":
					target = "joss_ws_obj_send"
				case "close":
					target = "joss_ws_obj_close"
				}
				if target != "" {
					owner := l.currentFn.NewTemp(PtrType(StructType("JossWsConnection", nil)), "ws_owner")
					l.currBlock.AddInstruction(&CastInst{Dest: owner, Val: receiverObj, TargetType: owner.Type()})
					args[0] = owner
					call := &CallInst{Callee: target, Args: args}
					if method == "send" || method == "subscribe" || method == "unsubscribe" {
						call.Dest = l.currentFn.NewTemp(TypeBool, "ws_ok")
					}
					l.currBlock.AddInstruction(call)
					if call.Dest == nil {
						return nil, nil
					}
					return call.Dest, nil
				}
			}
		}

		// Plugin bodies can arrive without call facts. Only route unbound
		// global calls to the standard owners, preserving user declarations.
		if builtinCandidate && !directlyResolved && l.prep != nil {
			_, declared := l.prep.Environment.Functions[calleeName]
			signature, builtin := l.prep.Builtins()[calleeName]
			if builtin && !declared {
				isBuiltin = true
				targetID = calleeName
				if signature.ReturnType.Kind != typesystem.Unknown {
					retType = l.mapTypeSystemType(signature.ReturnType)
				}
			}
		}
		if isBuiltin {
			var owner string
			resultType := TypeString
			switch calleeName {
			case "rand":
				owner, resultType = "__joss_builtin_rand", TypeI64
				if len(args) < 2 {
					args = []Value{NewConstInt(0, TypeI64), NewConstInt(2147483647, TypeI64)}
				} else {
					args = []Value{l.unboxIfTyped(args[0], TypeI64), l.unboxIfTyped(args[1], TypeI64)}
				}
			case "abs", "min", "max", "round", "floor", "ceil":
				return l.lowerScalarMath(calleeName, args)
			case "env":
				if len(args) != 2 {
					return nil, fmt.Errorf("env requires a key and optional default")
				}
				owner = "__joss_builtin_env"
				args[1] = l.boxIfMixed(args[1], TypeMixed)
			case "__joss_string_size":
				if len(args) != 1 {
					return nil, fmt.Errorf("%s requires one string", calleeName)
				}
				owner, resultType = "__joss_view_size", TypeI64
			case "__joss_view_load", "__joss_view_copy":
				if calleeName == "__joss_view_load" {
					if len(args) != 2 {
						return nil, fmt.Errorf("%s requires owner and offset", calleeName)
					}
					owner, resultType = "__joss_checked_view_load", TypeI64
				} else {
					if len(args) != 3 {
						return nil, fmt.Errorf("%s requires owner, offset and length", calleeName)
					}
					owner = "__joss_checked_view_copy"
				}
				for i := 1; i < len(args); i++ {
					args[i] = l.unboxIfTyped(args[i], TypeI64)
				}
			case "urldecode", "rawurldecode", "urlencode", "rawurlencode", "base64_encode":
				if len(args) != 1 {
					return nil, fmt.Errorf("%s requires one argument", calleeName)
				}
				owner = "__joss_builtin_" + calleeName
			case "strpos":
				if len(args) != 2 {
					return nil, fmt.Errorf("strpos requires a haystack and a needle")
				}
				owner, resultType = "__joss_utf8_strpos", TypeMixed
			case "strtolower":
				if len(args) != 1 {
					return nil, fmt.Errorf("strtolower requires one argument")
				}
				owner = "__joss_utf8_lower"
			case "strtoupper":
				if len(args) != 1 {
					return nil, fmt.Errorf("strtoupper requires one argument")
				}
				owner = "__joss_utf8_upper"
			case "strlen":
				if len(args) != 1 {
					return nil, fmt.Errorf("strlen requires one argument")
				}
				owner, resultType = "__joss_utf8_length", TypeI64
			case "substr":
				if len(args) != 2 && len(args) != 3 {
					return nil, fmt.Errorf("substr requires a string, a start and an optional length")
				}
				owner = "__joss_utf8_suffix"
				if len(args) == 3 {
					owner = "__joss_utf8_substr"
				}
				for index := 1; index < len(args); index++ {
					args[index] = l.unboxIfTyped(args[index], TypeI64)
				}
			case "chr":
				if len(args) != 1 {
					return nil, fmt.Errorf("chr requires one argument")
				}
				args[0] = l.unboxIfTyped(args[0], TypeI64)
				owner = "__joss_builtin_chr"
			}
			if owner != "" {
				result := l.currentFn.NewTemp(resultType, calleeName)
				l.currBlock.AddInstruction(&CallInst{Dest: result, Callee: owner, Args: args})
				return result, nil
			}
		}
		if isBuiltin && calleeName == "__joss_string_byte_at" {
			if len(args) != 2 {
				return nil, fmt.Errorf("%s requires a byte source and an index", calleeName)
			}
			// Use a direct dependency even in methods discovered after the
			// initial host-service pass. Dead-code pruning follows this edge.
			result := l.currentFn.NewTemp(TypeI64, "view_byte")
			l.currBlock.AddInstruction(&CallInst{Dest: result, Callee: "__joss_view_byte", Args: []Value{args[0], l.unboxIfTyped(args[1], TypeI64)}})
			return result, nil
		}
		if !isBlueprintCall && (source == nil || isBuiltin || isHost || isPrimitive) {
			if calleeName == "__joss_dev_view_chunk" && len(args) == 2 {
				retTmp := l.currentFn.NewTemp(TypeString, "view_chunk")
				l.currBlock.AddInstruction(&CallInst{
					Dest:   retTmp,
					Callee: "__joss_dev_view_chunk",
					Args:   args,
				})
				return retTmp, nil
			}
			if calleeName == "html_escape" && len(args) > 0 &&
				(args[0].Type().IsInteger() || args[0].Type().IsFloat() || args[0].Type().Kind == TypeKindBool) {
				convArg := l.currentFn.NewTemp(TypeString, "hesc_str")
				l.currBlock.AddInstruction(&CallRuntimeInst{
					Dest: convArg,
					Func: stringFormatter(args[0].Type()),
					Args: []Value{args[0]},
				})
				args[0] = convArg
			}
			switch calleeName {
			case "view", "SEO_render", "html_escape", "csrf_field", "Markdown_readFile", "Markdown_toHtml", "Str_trim", "__joss_byte_string", "toSql", "GranDB_toSql", "json", "response", "redirect", "with", "withCookie", "WebResponse_with", "WebResponse_withCookie", "substr", "str_replace", "strtolower", "strtoupper", "trim", "ltrim", "rtrim", "implode", "sprintf", "date", "now", "ucfirst", "ucwords", "urlencode", "urldecode", "base64_encode", "base64_decode", "strval", "to_string":
				retType = TypeString
			case "explode":
				retType = ArrayType(TypeString)
			case "__joss_file_get_bytes", "__joss_timezone_data":
				retType = ArrayType(TypeI64)
			case "floatval", "microtime":
				retType = TypeF64
			case "decimal":
				retType = TypeDecimal
			case "async":
				retType = PtrType(StructType("Future", nil))
				if l.futureReceivers == nil {
					l.futureReceivers = make(map[*Type]Type)
				}
				l.futureReceivers[retType.Elem] = TypeMixed
				// Each async expression has its own nominal type node. Copies
				// and closure captures share it without changing the Future ABI.
				if builtinCandidate && len(e.Arguments) == 1 && l.prep != nil && l.prep.Facts != nil {
					sig := l.prep.Facts.InferredTypes[e.Arguments[0]]
					if sig.Kind == typesystem.Callable && sig.Element != nil && sig.Element.Kind == typesystem.Class {
						l.futureReceivers[retType.Elem] = l.mapTypeSystemType(*sig.Element)
					}
				}
			case "await":
				retType = TypeMixed
				if builtinCandidate && len(args) == 1 && args[0].Type().Kind == TypeKindPtr {
					if receiver, ok := l.futureReceivers[args[0].Type().Elem]; ok {
						retType = receiver
					}
				}
			case "file_get_contents":
				retType = TypeMixed
			case "cancel", "check_cancellation":
				retType = TypeVoid
			case "strpos":
				retType = TypeMixed
			case "array_push", "append":
				if len(args) > 0 {
					retType = args[0].Type()
				}
			case "intval", "strlen", "len", "count":
				retType = TypeI64
			case "boolval", "str_contains", "contains":
				retType = TypeBool
			case "array_pop":
				if len(args) > 0 && args[0].Type().Kind == TypeKindArray && args[0].Type().Elem != nil {
					retType = *args[0].Type().Elem
				} else {
					retType = TypeI64
				}
			case "GranDB_table", "GranDB_setTable", "GranDB_where", "GranDB_orWhere", "GranDB_whereIn", "GranDB_orderBy", "GranDB_orderByDesc", "orderByDesc", "GranDB_whereLike", "whereLike", "GranDB_orWhereLike", "orWhereLike", "GranDB_limit", "GranDB_offset", "GranDB_select", "GranDB_selectString", "GranDB_selectArray", "GranDB_join", "GranDB_leftJoin":
				retType = PtrType(StructType("GranDB", nil))
			case "GranDB_first", "GranDB_find", "GranDB_paginate", "paginate":
				retType = PtrType(StructType("map", nil))
			case "GranDB_get":
				retType = ArrayType(PtrType(StructType("map", nil)))
			}
		}

		if ext, ok := l.externDecls[calleeName]; ok && !isBuiltin {
			retType = ext.RetType
		}
		// Internal bit operations use the same integer IR as ordinary expressions.
		if isBuiltin && builtinCandidate {
			var op Opcode
			switch calleeName {
			case "__joss_bit_and":
				op = OpAnd
			case "__joss_bit_or":
				op = OpOr
			case "__joss_bit_xor":
				op = OpXor
			}
			if op != "" {
				if len(args) != 2 {
					return nil, fmt.Errorf("%s requires two operands", calleeName)
				}
				left, right := l.unboxIfMixed(args[0]), l.unboxIfMixed(args[1])
				result := l.currentFn.NewTemp(TypeI64, "bits")
				l.currBlock.AddInstruction(&BinaryInst{Dest: result, Op: op, Left: left, Right: right})
				return result, nil
			}
		}
		// Keep the ratio calculation (including precision checks) intact.
		// A conversion of its result must also reject +2^63 on both CPUs.
		if builtinCandidate && calleeName == "intval" && len(args) == 1 && len(l.currBlock.Instructions) > 0 {
			if call, ok := l.currBlock.Instructions[len(l.currBlock.Instructions)-1].(*CallInst); ok && call.Callee == integerRatio && call.Dest == args[0] {
				dest := l.currentFn.NewTemp(TypeI64, "truncated_ratio")
				l.currBlock.AddInstruction(&CallInst{Dest: dest, Callee: truncateRatio, Args: args})
				return dest, nil
			}
		}
		// intval(int) is an identity conversion. Keeping it in IR as a runtime
		// call is unsafe for large untagged integers because the legacy C ABI
		// cannot distinguish them from raw pointers. Typed values need no cast.
		if builtinCandidate && calleeName == "intval" && len(args) == 1 && args[0].Type().IsInteger() {
			return args[0], nil
		}
		if builtinCandidate && (calleeName == "strval" || calleeName == "to_string") && len(args) == 1 && stringFormatter(args[0].Type()) != "to_string" {
			formatter := stringFormatter(args[0].Type())
			strDest := l.currentFn.NewTemp(TypeString, "number_str")
			l.currBlock.AddInstruction(&CallRuntimeInst{
				Dest: strDest,
				Func: formatter,
				Args: []Value{args[0]},
			})
			return strDest, nil
		}
		var dest *TempValue
		if retType.Kind != TypeKindVoid {
			dest = l.currentFn.NewTemp(retType, "call_ret")
		}

		if calleeName == "await" && (isBuiltin || (builtinCandidate && l.prog.Functions[calleeName] == nil)) {
			// Only an unmodified async binding has a proven Future identity.
			// A mixed scalar must retain its box until the heap lookup.
			if len(args) != 1 {
				return NewConstNull(TypeMixed), nil
			}
			candidate := args[0]
			if _, known := l.futureReceivers[candidate.Type().Elem]; !known || candidate.Type().Kind != TypeKindPtr {
				checked := l.currentFn.NewTemp(PtrType(StructType("Future", nil)), "checked_future")
				l.currBlock.AddInstruction(&CallRuntimeInst{Dest: checked, Func: "fn___joss_future_checked", Args: []Value{l.boxIfMixed(candidate, TypeMixed)}})
				candidate = checked
			}
			l.currBlock.AddInstruction(&CallBuiltinInst{Dest: dest, BuiltinID: calleeName, Args: []Value{candidate}})
			return dest, nil
		}
		if isBuiltin {
			unboxedArgs := make([]Value, len(args))
			for idx, a := range args {
				if calleeName == "floatval" || calleeName == "boolval" || calleeName == "chr" ||
					calleeName == "__joss_bit_and" || calleeName == "__joss_bit_or" || calleeName == "__joss_bit_xor" ||
					(idx > 0 && (calleeName == "substr" || calleeName == "array_slice")) {
					unboxedArgs[idx] = l.unboxIfMixed(a)
				} else if idx == 0 && needsTaggedOperand(calleeName) {
					unboxedArgs[idx] = l.boxIfMixed(a, TypeMixed)
				} else {
					unboxedArgs[idx] = a
				}
			}
			if (calleeName == "array_push" || calleeName == "append") && len(unboxedArgs) >= 2 &&
				unboxedArgs[0].Type().Kind == TypeKindArray && unboxedArgs[0].Type().Elem != nil {
				if unboxedArgs[0].Type().Elem.Kind == TypeKindMixed {
					unboxedArgs[1] = l.boxIfMixed(unboxedArgs[1], TypeMixed)
				} else {
					unboxedArgs[1] = l.unboxIfTyped(unboxedArgs[1], *unboxedArgs[0].Type().Elem)
				}
			}
			emittedJsonDecode := false
			if calleeName == "json_decode" {
				if fnStmt, ok := l.resolveFunction("__joss_host_JSON_decode"); ok && fnStmt != nil {
					l.currBlock.AddInstruction(&CallInst{
						Dest:   dest,
						Callee: "__joss_host_JSON_decode",
						Args:   unboxedArgs,
					})
					emittedJsonDecode = true
				}
			} else if calleeName == "hive_read_box" {
				if fnStmt, ok := l.resolveFunction("__joss_builtin_hive_read_box"); ok && fnStmt != nil {
					l.currBlock.AddInstruction(&CallInst{
						Dest:   dest,
						Callee: "__joss_builtin_hive_read_box",
						Args:   unboxedArgs,
					})
					emittedJsonDecode = true
				}
			}
			if !emittedJsonDecode {
				l.currBlock.AddInstruction(&CallBuiltinInst{
					Dest:      dest,
					BuiltinID: calleeName,
					Args:      unboxedArgs,
				})
				if len(goMovedSlots) > 0 && calleeName == "async" {
					l.disarmMovedSlots(goMovedSlots)
				}
			}
		} else if isPrimitive {
			parts := strings.Split(targetID, "::")
			typeKind := ""
			methodName := ""
			if len(parts) >= 3 {
				typeKind = parts[1]
				methodName = parts[2]
			} else if len(parts) == 2 {
				typeKind = parts[0]
				methodName = parts[1]
			}
			if strings.HasPrefix(strings.ToLower(typeKind), "array") && methodName == "push" {
				// Pack the already evaluated arguments once. The Joss method owns
				// copy semantics and is shared by all target ABIs.
				if len(args) == 0 || args[0] != receiverObj || retType.Kind != TypeKindArray || retType.Elem == nil {
					return nil, fmt.Errorf("lowerer: invalid array push receiver or result")
				}
				elem := *retType.Elem
				values := make([]Value, len(args)-1)
				for j, v := range args[1:] {
					if elem.Kind == TypeKindMixed || elem.Kind == TypeKindDecimal {
						values[j] = l.boxIfMixed(v, elem)
					} else {
						values[j] = l.unboxIfTyped(v, elem)
					}
				}
				suffix := l.currentFn.NewTemp(retType, "push_values")
				l.currBlock.AddInstruction(&NewArrayInst{Dest: suffix, ElemType: elem, Elements: values})
				l.currBlock.AddInstruction(&CallInst{Dest: dest, Callee: "__joss_array_pushed", Args: []Value{receiverObj, suffix}})
				return dest, nil
			}
			if strings.HasPrefix(strings.ToLower(typeKind), "string") && methodName == "length" {
				l.currBlock.AddInstruction(&CallInst{Dest: dest, Callee: "__joss_utf8_length", Args: []Value{receiverObj}})
				return dest, nil
			}
			if len(args) == 0 || args[0] != receiverObj {
				return nil, fmt.Errorf("lowerer: missing primitive receiver for %s", methodName)
			}
			unboxedArgs := make([]Value, len(args))
			for idx, a := range args {
				unboxedArgs[idx] = l.unboxIfMixed(a)
			}
			call := &CallPrimitiveMethodInst{Dest: dest, TypeKind: typeKind, MethodName: methodName, Recv: unboxedArgs[0], Args: unboxedArgs[1:]}
			if builtin := call.CollectionBuiltin(); builtin != nil {
				l.currBlock.AddInstruction(builtin)
			} else {
				l.currBlock.AddInstruction(call)
			}
		} else if isHost {
			parts := strings.Split(targetID, "::")
			className := ""
			methodName := ""
			if len(parts) >= 2 {
				className = parts[len(parts)-2]
				methodName = parts[len(parts)-1]
			} else {
				className = targetID
			}
			if owner := standardOwnerClass(className); owner != className {
				if owner == "JossBuffer" && (methodName == "new" || methodName == "Init") {
					var capacity Value = NewConstInt(64, TypeI64)
					if len(e.Arguments) != 0 {
						capacity = l.unboxIfTyped(args[len(args)-1], TypeI64)
					}
					obj := l.currentFn.NewTemp(PtrType(StructType(owner, nil)), "buffer")
					l.currBlock.AddInstruction(&NewObjectInst{Dest: obj, ClassName: owner})
					l.currBlock.AddInstruction(&CallInst{Callee: owner + "_Init", Args: []Value{obj, capacity}})
					return obj, nil
				}
				l.currBlock.AddInstruction(&CallInst{Dest: dest, Callee: owner + "_" + methodName, Args: args})
				if dest == nil {
					return NewConstInt(0, TypeVoid), nil
				}
				return dest, nil
			}
			hostArgs := args
			hostRecv := receiverObj
			if receiverObj != nil && len(hostArgs) > 0 && hostArgs[0] == receiverObj {
				switch className {
				case "Request", "Session", "SEO", "Cache", "Config", "Log", "Cookie", "Hash", "JWT", "Auth", "Schema", "Memory":
					hostArgs = hostArgs[1:]
					hostRecv = nil
				}
			}
			if hostFn := l.prog.Functions["__joss_host_"+className+"_"+methodName]; hostFn != nil && len(hostFn.Params) > 0 {
				paramOffset := 0
				if className == "Session" && len(hostFn.Params) > len(hostArgs) {
					paramOffset = 1
				}
				boxedArgs := make([]Value, len(hostArgs))
				for idx, a := range hostArgs {
					if idx+paramOffset < len(hostFn.Params) {
						pType := hostFn.Params[idx+paramOffset].Type()
						boxedArgs[idx] = l.unboxIfTyped(l.boxIfMixed(a, pType), pType)
					} else {
						boxedArgs[idx] = a
					}
				}
				hostArgs = boxedArgs
			}
			l.currBlock.AddInstruction(&CallHostServiceInst{
				Dest:       dest,
				ClassName:  className,
				MethodName: methodName,
				Recv:       hostRecv,
				Args:       hostArgs,
			})
		} else {
			if builtinCandidate && l.prog.Functions[calleeName] == nil && (calleeName == "cancel" || calleeName == "check_cancellation") {
				want := 0
				if calleeName == "cancel" {
					want = 1
				}
				if len(args) != want {
					return nil, fmt.Errorf("%s expects %d arguments, got %d", calleeName, want, len(args))
				}
				if want == 1 {
					args[0] = l.boxIfMixed(args[0], TypeMixed)
				}
				l.currBlock.AddInstruction(&CallBuiltinInst{BuiltinID: calleeName, Args: args})
			} else if builtinCandidate && l.prog.Functions[calleeName] == nil && (calleeName == "strlen" || calleeName == "count" || calleeName == "len" || calleeName == "array_push" || calleeName == "append" || calleeName == "to_string" ||
				calleeName == "intval" || calleeName == "floatval" || calleeName == "boolval" || calleeName == "array_pop" ||
				calleeName == "microtime" || calleeName == "array_fill" || calleeName == "file_get_contents" || calleeName == "explode" || calleeName == "async" ||
				calleeName == "str_contains" || calleeName == "contains" || calleeName == "map_delete") {
				unboxedArgs := make([]Value, len(args))
				for idx, a := range args {
					if idx > 0 && (calleeName == "array_push" || calleeName == "append") {
						unboxedArgs[idx] = a
					} else {
						unboxedArgs[idx] = l.unboxIfMixed(a)
					}
				}
				l.currBlock.AddInstruction(&CallBuiltinInst{
					Dest:      dest,
					BuiltinID: calleeName,
					Args:      unboxedArgs,
				})
			} else if ext, ok := l.externDecls[calleeName]; ok {
				externArgs := make([]Value, len(args))
				for idx, a := range args {
					if idx < len(ext.ArgTypes) && ext.ArgTypes[idx].Kind == TypeKindMixed {
						externArgs[idx] = l.boxIfMixed(a, TypeMixed)
					} else {
						externArgs[idx] = l.unboxIfMixed(a)
					}
				}
				l.currBlock.AddInstruction(&ExternCallInst{
					Dest:        dest,
					Symbol:      ext.Symbol,
					LibraryPath: ext.LibraryPath,
					CallingConv: ext.CallingConv,
					Args:        externArgs,
					RetType:     ext.RetType,
					ArgTypes:    ext.ArgTypes,
				})
			} else {
				if ptr, ok := l.varLocals[cleanVarName(calleeName)]; ok && globalCall && sourceFunction == nil && !directlyResolved {
					closureVal := l.currentFn.NewTemp(ptr.Type().ElemType(), cleanVarName(calleeName)+"_val")
					l.currBlock.AddInstruction(&LoadInst{Dest: closureVal, Ptr: ptr})
					l.currBlock.AddInstruction(&CallIndirectInst{
						Dest:      dest,
						CalleeVal: closureVal,
						Args:      args,
					})
				} else {
					if receiverObj != nil && (resolvedMethodStmt == nil || !resolvedMethodStmt.IsStatic) {
						if member, ok := e.Function.(*parser.MemberExpression); ok && member.Property != nil &&
							receiverObj.Type().Kind == TypeKindPtr && receiverObj.Type().Elem != nil &&
							receiverObj.Type().Elem.Name != "" && receiverObj.Type().Elem.Name != "map" {
							staticCls := receiverObj.Type().Elem.Name
							mName := member.Property.Value
							if overrides := l.collectVirtualOverrides(staticCls, mName, calleeName); len(overrides) > 0 {
								paramTypes := make([]Type, 0, len(args))
								if resolvedMethodStmt != nil {
									for _, p := range resolvedMethodStmt.Parameters {
										if p != nil {
											paramTypes = append(paramTypes, parameterABI(p, l.mapType(p.Type.Literal)))
										}
									}
								}
								for idx := 1 + len(paramTypes); idx < len(args); idx++ {
									paramTypes = append(paramTypes, args[idx].Type())
								}
								calleeName = l.ensureVirtualDispatchHelper(staticCls, mName, retType, paramTypes, overrides)
							}
						}
					}
					callArgs := args
					if targetFn := l.prog.Functions[calleeName]; targetFn != nil && len(targetFn.Params) > 0 {
						callArgs = make([]Value, len(args))
						for idx, a := range args {
							if idx < len(targetFn.Params) {
								pType := targetFn.Params[idx].Type()
								callArgs[idx] = l.unboxIfTyped(l.boxIfMixed(a, pType), pType)
							} else {
								callArgs[idx] = a
							}
						}
					} else {
						var expectedParams []*parser.Parameter
						paramOffset := 0
						if resolvedMethodStmt != nil {
							expectedParams = resolvedMethodStmt.Parameters
							if receiverObj != nil && !resolvedMethodStmt.IsStatic {
								paramOffset = 1
							}
						} else if sourceFunction != nil {
							expectedParams = sourceFunction.Parameters
						}
						if len(expectedParams) > 0 {
							callArgs = make([]Value, len(args))
							for idx, a := range args {
								pIdx := idx - paramOffset
								if pIdx >= 0 && pIdx < len(expectedParams) && expectedParams[pIdx] != nil && expectedParams[pIdx].Type.Literal != "" {
									pType := parameterABI(expectedParams[pIdx], l.mapType(expectedParams[pIdx].Type.Literal))
									callArgs[idx] = l.unboxIfTyped(l.boxIfMixed(a, pType), pType)
								} else {
									callArgs[idx] = a
								}
							}
						} else if (calleeName == "with" || calleeName == "WebResponse_with") && len(args) >= 3 {
							callArgs = append([]Value(nil), args...)
							callArgs[2] = l.boxIfMixed(callArgs[2], TypeMixed)
						}
					}
					l.currBlock.AddInstruction(&CallInst{
						Dest:   dest,
						Callee: calleeName,
						Args:   callArgs,
					})
				}
			}
		}

		if dest != nil {
			return dest, nil
		}
		return NewConstInt(0, TypeVoid), nil

	case *parser.AssignExpression:
		val, err := l.lowerExpression(e.Value)
		if err != nil {
			return nil, err
		}
		if deref, ok := e.Left.(*parser.DerefExpression); ok {
			ptr, ptrErr := l.lowerExpression(deref.Target)
			if ptrErr != nil {
				return nil, ptrErr
			}
			elemT := TypeI64
			hasElem := ptr.Type().Kind == TypeKindPtr && ptr.Type().Elem != nil
			if hasElem {
				elemT = *ptr.Type().Elem
			}
			l.guardTypedPointer(ptr, elemT, deref.Token.Line)
			storeVal := val
			if hasElem {
				storeVal = l.boxIfMixed(storeVal, elemT)
				storeVal = l.unboxIfTyped(storeVal, elemT)
			}
			l.currBlock.AddInstruction(&StoreInst{Val: storeVal, Ptr: ptr})
			return val, nil
		} else if ident, ok := e.Left.(*parser.Identifier); ok {
			l.assignIdentifier(ident, val)
			return val, nil
		} else if member, ok := e.Left.(*parser.MemberExpression); ok {
			if member.Token.Type == parser.DOUBLE_COLON {
				if ident, isIdent := member.Left.(*parser.Identifier); isIdent {
					if global := l.ensureStaticPropertyGlobal(ident.Value, member.Property.Value); global != nil {
						val = l.unboxIfTyped(l.boxIfMixed(val, global.Type), global.Type)
						l.currBlock.AddInstruction(&GlobalStoreInst{GlobalName: global.Name, Val: val})
						return val, nil
					}
				}
			}
			objVal, err := l.lowerExpression(member.Left)
			if err != nil {
				return nil, err
			}
			if l.isModelType(objVal.Type()) {
				l.currBlock.AddInstruction(&CallInst{
					Dest:   nil,
					Callee: "fn_Model_setAttr",
					Args:   []Value{objVal, NewConstString(member.Property.Value), l.boxIfMixed(val, TypeMixed)},
				})
				return val, nil
			}
			if objVal.Type().Kind == TypeKindPtr && objVal.Type().Elem != nil {
				if propertyType, exists := l.lookupClassPropertyType(objVal.Type().Elem.Name, member.Property.Value); exists {
					val = l.unboxIfTyped(l.boxIfMixed(val, propertyType), propertyType)
				}
			}
			l.currBlock.AddInstruction(&StoreFieldInst{
				Val:       val,
				Obj:       objVal,
				FieldName: member.Property.Value,
			})
			return val, nil
		} else if idxExpr, ok := e.Left.(*parser.IndexExpression); ok {
			colVal, err := l.lowerExpression(idxExpr.Left)
			if err != nil {
				return nil, err
			}
			if l.prep != nil && l.prep.Facts != nil {
				container := l.prep.Facts.InferredTypes[idxExpr.Left]
				if container.Element != nil && container.Element.Kind == typesystem.Decimal {
					val = l.boxIfMixed(val, TypeDecimal)
				}
			}
			if idxExpr.Index == nil {
				pushVal := val
				if colVal.Type().Kind == TypeKindArray && colVal.Type().Elem != nil {
					if colVal.Type().Elem.Kind == TypeKindMixed {
						pushVal = l.boxIfMixed(val, TypeMixed)
					} else {
						pushVal = l.unboxIfTyped(val, *colVal.Type().Elem)
					}
				}
				l.currBlock.AddInstruction(&CallBuiltinInst{
					Dest:      nil,
					BuiltinID: "array_push",
					Args:      []Value{colVal, pushVal},
				})
				return val, nil
			}
			idxVal, err := l.lowerExpression(idxExpr.Index)
			if err != nil {
				return nil, err
			}
			isMapCol := colVal.Type().Kind == TypeKindPtr && colVal.Type().Elem != nil && colVal.Type().Elem.Name == "map"
			if idxVal.Type().Kind == TypeKindString || isMapCol {
				mapVal := l.boxIfMixed(val, TypeMixed)
				l.currBlock.AddInstruction(&MapSetInst{
					Val: mapVal,
					Map: colVal,
					Key: idxVal,
				})
			} else {
				idxVal = l.unboxIfMixed(idxVal)
				arrVal := val
				if colVal.Type().Kind == TypeKindArray && colVal.Type().Elem != nil {
					if colVal.Type().Elem.Kind == TypeKindMixed {
						arrVal = l.boxIfMixed(val, TypeMixed)
					} else {
						arrVal = l.unboxIfTyped(val, *colVal.Type().Elem)
					}
				}
				l.currBlock.AddInstruction(&ArraySetInst{
					Val:   arrVal,
					Array: colVal,
					Index: idxVal,
				})
			}
			return val, nil
		}
		return nil, fmt.Errorf("lowerer: asignación a destino no soportado %T", e.Left)

	default:
		return nil, &UnsupportedCapabilityError{
			Feature: describeUnsupportedExpression(expr),
		}
	}
}

func (l *Lowerer) closureCaptures(e *parser.FunctionLiteral, savedLocals map[string]Value, fields map[string]typesystem.Type) map[string]bool {
	// Only free identifiers need an environment slot. A declaration becomes
	// visible after its initializer, and only within its lexical block.
	capturedSet := make(map[string]bool)
	bound := make(map[string]bool)
	var walk func(parser.Node)
	scoped := func(body *parser.BlockStatement, names ...string) {
		if body == nil {
			return
		}
		outer := bound
		bound = maps.Clone(outer)
		for _, name := range names {
			bound[cleanVarName(name)] = true
		}
		for _, stmt := range body.Statements {
			walk(stmt)
		}
		bound = outer
	}
	declare := func(id *parser.Identifier, init parser.Expression) {
		walk(init)
		if id != nil {
			bound[cleanVarName(id.Value)] = true
		}
	}
	walk = func(node parser.Node) {
		switch n := node.(type) {
		case nil:
			return
		case *parser.FunctionLiteral:
			var names []string
			for _, p := range n.Parameters {
				if p != nil && p.Name != nil {
					names = append(names, p.Name.Value)
				}
			}
			scoped(n.Body, names...)
		case *parser.BlockStatement:
			scoped(n)
		case *parser.LetStatement:
			declare(n.Name, n.Value)
		case *parser.MultiLetStatement:
			for _, d := range n.Declarations {
				declare(d.Name, d.Value)
			}
		case *parser.ForeachStatement:
			walk(n.Iterable)
			scoped(n.Body, n.Key, n.Value)
		case *parser.TryCatchStatement:
			scoped(n.TryBlock)
			scoped(n.CatchBlock, n.CatchVar)
		case *parser.CallExpression:
			// Skip a resolved static target, but keep same-named arguments.
			fact, known := l.prep.ResolvedCall(n)
			_, named := n.Function.(*parser.Identifier)
			if !named || !known || (fact.Kind != analyzer.CallKindBuiltin && fact.Kind != analyzer.CallKindFunction && fact.Kind != analyzer.CallKindPrimitive) {
				walk(n.Function)
			}
			for _, arg := range n.Arguments {
				walk(arg)
			}
		case *parser.Identifier:
			name := cleanVarName(n.Value)
			if !bound[name] && savedLocals[name] != nil {
				capturedSet[name] = true
				if fields != nil && l.prep != nil && l.prep.Facts != nil {
					if t, ok := l.prep.Facts.InferredTypes[n]; ok {
						fields[captureField(name)] = t
					}
				}
			}
		default:
			parser.WalkBodyChildren(node, false, walk)
		}
	}
	walk(e)
	return capturedSet
}

func (l *Lowerer) lowerFunctionLiteral(e *parser.FunctionLiteral, resultABI Type, boxCaptureless bool) (Value, error) {
	return l.lowerClosureWithReceiver(e, resultABI, boxCaptureless, "")
}

func (l *Lowerer) lowerClosureWithReceiver(e *parser.FunctionLiteral, resultABI Type, boxCaptureless bool, owner string) (Value, error) {
	return l.lowerClosureBody(e, resultABI, boxCaptureless, owner, false)
}

func (l *Lowerer) lowerGoDetachedStatement(s *parser.ExpressionStatement) error {
	call, ok := s.Expression.(*parser.CallExpression)
	if !ok || len(call.Arguments) != 1 {
		_, err := l.lowerExpression(s.Expression)
		return err
	}
	fn, ok := call.Arguments[0].(*parser.FunctionLiteral)
	if !ok {
		_, err := l.lowerExpression(s.Expression)
		return err
	}
	if l.prog.RuntimeRequirements == nil {
		l.prog.RuntimeRequirements = make(map[string]bool)
	}
	l.prog.RuntimeRequirements["mixed_throw"] = true
	movedSlots := l.collectGoMovedOwnerSlots(fn)
	closureVal, err := l.lowerClosureBodyWithCatch(fn, TypeMixed, false, "", false, true)
	if err != nil {
		return err
	}
	retType := PtrType(StructType("Future", nil))
	if l.futureReceivers == nil {
		l.futureReceivers = make(map[*Type]Type)
	}
	l.futureReceivers[retType.Elem] = TypeMixed
	futureVal := l.currentFn.NewTemp(retType, "go_future")
	l.currBlock.AddInstruction(&CallBuiltinInst{
		Dest:      futureVal,
		BuiltinID: "async",
		Args:      []Value{closureVal},
	})
	l.disarmMovedSlots(movedSlots)
	l.currBlock.AddInstruction(&CallRuntimeInst{
		Func: "fn___joss_future_detach",
		Args: []Value{futureVal},
	})
	return nil
}

func (l *Lowerer) lowerClosureBody(e *parser.FunctionLiteral, resultABI Type, boxCaptureless bool, owner string, producer bool) (Value, error) {
	return l.lowerClosureBodyWithCatch(e, resultABI, boxCaptureless, owner, producer, false)
}

func (l *Lowerer) lowerClosureBodyWithCatch(e *parser.FunctionLiteral, resultABI Type, boxCaptureless bool, owner string, producer bool, catchDetached bool) (Value, error) {
	closureID := l.closureCounter
	l.closureCounter++
	closureName := fmt.Sprintf("__closure_%d", closureID)

	retType := resultABI
	if retType.Kind == TypeKindUnknown {
		retType = l.mapType(e.ReturnType.Literal)
		if e.ReturnType.Literal == "" {
			retType = TypeI64
			if l.prep != nil && l.prep.Facts != nil {
				if inferred, ok := l.prep.Facts.InferredTypes[e]; ok && inferred.Kind == typesystem.Callable && inferred.Element != nil && inferred.Element.Kind != typesystem.Unknown {
					retType = l.mapTypeSystemType(*inferred.Element)
				}
			}
		}
	}

	savedFn := l.currentFn
	savedBlock := l.currBlock
	savedLocals := l.varLocals
	savedLoops := l.loopStack
	savedFnStmts := l.currentFnStmts
	savedClosureCaptured := l.activeClosureCaptured
	savedClosureEnv := l.activeClosureEnv
	savedDeferred := l.deferred
	l.deferred = deferState{lexical: producer}
	defer func() { l.deferred = savedDeferred }()

	fields := make(map[string]typesystem.Type)
	capturedSet := l.closureCaptures(e, savedLocals, fields)
	capturedKeys := make([]string, 0, len(capturedSet))
	for k := range capturedSet {
		capturedKeys = append(capturedKeys, k)
	}
	sort.Strings(capturedKeys)

	var envType Type
	if len(capturedKeys) > 0 {
		layout, typ, err := closureLayout(closureName, capturedKeys, fields, savedLocals)
		if err != nil {
			return nil, err
		}
		if l.prog.ClassLayouts[layout.Name] != nil {
			return nil, fmt.Errorf("duplicate closure layout %s", layout.Name)
		}
		l.prog.ClassLayouts[layout.Name] = layout
		envType = typ
	}
	fn := NewFunction(closureName, retType)
	l.currentFn = fn
	l.currBlock = fn.EntryBlock
	l.varLocals = make(map[string]Value)
	l.loopStack = nil
	if e.Body != nil {
		l.currentFnStmts = e.Body.Statements
	} else {
		l.currentFnStmts = nil
	}
	l.activeClosureCaptured = nil
	l.activeClosureEnv = nil

	if len(capturedKeys) > 0 {
		env := fn.NewTemp(envType, "closure_env")
		l.currBlock.AddInstruction(&CallRuntimeInst{Dest: env, Func: "joss_closure_env_get"})
		l.activeClosureCaptured = capturedSet
		l.activeClosureEnv = env
		for _, k := range capturedKeys {
			elemT := savedLocals[k].Type().ElemType()
			ptrTemp := fn.NewTemp(PtrType(elemT), k+"_cap_ptr")
			l.currBlock.AddInstruction(&AllocaInst{Dest: ptrTemp, AllocType: elemT})
			capVal := fn.NewTemp(elemT, k+"_cap_val")
			l.currBlock.AddInstruction(&LoadFieldInst{Dest: capVal, Obj: env, FieldName: captureField(k)})
			l.currBlock.AddInstruction(&StoreInst{Val: capVal, Ptr: ptrTemp})
			l.varLocals[k] = ptrTemp
		}
	}

	for index, param := range e.Parameters {
		paramType := l.mapType(param.Type.Literal)
		if index == 0 && owner != "" && paramType.Kind == TypeKindMixed {
			paramType = PtrType(StructType(owner, nil))
		}
		if paramType.Kind == TypeKindUnknown {
			paramType = TypeI64
		}
		l.bindParameter(param, paramType)
	}

	if e.Body != nil {
		var bodyErr error
		if catchDetached {
			tcID := l.tryCatchCount
			l.tryCatchCount++
			entryBlock := l.currBlock
			startTryIdx := len(fn.Blocks)
			tryBlock := fn.NewBlock(fmt.Sprintf("go_try_%d", tcID))
			l.currBlock = tryBlock
			bodyErr = l.lowerCallableBody(e.Body, e.Parameters, producer)
			if bodyErr == nil {
				tryBlocks := l.finishTryCatchRegion(startTryIdx, fmt.Sprintf("go_try_exit_%d", tcID))
				fn.Blocks = fn.Blocks[:startTryIdx]
				catchVarPtr := fn.NewTemp(PtrType(TypeMixed), "__joss_go_err_ptr")
				fn.EntryBlock.AddInstruction(&AllocaInst{Dest: catchVarPtr, AllocType: TypeMixed})
				catchBlock := fn.NewBlock(fmt.Sprintf("go_catch_%d", tcID))
				fn.Blocks = fn.Blocks[:startTryIdx]
				errVal := fn.NewTemp(TypeMixed, "go_err")
				catchBlock.AddInstruction(&LoadInst{Dest: errVal, Ptr: catchVarPtr})
				catchBlock.AddInstruction(&CallRuntimeInst{Func: "fn___joss_future_report_detached", Args: []Value{errVal}})
				catchBlock.SetTerminator(&ReturnTerminator{Val: NewConstNull(retType)})
				entryBlock.AddInstruction(&TryCatchInst{
					ID:          tcID,
					TryBlocks:   tryBlocks,
					CatchVar:    "__joss_go_err",
					CatchVarPtr: catchVarPtr,
					CatchBlocks: []*BasicBlock{catchBlock},
				})
				entryBlock.SetTerminator(&ReturnTerminator{Val: NewConstNull(retType)})
				l.currBlock = entryBlock
			}
		} else {
			bodyErr = l.lowerCallableBody(e.Body, e.Parameters, producer)
		}
		if bodyErr != nil {
			l.currentFn = savedFn
			l.currBlock = savedBlock
			l.varLocals = savedLocals
			l.loopStack = savedLoops
			l.currentFnStmts = savedFnStmts
			l.activeClosureCaptured = savedClosureCaptured
			l.activeClosureEnv = savedClosureEnv
			return nil, bodyErr
		}
	}

	if l.currBlock.Terminator == nil {
		if retType.Kind == TypeKindVoid {
			l.currBlock.SetTerminator(&ReturnTerminator{})
		} else if retType.Kind == TypeKindString {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstString("")})
		} else if retType.Kind == TypeKindPtr || retType.Kind == TypeKindStruct || retType.Kind == TypeKindArray {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstNull(retType)})
		} else {
			l.currBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, retType)})
		}
	}

	if err := l.finishDefers(); err != nil {
		return nil, err
	}
	l.prog.AddFunction(fn)

	l.currentFn = savedFn
	l.currBlock = savedBlock
	l.varLocals = savedLocals
	l.loopStack = savedLoops
	l.currentFnStmts = savedFnStmts
	l.activeClosureCaptured = savedClosureCaptured
	l.activeClosureEnv = savedClosureEnv

	fnPtr := NewConstFnPtr(closureName, PtrType(TypeVoid))
	if len(capturedKeys) == 0 && !boxCaptureless {
		return fnPtr, nil
	}
	var env Value = NewConstNull(PtrType(TypeVoid))
	if len(capturedKeys) > 0 {
		obj := l.currentFn.NewTemp(envType, "closure_env_out")
		l.currBlock.AddInstruction(&NewObjectInst{Dest: obj, ClassName: envType.Elem.Name})
		for _, k := range capturedKeys {
			outer := savedLocals[k]
			loaded := l.currentFn.NewTemp(outer.Type().ElemType(), k+"_cap_out")
			l.currBlock.AddInstruction(&LoadInst{Dest: loaded, Ptr: outer})
			l.currBlock.AddInstruction(&StoreFieldInst{Obj: obj, FieldName: captureField(k), Val: loaded})
		}
		env = obj
	}
	return l.allocateClosure(fnPtr, env), nil
}

func (l *Lowerer) allocateClosure(fnPtr, env Value) Value {
	closureBox := l.currentFn.NewTemp(PtrType(TypeVoid), "closure_box")
	l.currBlock.AddInstruction(&CallRuntimeInst{
		Dest: closureBox,
		Func: "joss_closure_alloc",
		Args: []Value{fnPtr, env},
	})
	return closureBox
}

func (l *Lowerer) lowerMatchExpression(e *parser.MatchExpression) (Value, error) {
	subjVal, err := l.lowerExpression(e.Subject)
	if err != nil {
		return nil, err
	}

	resType := l.inferNodeType(e)
	if resType.Kind == TypeKindUnknown || resType.Kind == TypeKindVoid {
		resType = TypeI64
	}
	resPtr := l.currentFn.NewTemp(PtrType(resType), "match_ptr")
	l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: resPtr, AllocType: resType})

	mergeBlock := l.currentFn.NewBlock("match_merge")
	if l.OptLevel > 0 && !l.disableComplexityOptimizations && subjVal.Type().Kind == TypeKindI64 {
		if plan, ok := planIntegerMatch(e.Arms); ok {
			if err := l.lowerIntegerMatch(e.Arms, subjVal, resPtr, mergeBlock, plan); err != nil {
				return nil, err
			}
			l.currBlock = mergeBlock
			result := l.currentFn.NewTemp(resType, "match_res")
			mergeBlock.AddInstruction(&LoadInst{Dest: result, Ptr: resPtr})
			return result, nil
		}
	}

	for idx, arm := range e.Arms {
		if arm.IsDefault || len(arm.Keys) == 0 {
			if err := l.lowerMatchArm(arm.Value, resPtr, mergeBlock); err != nil {
				return nil, err
			}
			break
		}

		var armCond Value
		for _, kExpr := range arm.Keys {
			kVal, err := l.lowerExpression(kExpr)
			if err != nil {
				return nil, err
			}
			var cmp Value
			switch {
			case subjVal.Type().Kind == TypeKindMixed || kVal.Type().Kind == TypeKindMixed:
				cmp, err = l.lowerPlainInfix("===", subjVal, kVal)
			case subjVal.Type().Kind == TypeKindDecimal || kVal.Type().Kind == TypeKindDecimal:
				cmp, err = l.lowerDecimalInfix("===", subjVal, kVal)
			default:
				result := l.currentFn.NewTemp(TypeBool, fmt.Sprintf("match_cmp_%d", idx))
				l.currBlock.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: result, Left: subjVal, Right: kVal})
				cmp = result
			}
			if err != nil {
				return nil, err
			}
			if armCond == nil {
				armCond = cmp
			} else {
				orTemp := l.currentFn.NewTemp(TypeBool, fmt.Sprintf("match_or_%d", idx))
				l.currBlock.AddInstruction(&BinaryInst{
					Op:    OpOr,
					Dest:  orTemp,
					Left:  armCond,
					Right: cmp,
				})
				armCond = orTemp
			}
		}

		armBlock := l.currentFn.NewBlock(fmt.Sprintf("match_arm_%d", idx))
		nextBlock := l.currentFn.NewBlock(fmt.Sprintf("match_next_%d", idx))
		l.currBlock.SetTerminator(&BranchTerminator{
			Cond:       armCond,
			TrueBlock:  armBlock,
			FalseBlock: nextBlock,
		})

		l.currBlock = armBlock
		if err := l.lowerMatchArm(arm.Value, resPtr, mergeBlock); err != nil {
			return nil, err
		}

		l.currBlock = nextBlock
	}

	if l.currBlock.Terminator == nil {
		var fallback Value
		switch {
		case resType.Kind == TypeKindString:
			fallback = NewConstString("")
		case resType.Kind == TypeKindBool:
			fallback = NewConstBool(false)
		case resType.IsFloat():
			fallback = NewConstFloat(0, resType)
		case resType.IsInteger():
			fallback = NewConstInt(0, resType)
		default:
			fallback = NewConstNull(resType)
		}
		l.currBlock.AddInstruction(&StoreInst{Val: fallback, Ptr: resPtr})
		l.currBlock.SetTerminator(&JumpTerminator{Target: mergeBlock})
	}

	l.currBlock = mergeBlock
	resTemp := l.currentFn.NewTemp(resType, "match_res")
	l.currBlock.AddInstruction(&LoadInst{Dest: resTemp, Ptr: resPtr})
	return resTemp, nil
}

func (l *Lowerer) lowerMatchArm(expression parser.Expression, result Value, merge *BasicBlock) error {
	value, err := l.lowerExpression(expression)
	if err != nil {
		return err
	}
	if l.currBlock.Terminator == nil {
		l.currBlock.AddInstruction(&StoreInst{Val: value, Ptr: result})
		l.currBlock.SetTerminator(&JumpTerminator{Target: merge})
	}
	return nil
}

func walkASTNode(node parser.Node, skipClosures bool, visit func(parser.Node)) {
	if node == nil {
		return
	}
	visit(node)
	parser.WalkBodyChildren(node, skipClosures, func(child parser.Node) {
		walkASTNode(child, skipClosures, visit)
	})
}

func (l *Lowerer) inferMethodReturnType(stmt *parser.MethodStatement) Type {
	return l.inferMethodReturnTypeVisited(stmt, make(map[*parser.MethodStatement]bool))
}

func (l *Lowerer) inferMethodReturnTypeVisited(stmt *parser.MethodStatement, visited map[*parser.MethodStatement]bool) Type {
	if stmt == nil {
		return TypeI64
	}
	if l.generatorBody(stmt.Body) {
		return generatorType()
	}
	if lit := strings.TrimSpace(stmt.ReturnType.Literal); lit != "" {
		return l.mapType(lit)
	}
	if stmt.Body == nil || visited[stmt] {
		return TypeI64
	}
	visited[stmt] = true

	var inferred []Type
	hasConcrete := false
	hasValueReturn := false
	walkASTNode(stmt.Body, true, func(n parser.Node) {
		ret, ok := n.(*parser.ReturnStatement)
		if !ok || ret.ReturnValue == nil {
			return
		}
		hasValueReturn = true
		if t, known := l.inferExprConcreteType(ret.ReturnValue, visited); known {
			inferred = append(inferred, t)
			hasConcrete = true
		}
	})
	if !hasConcrete || len(inferred) == 0 {
		if hasValueReturn {
			return TypeMixed
		}
		return TypeI64
	}
	first := inferred[0]
	for _, t := range inferred[1:] {
		if t.Kind == TypeKindMixed || first.Kind == TypeKindMixed || t.Kind != first.Kind {
			return TypeMixed
		}
	}
	if first.Kind == TypeKindUnknown {
		return TypeMixed
	}
	return first
}

func (l *Lowerer) inferExprConcreteType(expr parser.Expression, visited map[*parser.MethodStatement]bool) (Type, bool) {
	if expr == nil {
		return TypeUnknown, false
	}
	if l.prep != nil && l.prep.Facts != nil {
		if t, ok := l.prep.Facts.InferredTypes[expr]; ok && t.Kind != typesystem.Unknown {
			return l.mapTypeSystemType(t), true
		}
		if call, ok := expr.(*parser.CallExpression); ok {
			if resolved, ok := l.prep.Facts.ResolvedCalls[call]; ok && resolved.ReturnType.Kind != typesystem.Unknown {
				return l.mapTypeSystemType(resolved.ReturnType), true
			}
		}
	}
	switch e := expr.(type) {
	case *parser.IntegerLiteral:
		return TypeI64, true
	case *parser.FloatLiteral:
		return TypeF64, true
	case *parser.DecimalLiteral:
		return TypeDecimal, true
	case *parser.StringLiteral:
		return TypeString, true
	case *parser.Boolean:
		return TypeBool, true
	case *parser.MapLiteral:
		return PtrType(StructType("map", nil)), true
	case *parser.ArrayLiteral:
		return ArrayType(TypeMixed), true
	case *parser.NewExpression:
		if e.Class != nil {
			return l.mapType(e.Class.Value), true
		}
	case *parser.IndexExpression:
		return TypeMixed, true
	case *parser.InfixExpression:
		switch e.Operator {
		case ".":
			return TypeString, true
		case "==", "!=", "<", "<=", ">", ">=", "&&", "||":
			return TypeBool, true
		case "+", "-", "*", "/", "%":
			lt, lOk := l.inferExprConcreteType(e.Left, visited)
			rt, rOk := l.inferExprConcreteType(e.Right, visited)
			if e.Operator == "/" && lOk && rOk && lt.Equal(TypeI64) && rt.Equal(TypeI64) {
				return TypeF64, true
			}
			if (lOk && lt.Kind == TypeKindF64) || (rOk && rt.Kind == TypeKindF64) {
				return TypeF64, true
			}
			if (lOk && lt.Kind == TypeKindI64) || (rOk && rt.Kind == TypeKindI64) {
				return TypeI64, true
			}
		}
	case *parser.TernaryExpression:
		lt, lOk := l.inferExprConcreteType(e.True, visited)
		rt, rOk := l.inferExprConcreteType(e.False, visited)
		if lOk && rOk {
			if lt.Kind == rt.Kind && lt.Kind != TypeKindMixed {
				return lt, true
			}
			return TypeMixed, true
		}
		if lOk {
			return lt, true
		}
		if rOk {
			return rt, true
		}
	case *parser.CallExpression:
		name := ""
		className := ""
		switch fn := e.Function.(type) {
		case *parser.Identifier:
			name = fn.Value
		case *parser.MemberExpression:
			if fn.Property != nil {
				name = fn.Property.Value
			}
			if id, ok := fn.Left.(*parser.Identifier); ok {
				className = id.Value
			}
			// A member never inherits a global function's signature. Only use
			// the declaring class here when the receiver is statically known.
			if ctor, ok := fn.Left.(*parser.NewExpression); ok && ctor.Class != nil {
				className = ctor.Class.Value
			}
			if className == "" || l.prep == nil {
				return TypeUnknown, false
			}
			class, ok := l.prep.Environment.Classes[className]
			if !ok {
				return TypeUnknown, false
			}
			if method, ok := class.Methods[name]; ok && method.ReturnType.Kind != typesystem.Unknown {
				return l.mapTypeSystemType(method.ReturnType), true
			}
			return TypeUnknown, false
		}
		if l.prep != nil {
			if fn, ok := l.prep.Environment.Functions[name]; ok && fn.ReturnType.Kind != typesystem.Unknown {
				return l.mapTypeSystemType(fn.ReturnType), true
			}
		}
		if visited != nil {
			if fnStmt, ok := l.resolveFunction(name); ok && fnStmt != nil {
				if visited[fnStmt] {
					return TypeUnknown, false
				}
				return l.inferMethodReturnTypeVisited(fnStmt, visited), true
			}
		}
		switch name {
		case "file_get_contents":
			return TypeMixed, true
		case "view", "json", "response", "redirect", "back", "with", "withCookie",
			"render", "html_escape", "csrf_field", "readFile", "toHtml", "trim",
			"__joss_byte_string", "toSql", "strval", "to_string",
			"strtolower", "strtoupper", "substr", "implode", "sprintf", "format",
			"base64_encode", "hash", "env", "str_replace":
			return TypeString, true
		case "intval", "strlen", "len", "count", "time":
			return TypeI64, true
		case "floatval", "microtime":
			return TypeF64, true
		case "boolval", "str_contains", "contains", "str_starts_with", "str_ends_with",
			"is_string", "is_array", "is_map", "empty", "isset":
			return TypeBool, true
		}
	}
	return TypeUnknown, false
}

func (l *Lowerer) isVarReassignedIncompatible(varName string, initType Type, stmts []parser.Statement) bool {
	if len(stmts) == 0 || varName == "" {
		return false
	}
	incompatible := false
	for _, st := range stmts {
		walkASTNode(st, true, func(n parser.Node) {
			if incompatible {
				return
			}
			assign, ok := n.(*parser.AssignExpression)
			if !ok {
				return
			}
			ident, ok := assign.Left.(*parser.Identifier)
			if !ok || cleanVarName(ident.Value) != varName {
				return
			}
			// A later Future can have an unrelated payload even if its ABI
			// matches the first one. Only specialize a stable binding.
			if _, recorded := l.futureReceivers[initType.Elem]; recorded && initType.Kind == TypeKindPtr {
				incompatible = true
				return
			}
			rhsType, known := l.inferExprConcreteType(assign.Value, nil)
			if !known || rhsType.Kind == TypeKindMixed || rhsType.Kind == TypeKindUnknown || rhsType.Kind != initType.Kind {
				incompatible = true
			}
		})
		if incompatible {
			return true
		}
	}
	return false
}

func pluralizeIRClassName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	switch lower {
	case "person":
		return "people"
	case "man":
		return "men"
	case "child":
		return "children"
	case "foot":
		return "feet"
	case "tooth":
		return "teeth"
	case "mouse":
		return "mice"
	}
	if strings.HasSuffix(lower, "y") && len(lower) > 1 {
		secondLast := lower[len(lower)-2]
		if secondLast != 'a' && secondLast != 'e' && secondLast != 'i' && secondLast != 'o' && secondLast != 'u' {
			return s[:len(s)-1] + "ies"
		}
	}
	if strings.HasSuffix(lower, "s") || strings.HasSuffix(lower, "x") || strings.HasSuffix(lower, "z") || strings.HasSuffix(lower, "ch") || strings.HasSuffix(lower, "sh") {
		return s + "es"
	}
	return s + "s"
}

func (l *Lowerer) inferNodeType(expr parser.Node) Type {
	if l.prep != nil && l.prep.Facts != nil {
		if t, ok := l.prep.Facts.InferredTypes[expr]; ok {
			return l.mapTypeSystemType(t)
		}
	}
	return TypeI64
}

func (l *Lowerer) mapTypeSystemType(t typesystem.Type) Type {
	if cls := t.SliceClass(); cls != "" {
		return PtrType(StructType(cls, nil))
	}
	switch t.Kind {
	case typesystem.Own:
		if t.Element != nil {
			return l.mapTypeSystemType(*t.Element)
		}
		return TypeUnknown
	case typesystem.Int:
		return TypeI64
	case typesystem.Float:
		return TypeF64
	case typesystem.Bool:
		return TypeBool
	case typesystem.String:
		return TypeString
	case typesystem.Void:
		return TypeVoid
	case typesystem.Null:
		return PtrType(TypeVoid)
	case typesystem.Class:
		return PtrType(StructType(standardOwnerClass(t.Name), nil))
	case typesystem.Array:
		elem := TypeMixed
		if t.Element != nil {
			mapped := l.mapTypeSystemType(*t.Element)
			if mapped.Kind != TypeKindUnknown {
				elem = mapped
			}
		}
		return ArrayType(elem)
	case typesystem.Map:
		return PtrType(StructType("map", nil))
	case typesystem.Decimal:
		return TypeDecimal
	case typesystem.Mixed:
		return TypeMixed
	case typesystem.Union:
		if t.Name != "" {
			mapped := l.mapType(t.Name)
			if mapped.Kind != TypeKindI64 || strings.Contains(t.Name, "int") {
				return mapped
			}
		}
		return Type{Kind: TypeKindUnion}
	case typesystem.Channel:
		elem := TypeI64
		if t.Element != nil {
			elem = l.mapTypeSystemType(*t.Element)
		}
		return PtrType(StructType("channel", []Type{elem}))
	case typesystem.Callable:
		ret := TypeVoid
		if t.Element != nil {
			ret = l.mapTypeSystemType(*t.Element)
		}
		return FuncType(nil, ret)
	default:
		return TypeI64
	}
}

func (l *Lowerer) lookupClassPropertyType(className, propName string) (Type, bool) {
	if l.prog != nil {
		if layout := l.prog.ClassLayouts[className]; layout != nil && layout.IsStruct {
			if field, ok := layout.FieldTypes[propName]; ok {
				return l.mapType(field.String()), true
			}
		}
	}
	if l.prep == nil {
		return TypeI64, false
	}
	curr := className
	for curr != "" {
		nextSuper := ""
		for _, unit := range l.prep.Units {
			if unit.Program == nil {
				continue
			}
			for _, stmt := range unit.Program.Statements {
				cls, ok := stmt.(*parser.ClassStatement)
				if !ok || cls.Name == nil || cls.Name.Value != curr {
					continue
				}
				if cls.SuperClass != nil {
					nextSuper = cls.SuperClass.Value
				}
				if cls.Body != nil {
					for _, member := range cls.Body.Statements {
						switch m := member.(type) {
						case *parser.LetStatement:
							if m.Name != nil && cleanVarName(m.Name.Value) == propName {
								return l.mapType(m.Token.Literal), true
							}
						case *parser.MultiLetStatement:
							for _, d := range m.Declarations {
								if d.Name != nil && cleanVarName(d.Name.Value) == propName {
									return l.mapType(m.TypeToken.Literal), true
								}
							}
						}
					}
				}
			}
		}
		curr = nextSuper
	}
	return TypeI64, false
}

func (l *Lowerer) buildAllClassLayouts() error {
	if l.prep == nil {
		return nil
	}
	classMap := make(map[string]*parser.ClassStatement)
	interfaceNames := make(map[string]bool)
	for _, unit := range l.prep.Units {
		if unit.Program == nil {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			switch s := stmt.(type) {
			case *parser.ClassStatement:
				if s.Name != nil {
					classMap[s.Name.Value] = s
					if s.IsStruct {
						layout, err := typesystem.StructLayout(s)
						if err != nil {
							return err
						}
						l.prog.ClassLayouts[s.Name.Value] = layout
					}
				}
			case *parser.InterfaceStatement:
				if s.Name != nil {
					interfaceNames[s.Name.Value] = true
				}
			}
		}
	}

	var getOrBuildLayout func(name string) *ClassLayout
	getOrBuildLayout = func(name string) *ClassLayout {
		if layout, ok := l.prog.ClassLayouts[name]; ok {
			return layout
		}
		cs := classMap[name]
		if cs == nil {
			return nil
		}

		layout := &ClassLayout{
			Name:         name,
			FieldTypes:   map[string]typesystem.Type{},
			FieldOffsets: map[string]int32{"__joss_cls": 0},
		}

		var currentOffset int32 = 2 * typesystem.ObjectWord // RTTI and dynamic field list
		if cs.SuperClass != nil && cs.SuperClass.Value != "" {
			parentLayout := getOrBuildLayout(cs.SuperClass.Value)
			if parentLayout != nil {
				layout.Parent = parentLayout.Name
				for fName, off := range parentLayout.FieldOffsets {
					layout.FieldOffsets[fName] = off
					layout.FieldTypes[fName] = parentLayout.FieldTypes[fName]
					if off+8 > currentOffset {
						currentOffset = off + 8
					}
				}
			}
		}

		if cs.Body != nil {
			for _, member := range cs.Body.Statements {
				switch m := member.(type) {
				case *parser.LetStatement:
					if m.Name != nil {
						fName := cleanVarName(m.Name.Value)
						layout.FieldTypes[fName] = typesystem.Parse(m.Token.Literal)
						if _, exists := layout.FieldOffsets[fName]; !exists {
							layout.FieldOffsets[fName] = currentOffset
							currentOffset += 8
						}
					}
				case *parser.MultiLetStatement:
					for _, d := range m.Declarations {
						if d.Name != nil {
							fName := cleanVarName(d.Name.Value)
							layout.FieldTypes[fName] = typesystem.Parse(m.TypeToken.Literal)
							if _, exists := layout.FieldOffsets[fName]; !exists {
								layout.FieldOffsets[fName] = currentOffset
								currentOffset += 8
							}
						}
					}
				}
			}
		}

		layout.AllocSize = typesystem.ObjectAllocationBytes(int(currentOffset) / typesystem.ObjectWord)
		l.prog.ClassLayouts[name] = layout
		return layout
	}

	for className := range classMap {
		getOrBuildLayout(className)
	}
	for ifaceName := range interfaceNames {
		if _, exists := l.prog.ClassLayouts[ifaceName]; !exists {
			l.prog.ClassLayouts[ifaceName] = &ClassLayout{
				Name:         ifaceName,
				FieldOffsets: map[string]int32{"__joss_cls": 0},
				AllocSize:    16,
			}
		}
	}
	return nil
}

func (l *Lowerer) resolveClassMethod(className, methodName string) (string, Type, *parser.MethodStatement, bool) {
	if l.prep == nil {
		return "", TypeI64, nil, false
	}
	curr := className
	for curr != "" {
		nextSuper := ""
		for _, unit := range l.prep.Units {
			if unit.Program == nil {
				continue
			}
			for _, stmt := range unit.Program.Statements {
				cls, ok := stmt.(*parser.ClassStatement)
				if !ok || cls.Name == nil || cls.Name.Value != curr {
					continue
				}
				if cls.SuperClass != nil {
					nextSuper = cls.SuperClass.Value
				}
				if cls.Body != nil {
					for _, member := range cls.Body.Statements {
						if m, ok := member.(*parser.MethodStatement); ok && m.Name != nil && m.Name.Value == methodName {
							return curr + "_" + methodName, l.inferMethodReturnType(m), m, true
						}
					}
				}
			}
		}
		curr = nextSuper
	}
	return "", TypeI64, nil, false
}

func (l *Lowerer) resolveFunction(fnName string) (*parser.MethodStatement, bool) {
	if l.prep == nil {
		return nil, false
	}
	for _, unit := range l.prep.Units {
		if unit.Program == nil {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			if fn, ok := stmt.(*parser.MethodStatement); ok && fn.Name != nil && fn.Name.Value == fnName {
				return fn, true
			}
		}
	}
	return nil, false
}

// Public host types use the private storage layout and ordinary methods
// of the standard library. The analyzer retains their distinct public APIs.
func standardOwnerClass(name string) string {
	if name == "Exception" {
		return "JossException"
	}
	if name == "ByteBuffer" || name == "StringBuilder" {
		return "JossBuffer"
	}
	return name
}

func (l *Lowerer) mapType(lit string) Type {
	lit = standardOwnerClass(strings.TrimSpace(lit))
	if strings.HasPrefix(lit, "slice<") {
		return l.mapTypeSystemType(typesystem.Parse(lit))
	}
	if strings.HasPrefix(lit, "explicit ") {
		return l.mapType(strings.TrimSpace(strings.TrimPrefix(lit, "explicit ")))
	}
	if strings.HasPrefix(lit, "own<") && strings.HasSuffix(lit, ">") {
		return l.mapType(lit[4 : len(lit)-1])
	}
	if strings.HasPrefix(lit, "*") {
		return PtrType(l.mapType(strings.TrimSpace(strings.TrimPrefix(lit, "*"))))
	}
	if strings.HasSuffix(lit, "*") && len(lit) > 1 {
		return PtrType(l.mapType(strings.TrimSpace(strings.TrimSuffix(lit, "*"))))
	}
	if strings.HasPrefix(lit, "map<") {
		return PtrType(StructType("map", nil))
	}
	if lit == "channel" || (strings.HasPrefix(lit, "channel<") && strings.HasSuffix(lit, ">")) {
		return l.mapTypeSystemType(typesystem.Parse(lit))
	}
	if strings.HasPrefix(lit, "array<") && strings.HasSuffix(lit, ">") {
		element := strings.TrimSpace(lit[len("array<") : len(lit)-1])
		if element == "" {
			return ArrayType(TypeI64)
		}
		return ArrayType(l.mapType(element))
	}
	if strings.HasSuffix(lit, "?") {
		lit = strings.TrimSuffix(lit, "?") + "|null"
	}
	if strings.Contains(lit, "|") {
		parts := strings.Split(lit, "|")
		nullable := false
		for _, part := range parts {
			if strings.TrimSpace(part) == "null" {
				nullable = true
			}
		}
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part != "" && part != "null" {
				representation := l.mapType(part)
				// Scalar zero and false need a tag when null can share the slot.
				if nullable && isScalarBoxedKind(representation.Kind) {
					return TypeMixed
				}
				return representation
			}
		}
	}
	if strings.HasSuffix(lit, "[]") {
		elem := l.mapType(strings.TrimSuffix(lit, "[]"))
		return ArrayType(elem)
	}
	if (typesystem.Type{Kind: typesystem.Kind(strings.ToLower(lit))}).IsFixedInteger() {
		return TypeI64
	}
	switch lit {
	case "int":
		return TypeI64
	case "float":
		return TypeF64
	case "decimal":
		return TypeDecimal
	case "bool":
		return TypeBool
	case "string":
		return TypeString
	case "void":
		return TypeVoid
	case "null":
		return PtrType(TypeVoid)
	case "map":
		return PtrType(StructType("map", nil))
	case "array":
		return ArrayType(TypeMixed)
	case "mixed":
		return TypeMixed
	case "var", "unknown":
		return TypeUnknown
	default:
		if l.prep != nil {
			if l.prep.Environment.Classes != nil {
				if _, ok := l.prep.Environment.Classes[lit]; ok {
					return PtrType(StructType(lit, nil))
				}
			}
			if l.prep.Environment.Interfaces != nil {
				if _, ok := l.prep.Environment.Interfaces[lit]; ok {
					return PtrType(StructType(lit, nil))
				}
			}
		}
		return TypeI64
	}
}

func (l *Lowerer) lowerConstructorArguments(receiver Value, provided []parser.Expression, source *parser.MethodStatement, constructor *Function) ([]Value, error) {
	var defaults func([]Value) ([]Value, error)
	if source != nil && len(provided) < len(source.Parameters) {
		defaults = func(explicit []Value) ([]Value, error) {
			var extra []Value
			// Defaults belong to the constructor frame and can observe earlier
			// parameters. Explicit expressions above were evaluated in the caller.
			callerLocals := l.varLocals
			l.varLocals = make(map[string]Value)
			defer func() { l.varLocals = callerLocals }()
			this := l.currentFn.NewTemp(PtrType(receiver.Type()), "default_this")
			l.currBlock.AddInstruction(&AllocaInst{Dest: this, AllocType: receiver.Type()})
			l.currBlock.AddInstruction(&StoreInst{Val: receiver, Ptr: this})
			l.varLocals["this"] = this
			for i, param := range source.Parameters {
				target := l.mapType(param.Type.Literal)
				var arg Value
				if i < len(provided) {
					arg = explicit[i]
					if param.ByReference {
						l.varLocals[cleanVarName(param.Name.Value)] = arg
						continue
					}
				} else {
					if param.DefaultValue == nil {
						break
					}
					var err error
					arg, err = l.lowerExpression(param.DefaultValue)
					if err != nil {
						return nil, err
					}
				}
				arg = l.unboxIfTyped(l.boxIfMixed(arg, target), target)
				if i >= len(provided) {
					extra = append(extra, arg)
				}
				if i+1 < len(source.Parameters) {
					slot := l.currentFn.NewTemp(PtrType(target), "default_param")
					l.currBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: target})
					l.currBlock.AddInstruction(&StoreInst{Val: arg, Ptr: slot})
					l.varLocals[cleanVarName(param.Name.Value)] = slot
				}
			}
			return extra, nil
		}
	}
	actual, err := l.lowerArgumentTail(provided, false, nil, defaults)
	if err != nil {
		return nil, err
	}
	args := append([]Value{receiver}, actual...)
	if source == nil && constructor != nil && len(args) < len(constructor.DefaultArgs) {
		for _, value := range constructor.DefaultArgs[len(args):] {
			if value == nil {
				break
			}
			args = append(args, value)
		}
	}
	for idx := 1; idx < len(args); idx++ {
		if source != nil && idx-1 < len(source.Parameters) && source.Parameters[idx-1] != nil {
			param := source.Parameters[idx-1]
			if param.ByReference {
				continue
			}
			if constructor != nil && idx < len(constructor.Params) {
				pType := constructor.Params[idx].Type()
				args[idx] = l.unboxIfTyped(l.boxIfMixed(args[idx], pType), pType)
			} else if param.Type.Literal != "" {
				pType := parameterABI(param, l.mapType(param.Type.Literal))
				args[idx] = l.unboxIfTyped(l.boxIfMixed(args[idx], pType), pType)
			}
		} else if constructor != nil && idx < len(constructor.Params) {
			pType := constructor.Params[idx].Type()
			args[idx] = l.unboxIfTyped(l.boxIfMixed(args[idx], pType), pType)
		}
	}
	return args, nil
}

func (l *Lowerer) lowerConstantDefault(expression parser.Expression, parameterType Type) Value {
	switch value := expression.(type) {
	case *parser.IntegerLiteral:
		return NewConstInt(value.Value, parameterType)
	case *parser.FloatLiteral:
		return NewConstFloat(value.Value, parameterType)
	case *parser.StringLiteral:
		return NewConstString(value.Value)
	case *parser.Boolean:
		return NewConstBool(value.Value)
	case *parser.NullLiteral:
		return NewConstNull(PtrType(TypeVoid))
	case *parser.PrefixExpression:
		if value.Operator != "-" {
			return nil
		}
		switch operand := value.Right.(type) {
		case *parser.IntegerLiteral:
			return NewConstInt(-operand.Value, parameterType)
		case *parser.FloatLiteral:
			return NewConstFloat(-operand.Value, parameterType)
		}
	}
	return nil
}

func mapInfixOp(op string) (Opcode, bool) {
	switch op {
	case "+":
		return OpAdd, false
	case "-":
		return OpSub, false
	case "*":
		return OpMul, false
	case "/":
		return OpDiv, false
	case "%":
		return OpMod, false
	case "&&", "&":
		return OpAnd, false
	case "||", "|":
		return OpOr, false
	case "^":
		return OpXor, false
	case "<<":
		return OpShl, false
	case ">>":
		return OpShr, false
	case "==", "===":
		return OpCmpEq, true
	case "!=", "!==":
		return OpCmpNe, true
	case "<":
		return OpCmpLt, true
	case "<=":
		return OpCmpLe, true
	case ">":
		return OpCmpGt, true
	case ">=":
		return OpCmpGe, true
	case "<=>":
		return OpSpaceship, true
	default:
		return OpAdd, false
	}
}

func (l *Lowerer) lowerPlainInfix(operator string, left, right Value) (Value, error) {
	_, strictOwnerDeclared := l.prep.Environment.Functions["__joss_builtin_strict_equal"]
	if (operator == "===" || operator == "!==") &&
		(l.prog.Functions["__joss_builtin_strict_equal"] != nil || strictOwnerDeclared) {
		strictResult := l.currentFn.NewTemp(TypeBool, "strict_eq")
		l.currBlock.AddInstruction(&CallInst{
			Dest:   strictResult,
			Callee: "__joss_builtin_strict_equal",
			Args: []Value{
				l.boxIfMixed(left, TypeMixed),
				l.boxIfMixed(right, TypeMixed),
			},
		})
		if operator == "!==" {
			dest := l.currentFn.NewTemp(TypeBool, "strict_ne")
			l.currBlock.AddInstruction(&UnaryInst{Op: OpNot, Dest: dest, Val: strictResult})
			return dest, nil
		}
		return strictResult, nil
	}

	if operator == "/" && left.Type().Equal(TypeI64) && right.Type().Equal(TypeI64) && !(l.currentFn.Name == checkedQuotient && l.currentFn.SourceFile == divisionSource) {
		result := l.currentFn.NewTemp(TypeF64, "integer_ratio")
		l.currBlock.AddInstruction(&CallInst{Dest: result, Callee: integerRatio, Args: []Value{left, right}})
		return result, nil
	}
	op, isCmp := mapInfixOp(operator)
	if isCmp {
		cmpLeft := left
		cmpRight := right
		isStrictBoolMixed := (operator == "===" || operator == "!==") &&
			((cmpLeft.Type().Kind == TypeKindMixed && cmpRight.Type().Kind == TypeKindBool) ||
				(cmpRight.Type().Kind == TypeKindMixed && cmpLeft.Type().Kind == TypeKindBool))
		if isStrictBoolMixed {
			mixedVal := cmpLeft
			boolVal := cmpRight
			if cmpRight.Type().Kind == TypeKindMixed {
				mixedVal = cmpRight
				boolVal = cmpLeft
			}
			kindTemp := l.currentFn.NewTemp(TypeI64, "strict_kind")
			l.currBlock.AddInstruction(&CallBuiltinInst{
				Dest:      kindTemp,
				BuiltinID: "__joss_value_kind",
				Args:      []Value{mixedVal},
			})
			isBoolKind := l.currentFn.NewTemp(TypeBool, "strict_is_bool")
			l.currBlock.AddInstruction(&CompareInst{
				Op:    OpCmpEq,
				Dest:  isBoolKind,
				Left:  kindTemp,
				Right: NewConstInt(3, TypeI64),
			})
			unboxedMixed := l.unboxIfMixed(mixedVal)
			valEq := l.currentFn.NewTemp(TypeBool, "strict_bool_eq")
			l.currBlock.AddInstruction(&CompareInst{
				Op:    OpCmpEq,
				Dest:  valEq,
				Left:  unboxedMixed,
				Right: boolVal,
			})
			eqRes := l.currentFn.NewTemp(TypeBool, "strict_eq_res")
			l.currBlock.AddInstruction(&BinaryInst{
				Op:    OpAnd,
				Dest:  eqRes,
				Left:  isBoolKind,
				Right: valEq,
			})
			if operator == "!==" {
				neRes := l.currentFn.NewTemp(TypeBool, "strict_ne_res")
				l.currBlock.AddInstruction(&UnaryInst{Op: OpNot, Dest: neRes, Val: eqRes})
				return neRes, nil
			}
			return eqRes, nil
		}
		if (operator == "==" || operator == "!=") && cmpLeft.Type().Kind == TypeKindMixed && cmpRight.Type().Kind == TypeKindMixed {
			equal := l.currentFn.NewTemp(TypeBool, "mixed_equal")
			l.currBlock.AddInstruction(&CallRuntimeInst{Dest: equal, Func: "joss_word_equal", Args: []Value{cmpLeft, cmpRight}})
			if operator == "!=" {
				different := l.currentFn.NewTemp(TypeBool, "mixed_different")
				l.currBlock.AddInstruction(&UnaryInst{Op: OpNot, Dest: different, Val: equal})
				return different, nil
			}
			return equal, nil
		}
		if cmpLeft.Type().Kind == TypeKindMixed && cmpRight.Type().Kind == TypeKindMixed &&
			(op == OpCmpLt || op == OpCmpLe || op == OpCmpGt || op == OpCmpGe || op == OpSpaceship) {
			l.prog.RequireRuntime("mixed_order")
			order := l.currentFn.NewTemp(TypeI64, "mixed_order")
			l.currBlock.AddInstruction(&CallRuntimeInst{Dest: order, Func: "__joss_mixed_order", Args: []Value{cmpLeft, cmpRight}})
			if op == OpSpaceship {
				return order, nil
			}
			cmpLeft, cmpRight = order, NewConstInt(0, TypeI64)
		}
		// A boxed float carries IEEE bits. Decode its kind before numeric comparison.
		if cmpLeft.Type().Kind == TypeKindMixed && cmpRight.Type().IsFloat() {
			cmpLeft = l.convertMixedFloat(cmpLeft)
		} else if cmpRight.Type().Kind == TypeKindMixed && cmpLeft.Type().IsFloat() {
			cmpRight = l.convertMixedFloat(cmpRight)
		}
		if cmpLeft.Type().Kind == TypeKindMixed && cmpRight.Type().Kind != TypeKindString && cmpRight.Type().Kind != TypeKindMixed {
			cmpLeft = l.unboxIfMixed(cmpLeft)
		}
		if cmpRight.Type().Kind == TypeKindMixed && cmpLeft.Type().Kind != TypeKindString && cmpLeft.Type().Kind != TypeKindMixed {
			cmpRight = l.unboxIfMixed(cmpRight)
		}
		destType := TypeBool
		if op == OpSpaceship {
			destType = TypeI64
		}
		dest := l.currentFn.NewTemp(destType, "cmp")
		l.currBlock.AddInstruction(&CompareInst{
			Op:    op,
			Dest:  dest,
			Left:  cmpLeft,
			Right: cmpRight,
		})
		return dest, nil
	}

	isIntArith := (op == OpAdd || op == OpSub || op == OpMul || op == OpDiv || op == OpMod) &&
		!left.Type().IsFloat() && !right.Type().IsFloat() &&
		left.Type().Kind != TypeKindDecimal && right.Type().Kind != TypeKindDecimal
	if isIntArith && (left.Type().Kind == TypeKindMixed || left.Type().Kind == TypeKindString) {
		convL := l.currentFn.NewTemp(TypeI64, "arith_l")
		l.currBlock.AddInstruction(&CallBuiltinInst{
			Dest:      convL,
			BuiltinID: "intval",
			Args:      []Value{left},
		})
		left = convL
	} else {
		left = l.unboxIfMixed(left)
	}
	if isIntArith && (right.Type().Kind == TypeKindMixed || right.Type().Kind == TypeKindString) {
		convR := l.currentFn.NewTemp(TypeI64, "arith_r")
		l.currBlock.AddInstruction(&CallBuiltinInst{
			Dest:      convR,
			BuiltinID: "intval",
			Args:      []Value{right},
		})
		right = convR
	} else {
		right = l.unboxIfMixed(right)
	}
	{
		destType := left.Type()
		if op == OpAnd || op == OpOr {
			if left.Type().Kind == TypeKindBool || right.Type().Kind == TypeKindBool {
				destType = TypeBool
			}
		}
		dest := l.currentFn.NewTemp(destType, "binop")
		l.currBlock.AddInstruction(&BinaryInst{
			Op:    op,
			Dest:  dest,
			Left:  left,
			Right: right,
		})
		return dest, nil
	}
}

// Preserve the static scalar kind up to the Joss formatter. An unboxed
// boolean, float or large integer is not a tagged mixed word.
func stringFormatter(t Type) string {
	switch {
	case t.Kind == TypeKindBool:
		return "joss_bool_to_str"
	case t.IsInteger():
		return "joss_i64_to_str"
	case t.Kind == TypeKindF64:
		return "joss_f64_to_string"
	default:
		return "to_string"
	}
}

func cleanVarName(name string) string {
	return strings.TrimPrefix(name, "$")
}

func isZeroInitConstant(v Value) bool {
	switch c := v.(type) {
	case *ConstInt:
		return c.Val == 0
	case *ConstFloat:
		return c.Val == 0.0
	case *ConstBool:
		return !c.Val
	case *ConstNull:
		return true
	}
	return false
}

func (t Type) ElemType() Type {
	if t.Elem != nil {
		return *t.Elem
	}
	return TypeI64
}

// UnsupportedCapabilityError representa el rechazo en tiempo de compilación nativa
// de una característica de Joss que aún no tiene soporte directo en Native IR.
type UnsupportedCapabilityError struct {
	Feature string
}

func (e *UnsupportedCapabilityError) Error() string {
	return analyzer.FormatCapabilityError(e.Feature)
}

func describeUnsupportedStatement(stmt parser.Statement) string {
	switch stmt.(type) {
	case *parser.EnumStatement:
		return "Enumeraciones (enum)"
	case *parser.SelectStatement:
		return "Selección concurrente de canales (select)"
	case *parser.ForeachStatement:
		return "Iteración de colecciones dinámicas (foreach)"
	case *parser.InitStatement:
		return "Constructores Init de clases"
	case *parser.DestructureStatement:
		return "Desestructuración de colecciones"
	default:
		return fmt.Sprintf("Sentencia no soportada (%T)", stmt)
	}
}

func describeUnsupportedExpression(expr parser.Expression) string {
	switch expr.(type) {
	case *parser.MatchExpression:
		return "Expresiones de coincidencia de patrones (match)"
	case *parser.YieldExpression:
		return "Generadores y corrutinas (yield)"
	default:
		return fmt.Sprintf("Expresión no soportada (%T)", expr)
	}
}

// Type predicates must distinguish zero, false and null before crossing
// the single-word native ABI. Dynamic values already carry their tag.
func needsTaggedOperand(name string) bool {
	switch name {
	case "sleep", "usleep", "is_int", "is_integer", "is_float", "is_double", "is_null", "is_string", "is_array", "is_map", "__joss_value_kind":
		return true
	}
	return false
}

func isScalarBoxedKind(k TypeKind) bool {
	return k == TypeKindI8 || k == TypeKindI16 || k == TypeKindI32 || k == TypeKindI64 ||
		k == TypeKindU8 || k == TypeKindU16 || k == TypeKindU32 || k == TypeKindU64 ||
		k == TypeKindBool || k == TypeKindF64 || k == TypeKindF32 || k == TypeKindDecimal
}

func (l *Lowerer) boxIfMixed(val Value, targetType Type) Value {
	if val != nil && targetType.Kind == TypeKindDecimal {
		if val.Type().IsInteger() {
			return l.promoteDecimal(val)
		}
		return l.unboxIfTyped(val, targetType)
	}
	if val == nil || targetType.Kind != TypeKindMixed {
		return val
	}
	return boxMixedResult(l.currentFn, l.currBlock, val)
}

func boxMixedResult(fn *Function, block *BasicBlock, val Value) Value {
	if typ := val.Type(); typ.Kind == TypeKindPtr && typ.Elem != nil && typ.Elem.Name == "JossException" {
		box := fn.NewTemp(TypeMixed, "exception")
		message := fn.NewTemp(TypeString, "exception_message")
		block.AddInstruction(&CallInst{Dest: message, Callee: "JossException_getMessage", Args: []Value{val}})
		block.AddInstruction(&CallRuntimeInst{Dest: box, Func: "joss_exception_box", Args: []Value{val, message}})
		return box
	}
	if !isScalarBoxedKind(val.Type().Kind) {
		return val
	}
	boxed := fn.NewTemp(TypeMixed, "boxed")
	block.AddInstruction(scalarToMixed(boxed, val))
	return boxed
}

// Decimals already use the boxed representation. Other scalar results
// need their own tag before crossing a mixed ABI boundary.
func scalarToMixed(dest *TempValue, val Value) Instruction {
	if val.Type().Kind == TypeKindDecimal {
		return &MoveInst{Dest: dest, Src: val}
	}
	return &BoxValueInst{Dest: dest, Val: val}
}

func (l *Lowerer) unboxIfMixed(val Value) Value {
	if val == nil || val.Type().Kind != TypeKindMixed {
		return val
	}
	unboxed := l.currentFn.NewTemp(TypeI64, "unboxed")
	l.currBlock.AddInstruction(&UnboxValueInst{Dest: unboxed, Val: val})
	return unboxed
}

func (l *Lowerer) unboxIfTyped(val Value, targetType Type) Value {
	if val == nil || val.Type().Kind != TypeKindMixed {
		return val
	}
	if targetType.Kind == TypeKindPtr && targetType.Elem != nil && targetType.Elem.Name == "JossException" {
		checked := l.currentFn.NewTemp(targetType, "checked_exception")
		l.currBlock.AddInstruction(&CallRuntimeInst{Dest: checked, Func: "joss_exception_receiver", Args: []Value{val}})
		return checked
	}
	if targetType.Kind == TypeKindDecimal {
		result := l.currentFn.NewTemp(TypeDecimal, "checked_decimal")
		l.currBlock.AddInstruction(&CallInst{Dest: result, Callee: "__joss_decimal_require", Args: []Value{val}})
		return result
	}
	if isScalarBoxedKind(targetType.Kind) {
		unboxed := l.currentFn.NewTemp(targetType, "unboxed")
		l.currBlock.AddInstruction(&UnboxValueInst{Dest: unboxed, Val: val})
		return unboxed
	}
	return val
}

func (l *Lowerer) newDetachedBlock(prefix string) *BasicBlock {
	id := l.currentFn.NextBlockID
	l.currentFn.NextBlockID++
	return NewBasicBlock(id, fmt.Sprintf("%s%d", prefix, id))
}

func cleanTryCatchBlocks(blocks []*BasicBlock) []*BasicBlock {
	if len(blocks) == 0 {
		return blocks
	}
	inRegion := make(map[*BasicBlock]bool, len(blocks))
	for _, b := range blocks {
		inRegion[b] = true
	}
	reachable := make(map[*BasicBlock]bool, len(blocks))
	queue := []*BasicBlock{blocks[0]}
	reachable[blocks[0]] = true
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, succ := range curr.Successors() {
			if succ != nil && inRegion[succ] && !reachable[succ] {
				reachable[succ] = true
				queue = append(queue, succ)
			}
		}
	}
	cleaned := make([]*BasicBlock, 0, len(blocks))
	for _, b := range blocks {
		if reachable[b] {
			cleaned = append(cleaned, b)
		}
	}
	if len(cleaned) == 0 {
		return blocks[:1]
	}
	return cleaned
}

func (l *Lowerer) collectClassHierarchy(className string) []*parser.ClassStatement {
	if l.prep == nil || className == "" {
		return nil
	}
	classMap := make(map[string]*parser.ClassStatement)
	for _, unit := range l.prep.Units {
		if unit.Program == nil {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			if cs, ok := stmt.(*parser.ClassStatement); ok && cs.Name != nil {
				classMap[cs.Name.Value] = cs
			}
		}
	}
	var revChain []*parser.ClassStatement
	visited := make(map[string]bool)
	curr := className
	for curr != "" && !visited[curr] {
		visited[curr] = true
		cs := classMap[curr]
		if cs == nil {
			break
		}
		revChain = append(revChain, cs)
		if cs.SuperClass != nil {
			curr = cs.SuperClass.Value
		} else {
			curr = ""
		}
	}
	chain := make([]*parser.ClassStatement, len(revChain))
	for i, cs := range revChain {
		chain[len(revChain)-1-i] = cs
	}
	return chain
}

type virtualOverride struct {
	subClass  string
	implFn    string
	implOwner string
	implRet   Type
	implStmt  *parser.MethodStatement
}

func (l *Lowerer) collectVirtualOverrides(staticCls, methodName, staticImplFn string) []virtualOverride {
	if l.prep == nil || staticCls == "" || methodName == "" {
		return nil
	}
	childrenMap := make(map[string][]*parser.ClassStatement)
	for _, unit := range l.prep.Units {
		if unit.Program == nil {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			cs, ok := stmt.(*parser.ClassStatement)
			if !ok || cs.Name == nil {
				continue
			}
			if cs.SuperClass != nil && cs.SuperClass.Value != "" {
				childrenMap[cs.SuperClass.Value] = append(childrenMap[cs.SuperClass.Value], cs)
			}
			for _, iface := range cs.Interfaces {
				if iface != nil && iface.Value != "" {
					childrenMap[iface.Value] = append(childrenMap[iface.Value], cs)
				}
			}
		}
	}

	var overrides []virtualOverride
	visited := map[string]bool{staticCls: true}
	queue := append([]*parser.ClassStatement(nil), childrenMap[staticCls]...)
	for len(queue) > 0 {
		subCS := queue[0]
		queue = queue[1:]
		if subCS == nil || subCS.Name == nil {
			continue
		}
		subName := subCS.Name.Value
		if visited[subName] {
			continue
		}
		visited[subName] = true
		queue = append(queue, childrenMap[subName]...)
		if subCS.IsAbstract {
			continue
		}
		implFn, implRet, implStmt, found := l.resolveClassMethod(subName, methodName)
		if !found || implStmt == nil || implStmt.IsStatic || implStmt.IsAbstract || implStmt.Body == nil {
			continue
		}
		if implFn == staticImplFn {
			continue
		}
		implOwner := strings.TrimSuffix(implFn, "_"+methodName)
		overrides = append(overrides, virtualOverride{
			subClass:  subName,
			implFn:    implFn,
			implOwner: implOwner,
			implRet:   implRet,
			implStmt:  implStmt,
		})
	}
	sort.Slice(overrides, func(i, j int) bool {
		return overrides[i].subClass < overrides[j].subClass
	})
	return overrides
}

func (l *Lowerer) ensureVirtualDispatchHelper(staticCls, methodName string, retType Type, paramTypes []Type, overrides []virtualOverride) string {
	vcallName := "__joss_vcall_" + staticCls + "_" + methodName
	if l.prog.Functions[vcallName] != nil {
		return vcallName
	}

	savedFn := l.currentFn
	savedBlock := l.currBlock
	savedLocals := l.varLocals
	savedLoops := l.loopStack
	savedCap := l.activeClosureCaptured
	savedEnv := l.activeClosureEnv
	defer func() {
		l.currentFn = savedFn
		l.currBlock = savedBlock
		l.varLocals = savedLocals
		l.loopStack = savedLoops
		l.activeClosureCaptured = savedCap
		l.activeClosureEnv = savedEnv
	}()

	fn := NewFunction(vcallName, retType)
	l.currentFn = fn
	l.varLocals = nil
	l.loopStack = nil
	l.activeClosureCaptured = nil
	l.activeClosureEnv = nil

	thisVal := fn.AddParam("this", PtrType(StructType(staticCls, nil)))
	fn.DefaultArgs = append(fn.DefaultArgs, nil)
	params := make([]Value, 1, 1+len(paramTypes))
	params[0] = thisVal
	for idx, pt := range paramTypes {
		pv := fn.AddParam(fmt.Sprintf("arg%d", idx), pt)
		fn.DefaultArgs = append(fn.DefaultArgs, nil)
		params = append(params, pv)
	}

	curBlk := fn.EntryBlock
	clsName := fn.NewTemp(TypeString, "vcall_cls")
	curBlk.AddInstruction(&LoadFieldInst{
		Dest:      clsName,
		Obj:       thisVal,
		FieldName: "__joss_cls",
	})

	emitCallAndReturn := func(blk *BasicBlock, callee string, mStmt *parser.MethodStatement, targetRet Type) {
		l.currBlock = blk
		callArgs := make([]Value, len(params))
		copy(callArgs, params)
		// The dispatch helper receives the statically declared base handle,
		// while an override implementation has the concrete receiver type.
		// The RTTI comparison above proves that this branch is the matching
		// subtype; materialize the nominal pointer cast before the call.
		if len(callArgs) > 0 {
			owner := strings.TrimSuffix(callee, "_"+methodName)
			if owner != "" && owner != staticCls {
				concrete := fn.NewTemp(PtrType(StructType(owner, nil)), "vcall_receiver")
				blk.AddInstruction(&CastInst{Dest: concrete, Val: callArgs[0], TargetType: concrete.Type()})
				callArgs[0] = concrete
			}
		}
		if mStmt != nil {
			for pIdx, p := range mStmt.Parameters {
				argIdx := pIdx + 1
				if argIdx < len(callArgs) && p != nil && !p.ByReference && p.Type.Literal != "" {
					pType := l.mapType(p.Type.Literal)
					v := l.boxIfMixed(callArgs[argIdx], pType)
					v = l.unboxIfTyped(v, pType)
					callArgs[argIdx] = v
				}
			}
		}
		var callDest *TempValue
		if targetRet.Kind != TypeKindVoid {
			callDest = fn.NewTemp(targetRet, "vcall_ret")
		}
		blk.AddInstruction(&CallInst{
			Dest:   callDest,
			Callee: callee,
			Args:   callArgs,
		})
		if retType.Kind == TypeKindVoid {
			blk.SetTerminator(&ReturnTerminator{})
			return
		}
		if callDest == nil {
			if retType.Kind == TypeKindString {
				blk.SetTerminator(&ReturnTerminator{Val: NewConstString("")})
			} else if retType.Kind == TypeKindPtr || retType.Kind == TypeKindStruct || retType.Kind == TypeKindArray {
				blk.SetTerminator(&ReturnTerminator{Val: NewConstNull(retType)})
			} else {
				blk.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, retType)})
			}
			return
		}
		var retVal Value = callDest
		retVal = l.boxIfMixed(retVal, retType)
		retVal = l.unboxIfTyped(retVal, retType)
		blk.SetTerminator(&ReturnTerminator{Val: retVal})
	}

	for _, ov := range overrides {
		l.pendingVirtualMethods = append(l.pendingVirtualMethods, pendingVirtualMethod{
			className: ov.implOwner,
			method:    ov.implStmt,
		})
		cmp := fn.NewTemp(TypeBool, "is_sub")
		curBlk.AddInstruction(&CompareInst{
			Op:    OpCmpEq,
			Dest:  cmp,
			Left:  clsName,
			Right: NewConstString(ov.subClass),
		})
		hitBlk := fn.NewBlock("vcall_hit")
		nextBlk := fn.NewBlock("vcall_next")
		curBlk.SetTerminator(&BranchTerminator{
			Cond:       cmp,
			TrueBlock:  hitBlk,
			FalseBlock: nextBlk,
		})
		emitCallAndReturn(hitBlk, ov.implFn, ov.implStmt, ov.implRet)
		curBlk = nextBlk
	}

	baseFnName, baseRet, baseStmt, baseFound := l.resolveClassMethod(staticCls, methodName)
	if baseFound && baseStmt != nil && !baseStmt.IsStatic && !baseStmt.IsAbstract && baseStmt.Body != nil {
		baseOwner := strings.TrimSuffix(baseFnName, "_"+methodName)
		l.pendingVirtualMethods = append(l.pendingVirtualMethods, pendingVirtualMethod{
			className: baseOwner,
			method:    baseStmt,
		})
		emitCallAndReturn(curBlk, baseFnName, baseStmt, baseRet)
	} else {
		if retType.Kind == TypeKindVoid {
			curBlk.SetTerminator(&ReturnTerminator{})
		} else if retType.Kind == TypeKindString {
			curBlk.SetTerminator(&ReturnTerminator{Val: NewConstString("")})
		} else if retType.Kind == TypeKindPtr || retType.Kind == TypeKindStruct || retType.Kind == TypeKindArray {
			curBlk.SetTerminator(&ReturnTerminator{Val: NewConstNull(retType)})
		} else {
			curBlk.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, retType)})
		}
	}

	l.prog.AddFunction(fn)
	return vcallName
}

func (l *Lowerer) flushPendingVirtualMethods() error {
	if len(l.pendingVirtualMethods) == 0 {
		return nil
	}
	savedFn := l.currentFn
	savedBlock := l.currBlock
	savedLocals := l.varLocals
	savedLoops := l.loopStack
	savedCap := l.activeClosureCaptured
	savedEnv := l.activeClosureEnv
	defer func() {
		l.currentFn = savedFn
		l.currBlock = savedBlock
		l.varLocals = savedLocals
		l.loopStack = savedLoops
		l.activeClosureCaptured = savedCap
		l.activeClosureEnv = savedEnv
	}()

	seen := make(map[string]bool)
	for len(l.pendingVirtualMethods) > 0 {
		batch := l.pendingVirtualMethods
		l.pendingVirtualMethods = nil
		for _, item := range batch {
			if item.method == nil || item.method.Name == nil || item.className == "" {
				continue
			}
			fnName := item.className + "_" + item.method.Name.Value
			if seen[fnName] || l.prog.Functions[fnName] != nil {
				continue
			}
			seen[fnName] = true
			l.loopStack = nil
			l.activeClosureCaptured = nil
			l.activeClosureEnv = nil
			if err := l.lowerClassMethod(item.className, item.method); err != nil {
				return err
			}
		}
	}
	return nil
}

func isBlueprintMethod(name string) bool {
	switch name {
	case "id", "increments", "integer", "tinyInteger", "smallInteger", "mediumInteger",
		"bigInteger", "unsignedInteger", "unsignedBigInteger", "float", "double", "decimal",
		"char", "string", "text", "mediumText", "longText", "date", "dateTime", "time",
		"timestamp", "timestamps", "softDeletes", "boolean", "json", "enum", "nullable",
		"unsigned", "unique", "default", "comment", "after", "dropColumn", "renameColumn", "index",
		"uniqueIndex", "dropIndex", "foreign", "references", "on", "onDelete", "onUpdate",
		"dropForeign":
		return true
	}
	return false
}

// lowerMissingReachableStdlibCalls ensures any stdlib helper referenced via
// synthesized IR calls (e.g. __joss_host_JSON_decode, __joss_host_Blueprint_*)
// is lowered even if the AST-level reachability graph skipped its source unit.
func (l *Lowerer) lowerMissingReachableStdlibCalls() error {
	if l.prep == nil {
		return nil
	}
	type unitMethod struct {
		unitPath  string
		className string
		method    *parser.MethodStatement
	}
	index := make(map[string]unitMethod)
	for _, unit := range l.prep.Units {
		if unit.Program == nil {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			switch s := stmt.(type) {
			case *parser.MethodStatement:
				if s.Name != nil {
					if _, exists := index[s.Name.Value]; !exists {
						index[s.Name.Value] = unitMethod{unitPath: unit.Path, method: s}
					}
				}
			case *parser.ClassStatement:
				if s.Name != nil && s.Body != nil {
					for _, member := range s.Body.Statements {
						if m, ok := member.(*parser.MethodStatement); ok && m.Name != nil && !m.IsAbstract && m.Body != nil {
							qName := s.Name.Value + "_" + m.Name.Value
							if _, exists := index[qName]; !exists {
								index[qName] = unitMethod{unitPath: unit.Path, className: s.Name.Value, method: m}
							}
						}
					}
				}
			}
		}
	}
	// Bind the optional generated router once. The stdlib owns the behavior
	// of a program without routes, including WebSocket upgrades.
	dispatch := "__joss_http_dispatch"
	if l.prog.Functions[dispatch] == nil {
		dispatch = "__joss_http_without_routes"
	}
	var scanBlocks func([]*BasicBlock, map[string]bool)
	scanBlocks = func(blocks []*BasicBlock, missing map[string]bool) {
		for _, bb := range blocks {
			for pos, inst := range bb.Instructions {
				if callsListener(inst) && l.prog.Functions[listenerEndpoint] == nil {
					if _, ok := index[listenerEndpoint]; ok {
						missing[listenerEndpoint] = true
					}
				}
				switch call := inst.(type) {
				case *CallBuiltinInst:
					if call.BuiltinID == "__joss_http_dispatch" {
						inst = &CallInst{Dest: call.Dest, Callee: dispatch, Args: call.Args}
					}
				case *CallRuntimeInst:
					if call.Func == "__joss_http_dispatch" {
						inst = &CallInst{Dest: call.Dest, Callee: dispatch, Args: call.Args}
					}
				case *CallInst:
					if call.Callee == "__joss_http_dispatch" {
						call.Callee = dispatch
					}
				}
				bb.Instructions[pos] = inst
				switch c := inst.(type) {
				case *BoxValueInst:
					if c.Dest.Type().Kind == TypeKindDecimal {
						for _, fn := range decimalBoxRuntime {
							if _, exists := index[fn]; exists && l.prog.Functions[fn] == nil {
								missing[fn] = true
							}
						}
					}
				case *CallInst:
					if c.Callee == "strtotime" && l.prog.Functions["__joss_strtotime"] == nil {
						if _, ok := index["__joss_strtotime"]; ok {
							missing["__joss_strtotime"] = true
						}
					}
					if c.Callee == "base64_decode" && l.prog.Functions["__joss_base64url_decode_str"] == nil {
						if _, ok := index["__joss_base64url_decode_str"]; ok {
							missing["__joss_base64url_decode_str"] = true
						}
					}
					if c.Callee == "file_put_contents" && l.prog.Functions["__joss_file_put_contents"] == nil {
						if _, ok := index["__joss_file_put_contents"]; ok {
							missing["__joss_file_put_contents"] = true
						}
					}
					if c.Callee == "unlink" && l.prog.Functions["__joss_unlink"] == nil {
						if _, ok := index["__joss_unlink"]; ok {
							missing["__joss_unlink"] = true
						}
					}
					if c.Callee == "md5" && l.prog.Functions["__joss_md5"] == nil {
						if _, ok := index["__joss_md5"]; ok {
							missing["__joss_md5"] = true
						}
					}
					if l.prog.Functions[c.Callee] == nil {
						lookup := strings.TrimPrefix(c.Callee, "fn_")
						if _, ok := index[c.Callee]; ok {
							missing[c.Callee] = true
						} else if lookup != c.Callee && l.prog.Functions[lookup] == nil {
							if _, ok2 := index[lookup]; ok2 {
								missing[lookup] = true
							}
						}
					}
				case *CallRuntimeInst:
					if l.prog.Functions[c.Func] == nil {
						if _, ok := index[c.Func]; ok {
							missing[c.Func] = true
						} else {
							trimmed := strings.TrimPrefix(c.Func, "joss_")
							if _, ok2 := index[trimmed]; ok2 && l.prog.Functions[trimmed] == nil {
								missing[trimmed] = true
							}
						}
					}
				case *CallBuiltinInst:
					if owner := "__joss_builtin_" + c.BuiltinID; l.prog.Functions[owner] == nil {
						if unit, ok := index[owner]; ok && strings.HasPrefix(unit.unitPath, "<std/") {
							missing[owner] = true
						}
					}
					if c.BuiltinID == "strtotime" && l.prog.Functions["__joss_strtotime"] == nil {
						if _, ok := index["__joss_strtotime"]; ok {
							missing["__joss_strtotime"] = true
						}
					}
					if c.BuiltinID == "base64_decode" && l.prog.Functions["__joss_base64url_decode_str"] == nil {
						if _, ok := index["__joss_base64url_decode_str"]; ok {
							missing["__joss_base64url_decode_str"] = true
						}
					}
					if c.BuiltinID == "file_put_contents" && l.prog.Functions["__joss_file_put_contents"] == nil {
						if _, ok := index["__joss_file_put_contents"]; ok {
							missing["__joss_file_put_contents"] = true
						}
					}
					if c.BuiltinID == "unlink" && l.prog.Functions["__joss_unlink"] == nil {
						if _, ok := index["__joss_unlink"]; ok {
							missing["__joss_unlink"] = true
						}
					}
					if c.BuiltinID == "md5" && l.prog.Functions["__joss_md5"] == nil {
						if _, ok := index["__joss_md5"]; ok {
							missing["__joss_md5"] = true
						}
					}
					if l.prog.Functions[c.BuiltinID] == nil {
						if _, ok := index[c.BuiltinID]; ok {
							missing[c.BuiltinID] = true
						}
					}
				case *CallHostServiceInst:
					// Match the same source owners used by lowerJossHostServiceCalls,
					// including instance methods discovered in late stdlib bodies.
					method := c.ClassName + "_" + c.MethodName
					for _, name := range []string{"__joss_host_" + method, "__joss_native_" + method, method} {
						if _, ok := index[name]; ok && l.prog.Functions[name] == nil {
							missing[name] = true
						}
					}
				case *TryCatchInst:
					scanBlocks(c.TryBlocks, missing)
					scanBlocks(c.CatchBlocks, missing)
				}
			}
		}
	}
	initialCount := len(l.prog.Functions)
	for {
		missing := make(map[string]bool)
		for _, fn := range l.prog.Functions {
			scanBlocks(fn.Blocks, missing)
		}
		if len(missing) == 0 {
			break
		}
		progressed := false
		for name := range missing {
			um := index[name]
			prevUnit := l.currentUnitPath
			l.currentUnitPath = um.unitPath
			var err error
			if um.className != "" {
				err = l.lowerClassMethod(um.className, um.method)
			} else {
				err = l.lowerMethod(um.method)
			}
			l.currentUnitPath = prevUnit
			if err != nil {
				return err
			}
			progressed = true
		}
		if !progressed {
			break
		}

	}
	// Newly reached functions (for example decimal parsing) can themselves
	// call built-ins whose Joss owners were unavailable in the first pass.
	if len(l.prog.Functions) != initialCount {
		l.lowerJossHostServiceCalls()
	}
	return nil
}
