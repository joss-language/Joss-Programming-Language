package native_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

func TestNativeSQLiteCancellationFinalizesStatement(t *testing.T) {
	const source = `
guard (JossDbState::openSQLite(":memory:")) : { throw "could not open SQLite" }
__joss_db_execute("CREATE TABLE items (amount INTEGER)", [])
string $long = "WITH RECURSIVE numbers(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM numbers WHERE n<1000000000)"
var $started = make_chan()
var $worker = async {
    return GranDB::transaction(func (mixed $db): mixed {
        __joss_db_execute("INSERT INTO items VALUES (99)", [])
        send($started, true)
        return __joss_db_query($long . " SELECT sum(n) FROM numbers", [])
    })
}
recv($started)
usleep(250000)
cancel($worker)
try {
    await($worker)
    print(false)
} catch ($error) {
    print(strval($error) === "ExecutionCancelled: task cancelled")
}
var $after = __joss_db_query("SELECT count(*) AS total FROM items", [])
print($after[0]["total"] === 0)
__joss_db_execute("INSERT INTO items VALUES (7)", [])
var $next = async { return __joss_db_query("SELECT amount FROM items", []) }
var $result = await($next)
print($result[0]["amount"] === 7)
`
	work := t.TempDir()
	path := filepath.Join(work, "cancel_sqlite.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, output, err := wbBuildWithCLI(t, work, path, "cancel_sqlite", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	modes := []struct {
		name string
		args []string
	}{
		{"JIT", []string{wbBuildJossCLI(t), "run", path}},
		{"AOT", []string{binary}},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.args[0], mode.args[1:]...)
			cmd.Dir = work
			out, err := cmd.CombinedOutput()
			if got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")); err != nil || got != "true\ntrue\ntrue" {
				t.Fatalf("%s: expected cancellation, rollback and connection reuse, got %q (%v)", mode.name, got, err)
			}
		})
	}
}

func TestNativePhase8_PureJossStdlibDateJSONStreamsAndSQLiteZeroLLVM(t *testing.T) {
	tmpDir := t.TempDir()
	dbFile := filepath.ToSlash(filepath.Join(tmpDir, "phase8_test.sqlite"))
	txtFile := filepath.ToSlash(filepath.Join(tmpDir, "phase8_stream.txt"))

	src := `
// 1. DateTime & DateInterval
var $dt = DateTime::create(2026, 12, 1);
var $dt2 = $dt->add(DateInterval::hours(11));
var $iv = $dt2->diff($dt);
print("DT_ISO:" . $dt->iso());
print("DT_ADD_H:" . strval($dt2->hour()));
print("IV_SEC:" . strval($iv->totalSeconds()));

// 2. JSON decode / encode
var $decoded = json_decode("{\"lang\":\"joss\",\"phase\":8}");
print("JSON_LANG:" . strval($decoded["lang"]));
print("JSON_PHASE:" . strval($decoded["phase"]));

// 3. StreamWriter / StreamReader
var $sw = StreamWriter::open("` + txtFile + `", false);
$sw->writeLine("alpha");
$sw->writeLine("beta");
$sw->flush();
$sw->close();

var $sr = StreamReader::open("` + txtFile + `");
string $l1 = strval($sr->readLine());
string $l2 = strval($sr->readLine());
$sr->close();
print("STREAM:" . $l1 . "|" . $l2);

// 4. SQLite3 via pure-Joss extern FFI
bool $dbOk = JossDbState::openSQLite("` + dbFile + `");
print("DB_OPEN:" . strval($dbOk));

__joss_db_execute("CREATE TABLE IF NOT EXISTS items (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, qty INTEGER)", []);
__joss_db_execute("INSERT INTO items (name, qty) VALUES (?, ?)", ["tuerca", 42]);
var $rows = __joss_db_query("SELECT name, qty FROM items WHERE name = ?", ["tuerca"]);
print("DB_COUNT:" . strval(count($rows)));
print("DB_NAME:" . strval($rows[0]["name"]));
print("DB_QTY:" . strval($rows[0]["qty"]));
`

	for _, tgt := range []backend.Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	} {
		mod := prepareTestProgramForTarget(t, src, "phase8_pure_joss", tgt)
		outPath := filepath.Join(t.TempDir(), "phase8_"+tgt.OS+"_"+tgt.Arch)
		if tgt.OS == "windows" {
			outPath += ".exe"
		}
		res, err := backend.BuildProgram(mod, backend.BuildOptions{
			Target:     tgt,
			Backend:    backend.BackendAuto,
			OutputPath: outPath,
		})
		if err != nil {
			t.Fatalf("%s build failed: %v", tgt, err)
		}
		if res.BackendUsed != backend.BackendNative {
			t.Fatalf("%s expected BackendNative, got %s", tgt, res.BackendUsed)
		}
	}

	mod := prepareTestProgram(t, src, "phase8_pure_joss")
	hostOut := filepath.Join(t.TempDir(), "phase8_host")
	if runtime.GOOS == "windows" {
		hostOut += ".exe"
	}
	res, err := backend.BuildProgram(mod, backend.BuildOptions{
		Target:     backend.HostTarget(),
		Backend:    backend.BackendAuto,
		OutputPath: hostOut,
	})
	if err != nil {
		t.Fatalf("host build failed: %v", err)
	}
	outBytes, err := exec.Command(res.OutputPath).CombinedOutput()
	if err != nil {
		t.Fatalf("host run failed: %v\n%s", err, string(outBytes))
	}
	got := strings.ReplaceAll(string(outBytes), "\r\n", "\n")
	for _, want := range []string{
		"DT_ISO:2026-12-01T00:00:00Z",
		"DT_ADD_H:11",
		"IV_SEC:39600",
		"JSON_LANG:joss",
		"JSON_PHASE:8",
		"STREAM:alpha|beta",
		"DB_COUNT:1",
		"DB_NAME:tuerca",
		"DB_QTY:42",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in output, got:\n%s", want, got)
		}
	}
}
