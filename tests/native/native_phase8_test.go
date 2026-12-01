package native_test

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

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

	mod := prepareTestProgram(t, src, "phase8_pure_joss")

	for _, tgt := range []backend.Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	} {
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
