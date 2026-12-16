package core

import (
	"fmt"
	"sort"
	"sync"

	"github.com/jossecurity/joss/pkg/parser"
)

var (
	nativeClassesMu     sync.RWMutex
	nativeMethodCatalog = make(map[string][]NativeMethodDefinition)
)

// Helper to register a native class and its handler
func (r *Runtime) registerNative(name string, methods []string, handler NativeHandler) {
	definitions := make([]NativeMethodDefinition, 0, len(methods))
	declared := make(map[string]NativeMethodDefinition, len(migratedNativeMethods[name]))
	for _, definition := range migratedNativeMethods[name] {
		declared[definition.Name] = definition
	}
	for _, method := range methods {
		if definition, exists := declared[method]; exists {
			definitions = append(definitions, definition)
			continue
		}
		definitions = append(definitions, NativeMethodDefinition{
			Name:           method,
			ReturnType:     nativeMethodReturnType(name, method),
			Variadic:       true,
			ContractStatus: NativeContractLegacyIncomplete,
		})
	}
	r.registerNativeDefinitions(name, definitions, handler)
}

func (r *Runtime) registerNativeDefinitions(name string, definitions []NativeMethodDefinition, handler NativeHandler) {
	nativeClassesMu.Lock()
	nativeMethodCatalog[name] = cloneNativeMethodDefinitions(definitions)
	nativeClassesMu.Unlock()

	stmts := []parser.Statement{}
	for _, definition := range definitions {
		parameters := make([]*parser.Parameter, 0, len(definition.Parameters))
		for _, parameter := range definition.Parameters {
			var defaultValue parser.Expression
			if parameter.HasDefault {
				defaultValue = &parser.NullLiteral{}
			}
			parameters = append(parameters, &parser.Parameter{
				Name:         &parser.Identifier{Value: parameter.Name},
				Type:         parser.Token{Type: parser.IDENT, Literal: parameter.Type.String()},
				DefaultValue: defaultValue,
				ByReference:  parameter.ByReference,
			})
		}
		stmts = append(stmts, &parser.MethodStatement{
			Name:       &parser.Identifier{Value: definition.Name},
			Parameters: parameters,
			ReturnType: parser.Token{Type: parser.IDENT, Literal: definition.ReturnType.String()},
		})
	}

	classStmt := &parser.ClassStatement{
		Name: &parser.Identifier{Value: name},
		Body: &parser.BlockStatement{Statements: stmts},
	}
	r.registerClass(classStmt)
	r.NativeHandlers[name] = handler
}

// IsNativeClass returns true if the class name is a registered native class in Joss.
func IsNativeClass(name string) bool {
	nativeClassesMu.RLock()
	defer nativeClassesMu.RUnlock()
	_, exists := nativeMethodCatalog[name]
	return exists
}

// GetNativeMethodDefinitions returns detached semantic metadata for analyzer,
// documentation and tooling projections.
func GetNativeMethodDefinitions() map[string][]NativeMethodDefinition {
	runtime := &Runtime{Variables: make(map[string]interface{}), Classes: make(map[string]*parser.ClassStatement), NativeHandlers: make(map[string]NativeHandler)}
	runtime.RegisterNativeClasses()
	nativeClassesMu.RLock()
	defer nativeClassesMu.RUnlock()
	result := make(map[string][]NativeMethodDefinition, len(nativeMethodCatalog))
	for className, definitions := range nativeMethodCatalog {
		result[className] = cloneNativeMethodDefinitions(definitions)
	}
	return result
}

func cloneNativeMethodDefinitions(source []NativeMethodDefinition) []NativeMethodDefinition {
	result := make([]NativeMethodDefinition, len(source))
	for index, definition := range source {
		result[index] = definition
		result[index].Parameters = append([]NativeParameterDefinition(nil), definition.Parameters...)
		result[index].Effects = append([]string(nil), definition.Effects...)
		result[index].FailureModes = append([]string(nil), definition.FailureModes...)
		result[index].Capabilities = append([]string(nil), definition.Capabilities...)
	}
	return result
}

