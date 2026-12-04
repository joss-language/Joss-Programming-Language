package llvm

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/jossecurity/joss/pkg/backend/native"
)

func init() {
	RegisterAvailableToolchain()
}

// RegisterAvailableToolchain registra el compilador LLVM/C si hay un toolchain
// bundled, gestionado por Joss (~/.joss/toolchain) o instalado en el sistema.
func RegisterAvailableToolchain() {
	if ResolveToolchain().Available() {
		native.RegisterExternalLLVMCompiler(func(llvmIR string, outputPath string, opts native.BuildOptions) error {
			tc, err := EnsureToolchain()
			if err != nil {
				return err
			}
			return compileLLVMWithToolchain(tc, llvmIR, outputPath, opts)
		})
	}
}

func llvmTargetTriple(t native.Target) string {
	switch t.OS {
	case "linux":
		if t.Arch == "arm64" {
			return "aarch64-linux-gnu"
		}
		return "x86_64-linux-gnu"
	case "darwin":
		if t.Arch == "arm64" {
			return "arm64-apple-darwin"
		}
		return "x86_64-apple-darwin"
	case "windows":
		if t.Arch == "arm64" {
			return "aarch64-w64-mingw32"
		}
		return "x86_64-w64-mingw32"
	case "android":
		return "aarch64-linux-android21"
	}
	return ""
}

func zigTargetTriple(t native.Target) string {
	switch t.OS {
	case "linux":
		if t.Arch == "arm64" {
			return "aarch64-linux-gnu"
		}
		return "x86_64-linux-gnu"
	case "darwin":
		if t.Arch == "arm64" {
			return "aarch64-macos"
		}
		return "x86_64-macos"
	case "windows":
		if t.Arch == "arm64" {
			return "aarch64-windows-gnu"
		}
		return "x86_64-windows-gnu"
	case "android":
		return "aarch64-linux-android"
	}
	return ""
}

