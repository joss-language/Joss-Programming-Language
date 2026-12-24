package core

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/jossecurity/joss/pkg/parser"
	runtimeerrors "github.com/jossecurity/joss/pkg/runtime/errors"
	runtimeplan "github.com/jossecurity/joss/pkg/runtime/plan"
	"github.com/jossecurity/joss/std"
)

var runtimePool sync.Pool

func init() {
	runtimePool.New = newRuntimeState
}

func newRuntimeState() interface{} {
	r := &Runtime{
		Env:                  make(map[string]string),
		Variables:            make(map[string]interface{}),
		VarTypes:             make(map[string]string),
		Constants:            make(map[string]bool),
		HostGlobals:          make(map[string]bool),
		Classes:              make(map[string]*parser.ClassStatement),
		Interfaces:           make(map[string]*parser.InterfaceStatement),
		Enums:                make(map[string]*EnumDefinition),
		Functions:            make(map[string]*parser.MethodStatement),
		Routes:               make(map[string]map[string]interface{}),
		CurrentMiddleware:    make([]string, 0),
		CustomMiddlewares:    make(map[string]interface{}),
		NativeHandlers:       make(map[string]NativeHandler),
		NativePlugins:        make(map[string]*NativePluginDefinition),
		NativeDrivers:        make(map[string]*NativeDriverDefinition),
		staticProperties:     newStaticPropertyStore(),
		ownsStaticProperties: true,
		callablePlans:        make(map[*parser.MethodStatement]*runtimeplan.Callable),
		functionPlans:        make(map[*parser.FunctionLiteral]*runtimeplan.Callable),
		classMetadataCache:   make(map[string]*classMetadata),
		pluginASTEngines:     make(map[string]*PluginASTEngine),
		MaxCallDepth:         DefaultMaxCallDepth,
		Capabilities:         DefaultHostCapabilities(),
		Profile:              RuntimeProfileFull,
	}
	r.registerCanonicalHostState()
	return r
}

// NewRuntime acquires a clean runtime lifecycle from the pool.
func NewRuntime() *Runtime {
	return acquireRuntime(true)
}

// NewRuntimeWithoutPlugins acquires a runtime for internal framework bootstrap.
func NewRuntimeWithoutPlugins() *Runtime {
	return acquireRuntime(false)
}

func acquireRuntime(loadProjectPlugins bool) *Runtime {
	InitLogger()
	r := runtimePool.Get().(*Runtime)
	r.freed.Store(false)
	r.ensureLifecycleMaps()
	if _, ok := r.Variables["View"]; !ok {
		r.registerCanonicalHostState()
		GetAssetManager().Initialize()
	}
	if loadProjectPlugins {
		r.AutoloadPlugins(".")
	}
	r.markCurrentVariablesAsHostGlobals()
	return r
}

// NewRuntimeWithProfile acquires the normal Joss runtime and applies a
// capability profile. Core, server and full therefore share one interpreter,
// type system and metadata catalog.
func NewRuntimeWithProfile(profile RuntimeProfile) *Runtime {
	runtime := NewRuntime()
	runtime.ConfigureProfile(profile)
	return runtime
}

func (r *Runtime) ensureLifecycleMaps() {
	if r.callStack == nil {
		r.callStack = make([]runtimeerrors.Frame, 0, 1024)
	}
	if r.Env == nil {
		r.Env = make(map[string]string)
	}
	if r.Variables == nil {
		r.Variables = make(map[string]interface{})
	}
	if r.VarTypes == nil {
		r.VarTypes = make(map[string]string)
	}
	if r.Constants == nil {
		r.Constants = make(map[string]bool)
	}
	if r.HostGlobals == nil {
		r.HostGlobals = make(map[string]bool)
	}
	if r.Classes == nil {
		r.Classes = make(map[string]*parser.ClassStatement)
	}
	if r.Interfaces == nil {
		r.Interfaces = make(map[string]*parser.InterfaceStatement)
	}
	if r.Enums == nil {
		r.Enums = make(map[string]*EnumDefinition)
	}
	if r.Functions == nil {
		r.Functions = make(map[string]*parser.MethodStatement)
	}
	if r.Routes == nil {
		r.Routes = make(map[string]map[string]interface{})
	}
	if r.CustomMiddlewares == nil {
		r.CustomMiddlewares = make(map[string]interface{})
	}
	if r.NativeHandlers == nil {
		r.NativeHandlers = make(map[string]NativeHandler)
	}
	if r.NativePlugins == nil {
		r.NativePlugins = make(map[string]*NativePluginDefinition)
	}
	if r.NativeDrivers == nil {
		r.NativeDrivers = make(map[string]*NativeDriverDefinition)
	}
	if r.staticProperties == nil {
		r.staticProperties = newStaticPropertyStore()
		r.ownsStaticProperties = true
	}
	if r.callablePlans == nil {
		r.callablePlans = make(map[*parser.MethodStatement]*runtimeplan.Callable)
	}
	if r.functionPlans == nil {
		r.functionPlans = make(map[*parser.FunctionLiteral]*runtimeplan.Callable)
	}
	if r.classMetadataCache == nil {
		r.classMetadataCache = make(map[string]*classMetadata)
	}
	if r.MaxCallDepth <= 0 {
		r.MaxCallDepth = DefaultMaxCallDepth
	}
}

