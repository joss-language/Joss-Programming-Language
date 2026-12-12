package native_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// TestDifferential_SQLiteRollbackJournalReplay captures a genuine SQLite
// rollback journal while a transaction is still open. The Joss reader must
// reconstruct the pre-transaction image byte-for-byte, in both execution
// modes. The writer transaction is deliberately kept open until both readers
// have consumed the disposable capture; it is never committed.
func TestDifferential_SQLiteRollbackJournalReplay(t *testing.T) {
	work := t.TempDir()
	fixtures := filepath.Join(wbRepoRoot(t), "tests", "grandb")
	source := filepath.Join(fixtures, "sqlite-rollback-reader.joss")
	joss := wbBuildJossCLI(t)
	dbPath := filepath.Join(work, "journal.db")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	for _, statement := range []string{
		"PRAGMA page_size=512",
		"PRAGMA journal_mode=DELETE",
		"PRAGMA synchronous=FULL",
		"PRAGMA cache_size=1",
		"PRAGMA cache_spill=ON",
		"CREATE TABLE records (id INTEGER PRIMARY KEY, payload BLOB NOT NULL)",
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("reference SQLite statement %q: %v", statement, err)
		}
	}
	for i := 1; i <= 80; i++ {
		if _, err := db.Exec("INSERT INTO records(id, payload) VALUES (?, zeroblob(450))", i); err != nil {
			t.Fatalf("seed row %d: %v", i, err)
		}
	}
	baseline, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for i := 1; i <= 80; i++ {
		payload := bytes.Repeat([]byte{byte(i)}, 450)
		if _, err := tx.Exec("UPDATE records SET payload=? WHERE id=?", payload, i); err != nil {
			t.Fatalf("spill update %d: %v", i, err)
		}
	}

	// Enough new leaves to force some dirty pages past the original EOF.
	for i := 81; i <= 90; i++ {
		if _, err := tx.Exec("INSERT INTO records(id, payload) VALUES (?, zeroblob(450))", i); err != nil {
			t.Fatalf("spill insert %d: %v", i, err)
		}
	}

	journalPath := dbPath + "-journal"
	journal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatalf("SQLite did not leave a rollback journal while transaction was open: %v", err)
	}
	current, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(current) <= len(baseline) {
		t.Fatal("SQLite cache spill did not extend the on-disk database before rollback")
	}
	pageSize := int(binary.BigEndian.Uint16(baseline[16:18]))
	if pageSize == 0 {
		t.Fatal("SQLite baseline has an invalid page size")
	}
	if len(journal) < 28 {
		t.Fatalf("SQLite rollback journal header is incomplete: %d bytes", len(journal))
	}
	sectorSize := int(binary.BigEndian.Uint32(journal[20:24]))
	checksumOffset := sectorSize + 4 + pageSize
	if sectorSize < 32 || checksumOffset+4 > len(journal) {
		t.Fatalf("SQLite rollback journal has no complete record: len=%d sector=%d page=%d", len(journal), sectorSize, pageSize)
	}
	if !bytes.Equal(journal[:8], []byte{0xd9, 0xd5, 0x05, 0xf9, 0x20, 0xa1, 0x63, 0xd7}) {
		t.Fatalf("SQLite rollback journal has unexpected magic %x", journal[:8])
	}
	corruptJournal := bytes.Clone(journal)
	corruptJournal[checksumOffset] ^= 0xff

	artifact, buildOut, err := wbBuildWithCLI(t, work, source, "sqlite-rollback-reader", "native")
	if err != nil {
		t.Fatalf("build SQLite rollback reader: %v\n%s", err, buildOut)
	}
	checkSQLiteReaderImports(t, artifact)

	for _, mode := range []struct {
		name    string
		command string
		args    []string
	}{
		{name: "JIT", command: joss, args: []string{"run", source}},
		{name: "AOT", command: artifact},
	} {
		t.Run(mode.name, func(t *testing.T) {

			for _, state := range []struct {
				name       string
				image      []byte
				journal    []byte
				locked     bool
				diagnostic string
			}{
				{name: "commit_shrinks_image", image: baseline},
				{name: "commit_rejects_stale_image", image: current, diagnostic: "changed before commit"},
				{name: "commit_leaves_hot_journal", image: current, journal: journal, diagnostic: "without sidecars"},
				{name: "commit_respects_reader_lock", image: baseline, locked: true, diagnostic: "database is busy"},
			} {
				t.Run(state.name, func(t *testing.T) {
					dir := t.TempDir()
					target := filepath.Join(dir, "journal.db")
					journalFile := target + "-journal"
					if err := os.WriteFile(filepath.Join(dir, "original.db"), baseline, 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(target, state.image, 0600); err != nil {
						t.Fatal(err)
					}
					if state.journal != nil {
						if err := os.WriteFile(journalFile, state.journal, 0600); err != nil {
							t.Fatal(err)
						}
					}
					ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
					defer cancel()

					if state.locked {
						reference, err := sql.Open("sqlite", target)
						if err != nil {
							t.Fatal(err)
						}
						defer reference.Close()
						reader, err := reference.BeginTx(ctx, nil)
						if err != nil {
							t.Fatal(err)
						}
						defer reader.Rollback()
						var count int
						if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM records").Scan(&count); err != nil || count != 80 {
							t.Fatalf("hold a SQLite reader lock: count=%d error=%v", count, err)
						}
					}

					cmd := exec.CommandContext(ctx, mode.command, mode.args...)
					cmd.Dir = dir
					cmd.Env = append(os.Environ(), "DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=", "JOSS_SQLITE_COMMIT_IMAGE=1")
					out, runErr := cmd.CombinedOutput()
					actual, err := os.ReadFile(target)
					if err != nil {
						t.Fatal(err)
					}
					if state.diagnostic != "" {
						if runErr == nil || !strings.Contains(string(out), state.diagnostic) || !bytes.Equal(actual, state.image) {
							t.Fatalf("expected %q and unchanged image: %v\n%s", state.diagnostic, runErr, out)
						}
						if state.journal != nil {
							preserved, err := os.ReadFile(journalFile)
							if err != nil || !bytes.Equal(preserved, state.journal) {
								t.Fatalf("commit altered an existing journal: %v", err)
							}
						} else if _, err := os.Stat(journalFile); !os.IsNotExist(err) {
							t.Fatalf("failed commit created a journal: %v", err)
						}
						return
					}
					if runErr != nil || wbNormalizeOutput(string(out)) != "SQLITE-COMMIT-IMAGE-OK" {
						t.Fatalf("commit image: %v\n%s", runErr, out)
					}
					if len(actual) != 1024 || binary.BigEndian.Uint32(actual[24:28]) != binary.BigEndian.Uint32(baseline[24:28])+1 {
						t.Fatalf("commit did not shrink the image and advance its change counter: bytes=%d", len(actual))
					}
					if _, err := os.Stat(journalFile); !os.IsNotExist(err) {
						t.Fatalf("commit left its rollback journal: %v", err)
					}

					reference, err := sql.Open("sqlite", target)
					if err != nil {
						t.Fatal(err)
					}
					defer reference.Close()
					var integrity, payload string
					if err := reference.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
						t.Fatalf("committed SQLite image integrity = %q: %v", integrity, err)
					}
					if err := reference.QueryRowContext(ctx, "SELECT payload FROM records WHERE id=12").Scan(&payload); err != nil || payload != "committed" {
						t.Fatalf("committed SQLite row = %q: %v", payload, err)
					}
				})
			}

			t.Run("sqlite_recovers_joss_journal", func(t *testing.T) {
				dir := t.TempDir()
				recoveryPath := filepath.Join(dir, "journal.db")
				if err := os.WriteFile(filepath.Join(dir, "original.db"), baseline, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(recoveryPath, current, 0600); err != nil {
					t.Fatal(err)
				}

				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, mode.command, mode.args...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=", "JOSS_SQLITE_ENCODE_JOURNAL=1")
				out, err := cmd.CombinedOutput()
				if err != nil || wbNormalizeOutput(string(out)) != "SQLITE-ENCODE-JOURNAL-OK" {
					t.Fatalf("encode Joss rollback journal: %v\n%s", err, out)
				}

				reference, err := sql.Open("sqlite", recoveryPath)
				if err != nil {
					t.Fatal(err)
				}
				defer reference.Close()
				var integrity string
				if err := reference.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
					t.Fatalf("reference SQLite recovery integrity = %q: %v", integrity, err)
				}
				if err := reference.Close(); err != nil {
					t.Fatal(err)
				}
				restored, err := os.ReadFile(recoveryPath)
				if err != nil || !bytes.Equal(restored, baseline) {
					t.Fatalf("reference SQLite did not restore the byte-for-byte baseline: restored=%d baseline=%d error=%v", len(restored), len(baseline), err)
				}
			})
			for _, sample := range []struct {
				name    string
				journal []byte
				torn    bool
				inPlace bool
				bad     bool
			}{
				{name: "restores_original", journal: journal},
				{name: "rejects_bad_checksum", journal: corruptJournal, bad: true},
				{name: "recovers_and_truncates_copy", journal: journal, inPlace: true},
				{name: "recovers_torn_database_header", journal: journal, inPlace: true, torn: true},
				{name: "preserves_corrupt_copy", journal: corruptJournal, inPlace: true, bad: true},
			} {
				t.Run(sample.name, func(t *testing.T) {
					dir := t.TempDir()
					database := current
					if sample.torn {
						database = make([]byte, 37)
						if err := os.WriteFile(filepath.Join(dir, "original.db"), baseline, 0600); err != nil {
							t.Fatal(err)
						}
						ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
						defer cancel()
						cmd := exec.CommandContext(ctx, mode.command, mode.args...)
						cmd.Dir = dir
						cmd.Env = append(os.Environ(), "DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=", "JOSS_SQLITE_ENCODE_JOURNAL=1")
						if output, err := cmd.CombinedOutput(); err != nil {
							t.Fatalf("create a full journal for torn recovery: %v\n%s", err, output)
						}
					} else if err := os.WriteFile(filepath.Join(dir, "journal.db-journal"), sample.journal, 0600); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "journal.db"), database, 0600); err != nil {
						t.Fatal(err)
					}

					ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, mode.command, mode.args...)
					cmd.Dir = dir
					cmd.Env = append(os.Environ(), "DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=", "JOSS_SQLITE_RECOVER_COPY=", "JOSS_SQLITE_ENCODE_JOURNAL=", "JOSS_SQLITE_COMMIT_IMAGE=")
					recoveredPath := filepath.Join(dir, "recovered.db")
					if sample.inPlace {
						cmd.Env = append(cmd.Env, "JOSS_SQLITE_RECOVER_COPY=1")
						recoveredPath = filepath.Join(dir, "journal.db")
					}
					out, runErr := cmd.CombinedOutput()
					got := wbNormalizeOutput(string(out))

					if sample.bad {
						if runErr == nil || !strings.Contains(got, "SQLite rollback journal record checksum is invalid") {
							t.Fatalf("corrupt checksum: got %q (%v), want explicit checksum diagnostic", got, runErr)
						}
						if sample.inPlace {
							actual, err := os.ReadFile(recoveredPath)
							if err != nil || !bytes.Equal(actual, current) {
								t.Fatalf("corrupt checksum changed the database copy: %v", err)
							}
							actual, err = os.ReadFile(filepath.Join(dir, "journal.db-journal"))
							if err != nil || !bytes.Equal(actual, corruptJournal) {
								t.Fatalf("corrupt checksum changed the journal copy: %v", err)
							}
						} else if _, err := os.Stat(recoveredPath); !os.IsNotExist(err) {
							t.Fatalf("corrupt checksum unexpectedly wrote recovered.db: %v", err)
						}
						return
					}

					if runErr != nil || got != "SQLITE-ROLLBACK-OK" {
						t.Fatalf("rollback reader: got %q (%v), want SQLITE-ROLLBACK-OK", got, runErr)
					}
					recovered, err := os.ReadFile(recoveredPath)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(recovered, baseline) {
						t.Fatalf("recovered database differs from baseline: recovered=%d baseline=%d", len(recovered), len(baseline))
					}
					if sample.inPlace {
						info, err := os.Stat(filepath.Join(dir, "journal.db-journal"))
						if err != nil || info.Size() != 0 {
							t.Fatalf("recovery did not truncate the journal: %v", err)
						}
					}
				})
			}
		})
	}
}