// GetNativeClassMethods returns a detached catalog built by the same
// registration routine used by Runtime. Tooling generators consume it instead
// of maintaining a parallel native-class list.
func GetNativeClassMethods() map[string][]string {
	runtime := &Runtime{
		Variables:      make(map[string]interface{}),
		Classes:        make(map[string]*parser.ClassStatement),
		NativeHandlers: make(map[string]NativeHandler),
	}
	runtime.RegisterNativeClasses()
	result := make(map[string][]string, len(runtime.Classes))
	for name, class := range runtime.Classes {
		methods := []string{}
		if class != nil && class.Body != nil {
			for _, statement := range class.Body.Statements {
				if method, ok := statement.(*parser.MethodStatement); ok && method.Name != nil {
					methods = append(methods, method.Name.Value)
				}
			}
		}
		sort.Strings(methods)
		result[name] = methods
	}
	return result
}

// RegisterNativeClasses injects the native class definitions into the runtime
func (r *Runtime) RegisterNativeClasses() {
	// Note: We use (*Runtime).methodName to register UNBOUND methods as handlers.
	// This ensures that when they are called, we pass the *current* execution runtime 'r',
	// not the original 'r' that tried to register them.

	// Stack
	r.registerNativeDefinitions("Stack", migratedNativeMethods["Stack"], (*Runtime).executeStackMethod)

	// Queue
	r.registerNativeDefinitions("Queue", migratedNativeMethods["Queue"], (*Runtime).executeQueueMethod)

	// GranDB
	granDBMethods := []string{
		"table", "select", "changeDB", "changedb", "connection", "use", "distinct",
		"where", "orWhere", "orwhere", "whereLike", "wherelike", "orWhereLike", "orwherelike",
		"whereColumn", "wherecolumn", "orWhereColumn", "orwherecolumn",
		"whereNot", "wherenot", "orWhereNot", "orwherenot",
		"whereIn", "wherein", "orWhereIn", "orwherein", "whereNotIn", "wherenotin", "orWhereNotIn", "orwherenotin",
		"whereNull", "wherenull", "orWhereNull", "orwherenull", "whereNotNull", "wherenotnull", "orWhereNotNull", "orwherenotnull",
		"whereBetween", "wherebetween", "orWhereBetween", "orwherebetween", "whereNotBetween", "wherenotbetween", "orWhereNotBetween", "orwherenotbetween",
		"whereDate", "wheredate", "orWhereDate", "orwheredate", "whereYear", "whereyear", "orWhereYear", "orwhereyear",
		"whereMonth", "wheremonth", "orWhereMonth", "orwheremonth", "whereDay", "whereday", "orWhereDay", "orwhereday",
		"whereTime", "wheretime", "orWhereTime", "orwheretime", "whereJsonContains", "wherejsoncontains", "orWhereJsonContains", "orwherejsoncontains",
		"join", "innerJoin", "leftJoin", "rightJoin", "crossJoin", "crossjoin",
		"get", "first", "firstOrFail", "firstofail", "firstWhere", "firstwhere", "sole", "find", "findMany", "findmany", "findOrFail", "findorfail",
		"value", "pluck", "exists", "doesntExist", "paginate", "simplePaginate", "simplepaginate", "cursorPaginate", "cursorpaginate", "chunk", "chunkById", "chunkbyid",
		"count", "sum", "avg", "min", "max",
		"insert", "insertMany", "insertmany", "insertGetId", "insertgetid", "update", "updateOrInsert", "updateorinsert", "upsert", "delete", "deleteAll", "truncate", "increment", "decrement", "touch",
		"orderBy", "orderby", "orderByDesc", "orderbydesc", "orderByAsc", "orderbyasc", "latest", "oldest", "inRandomOrder", "reorder", "limit", "take", "offset", "skip", "forPage", "forpage",
		"groupBy", "groupby", "having", "orHaving", "orhaving",
		"when", "unless", "transaction", "toSql", "tosql", "getBindings", "getbindings", "explain", "dump", "dd",
	}
	// GranDB is now a canonical Pure Joss class defined in std/database/grandb.joss
	// r.registerNative("GranDB", granDBMethods, (*Runtime).executeGranDBMethod)
	modelMethods := append([]string{"query", "all", "create", "firstOrNew", "firstOrCreate", "updateOrCreate", "fill", "forceFill", "save", "refresh", "delete", "restore", "forceDelete", "withTrashed", "onlyTrashed", "withoutTrashed", "scope", "withoutGlobalScope", "withoutGlobalScopes", "isDirty", "isClean", "wasChanged", "getOriginal", "getChanges", "toMap", "toJSON", "belongsTo", "hasOne", "hasMany", "belongsToMany", "attach", "detach", "sync", "with", "load", "loadMissing"}, granDBMethods...)
	r.registerNative("Model", modelMethods, (*Runtime).executeModelMethod)

	// Auth
	r.registerNative("Auth", []string{"hash", "verifyHash", "issueToken", "claimPasswordReset", "prepareLogin2FA", "challengeToken", "databaseReady", "complete2FA", "verify2FAChallenge", "login", "create", "attempt", "check", "verify", "forgotPassword", "resetPassword", "resendVerification", "verificationStatus", "user", "guest", "hasRole", "id", "refresh", "update", "delete", "logout", "validateToken", "enabledSocialProviders", "socialRedirect", "socialCallback"}, (*Runtime).executeAuthMethod)
	r.Variables["Auth"] = &Instance{Class: r.Classes["Auth"], Fields: make(map[string]interface{})}

	// AuthLoginResult
	r.registerNative("AuthLoginResult", []string{"onSuccess", "onChallenge", "onFail", "response"}, (*Runtime).executeAuthLoginResultMethod)

	// MFA
	r.registerNative("MFA", []string{"generateTOTP", "verifyTOTP", "generateRecoveryCodes", "verifyRecoveryCode"}, (*Runtime).executeMFAMethod)
	r.Variables["MFA"] = &Instance{Class: r.Classes["MFA"], Fields: make(map[string]interface{})}

	// TwoFactor
	r.registerNative("TwoFactor", []string{"verify", "required"}, (*Runtime).executeTwoFactorMethod)
	r.Variables["TwoFactor"] = &Instance{Class: r.Classes["TwoFactor"], Fields: make(map[string]interface{})}

	// System
	r.registerNative("System", []string{"env", "Run", "load_driver", "driver_call", "log", "sleep", "now"}, (*Runtime).executeSystemMethod)
	r.Variables["System"] = &Instance{Class: r.Classes["System"], Fields: make(map[string]interface{})}

	// Plugin (JP v2 plugin runtime bridge)
	r.registerNative("Plugin", []string{"call", "stream", "path", "platform"}, (*Runtime).executePluginMethod)
	r.Variables["Plugin"] = &Instance{Class: r.Classes["Plugin"], Fields: make(map[string]interface{})}

	// Cron
	r.registerNative("Cron", []string{"schedule", "runDue"}, (*Runtime).executeCronMethod)
	r.Variables["Cron"] = &Instance{Class: r.Classes["Cron"], Fields: make(map[string]interface{})}

	// Task
	r.registerNative("Task", []string{"on_request"}, (*Runtime).executeTaskMethod)
	r.Variables["Task"] = &Instance{Class: r.Classes["Task"], Fields: make(map[string]interface{})}

	// View
	r.registerNative("View", []string{"render", "exists", "share"}, (*Runtime).executeViewMethod)
	r.Variables["View"] = &Instance{Class: r.Classes["View"], Fields: make(map[string]interface{})}

	// Router
	r.registerNative("Router", []string{"get", "post", "put", "patch", "delete", "head", "options", "query", "any", "match", "api", "ws", "group", "middleware", "registerMiddleware", "end"}, (*Runtime).executeRouterMethod)
	r.Variables["Router"] = &Instance{Class: r.Classes["Router"], Fields: make(map[string]interface{})}

	// Redirect (PHP-style convenience helper: Redirect::to("url", 302))
	r.registerNative("Redirect", []string{"to"}, (*Runtime).executeRedirectMethod)
	r.Variables["Redirect"] = &Instance{Class: r.Classes["Redirect"], Fields: make(map[string]interface{})}

	// Request
	r.registerNative("Request", []string{"input", "post", "all", "except", "file", "hasFile", "hasfile", "has", "cookie", "root", "header", "isMethod", "ismethod", "method", "path", "url", "uri", "ip", "userAgent", "useragent", "bearerToken", "bearertoken"}, (*Runtime).executeRequestMethod)
	r.Variables["Request"] = &Instance{Class: r.Classes["Request"], Fields: make(map[string]interface{})}

	// Response
	r.registerNative("Response", []string{"json", "error", "redirect", "back", "raw", "stream", "download"}, (*Runtime).executeResponseMethod)
	r.Variables["Response"] = &Instance{Class: r.Classes["Response"], Fields: make(map[string]interface{})}

	// WebResponse (replaces RedirectResponse)
	r.registerNative("WebResponse", []string{"with", "withCookie", "withHeader", "status"}, (*Runtime).executeWebResponseMethod)

	// WebSocket
	r.registerNative("WebSocket", []string{"broadcast", "send", "subscribe", "unsubscribe", "publish", "subscriberCount", "onMessage", "onClose", "close"}, (*Runtime).executeWebSocketMethod)
	r.Variables["WebSocket"] = &Instance{Class: r.Classes["WebSocket"], Fields: make(map[string]interface{})}

	// Schema
	r.registerNative("Schema", []string{"create", "table", "rename", "drop", "dropIfExists", "hasTable", "hasColumn", "hasForeign"}, (*Runtime).executeSchemaMethod)
	r.Variables["Schema"] = &Instance{Class: r.Classes["Schema"], Fields: make(map[string]interface{})}

	// Blueprint
	blueprintMethods := []string{"id", "increments", "integer", "tinyInteger", "smallInteger", "mediumInteger", "bigInteger", "unsignedInteger", "unsignedBigInteger", "float", "double", "decimal", "char", "string", "text", "mediumText", "longText", "date", "dateTime", "time", "timestamp", "timestamps", "softDeletes", "boolean", "json", "enum", "nullable", "unsigned", "unique", "default", "comment", "after", "dropColumn", "renameColumn", "index", "uniqueIndex", "dropIndex", "foreign", "references", "on", "onDelete", "onUpdate", "dropForeign"}
	r.registerNative("Blueprint", blueprintMethods, (*Runtime).executeBlueprintMethod)

	// Redis
	r.registerNative("Redis", []string{"connect", "set", "get", "del", "has", "forget", "ttl", "flush"}, (*Runtime).executeRedisMethod)
	r.Variables["Redis"] = &Instance{Class: r.Classes["Redis"], Fields: make(map[string]interface{})}

	// Migration
	r.registerNative("Migration", []string{}, nil)

	// Middleware
	r.registerNative("Middleware", []string{}, nil)

	// Math
	r.registerNativeDefinitions("Math", migratedNativeMethods["Math"], (*Runtime).executeMathMethod)
	r.Variables["Math"] = &Instance{Class: r.Classes["Math"], Fields: make(map[string]interface{})}

	// Session
	r.registerNative("Session", []string{"get", "put", "has", "forget", "all"}, (*Runtime).executeSessionMethod)
	r.Variables["Session"] = &Instance{Class: r.Classes["Session"], Fields: make(map[string]interface{})}

	// UUID
	r.registerNativeDefinitions("UUID", migratedNativeMethods["UUID"], (*Runtime).executeUUIDMethod)
	r.Variables["UUID"] = &Instance{Class: r.Classes["UUID"], Fields: make(map[string]interface{})}

	// UserStorage is canonical Pure Joss standard library (std/storage/storage.joss)
	// r.registerNative("UserStorage", []string{"put", "get", "getToFile", "delete", "path", "url"}, (*Runtime).executeUserStorageMethod)
	// r.Variables["UserStorage"] = &Instance{Class: r.Classes["UserStorage"], Fields: make(map[string]interface{})}

	// SQLite (Native)
	r.registerNative("SQLite", []string{"open", "query", "close"}, (*Runtime).executeSQLiteMethod)
	r.Variables["SQLite"] = &Instance{Class: r.Classes["SQLite"], Fields: make(map[string]interface{})}

	// Zip (Native)
	r.registerNativeDefinitions("Zip", migratedNativeMethods["Zip"], (*Runtime).executeZipMethod)
	r.Variables["Zip"] = &Instance{Class: r.Classes["Zip"], Fields: make(map[string]interface{})}

	// JSON
	r.registerNativeDefinitions("JSON", migratedNativeMethods["JSON"], (*Runtime).executeJSONMethod)
	r.Variables["JSON"] = &Instance{Class: r.Classes["JSON"], Fields: make(map[string]interface{})}

	// Markdown
	r.registerNativeDefinitions("Markdown", migratedNativeMethods["Markdown"], (*Runtime).executeMarkdownMethod)
	r.Variables["Markdown"] = &Instance{Class: r.Classes["Markdown"], Fields: make(map[string]interface{})}

	// Cache (Native)
	r.registerNative("Cache", []string{"put", "get", "has", "forget"}, (*Runtime).executeCacheMethod)
	r.Variables["Cache"] = &Instance{Class: r.Classes["Cache"], Fields: make(map[string]interface{})}

	// Memory (Native Diagnostics & GC Control)
	r.registerNativeDefinitions("Memory", migratedNativeMethods["Memory"], (*Runtime).executeMemoryMethod)
	r.Variables["Memory"] = &Instance{Class: r.Classes["Memory"], Fields: make(map[string]interface{})}

	// Http (General-purpose HTTP client)
	r.registerNative("Http", []string{"get", "post", "put", "patch", "delete", "head", "options", "json", "request"}, (*Runtime).executeHttpMethod)
	r.Variables["Http"] = &Instance{Class: r.Classes["Http"], Fields: make(map[string]interface{})}

	// SmtpClient (Native SMTP Engine)
	r.registerNative("SmtpClient", []string{"auth", "secure", "timeout", "send", "lastError"}, (*Runtime).executeSmtpClientMethod)
	r.Variables["SmtpClient"] = &Instance{Class: r.Classes["SmtpClient"], Fields: make(map[string]interface{})}

	// Stream (Native - Instantiated by Server)
	r.registerNative("Stream", []string{"send", "close"}, (*Runtime).executeStreamMethod)

	// Process (Native Execution)
	r.registerNative("Process", []string{"constructor", "start", "wait", "kill", "pid", "stdin", "stdout_chan", "stderr_chan"}, (*Runtime).executeProcessMethod)

	// Server Control
	r.registerNative("Server", []string{"start", "spawn"}, (*Runtime).executeServerControlMethod)
	r.Variables["Server"] = &Instance{Class: r.Classes["Server"], Fields: make(map[string]interface{})}

	// Lang (I18n)
	r.registerNativeDefinitions("Lang", migratedNativeMethods["Lang"], (*Runtime).executeLangMethod)
	r.Variables["Lang"] = &Instance{Class: r.Classes["Lang"], Fields: make(map[string]interface{})}

	// SEO
	r.registerNative("SEO", []string{"title", "description", "keywords", "og", "canonical", "meta", "render"}, (*Runtime).executeSEOMethod)
	r.Variables["SEO"] = &Instance{Class: r.Classes["SEO"], Fields: make(map[string]interface{})}

	// Sitemap
	r.registerNative("Sitemap", []string{"add", "provider", "exclude", "generate", "xsl"}, (*Runtime).executeSitemapMethod)
	r.Variables["Sitemap"] = &Instance{Class: r.Classes["Sitemap"], Fields: make(map[string]interface{})}

	// IndexNow
	r.registerNative("IndexNow", []string{"key", "enabled", "submit", "keyLocation"}, (*Runtime).executeIndexNowMethod)
	r.Variables["IndexNow"] = &Instance{Class: r.Classes["IndexNow"], Fields: make(map[string]interface{})}

	// Console (Terminal styling & ANSI colors)
	r.registerNativeDefinitions("Console", migratedNativeMethods["Console"], (*Runtime).executeConsoleMethod)
	r.Variables["Console"] = &Instance{Class: r.Classes["Console"], Fields: make(map[string]interface{})}

	// Exception
	r.registerNative("Exception", []string{"constructor", "getMessage", "getCode"}, (*Runtime).executeExceptionMethod)

	// FileStream, StreamReader, StreamWriter (Stream I/O)
	r.registerNativeDefinitions("FileStream", migratedNativeMethods["FileStream"], (*Runtime).executeFileStreamMethod)
	r.Variables["FileStream"] = &Instance{Class: r.Classes["FileStream"], Fields: make(map[string]interface{})}
	r.registerNativeDefinitions("StreamReader", migratedNativeMethods["StreamReader"], (*Runtime).executeStreamReaderMethod)
	r.Variables["StreamReader"] = &Instance{Class: r.Classes["StreamReader"], Fields: make(map[string]interface{})}
	r.registerNativeDefinitions("StreamWriter", migratedNativeMethods["StreamWriter"], (*Runtime).executeStreamWriterMethod)
	r.Variables["StreamWriter"] = &Instance{Class: r.Classes["StreamWriter"], Fields: make(map[string]interface{})}

	// Socket (Low-Level Networking)
	r.registerNativeDefinitions("Socket", migratedNativeMethods["Socket"], (*Runtime).executeSocketMethod)
	r.Variables["Socket"] = &Instance{Class: r.Classes["Socket"], Fields: make(map[string]interface{})}

	// DateTime, DateInterval (Object-Oriented Date & Time)
	r.registerNativeDefinitions("DateTime", migratedNativeMethods["DateTime"], (*Runtime).executeDateTimeMethod)
	r.Variables["DateTime"] = &Instance{Class: r.Classes["DateTime"], Fields: make(map[string]interface{})}
	r.registerNativeDefinitions("DateInterval", migratedNativeMethods["DateInterval"], (*Runtime).executeDateIntervalMethod)
	r.Variables["DateInterval"] = &Instance{Class: r.Classes["DateInterval"], Fields: make(map[string]interface{})}

	// Mutex, RWMutex, WaitGroup (Concurrency & Synchronization)
	r.registerNativeDefinitions("Mutex", migratedNativeMethods["Mutex"], (*Runtime).executeMutexMethod)
	r.registerNativeDefinitions("RWMutex", migratedNativeMethods["RWMutex"], (*Runtime).executeRWMutexMethod)
	r.registerNativeDefinitions("WaitGroup", migratedNativeMethods["WaitGroup"], (*Runtime).executeWaitGroupMethod)

	// Window (Desktop GUI & GPU Canvas)
	r.registerNativeDefinitions("Window", migratedNativeMethods["Window"], (*Runtime).executeWindowMethod)
	r.Variables["Window"] = &Instance{Class: r.Classes["Window"], Fields: make(map[string]interface{})}

	// ByteBuffer & StringBuilder (Phase 1 Memory & Buffer Foundations)
	r.registerNativeDefinitions("ByteBuffer", migratedNativeMethods["ByteBuffer"], (*Runtime).executeByteBufferMethod)
	r.Variables["ByteBuffer"] = &Instance{Class: r.Classes["ByteBuffer"], Fields: make(map[string]interface{})}
	r.registerNativeDefinitions("StringBuilder", migratedNativeMethods["StringBuilder"], (*Runtime).executeStringBuilderMethod)
	r.Variables["StringBuilder"] = &Instance{Class: r.Classes["StringBuilder"], Fields: make(map[string]interface{})}
}

