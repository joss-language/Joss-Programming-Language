package main

import (
	"io"
	"strings"
	"testing"
)

func TestInterruptedPackageReportsOnlyItsUnfinishedTests(t *testing.T) {
	const events = `{"Action":"run","Package":"p/sub","Test":"TestOther"}
{"Action":"run","Package":"p","Test":"TestSkip"}
{"Action":"skip","Package":"p","Test":"TestSkip"}
{"Action":"run","Package":"p","Test":"TestProbe"}
{"Action":"output","Package":"p","Test":"TestProbe","Output":"panic: test timed out\n"}
{"Action":"fail","Package":"p"}`
	var out strings.Builder
	_, err := collect(strings.NewReader(events), &out)
	if err == nil || out.String() != "Unfinished test: p/TestProbe\npanic: test timed out\n" {
		t.Fatalf("got %q, err %v", out.String(), err)
	}
}

func TestNativeProgressSurvivesTruncatedStream(t *testing.T) {
	const events = `{"Action":"pass","Package":"p","Test":"TestDone"}
{"Action":"run","Package":"p/tests/native","Test":"TestSocket"}
{"Action":"run","Package":"p/tests/native","Test":"TestSocket/reader"}
{"Action":"output","Package":"p/tests/native","Test":"TestSocket/reader","Output":"private payload"}
{"Action":"pass","Package":"p/tests/native","Test":"TestSocket/reader"}`
	var out strings.Builder
	_, err := collect(strings.NewReader(events), &out)
	if err == nil || out.String() != "Running TestSocket\nUnfinished test: p/tests/native/TestSocket\n" {
		t.Fatalf("truncated stream: %q, %v", out.String(), err)
	}
	out.Reset()
	complete := events + "\n" + `{"Action":"pass","Package":"p/tests/native","Test":"TestSocket"}`
	if _, err := collect(strings.NewReader(complete), &out); err != nil || out.String() != "Running TestSocket\n" {
		t.Fatalf("normal completion: %q, %v", out.String(), err)
	}
}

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