func compileLLVMWithToolchain(tc ToolchainInfo, llvmIR, outputPath string, opts native.BuildOptions) error {
	if opts.Target.OS == "" {
		opts.Target.OS = runtime.GOOS
	}
	if opts.Target.Arch == "" {
		opts.Target.Arch = runtime.GOARCH
	}
	effectiveOS := opts.Target.OS
	pieCompileArgs, pieLinkArgs := positionIndependentExecutableArgs(effectiveOS)
	systemIncludeDirs := nativeLinuxSystemIncludeDirs(opts.Target.OS, opts.Target.Arch, runtime.GOOS, runtime.GOARCH)
	rtCPath, err := EnsureRuntimeC(opts.RuntimeSource)
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp("", "joss-llvm-*")
	if err != nil {
		return fmt.Errorf("llvm compiler: crear directorio temporal: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	llPath := filepath.Join(tmpDir, "program.ll")
	progObjPath := filepath.Join(tmpDir, "program.o")
	rtObjPath := filepath.Join(tmpDir, "joss_rt.o")
	if err := os.WriteFile(llPath, []byte(llvmIR), 0644); err != nil {
		return fmt.Errorf("llvm compiler: escribir LLVM IR: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return err
	}

	optLevel := "-Os"
	hotOptLevel := "-O3"
	progOptLevel := hotOptLevel
	if opts.Debug {
		optLevel = "-O0"
		hotOptLevel = "-O0"
		progOptLevel = "-O0"
	} else if opts.FastJIT {
		// In dev/JIT mode, compile the user's program.ll with -O0 for fast turnaround
		// while keeping C runtime objects cached across runs.
		progOptLevel = "-O0"
		optLevel = "-O2"
		hotOptLevel = "-O2"
	}
	triple := llvmTargetTriple(opts.Target)
	zigTriple := zigTargetTriple(opts.Target)

	runCC := func(args ...string) error {
		var stderr bytes.Buffer
		var cmd *exec.Cmd
		if tc.UseZigCC {
			zigArgs := append([]string{"cc"}, args...)
			cmd = exec.Command(tc.CompilerPath, zigArgs...)
		} else {
			cmd = exec.Command(tc.CompilerPath, args...)
		}
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s %v failed: %w\n%s", tc.Kind, args, err, stderr.String())
		}
		return nil
	}

	var bundledInc, bundledLib string
	if tc.RootDir != "" {
		if fi, statErr := os.Stat(filepath.Join(tc.RootDir, "include")); statErr == nil && fi.IsDir() {
			bundledInc = filepath.Join(tc.RootDir, "include")
		}
		if fi, statErr := os.Stat(filepath.Join(tc.RootDir, "lib")); statErr == nil && fi.IsDir() {
			bundledLib = filepath.Join(tc.RootDir, "lib")
		}
	}

	compileArgsWithOpt := func(opt, src, obj string, extra ...string) []string {
		args := []string{"-c", opt, "-ffunction-sections", "-fdata-sections", "-Wno-override-module"}
		args = append(args, pieCompileArgs...)
		for _, includeDir := range systemIncludeDirs {
			if fi, statErr := os.Stat(includeDir); statErr == nil && fi.IsDir() {
				args = append(args, "-idirafter", includeDir)
			}
		}
		if !opts.Debug && strings.HasSuffix(src, ".c") {
			args = append(args, "-fvisibility=hidden", "-fmerge-all-constants", "-fno-unwind-tables", "-fno-asynchronous-unwind-tables")
		}
		if bundledInc != "" && strings.HasSuffix(src, ".c") {
			args = append(args, "-I"+bundledInc)
		}
		if tc.UseZigCC {
			if zigTriple != "" {
				args = append(args, "-target", zigTriple)
			}
		} else if triple != "" {
			args = append(args, "--target="+triple)
		}
		args = append(args, extra...)
		args = append(args, "-o", obj, src)
		return args
	}

	rtDir := filepath.Dir(rtCPath)
	rtHeaderBytes, _ := os.ReadFile(filepath.Join(rtDir, "joss_rt.h"))
	// Include every `.inc` translation-unit fragment in the cache key so edits to
	// fragments (e.g. joss_builtins_rt.inc) never reuse stale cached objects.
	if incFiles, globErr := filepath.Glob(filepath.Join(rtDir, "*.inc")); globErr == nil {
		sort.Strings(incFiles)
		for _, incPath := range incFiles {
			if incBytes, readErr := os.ReadFile(incPath); readErr == nil {
				rtHeaderBytes = append(rtHeaderBytes, []byte("\n---INC "+filepath.Base(incPath)+"---\n")...)
				rtHeaderBytes = append(rtHeaderBytes, incBytes...)
			}
		}
	}
	objCacheDir := filepath.Join(os.TempDir(), "joss-rt-obj-cache")
	_ = os.MkdirAll(objCacheDir, 0755)

	compilerIdentity := tc.Kind + ":" + tc.CompilerPath
	if fi, statErr := os.Stat(tc.CompilerPath); statErr == nil {
		compilerIdentity += fmt.Sprintf(":%d:%d", fi.Size(), fi.ModTime().UnixNano())
	}

	cachedObjectForC := func(opt, srcPath string, extra ...string) (string, bool) {
		srcBytes, readErr := os.ReadFile(srcPath)
		if readErr != nil {
			return "", false
		}
		h := sha256.New()
		h.Write([]byte(compilerIdentity + "\n"))
		h.Write([]byte(fmt.Sprintf("zig=%v triple=%s zigTriple=%s opt=%s debug=%v pie=%s systemIncludeMode=idirafter systemIncludes=%s\n", tc.UseZigCC, triple, zigTriple, opt, opts.Debug, strings.Join(pieCompileArgs, ","), strings.Join(systemIncludeDirs, ","))))
		h.Write([]byte("extra=" + strings.Join(extra, " ") + "\n"))
		h.Write(rtHeaderBytes)
		h.Write([]byte("\n---SRC---\n"))
		h.Write(srcBytes)
		key := hex.EncodeToString(h.Sum(nil))[:20]
		base := strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath))
		cachePath := filepath.Join(objCacheDir, fmt.Sprintf("%s-%s.o", base, key))
		if fi, statErr := os.Stat(cachePath); statErr == nil && !fi.IsDir() && fi.Size() > 0 {
			return cachePath, true
		}
		return cachePath, false
	}

	type compileJob struct {
		opt       string
		src       string
		obj       string
		cachePath string
		extra     []string
	}
	var jobs []compileJob
	jobs = append(jobs, compileJob{opt: progOptLevel, src: llPath, obj: progObjPath})

	resolveCUnit := func(opt, srcPath, fallbackObj string, extra ...string) string {
		if cachePath, hit := cachedObjectForC(opt, srcPath, extra...); hit {
			return cachePath
		} else if cachePath != "" {
			jobs = append(jobs, compileJob{
				opt:       opt,
				src:       srcPath,
				obj:       fallbackObj,
				cachePath: cachePath,
				extra:     extra,
			})
			return fallbackObj
		}
		jobs = append(jobs, compileJob{opt: opt, src: srcPath, obj: fallbackObj, extra: extra})
		return fallbackObj
	}

	rustStaticLib := EnsureRustRuntime(rtDir, opts.Target.OS, opts.Target.Arch)
	var rtDefines []string
	if rustStaticLib != "" {
		rtDefines = append(rtDefines, "-DJOSS_HAS_RUST_RT=1")
	}
	resolvedRtObj := resolveCUnit(hotOptLevel, rtCPath, rtObjPath, rtDefines...)
	linkArgs := []string{"-o", outputPath, progObjPath, resolvedRtObj}
	linkArgs = append(linkArgs, pieLinkArgs...)
	if bundledLib != "" {
		linkArgs = append(linkArgs, "-L"+bundledLib)
	}
	for _, libDir := range nativeLinuxSystemLibraryDirs(opts.Target.OS, opts.Target.Arch, runtime.GOOS, runtime.GOARCH) {
		if fi, statErr := os.Stat(libDir); statErr == nil && fi.IsDir() {
			linkArgs = append(linkArgs, "-L"+libDir)
		}
	}
	lldPath := tc.LLDPath
	runClang := runCC

	llvmWithoutModelReg := strings.ReplaceAll(llvmIR, "@fn_Model_registerClass", "")
	needsDB := strings.Contains(llvmIR, "joss___joss_db_") || strings.Contains(llvmIR, "@fn_Schema_") || strings.Contains(llvmIR, "@fn_Blueprint_") || strings.Contains(llvmIR, "@fn_GranDB_") || strings.Contains(llvmIR, "@fn_DB_") || strings.Contains(llvmWithoutModelReg, "@fn_Model_")
	needsGUI := opts.GUI || strings.Contains(llvmIR, "@fn_Window_")
	needsCrypto := strings.Contains(llvmIR, "joss_sha256") || strings.Contains(llvmIR, "joss_password_") || strings.Contains(llvmIR, "joss_random_hex") || strings.Contains(llvmIR, "joss_jwt_") || strings.Contains(llvmIR, "joss_totp_") || strings.Contains(llvmIR, "joss_rsa_sign_")
	needsWeb := needsDB || needsGUI || llvmNeedsWebRuntime(llvmIR) || strings.Contains(llvmIR, "@joss_set_active_request") || strings.Contains(llvmIR, "@joss_register_embedded_asset_resolver")
	needsThreads := strings.Contains(llvmIR, "@joss_async") || strings.Contains(llvmIR, "@joss_make_chan") ||
		strings.Contains(llvmIR, "@fn_Mutex_") || strings.Contains(llvmIR, "@fn_RWMutex_") || strings.Contains(llvmIR, "@fn_WaitGroup_")
	needsConcurrency := needsThreads || strings.Contains(llvmIR, "@joss_dp_get") || strings.Contains(llvmIR, "@joss_dp_put")

	dbDrivers := detectNeededDBDrivers(llvmIR, needsDB)
	var dbDefines []string
	if rustStaticLib != "" {
		dbDefines = append(dbDefines, "-DJOSS_HAS_RUST_RT=1")
	}
	if needsDB {
		if !dbDrivers.sqlite {
			dbDefines = append(dbDefines, "-DJOSS_DB_DISABLE_SQLITE")
		}
		if !dbDrivers.postgres {
			dbDefines = append(dbDefines, "-DJOSS_DB_DISABLE_PG")
		}
		if !dbDrivers.mysql {
			dbDefines = append(dbDefines, "-DJOSS_DB_DISABLE_MYSQL")
		}
		if !dbDrivers.odbc {
			dbDefines = append(dbDefines, "-DJOSS_DB_DISABLE_ODBC")
		}
	}

	var webDefines []string
	if rustStaticLib != "" {
		webDefines = append(webDefines, "-DJOSS_HAS_RUST_RT=1")
	}
	if !needsCrypto {
		webDefines = append(webDefines, "-DJOSS_DISABLE_OPENSSL_SIGN")
	}
	if !needsDB {
		webDefines = append(webDefines, "-DJOSS_NO_DB=1")
	}
	if opts.GUI {
		webDefines = append(webDefines, "-DJOSS_BUILD_GUI=1")
	}

	optionalUnits := []struct {
		file    string
		include bool
		defines []string
	}{
		{"joss_web_rt.c", needsWeb, webDefines},
		{"joss_concurrency_rt.c", needsConcurrency && rustStaticLib == "", rtDefines},
		{"joss_db_rt.c", needsDB, dbDefines},
		{"joss_gui_rt.c", needsGUI && rustStaticLib == "", nil},
	}
	for _, u := range optionalUnits {
		if !u.include {
			continue
		}
		srcPath := filepath.Join(rtDir, u.file)
		if _, statErr := os.Stat(srcPath); statErr == nil {
			objPath := filepath.Join(tmpDir, strings.TrimSuffix(u.file, ".c")+".o")
			resolvedObj := resolveCUnit(optLevel, srcPath, objPath, u.defines...)
			linkArgs = append(linkArgs, resolvedObj)
		}
	}
	if rustStaticLib != "" {
		linkArgs = append(linkArgs, rustStaticLib)
	}
	for _, lib := range opts.StaticLibs {
		if lib != "" && lib != "c" && lib != "libc" {
			linkArgs = append(linkArgs, lib)
		}
	}
	if effectiveOS == "linux" || effectiveOS == "android" {
		linkArgs = append(linkArgs, "-Wl,--as-needed")
	}
	hasHeader := func(rel string) bool {
		if bundledInc != "" {
			if _, err := os.Stat(filepath.Join(bundledInc, rel)); err == nil {
				return true
			}
		}
		if _, err := os.Stat(filepath.Join("/usr/include", rel)); err == nil {
			return true
		}
		return false
	}
	bundledSQLiteC := ""
	if needsDB && dbDrivers.sqlite {
		for _, cand := range []string{
			filepath.Join(rtDir, "sqlite3.c"),
			filepath.Join(bundledInc, "sqlite3.c"),
		} {
			if cand != "sqlite3.c" {
				if fi, statErr := os.Stat(cand); statErr == nil && !fi.IsDir() {
					bundledSQLiteC = cand
					break
				}
			}
		}
		if bundledSQLiteC != "" {
			sqliteObj := filepath.Join(tmpDir, "sqlite3.o")
			resolvedSQLite := resolveCUnit(optLevel, bundledSQLiteC, sqliteObj, "-DSQLITE_THREADSAFE=1", "-DSQLITE_OMIT_LOAD_EXTENSION")
			linkArgs = append(linkArgs, resolvedSQLite)
		}
	}

	// Compile program.ll and any cache-missed C runtime units in parallel.
	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	for _, job := range jobs {
		j := job
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := runCC(compileArgsWithOpt(j.opt, j.src, j.obj, j.extra...)...); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				return
			}
			if j.cachePath != "" {
				if data, readErr := os.ReadFile(j.obj); readErr == nil && len(data) > 0 {
					tmpCache := fmt.Sprintf("%s.tmp-%d", j.cachePath, os.Getpid())
					if writeErr := os.WriteFile(tmpCache, data, 0644); writeErr == nil {
						if renameErr := os.Rename(tmpCache, j.cachePath); renameErr != nil {
							_ = os.Remove(tmpCache)
						}
					}
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if needsDB {
		if dbDrivers.sqlite && bundledSQLiteC == "" && ((effectiveOS == "darwin" && runtime.GOOS == "darwin") || (effectiveOS == runtime.GOOS && hasHeader("sqlite3.h"))) {
			linkArgs = append(linkArgs, "-lsqlite3")
		}
		if dbDrivers.postgres && (hasHeader("postgresql/libpq-fe.h") || hasHeader("libpq-fe.h")) {
			linkArgs = append(linkArgs, "-lpq")
		}
		if dbDrivers.mysql {
			if hasHeader("mariadb/mysql.h") {
				linkArgs = append(linkArgs, "-lmariadb")
			} else if hasHeader("mysql/mysql.h") {
				linkArgs = append(linkArgs, "-lmysqlclient")
			}
		}
		if dbDrivers.odbc {
			if effectiveOS == "windows" {
				linkArgs = append(linkArgs, "-lodbc32")
			} else if hasHeader("sql.h") {
				linkArgs = append(linkArgs, "-lodbc")
			}
		}
	}
	if needsCrypto {
		if hasHeader("openssl/evp.h") {
			linkArgs = append(linkArgs, "-lcrypto")
		} else if effectiveOS == "windows" {
			linkArgs = append(linkArgs, "-lbcrypt", "-lcrypt32")
		}
	}
	if needsWeb && effectiveOS == "windows" {
		linkArgs = append(linkArgs, "-lws2_32", "-lbcrypt", "-lcrypt32")
	}
	if rustStaticLib != "" {
		targetOS := opts.Target.OS
		if targetOS == "" {
			targetOS = runtime.GOOS
		}
		linkArgs = append(linkArgs, rustRuntimeSystemLinkArgs(targetOS, tc.UseZigCC)...)
	}
	if needsGUI {
		targetOS := opts.Target.OS
		if targetOS == "" {
			targetOS = runtime.GOOS
		}
		switch targetOS {
		case "windows":
			linkArgs = append(linkArgs, "-luser32", "-lole32", "-lshell32", "-ldwmapi", "-lshlwapi", "-ladvapi32")
			if opts.GUI {
				// Use -Wl,--subsystem,windows instead of -mwindows because zig cc ignores -mwindows
				// and would leave the PE header as CUI (3) instead of GUI (2).
				linkArgs = append(linkArgs, "-Wl,--subsystem,windows")
			}
		case "darwin":
			linkArgs = append(linkArgs, "-framework", "Cocoa", "-framework", "WebKit")
		case "linux":
			linkArgs = append(linkArgs, "-ldl")
		}
	}
	if (needsThreads || needsWeb || needsDB || needsGUI) && effectiveOS == "linux" {
		linkArgs = append(linkArgs, "-pthread")
	}
	if !tc.UseZigCC && lldPath != "" && effectiveOS != "darwin" {
		linkArgs = append(linkArgs, "-fuse-ld=lld")
	}
	switch effectiveOS {
	case "linux", "android":
		linkArgs = append(linkArgs, "-Wl,--gc-sections")
		if !opts.Debug {
			linkArgs = append(linkArgs, "-Wl,--strip-all", "-Wl,--build-id=none")
			if lldPath != "" && !tc.UseZigCC {
				linkArgs = append(linkArgs, "-Wl,--icf=safe")
			}
		}
	case "windows":
		linkArgs = append(linkArgs, "-Wl,--gc-sections")
		if !opts.Debug {
			linkArgs = append(linkArgs, "-s")
		}
	case "darwin":
		linkArgs = append(linkArgs, "-Wl,-dead_strip")
	}
	if tc.UseZigCC {
		if zigTriple != "" {
			linkArgs = append(linkArgs, "-target", zigTriple)
		}
	} else if triple != "" {
		linkArgs = append(linkArgs, "--target="+triple)
	}
	return runClang(linkArgs...)
}

func rustRuntimeSystemLinkArgs(targetOS string, useZigCC bool) []string {
	switch targetOS {
	case "windows":
		if useZigCC {
			return []string{"-lws2_32", "-luserenv", "-lntdll", "-lbcrypt", "-lapi-ms-win-core-synch-l1-2-0", "-lunwind"}
		}
		return []string{"-lws2_32", "-luserenv", "-lntdll", "-lbcrypt", "-lsynchronization"}
	case "linux":
		// A Rust staticlib built with the stock Linux target references the
		// platform unwinder even when Joss C/LLVM units disable unwind tables.
		// Keep it after the archive so lld can resolve the _Unwind_* symbols.
		return []string{"-lpthread", "-ldl", "-lm", "-lunwind"}
	case "darwin":
		return []string{"-framework", "Security"}
	default:
		return nil
	}
}

func positionIndependentExecutableArgs(targetOS string) (compileArgs, linkArgs []string) {
	switch targetOS {
	case "linux", "android":
		return []string{"-fPIE"}, []string{"-pie"}
	default:
		return nil, nil
	}
}

func nativeLinuxSystemLibraryDirs(targetOS, targetArch, hostOS, hostArch string) []string {
	if targetOS != "linux" || hostOS != "linux" || targetArch != hostArch {
		return nil
	}
	multiarch := ""
	switch targetArch {
	case "amd64":
		multiarch = "x86_64-linux-gnu"
	case "arm64":
		multiarch = "aarch64-linux-gnu"
	case "arm":
		multiarch = "arm-linux-gnueabihf"
	default:
		return []string{"/usr/local/lib", "/usr/lib", "/lib"}
	}
	return []string{
		path.Join("/usr/lib", multiarch),
		path.Join("/lib", multiarch),
		"/usr/local/lib",
		"/usr/lib",
		"/lib",
	}
}

func nativeLinuxSystemIncludeDirs(targetOS, targetArch, hostOS, hostArch string) []string {
	if targetOS != "linux" || hostOS != "linux" || targetArch != hostArch {
		return nil
	}
	dirs := []string{"/usr/local/include", "/usr/include"}
	switch targetArch {
	case "amd64":
		return append(dirs, "/usr/include/x86_64-linux-gnu")
	case "arm64":
		return append(dirs, "/usr/include/aarch64-linux-gnu")
	case "arm":
		return append(dirs, "/usr/include/arm-linux-gnueabihf")
	default:
		return dirs
	}
}

type dbDriverSelection struct {
	sqlite   bool
	postgres bool
	mysql    bool
	odbc     bool
}

func detectNeededDBDrivers(llvmIR string, needsDB bool) dbDriverSelection {
	if !needsDB {
		return dbDriverSelection{}
	}
	envDrv := strings.ToLower(strings.TrimSpace(os.Getenv("DB_CONNECTION")))
	if envDrv == "" {
		envDrv = strings.ToLower(strings.TrimSpace(os.Getenv("DB_DRIVER")))
	}
	if envDrv == "" {
		envDrv = strings.ToLower(strings.TrimSpace(os.Getenv("DB")))
	}
	switch envDrv {
	case "sqlite", "sqlite3":
		return dbDriverSelection{sqlite: true}
	case "pgsql", "postgres", "postgresql", "pgx":
		return dbDriverSelection{postgres: true}
	case "mysql", "mariadb":
		return dbDriverSelection{mysql: true}
	case "sqlsrv", "mssql", "sqlserver", "odbc":
		return dbDriverSelection{odbc: true}
	}
	lowerIR := strings.ToLower(llvmIR)
	hasPG := strings.Contains(lowerIR, "postgres") || strings.Contains(lowerIR, "pgsql")
	hasMySQL := strings.Contains(lowerIR, "mysql") || strings.Contains(lowerIR, "mariadb")
	hasODBC := strings.Contains(lowerIR, "sqlsrv") || strings.Contains(lowerIR, "mssql") || strings.Contains(lowerIR, "odbc")
	hasSQLite := strings.Contains(lowerIR, "sqlite")
	if os.Getenv("DB_DATABASE") != "" {
		hasSQLite = true
	}
	if hasSQLite && !hasPG && !hasMySQL && !hasODBC {
		return dbDriverSelection{sqlite: true}
	}
	if hasPG || hasMySQL || hasODBC || hasSQLite {
		return dbDriverSelection{sqlite: true, postgres: hasPG, mysql: hasMySQL, odbc: hasODBC}
	}
	// Si no se puede determinar estÃ¡ticamente, habilitar todos los disponibles
	return dbDriverSelection{sqlite: true, postgres: true, mysql: true, odbc: true}
}

func llvmNeedsWebRuntime(llvmIR string) bool {
	markers := []string{
		"@fn_Socket_", "@fn_Request_", "@fn_Cache_", "@fn_Markdown_",
		"@fn_Response_", "@fn_WebResponse_", "@fn_System_", "@fn_Http_",
		"@fn_WebSocket_", "@fn_AI_", "@fn_Notify_", "@fn_Plugin_",
		"@fn_Console_", "@fn_FileStream_", "@fn_StreamReader_", "@fn_StreamWriter_", "@fn_DateTime_", "@fn_DateInterval_", "@fn_Lang_", "@fn_Zip_", "@fn_Redis_",
		"@fn_Process_", "@fn_Blueprint_", "@joss_csrf_field",
		"@joss_microtime", "@joss_sleep", "@joss_usleep", "@joss_is_dir", "@joss_is_file",
		"@joss_rand", "@joss_ord", "@joss_round", "@joss_floor", "@joss_ceil",
		"@joss_config", "@joss_toon_",
		"@joss_strval", "@joss_to_string", "@joss_str_concat_i64",
		"@joss_strpos", "@joss_substr",
		"@joss_explode", "@joss_count",
		"@joss_is_truthy", "@joss_is_array", "@joss_is_map", "@joss_is_string", "@joss_is_null",
		"@joss_boolval", "@joss_array_push", "@joss_floatval", "@joss_decimal",
		"@joss_sha1_base64", "@joss_sha256_base64", "@joss_md5", "@joss_gmdate", "@joss_rsa_sign_sha256",
		"@joss_time", "@joss_date", "@joss_strtotime",
		"@fn_Schema_", "@fn_Sitemap_", "@fn_Cron_", "@fn_IndexNow_", "@fn_Mail_", "@fn_SmtpClient_",
		"@joss_env", "@joss_file_", "@joss_json",
		"@joss_view", "@joss_dev_view_chunk", "@joss_request", "@joss_session", "@joss_is_empty",
		"@joss_json_decode", "@joss_set_active_session", "@joss_get_active_session", "@joss_get_active_request",
		"@joss___joss_rt_", "@joss___joss_http_", "@joss___joss_get_embedded_",
		"@joss___joss_socket_", "@joss___joss_tcp_", "@joss___joss_rate_", "@joss___joss_session_", "@joss___joss_jwt_",
		"@joss___joss_ws_", "@joss_register_plugin_dispatcher",
		"@joss___joss_byte_string", "@joss___joss_string_byte_at",
		"@joss___joss_local_utc_offset", "@joss___joss_timezone_data",
		"@joss___joss_http_append_header", "@joss___joss_flash_put", "@onSuccess(", "@onChallenge(", "@onFail(",
		"@response(", "@html_escape(", "@csrf_field(",
	}
	for _, m := range markers {
		if strings.Contains(llvmIR, m) {
			return true
		}
	}
	return false
}
