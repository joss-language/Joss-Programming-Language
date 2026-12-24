package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"runtime"
	"strings"
)

const josSecurityDir = "ejemplos/Joss-Red-JosSecurity/"
const josSecurityTest = "TestNativeJosSecurityFullProjectCompilationAndExecution"

// Test fixtures are opt-in and never available to the final CLI probes.
func suiteInput(name string) bool {
	if name == "ejemplos/http-websocket/main.joss" {
		return true
	}
	if !fs.ValidPath(name) || strings.Contains(name, "\\") {
		return false
	}
	if strings.HasSuffix(name, "_test.go") {
		base := path.Base(name)
		switch path.Dir(name) {
		case "tests/native":
			return true
		case "pkg/backend/native":
			return strings.HasPrefix(base, "joss_backend_phase5") || strings.HasPrefix(base, "phase52") ||
				base == "joss_socket_wire_test.go" || base == "joss_call_wire_test.go" ||
				base == "channel_events_windows_test.go" || base == "channel_events_unix_test.go" ||
				strings.HasPrefix(base, "jit_imports_") || base == "joss_wire_decode_test.go"
		case "std/compiler/native":
			return base == "backend_seed_test.go"
		}
	}
	if strings.HasPrefix(name, "ejemplos/tutorial-web/") || strings.HasPrefix(name, josSecurityDir) {
		switch strings.ToLower(path.Base(name)) {
		case "env.joss", ".env", "env.enc", ".env.enc":
			return false
		case "joss.lock":
			return true
		}
		switch path.Ext(name) {
		case ".joss", ".yaml", ".html", ".md", ".json", ".css", ".scss", ".js", ".arb", ".png", ".webp", ".svg", ".gif":
			return true
		}
	}
	return false
}

var integrationTests = []string{
	"TestDifferential_RegisterLifetimes",
	"TestDifferential_BinaryMapKeys",
	"TestDifferential_MixedOrderingAndBooleanText",
	"TestDifferential_NativeGCPauseMetrics",
	"TestDifferential_AutomaticLoopGC",
	"TestDifferential_ParkedExceptionLifetime",
	"TestDifferential_ParkedStackHomes",
	"TestDifferential_NativeFutureKeepsRequestResult",
	"TestDifferential_NativeFutureRethrowsAtAwait",
	"TestNative_HTTPPermitDoesNotPromoteTheRequestArena",
	"TestNativeOverlappedFileCompletion",
	"TestNative_OwnedScopeRestoresRequestArena",
	"TestNative_CacheSnapshotSurvivesRequestReset",
	"TestNative_MemorySessionSnapshotsEvictLeastRecentlyUsed",
	"TestNative_MemoryCollectionWaitsForActiveArena",
	"TestNative_MemoryWatchdogRearmsAfterRecovery",
	"TestNative_SmallMapsUseSparseStorage",
	"TestNative_MemoryDiagnosticsAndLeakGuard",
	"TestNativeHeapReleaseIncludesRecycledSlabs",
	"TestNativeClassTagLiteralIdentity",
	"TestNativeSharedRequestPromotion",
	"TestNativeHeapSweepRetainsFailedRelease",
	"TestNative_RuntimeGCCollectsUnreachableCycleThroughJossTrace",
	"TestNative_RuntimeGCReportsReservedReusableAndReleasedMemory",
	"TestNative_RuntimeGCPreservesRegisteredStaticRootsThroughJossScanner",
	"TestNativeFloatFormattingPreservesNumericType",
	"TestDifferential_TypedMapOrder",
	"TestNative_MemoryWorkerCapacity",
	"TestNativeWorkerContextLifecycle",
	"TestNativeWorkerThreadIsolation",
	"TestNativeWorkerPoolWakeAndShutdown",
	"TestNativeSystemNowUsesPureJossOwner",
	"TestDifferential_DateTimeZoneOffsets",
	"TestNativeBuildRejectsRetiredBackends",
	"TestNativeWebApp_TutorialWeb_LiveHTTP",
	"TestNativeHTTPTaskRequestContext",
	"TestNativeHTTPWorkersIsolateOverlappingRequests",
	"TestNativeHTTPWorkersSeparateTransactions",
	"TestNativeHTTPProgressWithPartialRequest",
	"TestNativeHTTPConcurrentSameRouteWebSocketPublish",
	"TestDifferential_SitemapRequestOwnership",
	"TestNativeWebSocketConnectionCallbacks",
	"TestNative_PluginJPCompilationAndCall",
	josSecurityTest,
	"TestDifferential_FileBytes",
	"TestNativeBinaryStreams",
	"TestDifferential_TCPLineFraming",
	"TestDifferential_StreamReaderEOFAndBorrowedCursor",
	"TestPhase0_NoBuildTimeEnvSecretEmbedding",
	"TestNative_EncryptedEnvironmentStartup",
	"TestPhase52EnvironmentAndTimer",
	"TestDifferential_MissingFileIsNotAStream",
	"TestNativeDarwinPipeInterruption",
	"TestDifferential_StaticPostfixUsesPropertySlot",
	"TestDifferential_GeneratorIteration",
	"TestDifferential_GeneratorExpressions",
	"TestDifferential_GeneratorLifetime",
	"TestDifferential_GeneratorCleanup",
	"TestDifferential_GeneratorCapturesAndMixedInputs",
	"TestDifferential_GeneratorRetainsPublishedItems",
	"TestNativeLargeFrameArguments",
	"TestCleanEnvironment001_JossBuildWithoutGoGCCClangMSVC",
	"TestNativeSocketListenHonorsIPv4Host",
	"TestNativeSocketListenReleasesFailedBindDescriptors",
	"TestNative_GranDB_RealSQLiteCRUD",
	"TestNative_DBWireAuthAndReconnect",
	"TestNativePBKDF2FullDigest",
	"TestNative_AutoDynamicProgramming_Fib50AndGridPaths",
	"TestDifferentialStructValueAndMutation",
	"TestDifferential_PureJossAuthUnauthenticatedPolicies",
	"TestNative_ParallelAsyncAwaitMatchesReference",
	"TestDifferential_ChannelRequestPublication",
	"TestDifferential_ChannelBufferedSelect",
	"TestDifferential_NativeChannelLifecycle",
	"TestDifferential_NativeFutureCancellation",
	"TestDifferential_ActiveTaskCount",
}