const ansiReset = "\033[0m"

var consoleAnsiCodes = map[string]string{
	"green":   "\033[32m",
	"red":     "\033[31m",
	"yellow":  "\033[33m",
	"blue":    "\033[34m",
	"cyan":    "\033[36m",
	"magenta": "\033[35m",
	"gray":    "\033[90m",
	"bold":    "\033[1m",
}

func (r *Runtime) executeConsoleMethod(instance *Instance, method string, args []interface{}) interface{} {
	text := ""
	if len(args) > 0 {
		text = fmt.Sprint(args[0])
	}

	if code, ok := consoleAnsiCodes[method]; ok {
		if len(args) == 0 {
			return code
		}
		return code + text + ansiReset
	}

	switch method {
	case "clear":
		return "\033[2J\033[H"
	case "color":
		if len(args) >= 2 {
			code := fmt.Sprint(args[1])
			return "\033[" + code + "m" + text + ansiReset
		}
		return text
	case "log":
		fmt.Println(text)
		return nil
	}
	return text
}

func (r *Runtime) executeExceptionMethod(instance *Instance, method string, args []interface{}) interface{} {
	if instance == nil {
		return nil
	}
	switch method {
	case "constructor":
		if len(args) > 0 {
			instance.Fields["message"] = args[0]
		} else {
			instance.Fields["message"] = ""
		}
		if len(args) > 1 {
			instance.Fields["code"] = args[1]
		} else {
			instance.Fields["code"] = int64(0)
		}
		return instance
	case "getMessage":
		if msg, ok := instance.Fields["message"]; ok {
			return msg
		}
		return ""
	case "getCode":
		if code, ok := instance.Fields["code"]; ok {
			return code
		}
		return int64(0)
	default:
		return nil
	}
}

