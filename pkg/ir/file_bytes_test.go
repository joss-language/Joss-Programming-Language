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
