package core

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jossecurity/joss/pkg/i18n"
	"github.com/jossecurity/joss/pkg/parser"
	runtimeplan "github.com/jossecurity/joss/pkg/runtime/plan"
	"github.com/jossecurity/joss/std"
)

var (
	// BroadcastFunc is a hook for WebSocket broadcasting
	BroadcastFunc func(msg interface{})

	// GlobalFileSystem is the VFS for the application
	GlobalFileSystem http.FileSystem
)

// SetFileSystem sets the global file system
func SetFileSystem(fs http.FileSystem) {
	GlobalFileSystem = fs
}

// ReadFileBytes attempts to read a file from GlobalFileSystem (VFS) if available,
// falling back to reading from local filesystem disk.
func ReadFileBytes(filePath string) ([]byte, error) {
	if GlobalFileSystem != nil {
		clean := strings.TrimPrefix(filepath.ToSlash(filePath), "/")
		if f, err := GlobalFileSystem.Open(clean); err == nil {
			defer f.Close()
			return io.ReadAll(f)
		}
	}
	return os.ReadFile(filePath)
}

// Fork creates a lightweight copy of the runtime for request isolation
func (r *Runtime) Fork() *Runtime {
	// A first call can populate either plan cache while another request forks.
	r.planMu.Lock()
	methods := copyCallablePlanMap(r.callablePlans)
	functions := copyFunctionPlanMap(r.functionPlans)
	r.planMu.Unlock()
	newR := &Runtime{
		Env:                  make(map[string]string, len(r.Env)),
		Classes:              copyClassMap(r.Classes),
		Interfaces:           copyInterfaceMap(r.Interfaces),
		Enums:                copyEnumMap(r.Enums),
		Functions:            copyMethodMap(r.Functions),
		Routes:               make(map[string]map[string]interface{}, len(r.Routes)),
		CurrentMiddleware:    make([]string, 0),
		CustomMiddlewares:    make(map[string]interface{}, len(r.CustomMiddlewares)),
		DB:                   r.DB, // Share DB Connection (Thread-Safe)
		executionContext:     r.executionContext,
		Variables:            make(map[string]interface{}, len(r.Variables)+8),
		VarTypes:             make(map[string]string, len(r.VarTypes)),
		Constants:            copyBoolMap(r.Constants),
		HostGlobals:          copyBoolMap(r.HostGlobals),
		NativeHandlers:       copyNativeHandlerMap(r.NativeHandlers),
		NativePlugins:        copyNativePluginMap(r.NativePlugins),
		NativeDrivers:        copyNativeDriverMap(r.NativeDrivers),
		staticProperties:     r.staticProperties,
		ownsStaticProperties: false,
		callablePlans:        methods,
		functionPlans:        functions,
		classMetadataCache:   make(map[string]*classMetadata),
		MaxCallDepth:         r.MaxCallDepth,
		PluginRegistry:       nil,
		ProjectRoot:          r.ProjectRoot,
		Out:                  r.Out,
		ErrOut:               r.ErrOut,
		Capabilities:         r.Capabilities,
		Profile:              r.Profile,
		RestrictedMode:       r.RestrictedMode,
	}
	if r.PluginRegistry != nil {
		newR.PluginRegistry = r.PluginRegistry.WithHost(newR)
	}
	if len(r.pluginASTEngines) > 0 {
		newR.pluginASTEngines = make(map[string]*PluginASTEngine, len(r.pluginASTEngines))
		for name, parentEngine := range r.pluginASTEngines {
			newR.pluginASTEngines[name] = &PluginASTEngine{
				Runtime:    newR,
				PluginName: name,
				Classes:    parentEngine.Classes,
				Functions:  parentEngine.Functions,
			}
		}
	}
	// fmt.Println("[RUNTIME] Fork: Maps initialized")

	// Copy Env
	for k, v := range r.Env {
		newR.Env[k] = v
	}

	// Copy Routes (Deep Copy to allow dynamic route modification per request without race)
	for method, routes := range r.Routes {
		newR.Routes[method] = make(map[string]interface{}, len(routes))
		for path, handler := range routes {
			newR.Routes[method][path] = handler
		}
	}

	// Copy Custom Middlewares
	for name, handler := range r.CustomMiddlewares {
		newR.CustomMiddlewares[name] = handler
	}

	// Initialize standard variables
	newR.Variables["cout"] = &Cout{}
	newR.Variables["cin"] = &Cin{}
	newR.Variables["cerr"] = &Cerr{}
	newR.Variables["endl"] = "\n"
	newR.Constants["endl"] = true
	newR.Variables["JOSS_VERSION"] = std.CompilerVersion()

	copyForkVariables(r.Variables, newR)

	for k, v := range r.VarTypes {
		newR.VarTypes[k] = v
	}

	// Copy Sitemap Entries, Providers & Exclusions
	if len(r.SitemapEntries) > 0 {
		newR.SitemapEntries = make([]SitemapEntry, len(r.SitemapEntries))
		copy(newR.SitemapEntries, r.SitemapEntries)
	}
	if len(r.SitemapProviders) > 0 {
		newR.SitemapProviders = make([]*CapturedFunction, len(r.SitemapProviders))
		copy(newR.SitemapProviders, r.SitemapProviders)
	}
	if len(r.SitemapExclusions) > 0 {
		newR.SitemapExclusions = make([]string, len(r.SitemapExclusions))
		copy(newR.SitemapExclusions, r.SitemapExclusions)
	}

	newR.IndexNowKey = r.IndexNowKey
	newR.PreparedProgram = r.PreparedProgram
	newR.AnalysisFacts = r.AnalysisFacts

	return newR
}