func (r *Runtime) executeNativeMethod(instance *Instance, method string, args []interface{}) interface{} {
	// Traverse class hierarchy (bottom-up)
	currentClass := instance.Class
	for currentClass != nil {
		className := currentClass.Name.Value
		// The reference evaluator owns OS entropy and callback-backed WebSocket
		// instances. Native Joss handlers expect raw memory and physical sockets.
		if owner := r.Functions["__joss_host_"+className+"_"+method]; className != "UUID" && className != "WebSocket" && owner != nil && owner.Body != nil {
			required := 0
			for _, parameter := range owner.Parameters {
				if parameter.DefaultValue == nil {
					required++
				}
			}
			if len(args) >= required && len(args) <= len(owner.Parameters) {
				return r.callMethodEvaluatedWithPlan(owner, nil, args, nil, r.planForMethod(owner))
			}
		}

		// Optimize: Check simple map lookup
		if handler, ok := r.NativeHandlers[className]; ok {
			if handler != nil {
				// PASS 'r' (the current runtime) as the first argument
				return handler(r, instance, method, args)
			}
		}

		// Move to parent
		if currentClass.SuperClass != nil {
			if parent, ok := r.Classes[currentClass.SuperClass.Value]; ok {
				currentClass = parent
			} else {
				break
			}
		} else {
			break
		}
	}
	return nil
}
