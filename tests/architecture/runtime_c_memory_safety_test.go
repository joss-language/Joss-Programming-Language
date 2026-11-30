package architecture_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestArchitecture_RuntimeCMiniGCIsPolicyBridgeOnly(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "native", "joss_rt.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	content := string(raw)
	for _, forbidden := range []string{
		"gc_ptr_table_rebuild",
		"gc_ptr_table_insert",
		"gc_find_header",
		"gc_trace_children",
		"gc_free_object",
		"JossGCWorklist",
	} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("C runtime reintroduced Mini-GC semantics %q; ownership belongs to std/mem/gc.joss", forbidden)
		}
	}
	for _, required := range []string{
		"joss_gc_set_alloc_policy",
		"joss_gc_set_scan_policy",
		"joss_gc_set_roots_policy",
		"joss_gc_set_trace_policy",
		"joss_gc_set_sweep_policy",
	} {
		if !strings.Contains(content, required) {
			t.Fatalf("C Mini-GC ABI bridge is missing %q", required)
		}
	}
}

func TestArchitecture_RuntimeCArenaIsPolicyBridgeOnly(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "native", "joss_rt.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	content := string(raw)
	for _, forbidden := range []string{
		"arena_new_chunk",
		"arena->default_chunk_cap",
		"arena->head",
		"JossArenaChunk* cur",
		"JossReqTrackList",
		"joss_req_track_ptr",
		"joss_req_retrack_addr",
		"joss_req_untrack_ptr",
	} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("C runtime reintroduced arena ownership %q; ownership belongs to std/mem/arena.joss or Rust", forbidden)
		}
	}
	if !strings.Contains(content, "joss_arena_set_policy") {
		t.Fatal("C arena ABI bridge is missing joss_arena_set_policy")
	}
}

func TestArchitecture_CacheOwnershipAndTTLLiveInJoss(t *testing.T) {
	ownerPath := filepath.Join("..", "..", "std", "system", "cache.joss")
	raw, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatalf("read %s: %v", ownerPath, err)
	}
	owner := string(raw)
	for _, required := range []string{
		"func __joss_host_Cache_put(",
		"func __joss_host_Cache_get(",
		"func __joss_host_Cache_has(",
		"func __joss_host_Cache_forget(",
		"joss_owned_scope_begin()",
		"joss_owned_scope_destroy(",
		"map<string, int> $expiry",
		"map<string, int> $owners",
	} {
		if !strings.Contains(owner, required) {
			t.Fatalf("pure-Joss Cache policy is missing %q", required)
		}
	}
	cPath := filepath.Join("..", "..", "runtime", "native", "joss_services_rt.inc")
	cRaw, err := os.ReadFile(cPath)
	if err != nil {
		t.Fatalf("read %s: %v", cPath, err)
	}
	for _, legacy := range []string{"fn_Cache_put(", "fn_Cache_get(", "fn_Cache_has(", "fn_Cache_forget(", "g_joss_cache_values"} {
		if strings.Contains(string(cRaw), legacy) {
			t.Fatalf("legacy C Cache policy must stay deleted: %s", legacy)
		}
	}
}

func TestArchitecture_JSONVerificationLivesInJoss(t *testing.T) {
	ownerPath := filepath.Join("..", "..", "std", "json", "decoder.joss")
	raw, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatalf("read %s: %v", ownerPath, err)
	}
	owner := string(raw)
	for _, required := range []string{"func verify(", "func __joss_builtin_json_verify("} {
		if !strings.Contains(owner, required) {
			t.Fatalf("pure-Joss JSON verification is missing %q", required)
		}
	}
	cPath := filepath.Join("..", "..", "runtime", "native", "joss_web_rt.c")
	cRaw, err := os.ReadFile(cPath)
	if err != nil {
		t.Fatalf("read %s: %v", cPath, err)
	}
	if strings.Contains(string(cRaw), "joss_json_verify(") {
		t.Fatal("JSON verification policy must not be reintroduced in C")
	}
}

func TestArchitecture_PublicJSONSerializationLivesInJoss(t *testing.T) {
	ownerPath := filepath.Join("..", "..", "std", "json", "encoder.joss")
	raw, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatalf("read %s: %v", ownerPath, err)
	}
	owner := string(raw)
	for _, required := range []string{
		"class JSONEncoder",
		"func __joss_builtin_json_encode(",
		"func __joss_builtin_json(",
	} {
		if !strings.Contains(owner, required) {
			t.Fatalf("pure-Joss JSON serialization is missing %q", required)
		}
	}
	cPath := filepath.Join("..", "..", "runtime", "native", "joss_web_rt.c")
	cRaw, err := os.ReadFile(cPath)
	if err != nil {
		t.Fatalf("read %s: %v", cPath, err)
	}
	cSource := string(cRaw)
	for _, forbidden := range []string{"const char* joss_json(", "const char* joss_json_encode("} {
		if strings.Contains(cSource, forbidden) {
			t.Fatalf("public JSON policy must not be reintroduced in C: %q", forbidden)
		}
	}
}

