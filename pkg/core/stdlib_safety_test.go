package core

import (
	"testing"

	"github.com/jossecurity/joss/pkg/diagnostics"
)

func TestStdlibResourceSafety(t *testing.T) {
	for _, osName := range []string{"windows", "linux", "darwin", "android"} {
		for _, arch := range []string{"amd64", "arm64"} {
			if osName == "android" && arch == "amd64" {
				continue
			}
			t.Run(osName+"-"+arch, func(t *testing.T) {
				report := AnalyzeSourceUnitsForTarget(nil, osName, arch)
				for _, item := range report.Diagnostics {
					if item.Severity == diagnostics.SeverityError || item.Code == diagnostics.CodeUncertainMemory {
						t.Error(item.String())
					}
				}
				if report.HasErrors() {
					t.Fail()
				}
			})
		}
	}
}