func (r *Runtime) installStandardBindings() {
	r.Variables["cout"] = &Cout{}
	r.Variables["cin"] = &Cin{}
	r.Variables["cerr"] = &Cerr{}
	r.Variables["endl"] = "\n"
	r.Constants["endl"] = true
	r.Variables["JOSS_VERSION"] = std.CompilerVersion()
}

func isNativeOnlyStdlibUnit(path string) bool {
	p := strings.Trim(filepath.ToSlash(path), "<>")
	for _, suffix := range []string{
		"std/database/db_native.joss",
		"std/database/sqlite_ffi.joss",
		"std/sys/sqlite.linux.joss",
		"std/sys/sqlite.darwin+windows.joss",
		"std/database/mysql_native.joss",
		"std/auth/rsa_native.joss",
		"std/auth/rsa_native.windows.joss",
		"std/auth/rsa_native.posix.joss",
		"std/date/datetime.joss",
		"std/database/blueprint.joss",
		"std/database/model_native.joss",
		"std/http/runtime_helpers.joss",
		"std/http/client_host.joss",
		"std/system/io_streams.joss",
		"std/net/socket_native.joss",
	} {
		if strings.HasSuffix(p, suffix) {
			return true
		}
	}
	return false
}

// Loading the catalog does not execute std. Build callable plans only for
// the functions and classes reached by the runtime, as for plugin calls.
func (r *Runtime) loadStdlib() {
	units := std.GetStdlibUnits()
	for _, unit := range units {
		if unit.Program == nil || isNativeOnlyStdlibUnit(unit.Path) {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			if classStmt, ok := stmt.(*parser.ClassStatement); ok {
				r.registerClassBindings(classStmt)
			}
			if ifaceStmt, ok := stmt.(*parser.InterfaceStatement); ok {
				r.RegisterInterface(ifaceStmt)
			}
			if enumStmt, ok := stmt.(*parser.EnumStatement); ok {
				r.RegisterEnum(enumStmt)
			}
			if methodStmt, ok := stmt.(*parser.MethodStatement); ok {
				r.Functions[methodStmt.Name.Value] = methodStmt
			}
		}
	}
}

func (r *Runtime) registerCanonicalHostState() {
	r.installStandardBindings()
	r.RegisterNativeClasses()
	r.loadStdlib()
	r.markCurrentVariablesAsHostGlobals()
}

// Free resets request/execution state and returns the runtime to the pool.
// External resources such as DB are not owned or closed by this lifecycle.
func (r *Runtime) Free() {
	if r == nil || !r.freed.CompareAndSwap(false, true) {
		return
	}
	if r.staticProperties != nil && r.ownsStaticProperties {
		r.staticProperties.reset()
	}
	r.staticProperties = newStaticPropertyStore()
	r.ownsStaticProperties = true
	clear(r.Env)
	clear(r.Variables)
	clear(r.VarTypes)
	clear(r.Constants)
	clear(r.HostGlobals)
	clear(r.Classes)
	clear(r.Interfaces)
	clear(r.Enums)
	clear(r.Functions)
	clear(r.Routes)
	clear(r.CustomMiddlewares)
	clear(r.NativeHandlers)
	clear(r.NativePlugins)
	releaseRuntimeNativeDrivers(r.NativeDrivers)
	clear(r.NativeDrivers)
	clear(r.callablePlans)
	clear(r.functionPlans)
	clear(r.classMetadataCache)
	clear(r.pluginASTEngines)

	// Registry symbol tables are bound to this Runtime. Retaining the registry
	// while clearing its exposed symbols would skip plugin registration on reuse.
	r.PluginRegistry = nil
	r.installStandardBindings()
	r.markCurrentVariablesAsHostGlobals()

	r.CurrentMiddleware = r.CurrentMiddleware[:0]
	r.ProjectRoot = ""
	r.PreparedProgram = nil
	r.AnalysisFacts = nil
	r.CurrentSource = ""
	r.CurrentFile = ""
	r.callDepth = 0
	r.currentClass = ""
	r.callStack = r.callStack[:0]
	r.topHasReturn = false
	r.topReturnValue = nil
	r.hasBreak = false
	r.hasContinue = false
	r.currentFrame = nil
	r.MaxCallDepth = DefaultMaxCallDepth
	r.captureEnvironment = nil
	r.SEO = nil
	r.SitemapEntries = r.SitemapEntries[:0]
	r.SitemapProviders = r.SitemapProviders[:0]
	r.SitemapExclusions = r.SitemapExclusions[:0]
	r.cinReader = nil
	r.cinTokens = r.cinTokens[:0]
	r.Capabilities = DefaultHostCapabilities()
	r.Profile = RuntimeProfileFull
	r.RestrictedMode = false
	r.Out = nil
	r.ErrOut = nil
	r.currentGenerator = nil
	r.generatorIndex = 0
	r.topDefers = r.topDefers[:0]
	r.activeTx = nil
	r.executionContext = nil
	r.queryCounting.Store(false)
	r.queryCount.Store(0)

	runtimePool.Put(r)
}

func releaseRuntimeNativeDrivers(drivers map[string]*NativeDriverDefinition) {
	released := make(map[*NativeDriverDefinition]struct{}, len(drivers))
	for _, driver := range drivers {
		if driver == nil {
			continue
		}
		if _, exists := released[driver]; exists {
			continue
		}
		_ = releaseNativeDriver(driver)
		released[driver] = struct{}{}
	}
}