func TestArchitecture_SitemapPolicyLivesInJoss(t *testing.T) {
	ownerPath := filepath.Join("..", "..", "std", "http", "sitemap_host.joss")
	raw, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatalf("read %s: %v", ownerPath, err)
	}
	owner := string(raw)
	for _, required := range []string{
		"func __joss_host_Sitemap_add(",
		"func __joss_host_Sitemap_provider(",
		"func __joss_host_Sitemap_exclude(",
		"func __joss_host_Sitemap_generate(",
		"func __joss_host_Sitemap_xsl(",
	} {
		if !strings.Contains(owner, required) {
			t.Fatalf("pure-Joss Sitemap policy is missing %q", required)
		}
	}
	cPath := filepath.Join("..", "..", "runtime", "native", "joss_builtins_rt.inc")
	cRaw, err := os.ReadFile(cPath)
	if err != nil {
		t.Fatalf("read %s: %v", cPath, err)
	}
	for _, forbidden := range []string{
		"fn_Sitemap_add(", "fn_Sitemap_provider(", "fn_Sitemap_exclude(",
		"fn_Sitemap_generate(", "g_sitemap_entries", "g_sitemap_providers",
	} {
		if strings.Contains(string(cRaw), forbidden) {
			t.Fatalf("legacy C Sitemap policy must stay deleted: %s", forbidden)
		}
	}
}

func TestArchitecture_MemoryClassPolicyLivesInJoss(t *testing.T) {
	legacy := filepath.Join("..", "..", "runtime", "native", "joss_memory_rt.inc")
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy C memory policy module must stay deleted: %s", legacy)
	}
	jossPath := filepath.Join("..", "..", "std", "mem", "diagnostics.joss")
	raw, err := os.ReadFile(jossPath)
	if err != nil {
		t.Fatalf("read %s: %v", jossPath, err)
	}
	policy := string(raw)
	for _, method := range []string{"rss", "arenaUsed", "gcStats", "gcCollect", "trim", "sizeOf", "snapshot", "diff", "report", "checkGrowth"} {
		owner := "__joss_host_Memory_" + method
		if !strings.Contains(policy, "func "+owner+"(") {
			t.Fatalf("Memory::%s policy must have a pure-Joss owner %s", method, owner)
		}
	}
	cPath := filepath.Join("..", "..", "runtime", "native", "joss_rt.c")
	cRaw, err := os.ReadFile(cPath)
	if err != nil {
		t.Fatalf("read %s: %v", cPath, err)
	}
	for _, legacySymbol := range []string{"fn_Memory_rss", "fn_Memory_arenaUsed", "fn_Memory_gcStats", "fn_Memory_gcCollect", "fn_Memory_trim", "fn_Memory_sizeOf", "fn_Memory_snapshot", "fn_Memory_diff", "fn_Memory_report", "fn_Memory_checkGrowth"} {
		if strings.Contains(string(cRaw), legacySymbol+"(") {
			t.Fatalf("legacy C Memory policy symbol %s must stay deleted", legacySymbol)
		}
	}
}

func TestArchitecture_ZipPolicyLivesInJossAndRust(t *testing.T) {
	legacy := filepath.Join("..", "..", "runtime", "native", "joss_zip_rt.inc")
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy C ZIP adapter must stay deleted: %s", legacy)
	}
	ownerPath := filepath.Join("..", "..", "std", "system", "zip_host.joss")
	raw, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatalf("read %s: %v", ownerPath, err)
	}
	owner := string(raw)
	if !strings.Contains(owner, "func __joss_host_Zip_extract(") || !strings.Contains(owner, "__joss_zip_extract(") {
		t.Fatal("Zip::extract policy must remain in Joss and delegate only its low-level primitive")
	}
	rustPath := filepath.Join("..", "..", "runtime", "rust", "src", "zip_rt.rs")
	rustRaw, err := os.ReadFile(rustPath)
	if err != nil {
		t.Fatalf("read %s: %v", rustPath, err)
	}
	if !strings.Contains(string(rustRaw), "joss_rs_zip_extract") {
		t.Fatal("Rust ZIP primitive joss_rs_zip_extract is missing")
	}
}

