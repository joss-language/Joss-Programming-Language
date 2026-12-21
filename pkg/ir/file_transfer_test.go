package ir

import "testing"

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