func copyForkVariables(source map[string]interface{}, target *Runtime) {
	for k, v := range source {
		target.Variables[k] = cloneForkValue(v, target)
	}
}

func cloneForkValue(v interface{}, target *Runtime) interface{} {
	switch val := v.(type) {
	case *Instance:
		return val.Clone()
	case *PluginNamespace:
		return &PluginNamespace{
			Name:    val.Name,
			Plugin:  val.Plugin,
			Runtime: target,
		}
	case map[string]interface{}:
		newMap := make(map[string]interface{}, len(val))
		for mk, mv := range val {
			newMap[mk] = mv
		}
		return newMap
	case []interface{}:
		newList := make([]interface{}, len(val))
		copy(newList, val)
		return newList
	default:
		return val
	}
}

func copyBoolMap(source map[string]bool) map[string]bool {
	result := make(map[string]bool, len(source))
	for name, value := range source {
		result[name] = value
	}
	return result
}

func copyClassMap(source map[string]*parser.ClassStatement) map[string]*parser.ClassStatement {
	result := make(map[string]*parser.ClassStatement, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func copyMethodMap(source map[string]*parser.MethodStatement) map[string]*parser.MethodStatement {
	result := make(map[string]*parser.MethodStatement, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func copyInterfaceMap(source map[string]*parser.InterfaceStatement) map[string]*parser.InterfaceStatement {
	if source == nil {
		return make(map[string]*parser.InterfaceStatement)
	}
	result := make(map[string]*parser.InterfaceStatement, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func copyEnumMap(source map[string]*EnumDefinition) map[string]*EnumDefinition {
	result := make(map[string]*EnumDefinition, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func (r *Runtime) RegisterInterface(stmt *parser.InterfaceStatement) {
	if stmt == nil || stmt.Name == nil {
		return
	}
	if r.Interfaces == nil {
		r.Interfaces = make(map[string]*parser.InterfaceStatement)
	}
	r.Interfaces[stmt.Name.Value] = stmt
}

func (r *Runtime) RegisterEnum(stmt *parser.EnumStatement) {
	if stmt == nil || stmt.Name == nil {
		return
	}
	if r.Enums == nil {
		r.Enums = make(map[string]*EnumDefinition)
	}
	enumDef := &EnumDefinition{
		Name:        stmt.Name.Value,
		BackingType: stmt.BackingType.Literal,
		Cases:       make(map[string]*EnumValue),
		CaseOrder:   make([]*EnumValue, 0, len(stmt.Cases)),
	}

	for _, c := range stmt.Cases {
		if c == nil || c.Name == nil {
			continue
		}
		caseName := c.Name.Value
		var val interface{} = caseName
		if c.Value != nil {
			val = r.evaluateExpression(c.Value)
		} else if stmt.BackingType.Literal == "int" {
			val = int64(len(enumDef.CaseOrder))
		}
		ev := &EnumValue{
			EnumName: stmt.Name.Value,
			Name:     caseName,
			Value:    val,
		}
		enumDef.Cases[caseName] = ev
		enumDef.CaseOrder = append(enumDef.CaseOrder, ev)
	}

	r.Enums[stmt.Name.Value] = enumDef
}

func copyNativeHandlerMap(source map[string]NativeHandler) map[string]NativeHandler {
	result := make(map[string]NativeHandler, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func copyNativePluginMap(source map[string]*NativePluginDefinition) map[string]*NativePluginDefinition {
	result := make(map[string]*NativePluginDefinition, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func copyNativeDriverMap(source map[string]*NativeDriverDefinition) map[string]*NativeDriverDefinition {
	result := make(map[string]*NativeDriverDefinition, len(source))
	retained := make(map[*NativeDriverDefinition]struct{}, len(source))
	for key, value := range source {
		if _, exists := retained[value]; !exists {
			if err := retainNativeDriver(value); err != nil {
				continue
			}
			retained[value] = struct{}{}
		}
		result[key] = value
	}
	return result
}

func copyCallablePlanMap(source map[*parser.MethodStatement]*runtimeplan.Callable) map[*parser.MethodStatement]*runtimeplan.Callable {
	result := make(map[*parser.MethodStatement]*runtimeplan.Callable, len(source))
	for method, compiled := range source {
		result[method] = compiled
	}
	return result
}

func copyFunctionPlanMap(source map[*parser.FunctionLiteral]*runtimeplan.Callable) map[*parser.FunctionLiteral]*runtimeplan.Callable {
	result := make(map[*parser.FunctionLiteral]*runtimeplan.Callable, len(source))
	for function, compiled := range source {
		result[function] = compiled
	}
	return result
}

// LoadEnv loads environment variables from env.joss
func (r *Runtime) LoadEnv(fs http.FileSystem) error {
	fmt.Println("[Security] Cargando entorno...")

	// Initialize I18n
	i18n.GlobalManager.Load(fs)

	detect := DetectAndLoadEnv(fs)
	if detect.Err != nil {
		return detect.Err
	}
	if detect.FilePath != "" {
		fmt.Printf("[Security] Entorno cargado desde '%s'\n", detect.FilePath)
	}

	for k, v := range detect.EnvMap {
		r.Env[k] = v
	}

	// Ensure APP_KEY exists
	if _, hasKey := r.Env["APP_KEY"]; !hasKey || r.Env["APP_KEY"] == "" {
		newKey := generateSecureKey()
		r.Env["APP_KEY"] = newKey
		if !detect.IsEncrypted {
			r.writeEnvJoss()
		}
	}

	// 4. Override with System Environment Variables (Docker/System Priority)
	for _, env := range os.Environ() {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) == 2 {
			k := parts[0]
			v := parts[1]
			r.Env[k] = v
		}
	}

	if r.Env["PREFIX"] == "" && r.Env["DB_PREFIX"] != "" {
		r.Env["PREFIX"] = r.Env["DB_PREFIX"]
	}
	if r.Env["DB_PREFIX"] == "" && r.Env["PREFIX"] != "" {
		r.Env["DB_PREFIX"] = r.Env["PREFIX"]
	}

	// 5. Autogenerate JWT_SECRET and APP_KEY if weak or missing
	updatedEnv := false
	jwtSec := r.Env["JWT_SECRET"]
	if jwtSec == "" || jwtSec == "joss_default_secret_change_in_production" || len(jwtSec) < 32 {
		r.Env["JWT_SECRET"] = generateSecureKey()
		updatedEnv = true
		fmt.Println("[Security] Advertencia: JWT_SECRET inexistente o debil. Autogenerando uno nuevo y seguro...")
	}

	appKey := r.Env["APP_KEY"]
	if appKey == "" || appKey == "joss_default_secret_change_in_production" || len(appKey) < 32 {
		r.Env["APP_KEY"] = generateSecureKey()
		updatedEnv = true
		fmt.Println("[Security] Advertencia: APP_KEY inexistente o debil. Autogenerando uno nuevo y seguro...")
	}

	if updatedEnv && !detect.IsEncrypted {
		r.writeEnvJoss()
	}
	return nil
}

func generateSecureKey() string {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		panic(fmt.Errorf("secure key generation: %w", err))
	}
	return hex.EncodeToString(bytes)
}

const defaultEnvFileName = "env.joss"

func (r *Runtime) writeEnvJoss() {
	if GlobalFileSystem != nil {
		return
	}
	filePath := resolveEnvFilePath()
	if filePath == "" {
		return
	}

	content, err := os.ReadFile(filePath)
	if err != nil {
		return
	}

	newLines := buildUpdatedEnvLines(string(content), r.Env["JWT_SECRET"], r.Env["APP_KEY"])
	_ = os.WriteFile(filePath, []byte(strings.Join(newLines, "\n")), 0644)
	fmt.Printf("[Security] Archivo de entorno %s actualizado con claves de seguridad fuertes.\n", filePath)
}

func resolveEnvFilePath() string {
	if _, err := os.Stat(defaultEnvFileName); err == nil {
		return defaultEnvFileName
	}
	if _, errDot := os.Stat(".env"); errDot == nil {
		return ".env"
	}
	f, errCreate := os.Create(defaultEnvFileName)
	if errCreate != nil {
		return ""
	}
	_ = f.Close()
	return defaultEnvFileName
}

func buildUpdatedEnvLines(content, jwtSecret, appKey string) []string {
	lines := strings.Split(content, "\n")
	hasJWT, hasKey := false, false

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "JWT_SECRET=") {
			lines[i] = fmt.Sprintf("JWT_SECRET=\"%s\"", jwtSecret)
			hasJWT = true
		} else if strings.HasPrefix(trimmed, "APP_KEY=") {
			lines[i] = fmt.Sprintf("APP_KEY=\"%s\"", appKey)
			hasKey = true
		}
	}

	if !hasJWT {
		lines = append(lines, fmt.Sprintf("JWT_SECRET=\"%s\"", jwtSecret))
	}
	if !hasKey {
		lines = append(lines, fmt.Sprintf("APP_KEY=\"%s\"", appKey))
	}
	return lines
}

// GetDB ensures the database connection is initialized and returns it.
func (r *Runtime) GetDB() *sql.DB {
	// If already connected, return it
	if r.DB != nil {
		return r.DB
	}

	// Connect to DB lazily
	dbDriver := "mysql"
	if val, ok := r.Env["DB"]; ok && strings.TrimSpace(val) != "" {
		dbDriver = normalizeDatabaseDriver(val)
	}

	db, err := OpenConfiguredDatabase(dbDriver, r.Env)
	if err == nil && db != nil {
		r.DB = db

		// Optimize SQLite for Concurrency
		if dbDriver == "sqlite" {
			_, err := db.Exec("PRAGMA journal_mode=WAL;")
			if err != nil {
				fmt.Printf("[Security] Error activando WAL: %v\n", err)
			}
			_, err = db.Exec("PRAGMA busy_timeout = 5000;")
			if err != nil {
				fmt.Printf("[Security] Error setting busy_timeout: %v\n", err)
			}
		}

		// Connection Pooling Settings
		db.SetMaxOpenConns(25)
		db.SetMaxIdleConns(25)
		db.SetConnMaxLifetime(5 * time.Minute)
	} else if err != nil {
		fmt.Printf("[Security] Error fatal de conexión SQL (%s): %v\n", dbDriver, err)
	}

	return r.DB
}

// ChangeDB dynamically switches the database connection and driver at runtime.
func (r *Runtime) ChangeDB(driverName string, config ...map[string]string) error {
	normalized := normalizeDatabaseDriver(driverName)
	if r.Env == nil {
		r.Env = make(map[string]string)
	}
	r.Env["DB"] = normalized
	if len(config) > 0 && config[0] != nil {
		for k, v := range config[0] {
			r.Env[k] = v
		}
	}
	if r.DB != nil {
		_ = r.DB.Close()
		r.DB = nil
	}
	db, err := OpenConfiguredDatabase(normalized, r.Env)
	if err != nil {
		return err
	}
	r.DB = db
	if normalized == "sqlite" {
		_, _ = db.Exec("PRAGMA journal_mode=WAL;")
		_, _ = db.Exec("PRAGMA busy_timeout = 5000;")
	}
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(25)
	db.SetConnMaxLifetime(5 * time.Minute)
	return nil
}

// Server connection is now handled lazily via r.GetDB()

// NewInstance creates a new instance of a class
func NewInstance(class *parser.ClassStatement) *Instance {
	return &Instance{
		Class:     class,
		Fields:    make(map[string]interface{}),
		Constants: make(map[string]bool),
	}
}

// Clone creates a deep copy of the instance (for runtime forking)
func (i *Instance) Clone() *Instance {
	if i == nil {
		return nil
	}
	newI := &Instance{
		Class:     i.Class,
		Fields:    make(map[string]interface{}),
		Constants: make(map[string]bool),
	}
	for k, v := range i.Fields {
		newI.Fields[k] = v
	}
	for k, v := range i.Constants {
		newI.Constants[k] = v
	}
	newI.model = i.model.clone()
	return newI
}

// PreloadAppFiles strictly preloads .joss files recursively within domain folders defined in parser.StandardAppDomains.
func (r *Runtime) PreloadAppFiles(targetPath string) {
	if targetPath == "" || targetPath == "app" {
		for _, domain := range parser.StandardAppDomains {
			r.preloadSingleDir(filepath.FromSlash(domain))
		}
		return
	}
	r.preloadSingleDir(targetPath)
}

func (r *Runtime) preloadSingleDir(dirPath string) {
	info, err := os.Stat(dirPath)
	if err != nil || !info.IsDir() {
		return
	}

	_ = filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if parser.IsIgnoredDirectory(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if parser.IsJossSourceFile(path) {
			if content, readErr := os.ReadFile(path); readErr == nil {
				r.parseAndExecuteJossContent(string(content), path)
			}
		}
		return nil
	})
}

func (r *Runtime) parseAndExecuteJossContent(content, sourcePath string) {
	l := parser.NewLexer(content)
	p := parser.NewParser(l)
	program := p.ParseProgram()
	if len(p.Errors()) == 0 {
		r.Execute(program)
		return
	}
	if sourcePath != "" {
		fmt.Printf("[Runtime Warning] Parser errors in %s:\n", sourcePath)
		for _, msg := range p.Errors() {
			fmt.Printf("\t%s\n", msg)
		}
	}
}

// PreloadVFSAppFiles recursively preloads .joss files from VFS within domain-scoped subfolders.
func (r *Runtime) PreloadVFSAppFiles(fs http.FileSystem, targetPath string) {
	if fs == nil {
		r.PreloadAppFiles(targetPath)
		return
	}

	domains := parser.StandardAppDomains
	if targetPath != "" && targetPath != "app" {
		domains = []string{filepath.ToSlash(targetPath)}
	}

	for _, domain := range domains {
		r.walkVFSAppDir(fs, domain)
	}
}

func (r *Runtime) walkVFSAppDir(fs http.FileSystem, dir string) {
	dirFile, err := fs.Open(dir)
	if err != nil {
		return
	}
	defer dirFile.Close()

	info, err := dirFile.Stat()
	if err != nil {
		return
	}
	if !info.IsDir() {
		if strings.HasSuffix(dir, ".joss") {
			if content, err := io.ReadAll(dirFile); err == nil {
				r.parseAndExecuteJossContent(string(content), "")
			}
		}
		return
	}

	readdir, ok := dirFile.(interface {
		Readdir(count int) ([]os.FileInfo, error)
	})
	if !ok {
		return
	}

	infos, err := readdir.Readdir(-1)
	if err != nil {
		return
	}
	for _, childInfo := range infos {
		childPath := filepath.ToSlash(filepath.Join(dir, childInfo.Name()))
		if childInfo.IsDir() {
			r.walkVFSAppDir(fs, childPath)
		} else if strings.HasSuffix(childInfo.Name(), ".joss") {
			if cf, err := fs.Open(childPath); err == nil {
				data, readErr := io.ReadAll(cf)
				cf.Close()
				if readErr == nil {
					r.parseAndExecuteJossContent(string(data), "")
				}
			}
		}
	}
}