func TestArchitecture_JWTAndTOTPPolicyLivesInJossAndRust(t *testing.T) {
	ownerPath := filepath.Join("..", "..", "std", "auth", "crypto_host.joss")
	raw, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatalf("read %s: %v", ownerPath, err)
	}
	owner := string(raw)
	for _, name := range []string{"jwt_sign", "jwt_verify", "totp_generate", "totp_verify"} {
		if !strings.Contains(owner, "func __joss_builtin_"+name+"(") {
			t.Fatalf("%s policy must have a pure-Joss builtin owner", name)
		}
		if !strings.Contains(owner, "joss_rs_"+name+"(") {
			t.Fatalf("%s owner must delegate only its low-level primitive to Rust", name)
		}
	}

	legacy := filepath.Join("..", "..", "runtime", "native", "joss_crypto_rt.c")
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy C crypto adapter must stay deleted: %s", legacy)
	}
}

func TestArchitecture_SHA256PolicyLivesInJossAndRust(t *testing.T) {
	ownerPath := filepath.Join("..", "..", "std", "auth", "crypto_host.joss")
	raw, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatalf("read %s: %v", ownerPath, err)
	}
	owner := string(raw)
	if !strings.Contains(owner, "func __joss_builtin_sha256(") || !strings.Contains(owner, "joss_rs_sha256(") {
		t.Fatal("sha256 policy must remain in Joss and delegate only its low-level primitive to Rust")
	}
	for _, name := range []string{"password_hash", "password_verify"} {
		if !strings.Contains(owner, "func __joss_builtin_"+name+"(") {
			t.Fatalf("%s policy must have a pure-Joss builtin owner", name)
		}
	}
}

func TestArchitecture_CronExpressionPolicyLivesInJoss(t *testing.T) {
	ownerPath := filepath.Join("..", "..", "std", "system", "cron_host.joss")
	raw, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatalf("read %s: %v", ownerPath, err)
	}
	owner := string(raw)
	for _, required := range []string{"class CronExpr", "func __joss_cron_matches_raw(", "CronExpr::isValid", "CronExpr::matches"} {
		if !strings.Contains(owner, required) {
			t.Fatalf("pure-Joss Cron expression policy is missing %q", required)
		}
	}
	legacy := filepath.Join("..", "..", "runtime", "native", "joss_cron_rt.inc")
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy C Cron scheduler must stay deleted: %s", legacy)
	}
	schedulerPath := filepath.Join("..", "..", "std", "system", "cron_scheduler.joss")
	schedulerRaw, err := os.ReadFile(schedulerPath)
	if err != nil {
		t.Fatalf("read %s: %v", schedulerPath, err)
	}
	scheduler := string(schedulerRaw)
	for _, required := range []string{"func __joss_host_Cron_schedule(", "func __joss_host_Cron_runDue(", "func __joss_runtime_shutdown(", "JossCronScheduler::shutdown", "await($ticker)", "$callback()"} {
		if !strings.Contains(scheduler, required) {
			t.Fatalf("pure-Joss Cron scheduler is missing %q", required)
		}
	}
}

func TestArchitecture_FutureOwnsClosureUntilAwait(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "native", "joss_concurrency_rt.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := string(raw)
	for _, required := range []string{"JOSS_FUTURE_MAGIC", "closure_ref", "rust_handle", "joss_policy_free(future)"} {
		if !strings.Contains(src, required) {
			t.Fatalf("Future ABI ownership is missing %q", required)
		}
	}
}

func TestArchitecture_HTTPRequestEndReleasesWorkerArena(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "native", "joss_web_rt.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := string(raw)
	start := strings.Index(src, "void joss___joss_http_request_end(void)")
	if start < 0 {
		t.Fatal("HTTP request-end lifecycle function is missing")
	}
	end := strings.Index(src[start:], "\n}")
	if end < 0 {
		t.Fatal("HTTP request-end lifecycle function is malformed")
	}
	body := src[start : start+end]
	if !strings.Contains(body, "joss_req_arena_release()") {
		t.Fatal("long-lived HTTP workers must destroy their request arena instead of retaining one arena per worker")
	}
}

func TestArchitecture_RuntimeCDoesNotOwnPermanentObjectSlabs(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "native", "joss_rt.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := string(raw)
	for _, forbidden := range []string{
		"g_tls_str_slab",
		"g_tls_map_slab",
		"g_tls_nom_slab",
		"allocating map slab",
		"nominal object slab",
	} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("runtime C must not retain permanent allocation slab %q; allocation ownership belongs to Joss", forbidden)
		}
	}
}

