package native_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"golang.org/x/crypto/pbkdf2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

func TestNative_GranDB_RealSQLiteCRUD(t *testing.T) {
	tmpDir := t.TempDir()
	dbFile := filepath.Join(tmpDir, "app.sqlite")

	source := `
__joss_db_execute("CREATE TABLE IF NOT EXISTS users (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT, email TEXT, balance TEXT)", []);
int $ins = GranDB::table("users")->insert({"name": "Alice", "email": "alice@joss.dev", "balance": 9223372036854775808.01m});
print($ins);

GranDB $aggregates = GranDB::table("users")->where("email", "alice@joss.dev");
guard (intval($aggregates->sum("id")) == 1 && intval($aggregates->min("id")) == 1 && intval($aggregates->max("id")) == 1 && intval($aggregates->avg("id")) == 1) : {
    throw "GranDB SQLite aggregate values do not match the table";
}
GranDB $grouped = GranDB::table("users")->where("id", 99)->where(func(GranDB $group): void {
    $group->where("id", 2)->orWhere("id", 1)
});
guard ($grouped->count() == 0) : {
    throw "GranDB where closure lost parentheses";
}
guard (GranDB::table("users")->whereColumn("id", "=", "id")->count() == 1) : {
    throw "GranDB whereColumn generated the wrong predicate";
}
guard (GranDB::table("users")->whereIn("id", [])->doesntExist() && GranDB::table("users")->whereNotIn("id", [])->count() == 1) : {
    throw "GranDB SQLite empty membership filters have invalid semantics";
}
bool $rejectedEmptyFilter = false;
try {
    GranDB::table("users")->whereNotIn("id", [])->delete();
} catch ($failure) {
    $rejectedEmptyFilter = true;
}
guard ($rejectedEmptyFilter) : {
    throw "GranDB SQLite accepted a DELETE without a restrictive filter";
}
var $row = GranDB::table("users")->where("email", "alice@joss.dev")->first();
print($row["name"]);
print($row["balance"]);

int $upd = GranDB::table("users")->where("email", "alice@joss.dev")->update({"name": "Alice Updated"});
print($upd);

var $row2 = GranDB::table("users")->where("email", "alice@joss.dev")->first();
print($row2["name"]);

int $del = GranDB::table("users")->where("email", "alice@joss.dev")->delete();
print($del);
int $generated = GranDB::table("users")->insertGetId({"name": "Second"});
mixed $returned = GranDB::table("users")->insertReturningKey({"name": "Third"}, "id");
guard ($generated == 2 && intval($returned) == 3) : {
    throw "GranDB did not return the SQLite generated keys";
}
__joss_db_execute("CREATE TABLE transfer_data (id INTEGER, group_id INTEGER, amount TEXT, payload BLOB, PRIMARY KEY (group_id, id))");
__joss_db_execute("CREATE TABLE transfer_child (id INTEGER PRIMARY KEY, value_id INTEGER, value_group INTEGER, FOREIGN KEY (value_group, value_id) REFERENCES transfer_data(group_id, id))");
__joss_db_execute("INSERT INTO transfer_data VALUES (1, 2, '0.50', NULL), (5, 1, '999.1234567890123456789', X'0001FF00'), (8, 1, '1.00', X'')");
array<string> $sequence = JossDatabaseCatalog::copyOrder(["transfer_child", "transfer_data"]);
guard (count($sequence) == 2 && $sequence[0] == "transfer_data" && $sequence[1] == "transfer_child") : {
    throw "SQLite copy must schedule foreign key parents first";
}
array<JossDatabaseColumn> $columns = JossDatabaseCatalog::columns("transfer_data");
guard ($columns[0]->primaryPosition == 2 && $columns[1]->primaryPosition == 1) : {
    throw "SQLite catalog must preserve composite key order";
}
array $firstPage = JossDatabaseCopySource::readPage("transfer_data", $columns, 1, 0);
array $remaining = JossDatabaseCopySource::readPage("transfer_data", $columns, 2, 1);
guard (count($firstPage) == 1 && $firstPage[0]["id"] === "5" && $firstPage[0]["amount"] === "999.1234567890123456789" && $firstPage[0]["payload"] === "0001FF00") : {
    throw "SQLite copy must preserve exact decimals and NUL bytes";
}
guard (count($remaining) == 2 && $remaining[0]["payload"] === "" && $remaining[1]["payload"] === null) : {
    throw "SQLite copy confused an empty BLOB with NULL";
}
__joss_db_execute("CREATE TABLE transfer_target (id INTEGER, group_id INTEGER, amount TEXT, payload BLOB, PRIMARY KEY (group_id, id))");
__joss_db_execute("BEGIN");
int $copied = JossDatabaseCopyTarget::writePage("transfer_target", $columns, $firstPage);
$copied = $copied + JossDatabaseCopyTarget::writePage("transfer_target", $columns, $remaining);
__joss_db_execute("COMMIT");
array $target = JossDatabaseCopySource::readPage("transfer_target", $columns, 3, 0);
guard ($copied == 3 && count($target) == 3 && $target[0]["amount"] === $firstPage[0]["amount"] && $target[0]["payload"] === "0001FF00" && $target[1]["payload"] === "" && $target[2]["payload"] === null) : {
    throw "SQLite copy did not round-trip the data";
}


`
	p := parser.NewParser(parser.NewLexer(source))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parser errors: %v", p.Errors())
	}
	units := append([]analyzer.SourceUnit{{Path: "grandb_sqlite.joss", Program: prog}}, std.GetStdlibUnits()...)
	prep := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prep.HasErrors() {
		t.Fatalf("analyzer errors: %v", prep.Diagnostics)
	}
	irProg, err := ir.NewLowerer(prep, nil).LowerProgram("grandb_sqlite")
	if err != nil {
		t.Fatalf("lowering failed: %v", err)
	}
	if err := ir.NewVerifier().Verify(irProg); err != nil {
		t.Fatalf("verify failed: %v", err)
	}

	outExe := filepath.Join(tmpDir, "grandb_sqlite_bin")
	if runtime.GOOS == "windows" {
		outExe += ".exe"
	}
	res, err := backend.BuildProgram(irProg, backend.BuildOptions{
		Target:     backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH},
		Backend:    backend.BackendAuto,
		OutputPath: outExe,
	})
	if err != nil {
		t.Fatalf("BuildProgram failed: %v", err)
	}

	cmd := exec.Command(outExe)
	cmd.Env = append(os.Environ(), "DB_CONNECTION=sqlite", "DB_DATABASE="+dbFile)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("running grandb_sqlite_bin failed: %v\n%s", err, string(out))
	}
	got := strings.TrimSpace(string(out))
	got = strings.ReplaceAll(got, "\r\n", "\n")
	want := "1\nAlice\n9223372036854775808.01\n1\nAlice Updated\n1"
	if got != want {
		t.Fatalf("GranDB SQLite CRUD mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
	t.Logf("[GranDB Native SQLite3] Real CRUD verified on disk (%s), binary=%d bytes", dbFile, res.ExecutableSize)
}

func TestNative_RustPrimitives_PBKDF2AndSHA256(t *testing.T) {

	source := `
string $digest = sha256("joss");
print($digest);

string $h = password_hash("Sup3rS3cret!");
print(strlen($h));
print(password_verify($h, "Sup3rS3cret!"));
print(password_verify($h, "WrongPass"));
`
	natOut, _ := compileAndRunNativeMemoryProbe(t, "openssl_crypto", source)
	lines := strings.Split(strings.TrimSpace(natOut), "\n")
	if len(lines) != 4 || lines[0] != "5d08c17929884fb7c199d17ed77fce23847382ad1ea0486f68aa9b7ffeabb63c" || lines[1] != "119" || lines[2] != "true" || lines[3] != "false" {
		t.Fatalf("unexpected native crypto output:\ngot:\n%s", natOut)
	}
	t.Logf("[Joss native crypto] SHA-256=%s, PBKDF2-HMAC-SHA256(100k) len=%s verify OK", lines[0], lines[1])
}

func TestNativePBKDF2FullDigest(t *testing.T) {
	var source, want strings.Builder
	for i, iterations := range []int{1, 2, 17, 100000} {
		pass := "abcd"
		if i == 2 {
			pass = strings.Repeat("A", 65)
		}
		fmt.Fprintf(&source, `array<int> $digest%d = __joss_pbkdf2_sha256_bytes(__joss_view_bytes("%s"), [0, 1, 127, 255], %d)
foreach ($digest%d as $byte%d) { print($byte%d) }
`, i, pass, iterations, i, i, i)
		for _, b := range pbkdf2.Key([]byte(pass), []byte{0, 1, 127, 255}, iterations, 32, sha256.New) {
			fmt.Fprintln(&want, b)
		}
	}
	got, exit, err := compileAndRunNative(t, source.String(), "pbkdf2_full")
	if err != nil || exit != 0 || strings.TrimSpace(got) != strings.TrimSpace(want.String()) {
		t.Fatalf("PBKDF2 mismatch exit=%d err=%v got=%q", exit, err, got)
	}
}

func TestPhase3_GranDBInMemoryStoreAndSeedTables(t *testing.T) {
	sourceInMem := `
int $ins1 = GranDB::table("users")->insert({"name": "Alice", "role": "admin"})
int $ins2 = GranDB::table("users")->insert({"name": "Bob", "role": "member"})
array $all = GranDB::table("users")->get()
array $admins = GranDB::table("users")->where("role", "admin")->get()
int $upd = GranDB::table("users")->where("name", "Bob")->update({"role": "lead"})
var $bob = GranDB::table("users")->where("name", "Bob")->first()
int $del = GranDB::table("users")->where("name", "Alice")->delete()
array $after = GranDB::table("users")->get()
print($ins1)
print($ins2)
print(count($all))
print(count($admins))
print($upd)
print($bob["role"])
print($del)
print(count($after))
print($after[0]["name"])
`
	const wantInMem = "1 2 2 1 1 lead 1 1 Bob"

	cli := wbBuildJossCLI(t)
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(mainPath, []byte(sourceInMem), 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr := jitAndAOTStreams(t, cli, dir)
	if stderr != "" || strings.Join(strings.Fields(out), " ") != wantInMem {
		t.Fatalf("JIT/AOT GranDB in-memory mismatch:\nstdout=%q\nstderr=%q\nwant=%q", out, stderr, wantInMem)
	}
	runQemuARM64 := func(exe string) ([]byte, []byte, bool, error) {
		qemu, err := exec.LookPath("qemu-aarch64")
		if err != nil {
			return nil, nil, false, nil
		}
		var args []string
		if _, err := os.Stat("/usr/aarch64-linux-gnu/lib/ld-linux-aarch64.so.1"); err == nil {
			args = []string{"-L", "/usr/aarch64-linux-gnu", exe}
		} else if _, err := os.Stat("/lib/ld-linux-aarch64.so.1"); err == nil {
			args = []string{exe}
		} else {
			return nil, nil, false, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, qemu, args...)
		cmd.Dir = dir
		var armOut, armErr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &armOut, &armErr
		err = cmd.Run()
		return armOut.Bytes(), armErr.Bytes(), true, err
	}

	if _, err := exec.LookPath("qemu-aarch64"); err == nil {
		armExe, buildOut, buildErr := wbBuildWithCLI(t, dir, "main.joss", "phase3_grandb_inmem_arm64", "", "--target", "linux-arm64")
		if buildErr != nil {
			t.Fatalf("linux-arm64 in-memory GranDB build failed: %v\n%s", buildErr, buildOut)
		}
		if armOut, armErr, ran, err := runQemuARM64(armExe); ran {
			if err != nil {
				t.Fatalf("qemu-aarch64 in-memory GranDB run failed: %v\nout=%q\nerr=%q", err, string(armOut), string(armErr))
			}
			if string(armOut) != out || string(armErr) != stderr {
				t.Fatalf("linux-arm64 in-memory GranDB mismatch vs amd64:\narm64=(%q,%q)\namd64=(%q,%q)", string(armOut), string(armErr), out, stderr)
			}
		}
	}

	sourceSeeded := `
array $seeded = GranDB::table("seeded_items")->get()
var $first = GranDB::table("seeded_items")->where("id", "1")->first()
int $upd = GranDB::table("seeded_items")->where("id", "2")->update({"label": "beta2"})
var $second = GranDB::table("seeded_items")->where("id", "2")->first()
print(count($seeded))
print($first["label"])
print($upd)
print($second["label"])
`
	const wantSeeded = "2 alpha 1 beta2"

	p := parser.NewParser(parser.NewLexer(sourceSeeded))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parser errors: %v", p.Errors())
	}
	units := append([]analyzer.SourceUnit{{Path: "grandb_seeded.joss", Program: prog}}, std.GetStdlibUnits()...)
	prep := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prep.HasErrors() {
		t.Fatalf("analyzer errors: %v", prep.Diagnostics)
	}
	irProg, err := ir.NewLowerer(prep, nil).LowerProgram("grandb_seeded")
	if err != nil {
		t.Fatalf("lowering failed: %v", err)
	}
	seeds := map[string][]map[string]string{
		"seeded_items": {
			{"id": "1", "label": "alpha"},
			{"id": "2", "label": "beta"},
		},
	}

	hostExe := filepath.Join(dir, "grandb_seeded_host")
	if runtime.GOOS == "windows" {
		hostExe += ".exe"
	}
	if _, err := backend.BuildProgram(irProg, backend.BuildOptions{
		Target:     backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH},
		Backend:    backend.BackendAuto,
		OutputPath: hostExe,
		SeedTables: seeds,
	}); err != nil {
		t.Fatalf("host BuildProgram(SeedTables) failed: %v", err)
	}
	hostOut, hostErr := exec.Command(hostExe).CombinedOutput()
	if hostErr != nil {
		t.Fatalf("host seeded binary failed: %v\n%s", hostErr, string(hostOut))
	}
	if strings.Join(strings.Fields(string(hostOut)), " ") != wantSeeded {
		t.Fatalf("host seeded GranDB mismatch: got=%q want=%q", string(hostOut), wantSeeded)
	}

	if _, err := exec.LookPath("qemu-aarch64"); err == nil {
		armSeedExe := filepath.Join(dir, "grandb_seeded_arm64")
		if _, err := backend.BuildProgram(irProg, backend.BuildOptions{
			Target:     backend.Target{OS: "linux", Arch: "arm64"},
			Backend:    backend.BackendAuto,
			OutputPath: armSeedExe,
			SeedTables: seeds,
		}); err != nil {
			t.Fatalf("arm64 BuildProgram(SeedTables) failed: %v", err)
		}
		if armSeedOut, armSeedErr, ran, err := runQemuARM64(armSeedExe); ran {
			if err != nil {
				t.Fatalf("arm64 seeded binary failed: %v\nout=%q\nerr=%q", err, string(armSeedOut), string(armSeedErr))
			}
			if string(armSeedOut) != string(hostOut) {
				t.Fatalf("arm64 seeded GranDB mismatch vs amd64: arm64=%q amd64=%q", string(armSeedOut), string(hostOut))
			}
		}
	}
}
