package main

import (
	"io"
	"strings"
	"testing"
)

func TestAllSubtestsAndMedian(t *testing.T) {
	const events = `{"Action":"pass","Package":"p","Test":"TestCodec/json","Elapsed":2.4}
{"Action":"pass","Package":"p","Test":"TestCodec","Elapsed":3}
{"Action":"pass","Package":"p","Elapsed":3.1}
{"Action":"skip","Package":"p","Test":"TestSkipped"}`
	got, err := collect(strings.NewReader(events), io.Discard)
	if err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	var out strings.Builder
	next := compare(history{"p/TestCodec/json": {1, 1, 1, 1, 9}, "p/TestCodec": {1, 1}}, got, &out)
	if strings.Count(out.String(), "::warning::") != 1 || len(next["p/TestCodec/json"]) != 5 || next["p/TestCodec/json"][4] != 2.4 {
		t.Fatal(next, out.String())
	}
	for _, broken := range []string{"", events + "!", events + "\n" + `{"Action":"fail"}`} {
		if _, err := collect(strings.NewReader(broken), io.Discard); err == nil {
			t.Error("accepted failed stream")
		}
	}
}
