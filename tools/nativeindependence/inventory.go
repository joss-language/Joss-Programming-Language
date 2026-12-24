package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// The migration inventory counts both the product and the historical
// emitters still present before phase 6. No admissible source can select
// instruction forms in Go or emit bytes manually, even on another host.
func checkEmissionInventory(in io.Reader) error {
	var inventory struct {
		Schema     int
		Operations map[string]struct {
			Variants []struct {
				Source    string
				Selection map[string]int `json:"go_selection"`
				Emission  map[string]int
			}
		}
	}
	decoder := json.NewDecoder(in)
	if err := decoder.Decode(&inventory); err != nil {
		return fmt.Errorf("read native inventory: %w", err)
	}
	if inventory.Schema != 1 || len(inventory.Operations) == 0 || decoder.Decode(new(any)) != io.EOF {
		return fmt.Errorf("invalid native inventory")
	}
	excluded := 0
	for id, operation := range inventory.Operations {
		for _, v := range operation.Variants {
			if len(v.Selection) == 0 && len(v.Emission) == 0 {
				continue
			}
			name, _, ok := strings.Cut(v.Source, ":")
			if !ok || name == "" {
				return fmt.Errorf("invalid inventoried emitter source %q", v.Source)
			}
			if sourceFile(name) || bootstrapSource(name) || suiteInput(name) {
				return fmt.Errorf("legacy emission or instruction selection admitted for %s from %s", id, v.Source)
			}
			for _, sites := range []map[string]int{v.Selection, v.Emission} {
				for _, count := range sites {
					if count <= 0 {
						return fmt.Errorf("invalid call count for %s", v.Source)
					}
					excluded += count
				}
			}
		}
	}
	fmt.Printf("inventory: %d operations, %d historical call sites excluded, zero admitted\n", len(inventory.Operations), excluded)
	return nil
}

func verifyEmissionInventory() error {
	file, err := os.Open("migration/native-inventory.json")
	if err != nil {
		return err
	}
	defer file.Close()
	return checkEmissionInventory(file)
}