func TestArchitecture_RuntimeCOwnedScopeUsesJossPolicy(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "native", "joss_rt.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := string(raw)
	for _, required := range []string{
		"joss_owned_scope_set_policy",
		"g_joss_owned_scope_create_policy",
		"g_joss_owned_scope_destroy_policy",
	} {
		if !strings.Contains(src, required) {
			t.Fatalf("owned-scope ABI bridge is missing Joss policy hook %q", required)
		}
	}
}

func TestArchitecture_RuntimeCBufferUsesJossOwnershipPolicy(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "native", "joss_rt.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := string(raw)
	for _, required := range []string{
		"joss_buffer_set_policy",
		"g_joss_buffer_create_policy",
		"g_joss_buffer_grow_policy",
		"g_joss_buffer_destroy_policy",
	} {
		if !strings.Contains(src, required) {
			t.Fatalf("ByteBuffer ABI bridge is missing Joss ownership hook %q", required)
		}
	}
}

func TestArchitecture_RuntimeCRawHeapIsJossPolicyBridgeOnly(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "native", "joss_rt.c")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := string(raw)
	for _, required := range []string{
		"joss_raw_memory_set_policy",
		"g_joss_raw_allocate_policy",
		"g_joss_raw_resize_policy",
		"g_joss_raw_reallocate_policy",
		"g_joss_raw_release_policy",
	} {
		if !strings.Contains(src, required) {
			t.Fatalf("raw-memory ABI bridge is missing Joss policy hook %q", required)
		}
	}
	rawCalls := regexp.MustCompile(`\b(?:malloc|calloc|realloc|free)\s*\(`).FindAllStringIndex(src, -1)
	if len(rawCalls) != 5 {
		t.Fatalf("joss_rt.c must keep exactly five bootstrap libc calls inside the raw-policy bridge, got %d", len(rawCalls))
	}
}

func TestArchitecture_AllNativeHeapCallsRouteThroughJossPolicy(t *testing.T) {
	path := filepath.Join("..", "..", "runtime", "native", "joss_rt.h")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := string(raw)
	for _, macro := range []string{
		"#define malloc(size)",
		"#define calloc(count, size)",
		"#define realloc(ptr, size)",
		"#define free(ptr)",
	} {
		if !strings.Contains(src, macro) {
			t.Fatalf("native heap operation is not routed through Joss policy: %s", macro)
		}
	}
	for _, file := range []string{
		"joss_web_rt.c",
		"joss_db_rt.c",
		"joss_concurrency_rt.c",
		"joss_gui_rt.c",
	} {
		modulePath := filepath.Join("..", "..", "runtime", "native", file)
		moduleRaw, readErr := os.ReadFile(modulePath)
		if readErr != nil {
			t.Fatalf("read %s: %v", modulePath, readErr)
		}
		if !strings.Contains(string(moduleRaw), "#define JOSS_USE_RAW_POLICY_MACROS 1") {
			t.Fatalf("%s does not opt into the Joss raw-memory policy", file)
		}
	}
}

