package main

import (
	"strings"
	"testing"
)

func TestCheckCPUReport(t *testing.T) {
	const row = "[Server] [status:200] GET /test?secret=hidden [process wall_us=8000 cpu_us=2000 cpu_pct=25 cpu_focus=json wall_focus=http rss_after=1048576] [gc_attempts=0 gc_runs=0 gc_pause_ns=0] [sql_us=100 sql_cpu_us=80 http_us=6000 http_cpu_us=200 json_decode_cpu_us=1000 json_encode_cpu_us=50]\n"
	var out strings.Builder
	err := summarizeCPU(strings.NewReader(row+strings.Replace(row, "200] GET", "500] [JOSS-CPU-005] Advertencia [CPU proceso 2390 ms, JSONDecoder::decode 2239 ms] [Metodo: GET] [CPU: 25%] [RAM: 1 MiB]", 1)+"[Server] [status:200] GET /old\n[JOSS-CPU-002] cpu_pct=50\n"), &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"routes=1 skipped=1", "JOSS-CPU-002=1", "n=2 errors=1", "JOSS-CPU-005=1", "cpu_focus=json wall_focus=http", "rss_peak_mib=1.00", "avg_cpu_us=2000.00"} {
		if !strings.Contains(out.String(), v) {
			t.Fatal(out.String())
		}
	}
	if strings.Contains(out.String(), "secret") {
		t.Fatal("query leaked")
	}
	if summarizeCPU(strings.NewReader("no metrics"), &out) == nil {
		t.Fatal("missing samples accepted")
	}
}
