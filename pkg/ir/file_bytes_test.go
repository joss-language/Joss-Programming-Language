package ir

import "testing"

func TestFileBytesLinkage(t *testing.T) {
	p := NewProgram("direct")
	l, err := LinkFileReader(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 {
		t.Fatal("mutated input")
	}
	f := l.Functions["__joss_file_get_bytes"]
	if f == nil || f.SourceFile != "<std/system/file_bytes.joss>" {
		t.Fatal("wrong file reader owner")
	}
	if err := NewVerifier().Verify(l); err != nil {
		t.Fatal(err)
	}
	p.AddFunction(l.Functions["__joss_view_bytes"])
	if _, err := LinkFileReader(p, true); err != nil {
		t.Fatal(err)
	}
	p.Functions["__joss_view_bytes"].SourceFile = "app.joss"
	if _, err := LinkFileReader(p, true); err == nil {
		t.Fatal("accepted a foreign view")
	}
	for _, symbol := range []string{"file_get_contents", "fn_file_get_contents", "__joss_file_get_bytes", "fn___joss_file_get_bytes"} {
		p := NewProgram("conflict")
		p.AddFunction(NewFunction(symbol, TypeI64))
		if _, err := LinkFileReader(p, true); err == nil {
			t.Fatalf("accepted reserved symbol %s", symbol)
		}
	}
}

func TestFileReaderUsesTargetStreamABI(t *testing.T) {
	for _, tc := range []struct{ os, arch, owner string }{
		{"windows", "amd64", "windows"},
		{"windows", "arm64", "windows"},
		{"darwin", "amd64", "darwin"},
		{"darwin", "arm64", "darwin"},
		{"linux", "amd64", "linux"},
		{"linux", "arm64", "linux"},
		{"android", "arm64", "linux"},
	} {
		t.Run(tc.os+"-"+tc.arch, func(t *testing.T) {
			p := NewProgram("direct")
			linked, err := LinkFileReaderForTarget(p, false, tc.os, tc.arch)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Functions) != 0 {
				t.Fatal("mutated input")
			}
			owners := map[string]string{
				"joss_stream_open":         "file_open.windows.joss",
				"__joss_stream_read_retry": "file_reader.joss",
			}
			if tc.os != "windows" {
				owners["joss_stream_open"] = "file_open.posix.joss"
				owners["__joss_file_open_flags"] = "file_open." + tc.owner + ".joss"
			} else if linked.Functions["__joss_file_open_flags"] != nil {
				t.Fatal("Windows retained POSIX open flags")
			}
			for name, owner := range owners {
				fn := linked.Functions[name]
				if fn == nil || fn.SourceFile != "<std/sys/"+owner+">" {
					t.Fatalf("unexpected owner for %s", name)
				}
				for _, symbol := range []string{name, "fn_" + name} {
					p.Functions[symbol] = NewFunction(symbol, TypeI64)
					if _, err := LinkFileReaderForTarget(p, false, tc.os, tc.arch); err == nil {
						t.Fatalf("accepted foreign %s", symbol)
					}
					delete(p.Functions, symbol)
				}
			}
		})
	}
	if _, err := LinkFileReaderForTarget(NewProgram("bad"), false, "unknown", "arm64"); err == nil {
		t.Fatal("unknown file ABI must fail")
	}
}

func TestFileReaderLinksOnlyRequiredViews(t *testing.T) {
	p, err := LinkFileReader(NewProgram("text"), false)
	if err != nil {
		t.Fatal(err)
	}
	f := p.Functions["file_get_contents"]
	if f == nil || f.SourceFile != "<std/sys/file_reader.joss>" || p.Functions["__joss_file_get_bytes"] != nil || p.Functions["__joss_view_bytes"] != nil {
		t.Fatal("incorrect file reader dependency selection")
	}
	if err := NewVerifier().Verify(p); err != nil {
		t.Fatal(err)
	}
}