// TestArchitecture_RuntimeCMemorySafetyGate analyzes every C11 runtime source
// file in runtime/native/*.c and *.inc and hard-fails the test suite (blocking
// CI and builds) if any banned unsafe C function, leaky per-request allocation
// pattern, unbalanced StringBuilder/FILE resource, or unapproved raw heap
// allocation is introduced.
func TestArchitecture_RuntimeCMemorySafetyGate(t *testing.T) {
	rtDir := filepath.Join("..", "..", "runtime", "native")
	entries, err := os.ReadDir(rtDir)
	if err != nil {
		t.Fatalf("failed reading runtime/native: %v", err)
	}

	// 1. Banned unsafe C functions (zero tolerance)
	bannedUnsafeRe := regexp.MustCompile(`\b(gets|strcpy|strcat|sprintf|vsprintf|alloca|valloc|strdup|strndup)\s*\(`)
	// 2. Banned return of persistent joss_web_strdup directly to Joss callers
	//    (must use joss_req_strdup unless annotated /* joss-mem: persistent-ok */)
	returnWebStrdupRe := regexp.MustCompile(`\breturn\b[^;]*\bjoss_web_strdup\s*\(`)
	// 3. Raw heap allocation ratchet per file (exact audited ceiling — prevents
	//    introducing new unreviewed malloc/calloc/realloc calls in runtime/native/)
	rawAllocRe := regexp.MustCompile(`\b(malloc|calloc|realloc)\s*\(`)
	// 4. Function header matcher for per-function resource balance checks
	funcHeaderRe := regexp.MustCompile(`^(?:static\s+)?(?:inline\s+)?[A-Za-z_][A-Za-z0-9_\s\*]+\s+([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)\s*\{`)
	sbNewRe := regexp.MustCompile(`\bjoss_sb_new\s*\(`)
	sbFreeRe := regexp.MustCompile(`\bjoss_sb_free\s*\(`)
	sbToStringRetRe := regexp.MustCompile(`char\*\s+([A-Za-z_][A-Za-z0-9_]*)\s*=\s*joss_sb_to_string\s*\(`)
	fopenRe := regexp.MustCompile(`\bfopen\s*\(`)
	fcloseRe := regexp.MustCompile(`\bfclose\s*\(`)
	lockRe := regexp.MustCompile(`\bjoss_global_lock\s*\(`)
	unlockRe := regexp.MustCompile(`\bjoss_global_unlock\s*\(`)
	arenaPauseRe := regexp.MustCompile(`\bjoss_req_arena_pause\s*\(`)
	arenaResumeRe := regexp.MustCompile(`\bjoss_req_arena_resume\s*\(`)
	scopeBeginRe := regexp.MustCompile(`\bjoss_owned_scope_begin\s*\(`)
	scopeEndRe := regexp.MustCompile(`\bjoss_owned_scope_end\s*\(`)
	bufNewRe := regexp.MustCompile(`\bjoss_buf_new\s*\(`)
	bufFreeRe := regexp.MustCompile(`\bjoss_buf_free\s*\(`)
	sqlitePrepRe := regexp.MustCompile(`\bsqlite3_prepare_v2\s*\(`)
	sqliteFinRe := regexp.MustCompile(`\bsqlite3_finalize\s*\(`)
	evpNewRe := regexp.MustCompile(`\bEVP_MD_CTX_new\s*\(`)
	evpFreeRe := regexp.MustCompile(`\bEVP_MD_CTX_free\s*\(`)
	bioNewRe := regexp.MustCompile(`\bBIO_new_mem_buf\s*\(`)
	bioFreeRe := regexp.MustCompile(`\bBIO_free\s*\(`)
	bcryptAlgOpenRe := regexp.MustCompile(`\bBCryptOpenAlgorithmProvider\s*\(`)
	bcryptAlgCloseRe := regexp.MustCompile(`\bBCryptCloseAlgorithmProvider\s*\(`)
	bcryptHashCreateRe := regexp.MustCompile(`\bBCryptCreateHash\s*\(`)
	bcryptHashDestroyRe := regexp.MustCompile(`\bBCryptDestroyHash\s*\(`)
	pthreadLockRe := regexp.MustCompile(`\bpthread_mutex_lock\s*\(`)
	pthreadUnlockRe := regexp.MustCompile(`\bpthread_mutex_unlock\s*\(`)
	winLockRe := regexp.MustCompile(`\bEnterCriticalSection\s*\(`)
	winUnlockRe := regexp.MustCompile(`\bLeaveCriticalSection\s*\(`)
	mmapRe := regexp.MustCompile(`\bmmap\s*\(`)
	munmapRe := regexp.MustCompile(`\bmunmap\s*\(`)
	pqExecRe := regexp.MustCompile(`\bPQexec(?:Params)?\s*\(`)
	pqClearRe := regexp.MustCompile(`\bPQclear\s*\(`)
	mysqlStmtInitRe := regexp.MustCompile(`\bmysql_stmt_init\s*\(`)
	mysqlStmtCloseRe := regexp.MustCompile(`\bmysql_stmt_close\s*\(`)
	popenRe := regexp.MustCompile(`\bpopen\s*\(`)
	pcloseRe := regexp.MustCompile(`\bpclose\s*\(`)
	createPipeRe := regexp.MustCompile(`\bCreatePipe\s*\(`)
	closeHandleRe := regexp.MustCompile(`\bCloseHandle\s*\(`)
	redisConnRe := regexp.MustCompile(`\bjoss_redis_connect_fd\s*\(`)
	redisCloseRe := regexp.MustCompile(`\bjoss_redis_close_fd\s*\(`)
	cryptDecodeAllocRe := regexp.MustCompile(`\bCRYPT_DECODE_ALLOC_FLAG\b`)
	localFreeRe := regexp.MustCompile(`\bLocalFree\s*\(`)
	selfReallocRe := regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_>.-]*)\s*=\s*(?:\([^)]+\)\s*)?realloc\s*\(\s*([A-Za-z_][A-Za-z0-9_>.-]*)\s*,`)

	// Audited raw malloc/calloc/realloc ceiling per file.
	// To add new allocations in runtime/native/, prefer joss_req_alloc /
	// joss_req_alloc_zeroed / joss_sb_to_req_string / JossOwnedScope instead.
	maxRawAllocs := map[string]int{
		"joss_rt.c":                  32,
		"joss_web_rt.c":              17,
		"joss_services_rt.inc":       5,
		"joss_ws_rt.inc":             7,
		"joss_plugin_rt.inc":         0,
		"joss_builtins_rt.inc":       10,
		"joss_session_rt.inc":        5,
		"joss_concurrency_rt.c":      14,
		"joss_db_rt.c":               16,
		"joss_db_wire.inc":           20,
		"joss_crypto_primitives.inc": 2,
		"joss_gui_rt.c":              5,
	}

	var violations []string
	scannedFiles := 0

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasSuffix(name, "_test.c") {
			continue
		}
		if !strings.HasSuffix(name, ".c") && !strings.HasSuffix(name, ".inc") {
			continue
		}
		scannedFiles++
		fullPath := filepath.Join(rtDir, name)
		rawBytes, readErr := os.ReadFile(fullPath)
		if readErr != nil {
			t.Fatalf("failed reading %s: %v", fullPath, readErr)
		}
		content := string(rawBytes)
		lines := strings.Split(content, "\n")

		rawAllocCount := 0
		inBlockComment := false

		// Per-function tracking for StringBuilder leak & joss_sb_to_string return checks
		curFunc := ""
		braceDepth := 0
		fnHasSbNew := false
		fnHasSbFree := false
		fnSbToStrVars := map[string]int{}
		fnBodyLines := []string{}

		flushFunc := func() {
			if curFunc == "" {
				return
			}
			body := strings.Join(fnBodyLines, "\n")
			hasAutoRAII := strings.Contains(body, "JOSS_AUTO(") || strings.Contains(body, "JOSS_AUTO_")

			if fnHasSbNew && !fnHasSbFree && !strings.Contains(body, "JOSS_AUTO_SB") && curFunc != "joss_sb_new" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a joss_sb_new() sin joss_sb_free() ni JOSS_AUTO_SB — usa JOSS_AUTO_SB o libera antes de retornar.",
					name, curFunc))
			}
			if fopenRe.MatchString(body) && !fcloseRe.MatchString(body) && !strings.Contains(body, "JOSS_AUTO_FILE") &&
				curFunc != "fn_FileStream_open" && curFunc != "fn_StreamReader_open" && curFunc != "fn_StreamWriter_open" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a fopen() sin fclose() ni JOSS_AUTO_FILE (fuga de descriptor de archivo).",
					name, curFunc))
			}
			if lockRe.MatchString(body) && !unlockRe.MatchString(body) && curFunc != "joss_global_lock" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a joss_global_lock() sin joss_global_unlock() (riesgo de deadlock).",
					name, curFunc))
			}
			if arenaPauseRe.MatchString(body) && !arenaResumeRe.MatchString(body) && curFunc != "joss_req_arena_pause" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a joss_req_arena_pause() sin joss_req_arena_resume() (fuga permanente en worker HTTP).",
					name, curFunc))
			}
			if scopeBeginRe.MatchString(body) && !scopeEndRe.MatchString(body) && curFunc != "joss_owned_scope_begin" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a joss_owned_scope_begin() sin joss_owned_scope_end() (arena TLS corrupto).",
					name, curFunc))
			}
			if bufNewRe.MatchString(body) && !bufFreeRe.MatchString(body) && !strings.Contains(body, "JOSS_AUTO_BUF") && curFunc != "joss_sb_new" && curFunc != "joss_buf_new" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a joss_buf_new() sin joss_buf_free() ni JOSS_AUTO_BUF (fuga de ByteBuffer).",
					name, curFunc))
			}
			if sqlitePrepRe.MatchString(body) && !sqliteFinRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a sqlite3_prepare_v2() sin sqlite3_finalize() ni JOSS_AUTO (fuga de statement SQLite).",
					name, curFunc))
			}
			if evpNewRe.MatchString(body) && !evpFreeRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a EVP_MD_CTX_new() sin EVP_MD_CTX_free() ni JOSS_AUTO (fuga de contexto OpenSSL).",
					name, curFunc))
			}
			if bioNewRe.MatchString(body) && !bioFreeRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a BIO_new_mem_buf() sin BIO_free() ni JOSS_AUTO (fuga de BIO OpenSSL).",
					name, curFunc))
			}
			if bcryptAlgOpenRe.MatchString(body) && !bcryptAlgCloseRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a BCryptOpenAlgorithmProvider() sin BCryptCloseAlgorithmProvider() ni JOSS_AUTO (fuga de handle Win32).",
					name, curFunc))
			}
			if bcryptHashCreateRe.MatchString(body) && !bcryptHashDestroyRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a BCryptCreateHash() sin BCryptDestroyHash() ni JOSS_AUTO (fuga de handle Win32).",
					name, curFunc))
			}
			if pthreadLockRe.MatchString(body) && !pthreadUnlockRe.MatchString(body) && curFunc != "joss_global_lock" && curFunc != "fn_Mutex_lock" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a pthread_mutex_lock() sin pthread_mutex_unlock() (riesgo de deadlock).",
					name, curFunc))
			}
			if winLockRe.MatchString(body) && !winUnlockRe.MatchString(body) && curFunc != "fn_Mutex_lock" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a EnterCriticalSection() sin LeaveCriticalSection() (riesgo de deadlock).",
					name, curFunc))
			}
			if mmapRe.MatchString(body) && !munmapRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a mmap() sin munmap() ni JOSS_AUTO en C11 (fuga de páginas virtuales).",
					name, curFunc))
			}
			if pqExecRe.MatchString(body) && !pqClearRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a PQexec/PQexecParams() sin PQclear() ni JOSS_AUTO (fuga de PGresult).",
					name, curFunc))
			}
			if mysqlStmtInitRe.MatchString(body) && !mysqlStmtCloseRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a mysql_stmt_init() sin mysql_stmt_close() ni JOSS_AUTO (fuga de MYSQL_STMT).",
					name, curFunc))
			}
			if popenRe.MatchString(body) && !pcloseRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a popen() sin pclose() ni JOSS_AUTO (fuga de proceso/pipe).",
					name, curFunc))
			}
			if createPipeRe.MatchString(body) && !closeHandleRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a CreatePipe() sin CloseHandle() ni JOSS_AUTO (fuga de handle Win32).",
					name, curFunc))
			}
			if redisConnRe.MatchString(body) && !redisCloseRe.MatchString(body) && !hasAutoRAII && curFunc != "joss_redis_connect_fd" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): llama a joss_redis_connect_fd() sin joss_redis_close_fd() ni JOSS_AUTO (fuga de socket Redis).",
					name, curFunc))
			}
			if cryptDecodeAllocRe.MatchString(body) && !localFreeRe.MatchString(body) && !hasAutoRAII {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s (%s): usa CRYPT_DECODE_ALLOC_FLAG sin LocalFree() ni JOSS_AUTO (fuga de memoria Win32).",
					name, curFunc))
			}
			for varName, lineNum := range fnSbToStrVars {
				retRe := regexp.MustCompile(`\breturn\s+(?:\([^)]*\)\s*)?` + regexp.QuoteMeta(varName) + `\b`)
				freeRe := regexp.MustCompile(`\bfree\s*\(\s*` + regexp.QuoteMeta(varName) + `\s*\)`)
				if retRe.MatchString(body) && !freeRe.MatchString(body) &&
					curFunc != "joss_sb_to_string" && curFunc != "joss_buf_to_cstr" &&
					!strings.Contains(body, "joss-mem: persistent-ok") &&
					curFunc != "joss_json_parse_string_val" && curFunc != "joss_run_cmd_capture" &&
					curFunc != "rewrite_pg_placeholders" && curFunc != "joss_wire_bind_sql" {
					violations = append(violations, fmt.Sprintf(
						"BLOQUEADO [JOSS-MEM-GATE] %s:%d (%s): retorna `%s` creado con joss_sb_to_string() (malloc crudo) sin free() — usa joss_sb_to_req_string(sb).",
						name, lineNum, curFunc, varName))
				}
			}
			curFunc = ""
			fnHasSbNew = false
			fnHasSbFree = false
			fnSbToStrVars = map[string]int{}
			fnBodyLines = nil
		}

		for idx, rawLine := range lines {
			lineNo := idx + 1
			line := strings.TrimSpace(rawLine)

			// Strip single-line comments & track block comments for pattern scanning
			scanLine := rawLine
			if inBlockComment {
				if endIdx := strings.Index(scanLine, "*/"); endIdx >= 0 {
					scanLine = scanLine[endIdx+2:]
					inBlockComment = false
				} else {
					continue
				}
			}
			for {
				startIdx := strings.Index(scanLine, "/*")
				if startIdx < 0 {
					break
				}
				endIdx := strings.Index(scanLine[startIdx+2:], "*/")
				if endIdx >= 0 {
					scanLine = scanLine[:startIdx] + scanLine[startIdx+2+endIdx+2:]
				} else {
					scanLine = scanLine[:startIdx]
					inBlockComment = true
					break
				}
			}
			if slIdx := strings.Index(scanLine, "//"); slIdx >= 0 {
				scanLine = scanLine[:slIdx]
			}
			trimmedScan := strings.TrimSpace(scanLine)
			if trimmedScan == "" {
				continue
			}

			// Rule 1: Zero banned unsafe C functions
			if m := bannedUnsafeRe.FindStringSubmatch(trimmedScan); m != nil {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s:%d: función insegura prohibida `%s()` — usa snprintf / joss_req_strdup / joss_req_alloc.",
					name, lineNo, m[1]))
			}

			// Rule 2: Zero direct `return joss_web_strdup(...)` unless explicitly approved
			if returnWebStrdupRe.MatchString(trimmedScan) &&
				!strings.Contains(rawLine, "joss-mem: persistent-ok") &&
				curFunc != "joss_clone_session_string" && curFunc != "joss_web_strdup" {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s:%d (%s): retorno directo de `joss_web_strdup()` (fuga en heap) — usa `joss_req_strdup()`.",
					name, lineNo, curFunc))
			}

			// Rule 3: Count raw malloc/calloc/realloc calls + block `p = realloc(p, ...)` overwrite leaks
			if sm := selfReallocRe.FindStringSubmatch(trimmedScan); sm != nil && sm[1] == sm[2] {
				violations = append(violations, fmt.Sprintf(
					"BLOQUEADO [JOSS-MEM-GATE] %s:%d (%s): patrón inseguro `%s = realloc(%s, ...)` — usa un puntero temporal `next = realloc(...)` para no fugar memoria si retorna NULL.",
					name, lineNo, curFunc, sm[1], sm[2]))
			}
			if matches := rawAllocRe.FindAllString(trimmedScan, -1); len(matches) > 0 {
				if !strings.Contains(rawLine, "joss-mem: persistent-ok") {
					rawAllocCount += len(matches)
				}
			}

			// Track function scope for Rule 4 (StringBuilder & sb_to_string balance)
			if braceDepth == 0 {
				if fm := funcHeaderRe.FindStringSubmatch(trimmedScan); fm != nil {
					curFunc = fm[1]
					fnHasSbNew = false
					fnHasSbFree = false
					fnSbToStrVars = map[string]int{}
					fnBodyLines = []string{rawLine}
				}
			} else if curFunc != "" {
				fnBodyLines = append(fnBodyLines, rawLine)
			}

			if curFunc != "" {
				if sbNewRe.MatchString(trimmedScan) {
					fnHasSbNew = true
				}
				if sbFreeRe.MatchString(trimmedScan) {
					fnHasSbFree = true
				}
				if sm := sbToStringRetRe.FindStringSubmatch(trimmedScan); sm != nil {
					fnSbToStrVars[sm[1]] = lineNo
				}
			}

			braceDepth += strings.Count(trimmedScan, "{") - strings.Count(trimmedScan, "}")
			if braceDepth < 0 {
				braceDepth = 0
			}
			if braceDepth == 0 && curFunc != "" && strings.Contains(trimmedScan, "}") {
				flushFunc()
			}
			_ = line
		}
		flushFunc()

		// Enforce strict raw allocation ratchet ceiling per file
		ceiling, known := maxRawAllocs[name]
		if !known {
			violations = append(violations, fmt.Sprintf(
				"BLOQUEADO [JOSS-MEM-GATE] %s: nuevo archivo C en runtime/native/ no registrado en maxRawAllocs (raw allocs=%d) — audítalo y regístralo.",
				name, rawAllocCount))
		} else if rawAllocCount > ceiling {
			violations = append(violations, fmt.Sprintf(
				"BLOQUEADO [JOSS-MEM-GATE] %s: se detectaron %d llamadas crudas a malloc/calloc/realloc (límite auditado: %d) — usa joss_req_alloc / joss_req_alloc_zeroed / JossOwnedScope.",
				name, rawAllocCount, ceiling))
		}
	}

	if scannedFiles < 8 {
		t.Fatalf("expected at least 8 C11 runtime files in %s, scanned %d", rtDir, scannedFiles)
	}
	if len(violations) > 0 {
		t.Fatalf("Auditoría estática de seguridad de memoria C11 BLOQUEADA (%d violaciones):\n%s",
			len(violations), strings.Join(violations, "\n"))
	}
}