// go test exits successfully on skipped or unmatched tests. Require evidence
// for every named integration test and reject skips, including subtests.
func suiteResults(data io.Reader, required []string) error {
	return writeSuiteResults(data, required, os.Stdout)
}

func writeSuiteResults(data io.Reader, required []string, log io.Writer) error {
	decoder := json.NewDecoder(data)
	passed := map[string]bool{}
	var failures []error
	for {
		var event struct {
			Action, Test, Output string
			Elapsed              float64
		}
		if err := decoder.Decode(&event); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		// Private fixture diagnostics may include source snippets, generated
		// configuration or response bodies. Expose only the test verdict.
		if event.Test == josSecurityTest || strings.HasPrefix(event.Test, josSecurityTest+"/") {
			switch event.Action {
			case "run":
				fmt.Fprintf(log, "=== RUN   %s\n", josSecurityTest)
			case "fail", "skip", "pass":
				fmt.Fprintf(log, "--- %s: %s (%.2fs)\n", strings.ToUpper(event.Action), josSecurityTest, event.Elapsed)
			}
		} else {
			fmt.Fprint(log, event.Output)
		}
		switch event.Action {
		case "pass":
			if event.Test != "" {
				passed[event.Test] = true
			}
		case "fail", "skip":
			name := event.Test
			if strings.HasPrefix(name, josSecurityTest+"/") {
				name = josSecurityTest
			}
			failures = append(failures, fmt.Errorf("%s: %s", name, event.Action))
		}
	}
	for _, name := range required {
		if !passed[name] {
			failures = append(failures, fmt.Errorf("no passing result for %s", name))
		}
	}
	return errors.Join(failures...)
}

func runSuites(goCmd goRunner) error {
	requiredNative := append([]string(nil), integrationTests...)
	if runtime.GOOS == "linux" {
		requiredNative = append(requiredNative,
			"TestNative_AggressivePruning_CLIAndSQLiteDependencies",
			"TestNativeFileStreamPublishesRootsWhileBlocked")
	}
	eventTest := "TestPhase52UnixChannelSignalBeforeWait"
	if runtime.GOOS == "windows" {
		eventTest = "TestPhase52WindowsChannelSignalBeforeWait"
		requiredNative = append(requiredNative, "TestWindowsEnvironmentLeafIsolation")
	}
	var failures []error
	for _, suite := range []struct {
		pkg, pattern string
		required     []string
	}{
		{"./std/compiler/native", "^Test(BackendDriverSource|DecodeBackendSeed.*|LoadBackendSeed.*)$", []string{"TestBackendDriverSource", "TestLoadBackendSeedValidatesEmbeddedRecord"}},
		{"./pkg/backend/native", "^Test(Phase52.*|WireListenerLinksTransitiveOwners|WireDirectCallNames|DecodeJossBackendResponse.*|JITImports.*)$", []string{
			"TestPhase52Arm64StackAddresses",
			"TestPhase52SyscallRegisterWindow",
			"TestPhase52a_SpaceshipAndFieldLayoutParity",
			"TestPhase52b_ExceptionsLocalNestedAndCrossFunctionParity",
			"TestPhase52c_HeapObjectsAndBoxedThrowParity",
			"TestPhase52d_ArraysAndClosuresParity",
			"TestPhase52e_ClosuresMapsAndStringsParity",
			"TestPhase52f_FloatsStringsAndDeferParity",
			"TestPhase52g_SelfCompileProbe",
			"TestPhase52LargeLiteralBytes",
			"TestPhase52ExecutableOnlyMatchesTrace",
			"TestWireDirectCallNames",
			"TestJITImportsPublishedSlots",
			"TestJITImportsExternPID",
			"TestWireListenerLinksTransitiveOwners",
			"TestPhase52POSIXStreamDescriptor", eventTest}},
		{"./tests/native", "^(" + strings.Join(requiredNative, "|") + ")$", requiredNative},
	} {
		fmt.Printf("clean suite %s %s\n", suite.pkg, suite.pattern)
		cmd := goCmd("test", "-count=1", "-json", "-timeout=25m", "-run", suite.pattern, suite.pkg)
		cmd.Stderr = os.Stderr
		// Stream test names immediately so a blocked subprocess is visible in CI.
		output, err := cmd.StdoutPipe()
		if err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		if err := cmd.Start(); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		report := suiteResults(output, suite.required)
		// Drain any remaining input after a malformed event before waiting.
		_, drainErr := io.Copy(io.Discard, output)
		if result := errors.Join(report, drainErr, cmd.Wait()); result != nil {
			failures = append(failures, fmt.Errorf("%s: %w", suite.pkg, result))
		}
	}
	return errors.Join(failures...)
}
