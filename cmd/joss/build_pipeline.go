package main

import (
	"os"
	"strings"
)

type ProjectBuildConfig struct {
	KeepClasses []string
	KeepSymbols []string
}

// LoadProjectBuildConfig reads the reachability overrides used by native lowering.
func LoadProjectBuildConfig() ProjectBuildConfig {
	data, err := os.ReadFile("joss.yaml")
	if err != nil {
		return ProjectBuildConfig{}
	}
	content := string(data)
	return ProjectBuildConfig{
		KeepClasses: parseManifestStringList(content, "keep_classes"),
		KeepSymbols: parseManifestStringList(content, "keep_symbols"),
	}
}

func parseManifestStringList(content, key string) []string {
	var result []string
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	active := false
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if trimmed == key+":" {
			active = true
			continue
		}
		if active {
			if strings.HasPrefix(trimmed, "- ") {
				item := strings.Trim(strings.TrimPrefix(trimmed, "- "), "\"' \t")
				if item != "" {
					result = append(result, item)
				}
			} else if !strings.HasPrefix(raw, " ") && !strings.HasPrefix(raw, "\t") {
				break
			}
		}
	}
	return result
}
