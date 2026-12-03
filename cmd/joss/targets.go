package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/jossecurity/joss/pkg/backend/native"
)

func handleTargetsCommand(args []string) int {
	asJSON := false
	targetFilter := ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--json":
			asJSON = true
		case strings.HasPrefix(args[i], "--target="):
			targetFilter = strings.TrimPrefix(args[i], "--target=")
		case args[i] == "--target" && i+1 < len(args):
			i++
			targetFilter = args[i]
		default:
			fmt.Fprintf(os.Stderr, "Uso: joss targets [--json] [--target=os-arch]\n")
			return 2
		}
	}

	capabilities := native.KnownTargetCapabilities()
	if targetFilter != "" {
		target, err := native.ParseTarget(targetFilter)
		if err != nil {
			fmt.Fprintf(os.Stderr, "JOSS-NATIVE-001: %v\n", err)
			return 1
		}
		capability, ok := native.LookupTargetCapabilities(target)
		if !ok {
			fmt.Fprintf(os.Stderr, "JOSS-NATIVE-001: target no soportado %s\n", target.DashString())
			return 1
		}
		capabilities = []native.TargetCapabilities{capability}
	}

	if asJSON {
		payload := struct {
			Host    native.Target               `json:"host"`
			Targets []native.TargetCapabilities `json:"targets"`
		}{Host: native.HostTarget(), Targets: capabilities}
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "no se pudo serializar capacidades: %v\n", err)
			return 1
		}
		fmt.Println(string(encoded))
		return 0
	}

	fmt.Printf("Host detectado: %s\n", native.HostTarget().DashString())
	fmt.Println("TARGET             NIVEL             FORMATO    ABI                    HOST")
	for _, capability := range capabilities {
		host := "no"
		if capability.ExecutableOnHost {
			host = "sí"
		}
		fmt.Printf("%-18s %-17s %-10s %-22s %s\n",
			capability.Target.DashString(), capability.Level, capability.Format, capability.ABI, host)
		for _, reason := range capability.Reasons {
			fmt.Printf("  - %s\n", reason)
		}
	}
	return 0
}
