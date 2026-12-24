package ir

import "testing"

func TestPOSIXTaskStreamOwners(t *testing.T) {
	for _, target := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"android", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}} {
		t.Run(target[0]+"-"+target[1], func(t *testing.T) {
			p := NewProgram("streams")
			streams, err := LinkPOSIXTaskStreams(p, target[0], target[1])
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Functions) != 0 || streams.Functions["__joss_process_spawn"] != nil || streams.Functions["__joss_process_events"] != nil {
				t.Fatal("stream linkage changed the input or retained process operations")
			}
			osName := target[0]
			if osName == "android" {
				osName = "linux"
			}
			owner, foreign := "__joss_file_ring_setup", "__joss_file_aio_transfer"
			if osName == "darwin" {
				owner, foreign = foreign, owner
			}
			if f := streams.Functions[owner]; f == nil || f.SourceFile != posixFileTaskSource(osName) || streams.Functions[foreign] != nil {
				t.Fatalf("invalid platform binding for %s", owner)
			}
			both, err := LinkPOSIXProcessLaunch(streams, target[0], target[1], true)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"__joss_posix_io_register", "__joss_future_io_update"} {
				if streams.Functions[name] == nil || both.Functions[name] != streams.Functions[name] {
					t.Fatalf("did not reuse %s", name)
				}
			}
			for name := range streams.Functions {
				for _, candidate := range []string{name, "fn_" + name} {
					p.Functions[candidate] = NewFunction(candidate, TypeI64)
					if _, err := LinkPOSIXTaskStreams(p, target[0], target[1]); err == nil {
						t.Errorf("accepted forged %s", candidate)
					}
					delete(p.Functions, candidate)
				}
			}
		})
	}
}

func TestWindowsTaskStreamOwners(t *testing.T) {
	input := NewProgram("worker_streams")
	linked, err := LinkWindowsTaskStreams(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(input.Functions) != 0 {
		t.Fatal("mutated input")
	}
	for _, name := range []string{"__joss_file_win_result", "__joss_file_win_register", "__joss_file_win_cancel", "__joss_file_win_receive", "__joss_file_win_send", "__joss_future_io_update"} {
		f := linked.Functions[name]
		source := fileOverlappedSource
		if name == "__joss_future_io_update" {
			source = futureIOSource
		}
		if f == nil || f.SourceFile != source {
			t.Fatalf("missing owner %s", name)
		}
		for _, shadow := range []string{name, "fn_" + name} {
			input.Functions[shadow] = NewFunction(shadow, TypeI64)
			if _, err := LinkWindowsTaskStreams(input); err == nil {
				t.Fatalf("accepted shadow %s", shadow)
			}
			delete(input.Functions, shadow)
		}
	}
	if again, err := LinkWindowsTaskStreams(linked); err != nil || again != linked {
		t.Fatalf("non-idempotent stream binding: %v", err)
	}
}

func TestFileTransferOwners(t *testing.T) {
	for _, osName := range []string{"darwin", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			t.Run(osName+"-"+arch, func(t *testing.T) {
				p := NewProgram("files")
				linked, err := LinkFileTransfer(p, osName, arch)
				if err != nil {
					t.Fatal(err)
				}
				names := []string{"__joss_file_aio_wait"}
				source := fileAIOSource
				if osName == "windows" {
					names = []string{"__joss_file_overlapped_begin", "__joss_file_overlapped_complete"}
					source = fileOverlappedSource
				}
				if len(p.Functions) != 0 || len(linked.Functions) != len(names) {
					t.Fatal("unexpected file transfer dependency or input mutation")
				}
				if again, err := LinkFileTransfer(linked, osName, arch); err != nil || again != linked {
					t.Fatalf("non-idempotent file owner: %v", err)
				}
				for _, name := range names {
					fn := linked.Functions[name]
					if fn == nil || fn.SourceFile != source {
						t.Fatalf("missing %s", name)
					}
					for _, bad := range []string{name, "fn_" + name} {
						p.Functions[bad] = NewFunction(bad, TypeI64)
						if _, err := LinkFileTransfer(p, osName, arch); err == nil {
							t.Fatalf("accepted forged %s", bad)
						}
						delete(p.Functions, bad)
					}
					p.Functions[name] = fn
					patched, err := LinkFileTransfer(p, osName, arch)
					if err != nil || patched.Functions[name] != fn || len(patched.Functions) != len(names) {
						t.Fatalf("cannot preserve partial %s: %v", name, err)
					}
					delete(p.Functions, name)
				}
			})
		}
	}
	for _, bad := range [][2]string{{"linux", "amd64"}, {"android", "arm64"}, {"darwin", "386"}} {
		if _, err := LinkFileTransfer(NewProgram("invalid"), bad[0], bad[1]); err == nil {
			t.Fatalf("accepted unsupported transfer target %v", bad)
		}
	}
}
