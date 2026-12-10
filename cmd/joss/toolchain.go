package main

import (
	"fmt"
)

func handleToolchainCommand(args []string) int {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		fmt.Println("✓ Backend nativo integrado para x86-64 y AArch64.")
		fmt.Println("✓ Las aplicaciones pueden declarar bibliotecas compartidas con extern.")
		return 0

	case "install":
		fmt.Println("✓ Joss Native ya incluye su propio compilador nativo integrado; no requiere toolchain externo.")
		return 0

	default:
		fmt.Println("Uso: joss toolchain [status | install]")
		return 1
	}
}
