package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
)

func checkCPULog(path string, out io.Writer) error {
	if path == "-" {
		return summarizeCPU(os.Stdin, out)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return summarizeCPU(f, out)
}

type cpuRoute struct {
	count, errors, alerts int
	sums                  map[string]float64
	peakRSS               int64
	focus                 [2]map[string]int
}

func majorityCPU(counts map[string]int, n int) string {
	for name, count := range counts {
		if count > n/2 {
			return name
		}
	}
	return "mixed"
}

// Parse only the metrics suffix. Never echo arbitrary log lines, query
// parameters, response bodies or user-provided diagnostic labels.
func summarizeCPU(r io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	routes := map[string]*cpuRoute{}
	keys := strings.Fields("wall_us cpu_us sql_us sql_cpu_us http_us http_cpu_us json_decode_cpu_us json_encode_cpu_us gc_attempts gc_runs gc_pause_ns rss_after")
	skipped, high, growth := 0, 0, 0
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "[JOSS-CPU-001] cpu_pct=") {
			high++
		}
		if strings.Contains(line, "[JOSS-CPU-002] cpu_pct=") {
			growth++
		}
		start := strings.Index(line, "[status:")
		if start < 0 {
			continue
		}
		prefix, suffix, ok := strings.Cut(line[start:], " [process ")
		head := strings.Fields(prefix)
		if !ok || len(head) < 3 || len(suffix) > 4096 {
			skipped++
			continue
		}
		method, path := head[len(head)-2], head[len(head)-1]
		if _, tail, found := strings.Cut(prefix, "[Metodo: "); found {
			method, _, _ = strings.Cut(tail, "]")
			if method == "" || strings.ContainsAny(method, " \t") {
				skipped++
				continue
			}
		}
		path, _, _ = strings.Cut(path, "?")
		status, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(head[0], "[status:"), "]"))
		if err != nil || status < 100 || status > 599 || !strings.HasPrefix(path, "/") || len(method) > 16 || len(path) > 512 {
			skipped++
			continue
		}
		fields := map[string]string{}
		for _, field := range strings.Fields(suffix) {
			name, value, ok := strings.Cut(strings.Trim(field, "[]"), "=")
			if ok {
				fields[name] = value
			}
		}
		values := map[string]int64{}
		for _, key := range keys {
			value, err := strconv.ParseInt(fields[key], 10, 64)
			if err != nil || value < 0 {
				break
			}
			values[key] = value
		}
		if len(values) != len(keys) {
			skipped++
			continue
		}
		name := strconv.QuoteToASCII(method + " " + path)
		if routes[name] == nil && len(routes) >= 4096 {
			name = "*"
		}
		row := routes[name]
		if row == nil {
			row = &cpuRoute{sums: map[string]float64{}, focus: [2]map[string]int{{}, {}}}
			routes[name] = row
		}
		row.count++
		if strings.Contains(prefix, "[JOSS-CPU-005] Advertencia ") {
			row.alerts++
		}
		if status >= 400 {
			row.errors++
		}
		for k, v := range values {
			row.sums[k] += float64(v)
		}
		row.peakRSS = max(row.peakRSS, values["rss_after"])
		for i, key := range []string{"cpu_focus", "wall_focus"} {
			switch v := fields[key]; v {
			case "sql", "http", "json", "gc", "other", "unknown":
				row.focus[i][v]++
			default:
				row.focus[i]["unknown"]++
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	fmt.Fprintf(out, "[CPU] routes=%d skipped=%d JOSS-CPU-001=%d JOSS-CPU-002=%d\n", len(routes), skipped, high, growth)
	if len(routes) == 0 {
		return fmt.Errorf("JOSS-CPU-003: no complete HTTP metrics")
	}
	names := make([]string, 0, len(routes))
	for name := range routes {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := routes[names[i]].sums["cpu_us"], routes[names[j]].sums["cpu_us"]
		if a == b {
			return names[i] < names[j]
		}
		return a > b
	})
	for _, name := range names {
		row := routes[name]
		n := float64(row.count)
		fmt.Fprintf(out, "%s n=%d errors=%d cpu_focus=%s wall_focus=%s rss_peak_mib=%.2f", name, row.count, row.errors, majorityCPU(row.focus[0], row.count), majorityCPU(row.focus[1], row.count), float64(row.peakRSS)/(1<<20))
		for _, k := range keys[:len(keys)-1] {
			fmt.Fprintf(out, " avg_%s=%.2f", k, row.sums[k]/n)
		}
		fmt.Fprintf(out, " JOSS-CPU-005=%d\n", row.alerts)
	}
	return nil
}
