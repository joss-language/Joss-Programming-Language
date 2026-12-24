// Command testperf consumes go test -json. Keep elapsed times only, never
// cache test output. Compare on the same runner OS and architecture.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"strings"
)

type history map[string][]float64

func collect(r io.Reader, out io.Writer) (map[string]float64, error) {
	d := json.NewDecoder(r)
	times := map[string]float64{}
	failed := false
	type testID struct{ pkg, name string }
	logs := map[testID]string{}
	for {
		var event struct {
			Action, Package, Test, Output string
			Elapsed                       float64
		}
		err := d.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		key := testID{event.Package, event.Test}
		switch event.Action {
		case "run":
			logs[key] = ""
			// Preserve the last operation in the job log even if a runner is
			// stopped before the package can report a failure. No test output.
			if strings.HasSuffix(event.Package, "/tests/native") && !strings.Contains(event.Test, "/") {
				fmt.Fprintf(out, "Running %s\n", event.Test)
			}
		case "skip":
			delete(logs, key)
		case "fail", "build-fail":
			failed = true
			fmt.Fprint(out, logs[key])
			delete(logs, key)
			// A package timeout can omit the final event for the active test.
			if event.Test == "" {
				for id, output := range logs {
					if id.pkg == event.Package {
						fmt.Fprintf(out, "Unfinished test: %s/%s\n%s", id.pkg, id.name, output)
						delete(logs, id)
					}
				}
			}
		case "build-output":
			fmt.Fprint(out, event.Output)
		case "output":
			if event.Test == "" {
				fmt.Fprint(out, event.Output)
			} else {
				logs[key] += event.Output
				if len(logs[key]) > 65536 {
					logs[key] = logs[key][len(logs[key])-65536:]
				}
			}
		case "pass":
			if event.Test != "" {
				times[event.Package+"/"+event.Test] = event.Elapsed
				delete(logs, key)
			}
		}
	}
	if !failed && len(logs) != 0 {
		for id := range logs {
			fmt.Fprintf(out, "Unfinished test: %s/%s\n", id.pkg, id.name)
		}
		return nil, fmt.Errorf("truncated test stream")
	}
	if failed || len(times) == 0 {
		return nil, fmt.Errorf("unsuccessful or empty test stream")
	}
	return times, nil
}

func compare(prev history, times map[string]float64, out io.Writer) history {
	next := history{}
	for name, now := range times {
		samples := prev[name]
		if len(samples) >= 3 {
			sorted := slices.Clone(samples)
			slices.Sort(sorted)
			median := sorted[len(sorted)/2]
			// Wall time includes scheduling, I/O and compilation. Flag sustained
			// changes for inspection; CPU scaling tests provide hard limits.
			if now > median*2 && now-median > 0.5 {
				fmt.Fprintf(out, "::warning::%s took %.3fs (median %.3fs)\n", strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(name), now, median)
			}
		}
		samples = append(samples, now)
		next[name] = samples[max(0, len(samples)-5):]
	}
	return next
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go test -json ./... | testperf history.json")
	}
	path := os.Args[1]
	var prev history
	if data, err := os.ReadFile(path); err == nil {
		if err = json.Unmarshal(data, &prev); err != nil {
			log.Fatal(err)
		}
	} else if !os.IsNotExist(err) {
		log.Fatal(err)
	}
	times, err := collect(os.Stdin, os.Stdout)
	if err != nil {
		log.Fatal(err)
	}
	data, err := json.Marshal(compare(prev, times, os.Stdout))
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Recorded %d test and subtest durations\n", len(times))
}
