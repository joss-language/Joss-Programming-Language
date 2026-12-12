package native_test

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const rangeLockSource = `
string $ready = env("JOSS_LOCK_READY")
string $release = env("JOSS_LOCK_RELEASE")
string $done = env("JOSS_LOCK_DONE")
int $h = JossOS::openLockableRaw(env("JOSS_LOCK_PATH"), false)
guard ($h != 0) : { file_put_contents($ready, "open-error"); throw "open lock failed" }
int $rc = JossOS::lockRangeRaw($h, 1073741826, 510, false)
file_put_contents($ready, strval($rc))
guard ($rc == 0) : { throw "lock failed" }
while (!file_exists($release)) {}
int $urc = JossOS::unlockRangeRaw($h, 1073741826, 510)
file_put_contents($done, strval($urc))
`

const localRangeLockSource = `
int $one = JossOS::openLockableRaw(env("JOSS_LOCK_PATH"), true)
int $two = JossOS::openLockableRaw(env("JOSS_LOCK_PATH"), true)
guard ($one != 0 && $two != 0) : { throw "open lock failed" }
int $first = JossOS::lockRangeRaw($one, 1073741826, 510, true)
int $busy = JossOS::lockRangeRaw($two, 1073741826, 510, true)
int $release = JossOS::unlockRangeRaw($one, 1073741826, 510)
int $again = JossOS::lockRangeRaw($two, 1073741826, 510, true)
int $final = JossOS::unlockRangeRaw($two, 1073741826, 510)
file_put_contents(env("JOSS_LOCAL_RESULT"), strval($first) . ":" . strval($busy) . ":" . strval($release) . ":" . strval($again) . ":" . strval($final))
`

func rangeLockCommand(t *testing.T, dir, source, name string) (*exec.Cmd, string) {
	t.Helper()
	path := filepath.Join(dir, name+".joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(name, "_jit") {
		return exec.Command(wbBuildJossCLI(t), "run", path), path
	}
	exe, buildOut, err := wbBuildWithCLI(t, dir, filepath.Base(path), name, "native")
	if err != nil {
		t.Fatalf("range-lock AOT build failed: %v\n%s", err, buildOut)
	}
	return exec.Command(exe), path
}

func waitRangeMarker(t *testing.T, path string, want string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && strings.TrimSpace(string(data)) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for marker %s=%q", path, want)
}

func runRangeLockReference(t *testing.T, mode string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "reference.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE probe (id INTEGER PRIMARY KEY, value TEXT)"); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	ready := filepath.Join(dir, "ready")
	release := filepath.Join(dir, "release")
	done := filepath.Join(dir, "done")
	// The lock handle must refer to an existing file.  Use the real SQLite
	// database so the byte-range protocol is exercised against SQLite's VFS.
	lockPath := dbPath
	cmd, _ := rangeLockCommand(t, dir, rangeLockSource, "range_lock_"+mode)
	cmd.Dir = dir
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd = exec.CommandContext(ctx, cmd.Args[0], cmd.Args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"JOSS_LOCK_PATH="+lockPath,
		"JOSS_LOCK_READY="+ready,
		"JOSS_LOCK_RELEASE="+release,
		"JOSS_LOCK_DONE="+done,
		"DB_CONNECTION=sqlite", "DB_DATABASE="+dbPath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	waitRangeMarker(t, ready, "0")

	check, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	check.SetMaxOpenConns(4)
	if _, err := check.Exec("PRAGMA busy_timeout=0"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := check.QueryRow("SELECT count(*) FROM probe").Scan(&n); err != nil {
		t.Fatalf("SHARED range lock must permit SELECT: %v", err)
	}
	conn, err := check.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("SHARED range lock must permit BEGIN IMMEDIATE: %v", err)
	}
	_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
	conn.Close()
	if _, err := check.Exec("BEGIN EXCLUSIVE"); err == nil {
		t.Fatal("SHARED range lock must block BEGIN EXCLUSIVE")
	} else {
		message := strings.ToLower(err.Error())
		if !strings.Contains(message, "busy") && !strings.Contains(message, "locked") {
			t.Fatalf("BEGIN EXCLUSIVE returned non-SQLITE_BUSY error: %v", err)
		}
	}
	check.Close()

	if err := os.WriteFile(release, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
	waitRangeMarker(t, done, "0")
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%s lock process failed: %v", mode, err)
	}
	check, err = sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := check.Exec("BEGIN EXCLUSIVE"); err != nil {
		t.Fatalf("BEGIN EXCLUSIVE must work after range unlock: %v", err)
	}
	_, _ = check.Exec("ROLLBACK")
	check.Close()
}

func TestNativeFileRangeLockSQLiteReferenceJITAndAOT(t *testing.T) {
	for _, mode := range []string{"jit", "aot"} {
		t.Run(mode, func(t *testing.T) { runRangeLockReference(t, mode) })
	}
}

func TestNativeFileRangeLockLocalDescriptorRelease(t *testing.T) {
	for _, mode := range []string{"jit", "aot"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "local.lock")
			result := filepath.Join(dir, "local.result")
			if err := os.WriteFile(path, []byte("lock"), 0600); err != nil {
				t.Fatal(err)
			}
			cmd, _ := rangeLockCommand(t, dir, localRangeLockSource, "local_range_lock_"+mode)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "JOSS_LOCK_PATH="+path, "JOSS_LOCAL_RESULT="+result)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s local descriptor probe failed: %v\n%s", mode, err, out)
			}
			waitRangeMarker(t, result, "0:1:0:0:0")
			data, readErr := os.ReadFile(result)
			if readErr != nil {
				t.Fatal(readErr)
			}
			got := strings.TrimSpace(string(data))
			if got != "0:1:0:0:0" {
				t.Fatalf("%s local descriptor protocol = %q, want 0:1:0:0:0", mode, got)
			}
		})
	}
}
