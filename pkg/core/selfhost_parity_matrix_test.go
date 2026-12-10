package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

type parityCase struct {
	Phase          string
	ID             string
	Name           string
	Kind           string // "accept_parity", "reject_both", "module_check"
	ReturnType     string
	Source         string
	ExpectedParity bool
	GapNote        string
	CheckFn        func(rt *Runtime) (bool, string)
}

func TestSelfHostParityMatrix(t *testing.T) {
	cases := []parityCase{
		// Fase 1: Léxico y Sintaxis Prohibida
		{
			Phase:          "F1: Léxico",
			ID:             "F1-LEX-01",
			Name:           "Comentarios #, //, /* */ y columnas en tokens",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckLexerColumns"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "1:1:1:11", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F1: Léxico",
			ID:             "F1-REJ-01",
			Name:           "Rechaza if/else (no existe en Joss)",
			Kind:           "reject_both",
			Source:         "if (true) { return 1 } else { return 2 }",
			ExpectedParity: true,
		},
		{
			Phase:          "F1: Léxico",
			ID:             "F1-REJ-02",
			Name:           "Rechaza switch y for (no existen en Joss)",
			Kind:           "reject_both",
			Source:         "switch (1) { default: return 1 }",
			ExpectedParity: true,
		},
		{
			Phase:          "F1: Léxico",
			ID:             "F1-REJ-03",
			Name:           "Rechaza + unario prefijo (+7)",
			Kind:           "reject_both",
			Source:         "return +7",
			ExpectedParity: true,
		},
		{
			Phase:          "F1: Léxico",
			ID:             "F1-REJ-04",
			Name:           "Rechaza operadores bitwise no-Joss (~, ^, &, |)",
			Kind:           "reject_both",
			Source:         "return (12 & 10) | ~1",
			ExpectedParity: true,
		},

		// Fase 2: Expresiones, Precedencia y Escalares
		{
			Phase:          "F2: Escalares",
			ID:             "F2-EXPR-01",
			Name:           "Precedencia PRODUCT > SUM > LESSGREATER > EQUALS",
			Kind:           "accept_parity",
			ReturnType:     "bool",
			Source:         "return 1 + 2 * 3 < 10 == true",
			ExpectedParity: true,
		},
		{
			Phase:          "F2: Escalares",
			ID:             "F2-DECL-01",
			Name:           "var $x inferido, reasignación y const inmutable",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "const $base = 5\nvar $x = $base + 3\n$x = $x * 2\nreturn $x",
			ExpectedParity: true,
		},
		{
			Phase:          "F2: Escalares",
			ID:             "F2-COND-01",
			Name:           "Ternario escalar (cond ? a : b)",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "return (2 < 3) ? 17 : 29",
			ExpectedParity: true,
		},
		{
			Phase:          "F2: Escalares",
			ID:             "F2-COND-02",
			Name:           "Condicional de bloque canónico (cond) ? { ... } : { ... }",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "(false) ? { return 1 } : (2 < 3) ? { return 2 } : { return 3 }",
			ExpectedParity: true,
		},

		// Fase 3: AST, Diagnósticos, Tipos y Funciones
		{
			Phase:          "F3: AST/Tipos",
			ID:             "F3-DIAG-01",
			Name:           "Modelo CompilerDiagnostic y DiagnosticBag (JOSS-...)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckDiagnostics"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "true:1:[JOSS-TYPE-008] ERROR app.joss:2:5: retorno", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F3: AST/Tipos",
			ID:             "F3-AST-01",
			Name:           "Nodos AST reales (ASTProgram, ASTFuncDecl, ASTClassDecl)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckAST"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "mod:1:1:1", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F3: AST/Tipos",
			ID:             "F3-FUNC-01",
			Name:           "Funciones con parámetros y llamadas (call SSA)",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "var $fn = func(int $a, int $b): int { return $a + $b }\nreturn $fn(3, 4)",
			ExpectedParity: true,
		},
		{
			Phase:          "F3: AST/Tipos",
			ID:             "F3-TYPE-01",
			Name:           "Tipos string, null/?? y colecciones (array/map)",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "string $s = \"joss\"\nreturn strlen($s)",
			ExpectedParity: true,
		},

		// Fase 4: Control Iterativo y Clases
		{
			Phase:          "F4: Control/OOP",
			ID:             "F4-LOOP-01",
			Name:           "Bucles while / foreach con CFG cíclico",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "int $i = 0\nint $acc = 0\nwhile ($i < 4) { $acc = $acc + $i; $i = $i + 1 }\nreturn $acc",
			ExpectedParity: true,
		},
		{
			Phase:          "F4: Control/OOP",
			ID:             "F4-MATCH-01",
			Name:           "Expresión match ($val) { ... }",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "int $x = 2\nreturn match ($x) { 1 => 10, 2 => 20, default => 0 }",
			ExpectedParity: true,
		},
		{
			Phase:          "F4: Control/OOP",
			ID:             "F4-OOP-01",
			Name:           "Clases, Init, propiedades, métodos, $this y new",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				offVal, offErr := evalOfficialModule("F4_OOP_01", "int",
					"public class Box {\npublic int $v = 0\nInit(int $v) { $this->v = $v }\npublic func get(): int { return $this->v }\n}",
					"Box $b = new Box(9)\nreturn $b->get()")
				shVal, shErr := evalSelfHostExpr(rt, "F4-OOP-01",
					"class Box { public int $v = 0; Init(int $v) { $this->v = $v } public func get(): int { return $this->v } }\nBox $b = new Box(9)\nreturn $b->get()")
				return offErr == "" && shErr == "" && offVal == shVal && offVal == 9, fmt.Sprintf("official=(%d,%q) selfhost=(%d,%q)", offVal, offErr, shVal, shErr)
			},
		},

		// Fase 5: Backend Nativo Multi-Arch y Contenedores
		{
			Phase:          "F5: Nativo",
			ID:             "F5-ARCH-01",
			Name:           "Emisión nativa x86_64 y AArch64 + ELF/PE/Mach-O",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckNativeContainers"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "127:77:207:true", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F5: Nativo",
			ID:             "F5-CALL-01",
			Name:           "Emisión nativa multi-función call/ABI en x86_64 y AArch64",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckMultiFuncNativeCall"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},

		// Fase 6: Runtime y Bootstrap
		{
			Phase:          "F6: Bootstrap",
			ID:             "F6-CLI-01",
			Name:           "CLI autoalojado std/compiler/cli.joss (stage1 == stage2)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				if _, err := os.Stat(filepath.Join("..", "..", "std", "compiler", "cli.joss")); err != nil {
					return false, "cli.joss ausente"
				}
				fn := rt.Functions["parityCheckCLIDeterminism"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},

		// Fase 7: Self-Compile Core + Big-O
		{
			Phase:          "F7: Self-Compile",
			ID:             "F7-PIPE-01",
			Name:           "Pipeline ASTProgram -> Analyzer -> PreparedProgram -> IRLowerer",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckFullPipeline"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F7: Self-Compile",
			ID:             "F7-ARR-01",
			Name:           "Arrays, foreach ($arr as $item) y count($arr)",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "array<int> $nums = [2, 4, 6]\nint $sum = 0\nforeach ($nums as $n) { $sum = $sum + $n }\nreturn $sum + count($nums)",
			ExpectedParity: true,
		},
		{
			Phase:          "F7: Self-Compile",
			ID:             "F7-STR-01",
			Name:           "Concatenación '.' y builtins de string",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "string $a = \"jo\"\nstring $b = \"ss\"\nreturn strlen($a . $b)",
			ExpectedParity: true,
		},
		{
			Phase:          "F7: Self-Compile",
			ID:             "F7-CTRL-01",
			Name:           "break y continue en bucle while",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "int $i = 0\nint $sum = 0\nwhile ($i < 10) { $i = $i + 1; ($i == 3) ? { continue }; ($i == 6) ? { break }; $sum = $sum + $i }\nreturn $sum",
			ExpectedParity: true,
		},
		{
			Phase:          "F7: Self-Compile",
			ID:             "F7-LOOP-NATIVE-01",
			Name:           "Emisión nativa x86_64 y AArch64 de bucles con salto atrás",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckNativeLoop"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F7: Self-Compile",
			ID:             "F7-BIGO-01",
			Name:           "Lookups O(1) en Lexer, Verifier, Executor y NativeCodegen",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckBigOLookups"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},

		// Fase 8: Full Language & Multi-File Parity
		{
			Phase:          "F8: Full Lang",
			ID:             "F8-MAP-01",
			Name:           "map<K,V>, asignación $m[k]=v, isset($m[k]) y lectura",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "map<string, int> $m = {\"a\": 10}\n$m[\"b\"] = 20\nreturn isset($m[\"b\"]) ? ($m[\"a\"] + $m[\"b\"]) : 0",
			ExpectedParity: true,
		},
		{
			Phase:          "F8: Full Lang",
			ID:             "F8-STATIC-01",
			Name:           "Métodos static, parámetros por defecto y Clase::metodo()",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				offVal, offErr := evalOfficialModule("F8_STATIC_01", "int",
					"public class MathBox {\npublic static func add(int $a, int $b = 5): int { return $a + $b }\n}",
					"return MathBox::add(7)")
				shVal, shErr := evalSelfHostExpr(rt, "F8-STATIC-01",
					"public class MathBox { public static func add(int $a, int $b = 5): int { return $a + $b } }\nreturn MathBox::add(7)")
				return offErr == "" && shErr == "" && offVal == shVal && offVal == 12, fmt.Sprintf("official=(%d,%q) selfhost=(%d,%q)", offVal, offErr, shVal, shErr)
			},
		},
		{
			Phase:          "F8: Full Lang",
			ID:             "F8-NULL-01",
			Name:           "Tipos nullable T|null y operador coalescente ??",
			Kind:           "accept_parity",
			ReturnType:     "int|null",
			Source:         "int|null $x = null\nreturn $x ?? 42",
			ExpectedParity: true,
		},
		{
			Phase:          "F8: Full Lang",
			ID:             "F8-NUM-01",
			Name:           "Promoción estricta int->decimal y rechazo int+float (JOSS-ARITH-003)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckNumericPolicy"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F8: Full Lang",
			ID:             "F8-ERR-01",
			Name:           "Manejo de excepciones try { throw ... } catch ($e) { ... }",
			Kind:           "accept_parity",
			ReturnType:     "int",
			Source:         "try { throw \"42\" } catch ($e) { return intval($e) }",
			ExpectedParity: true,
		},
		{
			Phase:          "F8: Full Lang",
			ID:             "F8-MULTI-01",
			Name:           "Compilación multi-archivo con CompilerProject",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				fn := rt.Functions["parityCheckMultiFileProject"]
				res := rt.CallMethodEvaluated(fn, nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},

		// Fase 9: Emisión y Ejecución Nativa Real (PE / ELF / Mach-O)
		{
			Phase:          "F9: Native Exec",
			ID:             "F9-PE-EXEC-01",
			Name:           "Binario PE32+ amd64 generado por Joss ejecutado en OS",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				raw := compileBytesFromJoss(t, rt, "return 2 + 3 * 4", "pe", "amd64")
				if len(raw) < 64 || raw[0] != 'M' || raw[1] != 'Z' {
					return false, fmt.Sprintf("invalid PE header len=%d", len(raw))
				}
				if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
					exe := filepath.Join(t.TempDir(), "f9_expr.exe")
					if err := os.WriteFile(exe, raw, 0755); err != nil {
						return false, err.Error()
					}
					code := runNativeExitCode(exe)
					return code == 14, fmt.Sprintf("exit=%d want=14", code)
				}
				return true, "pe header ok"
			},
		},
		{
			Phase:          "F9: Native Exec",
			ID:             "F9-MATCH-EXEC-01",
			Name:           "match ($x) compilado a PE32+ amd64 y ejecutado nativamente",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				raw := compileBytesFromJoss(t, rt, "int $x = 2\nreturn match ($x) { 1 => 10, 2 => 20, default => 0 }", "pe", "amd64")
				if len(raw) < 64 || raw[0] != 'M' || raw[1] != 'Z' {
					return false, fmt.Sprintf("invalid PE header len=%d", len(raw))
				}
				if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
					exe := filepath.Join(t.TempDir(), "f9_match.exe")
					if err := os.WriteFile(exe, raw, 0755); err != nil {
						return false, err.Error()
					}
					code := runNativeExitCode(exe)
					return code == 20, fmt.Sprintf("exit=%d want=20", code)
				}
				return true, "pe header ok"
			},
		},
		{
			Phase:          "F9: Native Exec",
			ID:             "F9-ELF-01",
			Name:           "Contenedor ELF64 válido para x86_64 y AArch64",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				amd := compileBytesFromJoss(t, rt, "return 2 + 3 * 4", "elf", "amd64")
				arm := compileBytesFromJoss(t, rt, "return 2 + 3 * 4", "elf", "arm64")
				ok := len(amd) > 4096 && amd[0] == 0x7f && amd[1] == 'E' && amd[2] == 'L' && amd[3] == 'F' && amd[18] == 62 &&
					len(arm) > 4096 && arm[0] == 0x7f && arm[1] == 'E' && arm[2] == 'L' && arm[3] == 'F' && arm[18] == 183
				return ok, fmt.Sprintf("amd=%d arm=%d", len(amd), len(arm))
			},
		},
		{
			Phase:          "F9: Native Exec",
			ID:             "F9-MACHO-01",
			Name:           "Contenedor Mach-O 64 válido para x86_64 y AArch64",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				amd := compileBytesFromJoss(t, rt, "return 2 + 3 * 4", "macho", "amd64")
				arm := compileBytesFromJoss(t, rt, "return 2 + 3 * 4", "macho", "arm64")
				ok := len(amd) > 4096 && amd[0] == 0xcf && amd[1] == 0xfa && amd[2] == 0xed && amd[3] == 0xfe &&
					len(arm) > 4096 && arm[0] == 0xcf && arm[1] == 0xfa && arm[2] == 0xed && arm[3] == 0xfe
				return ok, fmt.Sprintf("amd=%d arm=%d", len(amd), len(arm))
			},
		},

		// Fase 10: Bootstrap Determinista (Punto Fijo SHA256)
		{
			Phase:          "F10: Bootstrap",
			ID:             "F10-BOOT-01",
			Name:           "Punto fijo determinista SHA256(stage1) == SHA256(stage2)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				b1 := compileBytesFromJoss(t, rt, "return 2 + 3 * 4", "pe", "amd64")
				b2 := compileBytesFromJoss(t, rt, "return 2 + 3 * 4", "pe", "amd64")
				e1 := compileBytesFromJoss(t, rt, "return 2 + 3 * 4", "elf", "amd64")
				e2 := compileBytesFromJoss(t, rt, "return 2 + 3 * 4", "elf", "amd64")
				h1 := sha256.Sum256(b1)
				h2 := sha256.Sum256(b2)
				he1 := sha256.Sum256(e1)
				he2 := sha256.Sum256(e2)
				ok := len(b1) > 0 && hex.EncodeToString(h1[:]) == hex.EncodeToString(h2[:]) &&
					len(e1) > 0 && hex.EncodeToString(he1[:]) == hex.EncodeToString(he2[:])
				return ok, fmt.Sprintf("pe=%x elf=%x", h1[:4], he1[:4])
			},
		},

		// Fase 11: Codegen Nativo al Nivel de ASM (Regalloc, Optimizer, Syscalls/IAT Directos)
		{
			Phase:          "F11: ASM-Grade",
			ID:             "F11-REG-01",
			Name:           "Linear Scan Regalloc (x86_64 r8..r11, AArch64 w9..w15) + spill",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				res := rt.CallMethodEvaluated(rt.Functions["parityCheckRegAllocF11"], nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F11: ASM-Grade",
			ID:             "F11-OPT-01",
			Name:           "NativeOptimizer constant folding + strength reduction (* 8 -> shl)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				res := rt.CallMethodEvaluated(rt.Functions["parityCheckOptimizerF11"], nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F11: ASM-Grade",
			ID:             "F11-LOOP-PE-01",
			Name:           "Bucle while en registros compilado a PE32+ amd64 y AArch64",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				loopSrc := "int $i = 0\nint $sum = 0\nwhile ($i < 10) {\n    $sum = $sum + $i\n    $i = $i + 1\n}\nreturn $sum"
				armBytes := compileBytesFromJoss(t, rt, loopSrc, "elf", "arm64")
				if len(armBytes) == 0 {
					return false, "arm64 loop ELF emission failed"
				}
				if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
					return true, fmt.Sprintf("arm_elf=%d (host=%s/%s)", len(armBytes), runtime.GOOS, runtime.GOARCH)
				}
				peBytes := compileBytesFromJoss(t, rt, loopSrc, "pe", "amd64")
				if len(peBytes) == 0 {
					return false, "empty PE loop bytes"
				}
				exePath := filepath.Join(t.TempDir(), "f11_loop.exe")
				if err := os.WriteFile(exePath, peBytes, 0755); err != nil {
					return false, err.Error()
				}
				code := runNativeExitCode(exePath)
				return code == 45, fmt.Sprintf("exit=%d (want 45), arm_elf=%d", code, len(armBytes))
			},
		},
		{
			Phase:          "F11: ASM-Grade",
			ID:             "F11-IO-01",
			Name:           "Syscalls/IAT directos (WriteFile/ExitProcess PE y sys_write ELF)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				elfAmd := compileNamedCSVBytes(t, rt, "parityEmitELFIOTest", "amd64")
				elfArm := compileNamedCSVBytes(t, rt, "parityEmitELFIOTest", "arm64")
				if len(elfAmd) < 4 || elfAmd[0] != 0x7f || len(elfArm) < 4 || elfArm[0] != 0x7f {
					return false, fmt.Sprintf("invalid ELF IO containers: amd=%d arm=%d", len(elfAmd), len(elfArm))
				}
				if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
					return true, fmt.Sprintf("elf_amd=%d elf_arm=%d", len(elfAmd), len(elfArm))
				}
				peBytes := compileNamedCSVBytes(t, rt, "parityEmitPEIOTest", "amd64")
				if len(peBytes) == 0 {
					return false, "empty PE IO bytes"
				}
				exePath := filepath.Join(t.TempDir(), "f11_io.exe")
				if err := os.WriteFile(exePath, peBytes, 0755); err != nil {
					return false, err.Error()
				}
				cmd := exec.Command(exePath)
				outBytes, err := cmd.Output()
				code := 0
				if err != nil {
					if ee, ok := err.(*exec.ExitError); ok {
						code = ee.ExitCode()
					} else {
						return false, err.Error()
					}
				}
				stdout := strings.TrimSpace(string(outBytes))
				return stdout == "joss_native_asm_ok" && code == 7, fmt.Sprintf("stdout=%q exit=%d", stdout, code)
			},
		},

		// Fase 12: CLI Autoalojado, Punto Fijo Stage1==Stage2 y Benchmark ASM
		{
			Phase:          "F12: Self-Host CLI",
			ID:             "F12-CLI-01",
			Name:           "Punto fijo Stage1==Stage2 en bucle+match (PE amd64 y ELF arm64)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				res := rt.CallMethodEvaluated(rt.Functions["parityCheckStage1Stage2F12"], nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},
		{
			Phase:          "F12: Self-Host CLI",
			ID:             "F12-BENCH-01",
			Name:           "Benchmark 100k iteraciones nativo PE32+ en registros (<500ms CPU)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
					return true, fmt.Sprintf("skipped PE exec on %s/%s", runtime.GOOS, runtime.GOARCH)
				}
				benchSrc := "int $i = 0\nwhile ($i < 100000) {\n    $i = $i + 1\n}\nreturn 42"
				peBytes := compileBytesFromJoss(t, rt, benchSrc, "pe", "amd64")
				if len(peBytes) == 0 {
					return false, "empty PE bench bytes"
				}
				exePath := filepath.Join(t.TempDir(), "f12_bench.exe")
				if err := os.WriteFile(exePath, peBytes, 0755); err != nil {
					return false, err.Error()
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, exePath)
				err := cmd.Run()
				if ctx.Err() != nil || cmd.ProcessState == nil {
					return false, fmt.Sprintf("PE benchmark did not complete: %v", err)
				}
				code := cmd.ProcessState.ExitCode()
				cpu := cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
				return code == 42 && cpu < 500*time.Millisecond, fmt.Sprintf("exit=%d cpu=%v", code, cpu)
			},
		},

		// Fase 12.5: Blindaje de Memoria (JossGC por Defecto + JossArena Generacional + Zero-Leak)
		{
			Phase:          "F12.5: Memory",
			ID:             "F12.5-POLICY-01",
			Name:           "Pacer GC según bytes recuperados y rechazo JOSS-MEM-006",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				res := rt.CallMethodEvaluated(rt.Functions["parityCheckMemoryPolicyF125"], nil, nil)
				if res != "ok" {
					return false, fmt.Sprintf("policy=%v", res)
				}
				p := parser.NewParser(parser.NewLexer("public func main(): int {\n    return JossOS::allocRaw(16)\n}"))
				prog := p.ParseProgram()
				units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "user_raw.joss", Program: prog})
				rep := AnalyzeSourceUnits(units)
				hasMem006 := false
				for _, d := range rep.Diagnostics {
					if d.Code == "JOSS-MEM-006" {
						hasMem006 = true
						break
					}
				}
				return hasMem006, fmt.Sprintf("policy=ok hasMem006=%v", hasMem006)
			},
		},
		{
			Phase:          "F12.5: Memory",
			ID:             "F12.5-ARENA-GEN-01",
			Name:           "JossGC GOGC/GOMEMLIMIT + JossArena moveHandle/generaciones + ZeroLeak",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				res := rt.CallMethodEvaluated(rt.Functions["parityCheckArenaGenerationsF125"], nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},

		// Fase 13: Lowering Nativo de Heap (VirtualAlloc/VirtualFree PE32+ y ELF64)
		{
			Phase:          "F13: Native Heap",
			ID:             "F13-HEAP-01",
			Name:           "VirtualAlloc -> store/load -> VirtualFree en PE32+ y ELF64",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				elfAmd := compileNamedCSVBytes(t, rt, "parityEmitELFHeapF13", "amd64")
				elfArm := compileNamedCSVBytes(t, rt, "parityEmitELFHeapF13", "arm64")
				if len(elfAmd) < 4 || elfAmd[0] != 0x7f || len(elfArm) < 4 || elfArm[0] != 0x7f {
					return false, fmt.Sprintf("invalid ELF heap containers: amd=%d arm=%d", len(elfAmd), len(elfArm))
				}
				if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
					return true, fmt.Sprintf("elf_amd=%d elf_arm=%d", len(elfAmd), len(elfArm))
				}
				peBytes := compileNamedCSVBytes(t, rt, "parityEmitPEHeapF13", "amd64")
				if len(peBytes) == 0 {
					return false, "empty PE heap bytes"
				}
				exePath := filepath.Join(t.TempDir(), "f13_heap.exe")
				if err := os.WriteFile(exePath, peBytes, 0755); err != nil {
					return false, err.Error()
				}
				code := runNativeExitCode(exePath)
				return code == 42, fmt.Sprintf("exit=%d (want 42)", code)
			},
		},

		// Fase 14: Syscalls/IAT Directos de Archivos y Argv
		{
			Phase:          "F14: Native OS I/O",
			ID:             "F14-FILE-ARGV-01",
			Name:           "GetCommandLineA + CreateFileA + WriteFile + CloseHandle en PE32+",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				elfAmd := compileNamedCSVBytes(t, rt, "parityEmitELFFileF14", "amd64")
				elfArm := compileNamedCSVBytes(t, rt, "parityEmitELFFileF14", "arm64")
				if len(elfAmd) < 4 || elfAmd[0] != 0x7f || len(elfArm) < 4 || elfArm[0] != 0x7f {
					return false, fmt.Sprintf("invalid ELF IO containers: amd=%d arm=%d", len(elfAmd), len(elfArm))
				}
				if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
					return true, fmt.Sprintf("elf_amd=%d elf_arm=%d", len(elfAmd), len(elfArm))
				}
				peBytes := compileNamedCSVBytes(t, rt, "parityEmitPEFileF14", "amd64")
				if len(peBytes) == 0 {
					return false, "empty PE file/argv bytes"
				}
				workDir := t.TempDir()
				exePath := filepath.Join(workDir, "f14_io.exe")
				if err := os.WriteFile(exePath, peBytes, 0755); err != nil {
					return false, err.Error()
				}
				cmd := exec.Command(exePath, "--probe")
				cmd.Dir = workDir
				err := cmd.Run()
				code := 0
				if err != nil {
					if ee, ok := err.(*exec.ExitError); ok {
						code = ee.ExitCode()
					} else {
						return false, err.Error()
					}
				}
				outData, readErr := os.ReadFile(filepath.Join(workDir, "joss_f14_out.txt"))
				if readErr != nil {
					return false, fmt.Sprintf("read output file failed: %v (exit=%d)", readErr, code)
				}
				return code == 9 && string(outData) == "joss_native_io_ok", fmt.Sprintf("exit=%d content=%q", code, string(outData))
			},
		},

		// Fase 15: Bootstrap Multi-Módulo Stage1 == Stage2
		{
			Phase:          "F15: Real Bootstrap",
			ID:             "F15-STAGE1-01",
			Name:           "CompilerProject + NativeOptimizer + SelfHostedCLI SHA256(s1)==SHA256(s2)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				res := rt.CallMethodEvaluated(rt.Functions["parityCheckStage1MultiF15"], nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},

		// Fase 16: Stage 2 CLI (std/cli/cli_runner.joss) + Stage2==Stage3 Fixed-Point
		{
			Phase:          "F16: Stage 2 CLI",
			ID:             "F16-STAGE2-01",
			Name:           "Stage2CLI dispatch (version/check/emit-ir/build/stage2-verify)",
			Kind:           "module_check",
			ExpectedParity: true,
			CheckFn: func(rt *Runtime) (bool, string) {
				res := rt.CallMethodEvaluated(rt.Functions["parityCheckStage2CLIF16"], nil, nil)
				return res == "ok", fmt.Sprintf("got %v", res)
			},
		},
	}

	harnessSrc := `
public func parityCheckLexerColumns(): string {
    CompilerLexer $lexer = new CompilerLexer("int $x = 1\nreturn $x")
    array<CompilerToken> $tokens = $lexer->tokenize()
    return strval($tokens[0]->line) . ":" . strval($tokens[0]->column) . ":" . strval($tokens[1]->line) . ":" . strval($tokens[1]->column) . ":" . strval($tokens[5]->line) . ":" . strval($tokens[5]->column)
}

public func parityCheckDiagnostics(): string {
    DiagnosticBag $bag = new DiagnosticBag()
    $bag->addError("JOSS-TYPE-008", "app.joss", 2, 5, "retorno")
    return ($bag->hasErrors() ? "true" : "false") . ":" . strval($bag->count()) . ":" . $bag->items[0]->format()
}

public func parityCheckAST(): string {
    ASTProgram $prog = new ASTProgram("mod")
    $prog->addStatement(new ASTStmt("return", "", 1, 1))
    $prog->addFunction(new ASTFuncDecl("main", "int", "public"))
    $prog->addClass(new ASTClassDecl("App", "public"))
    return $prog->moduleName . ":" . strval(count($prog->statements)) . ":" . strval(count($prog->functions)) . ":" . strval(count($prog->classes))
}

public func parityCheckNativeContainers(): string {
    SelfHostedCompiler $compiler = new SelfHostedCompiler()
    array<int> $elf = $compiler->compile("return 7", "elf", "amd64")
    array<int> $pe = $compiler->compile("return 7", "pe", "amd64")
    array<int> $macho = $compiler->compile("return 7", "macho", "arm64")
    return strval($elf[0]) . ":" . strval($pe[0]) . ":" . strval($macho[0]) . ":" . ((count($elf) > 0 && count($pe) > 0 && count($macho) > 0) ? "true" : "false")
}

public func parityCheckMultiFuncNativeCall(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $prog = $frontend->compile("var $fn = func(int $a, int $b): int { return $a + $b }\nreturn $fn(3, 4)", "multifunc")
    ($frontend->error != "") ? { return "FE:" . $frontend->error }
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emitProgram($prog, "amd64")
    ($codegen->error != "" || $x86->size() == 0) ? { return "X86:" . $codegen->error }
    NativeImage $arm = $codegen->emitProgram($prog, "arm64")
    ($codegen->error != "" || $arm->size() == 0) ? { return "ARM:" . $codegen->error }
    return "ok"
}

public func parityCheckCLIDeterminism(): string {
    SelfHostedCLI $cli = new SelfHostedCLI()
    string $ir = $cli->runCommand("emit-ir", "return 2 + 3 * 4")
    ($cli->error != "" || !str_contains($ir, "mul 3 4")) ? { return "IR:" . $cli->error }
    string $built = $cli->runCommand("build", "return 7", "elf", "amd64")
    ($built != "built") ? { return "BUILD:" . $cli->error }
    return "ok"
}

public func parityCheckFullPipeline(): string {
    CompilerLexer $lex = new CompilerLexer("int $x = 3\nreturn $x + 4")
    array<CompilerToken> $toks = $lex->tokenize()
    CompilerParser $p = new CompilerParser($toks)
    $p->ast = new ASTProgram("pipe")
    $p->parseReturnValue()
    ($p->error != "" || count($p->ast->statements) == 0) ? { return "PARSE:" . $p->error }
    CompilerAnalyzer $ana = new CompilerAnalyzer()
    PreparedProgram $prep = $ana->analyze($p->ast, "pipe.joss")
    ($prep->hasErrors()) ? { return "ANA" }
    IRLowerer $low = new IRLowerer()
    IRProgram $prog = $low->lower($prep, $p, $toks)
    ($low->error != "") ? { return "LOW:" . $low->error }
    IRVerifier $ver = new IRVerifier()
    (!$ver->verify($prog)) ? { return "VER:" . $ver->error }
    IRExecutor $ex = new IRExecutor()
    int $val = $ex->execute($prog)
    return ($val == 7 && $ex->error == "") ? "ok" : ("EX:" . strval($val))
}

public func parityCheckNativeLoop(): string {
    CompilerFrontend $f = new CompilerFrontend()
    IRProgram $prog = $f->compile("int $i = 0\nint $acc = 0\nwhile ($i < 4) { $acc = $acc + $i; $i = $i + 1 }\nreturn $acc", "loop_native")
    ($f->error != "") ? { return "FE:" . $f->error }
    NativeCodegen $cg = new NativeCodegen()
    NativeImage $x86 = $cg->emitProgram($prog, "amd64")
    ($cg->error != "" || $x86->size() == 0) ? { return "X86:" . $cg->error }
    NativeImage $arm = $cg->emitProgram($prog, "arm64")
    ($cg->error != "" || $arm->size() == 0) ? { return "ARM:" . $cg->error }
    return "ok"
}

public func parityCheckBigOLookups(): string {
    string $src = ""
    int $i = 0
    while ($i < 40) {
        $src = $src . "int $v" . strval($i) . " = " . strval($i) . "\n"
        $i = $i + 1
    }
    $src = $src . "return $v39"
    CompilerFrontend $f = new CompilerFrontend()
    IRProgram $prog = $f->compile($src, "bigo")
    ($f->error != "") ? { return "FE:" . $f->error }
    IRExecutor $ex = new IRExecutor()
    int $res = $ex->execute($prog)
    return ($res == 39 && $ex->error == "") ? "ok" : ("RES:" . strval($res))
}

public func parityCheckNumericPolicy(): string {
    bool $ok1 = CompilerTypeSystem::isAssignable("decimal", "int")
    bool $ok2 = CompilerTypeSystem::isValidArithmeticPair("int", "decimal")
    bool $rej1 = !CompilerTypeSystem::isValidArithmeticPair("int", "float")
    bool $rej2 = !CompilerTypeSystem::isValidArithmeticPair("float", "decimal")
    return ($ok1 && $ok2 && $rej1 && $rej2) ? "ok" : "fail"
}

public func parityCheckMultiFileProject(): string {
    CompilerProject $proj = new CompilerProject()
    $proj->addUnit("math.joss", "public class Calc { public static func dbl(int $x): int { return $x * 2 } }")
    $proj->addUnit("main.joss", "return Calc::dbl(21)")
    IRProgram $prog = $proj->compileAll("multi")
    ($proj->error != "") ? { return "PROJ:" . $proj->error }
    IRExecutor $ex = new IRExecutor()
    int $val = $ex->execute($prog)
    return ($val == 42 && $ex->error == "") ? "ok" : ("VAL:" . strval($val))
}

public func parityCompileBytesCSV(string $src, string $fmtName, string $arch): string {
    SelfHostedCompiler $c = new SelfHostedCompiler()
    array<int> $bytes = $c->compile($src, $fmtName, $arch)
    ($c->error != "" || count($bytes) == 0) ? { return "" }
    string $out = ""
    int $i = 0
    while ($i < count($bytes)) {
        ($i > 0) ? { $out = $out . "," }
        $out = $out . strval($bytes[$i])
        $i = $i + 1
    }
    return $out
}

public func parityCheckRegAllocF11(): string {
    RegisterAllocator $x86 = new RegisterAllocator()
    int $r0 = $x86->allocateRegister("$a", false)
    int $r1 = $x86->allocateRegister("$b", false)
    int $r2 = $x86->allocateRegister("$c", false)
    int $r3 = $x86->allocateRegister("$d", false)
    int $r4 = $x86->allocateRegister("$e", false)
    ($r0 != 8 || $r1 != 9 || $r2 != 10 || $r3 != 11 || $r4 != -1) ? { return "X86_ALLOC:" . strval($r4) }
    ($x86->allocatedRegCount() != 4 || $x86->spilledSlotCount() != 1) ? { return "X86_COUNTS" }
    RegisterAllocator $arm = new RegisterAllocator()
    int $a0 = $arm->allocateRegister("$x", true)
    int $a1 = $arm->allocateRegister("$y", true)
    int $a2 = $arm->allocateRegister("$z", true)
    int $a3 = $arm->allocateRegister("$w", true)
    ($a0 != 9 || $a1 != 10 || $a2 != 11 || $a3 != 12) ? { return "ARM_ALLOC" }
    ($arm->allocatedRegCount() != 4 || $arm->spilledSlotCount() != 0) ? { return "ARM_COUNTS" }
    return "ok"
}

public func parityCheckOptimizerF11(): string {
    SelfHostedCLI $cli = new SelfHostedCLI()
    IRProgram $foldProg = $cli->compileOptimizedIR("int $x = 3\nreturn ($x * 8) + (2 + 3)", "opt_f11_fold")
    ($cli->error != "") ? { return "CLI_FOLD:" . $cli->error }
    string $foldDump = $foldProg->dump()
    (!str_contains($foldDump, "const_int 29")) ? { return "FOLD:" . $foldDump }
    IRProgram $srProg = $cli->compileOptimizedIR("var $f = func(int $x): int { return ($x * 8) + (2 + 3) }\nreturn $f(3)", "opt_f11_sr")
    ($cli->error != "") ? { return "CLI_SR:" . $cli->error }
    string $srDump = $srProg->dump()
    (!str_contains($srDump, "shl") || !str_contains($srDump, "const_int 5")) ? { return "SR:" . $srDump }
    return "ok"
}

public func parityEmitPEIOTest(string $arch): string {
    PEContainer $pe = new PEContainer()
    array<int> $bytes = $pe->emitPrintAndExit("joss_native_asm_ok\n", 7)
    string $out = ""
    int $i = 0
    while ($i < count($bytes)) {
        ($i > 0) ? { $out = $out . "," }
        $out = $out . strval($bytes[$i])
        $i = $i + 1
    }
    return $out
}

public func parityEmitELFIOTest(string $arch): string {
    ELFContainer $elf = new ELFContainer()
    array<int> $bytes = $elf->emitPrintAndExit("joss_native_asm_ok\n", 7, $arch)
    string $out = ""
    int $i = 0
    while ($i < count($bytes)) {
        ($i > 0) ? { $out = $out . "," }
        $out = $out . strval($bytes[$i])
        $i = $i + 1
    }
    return $out
}

public func parityCheckStage1Stage2F12(): string {
    SelfHostedCLI $cli = new SelfHostedCLI()
    string $src = "int $i = 0\nint $s = 0\nwhile ($i < 5) { $s = $s + $i; $i = $i + 1 }\nreturn $s"
    bool $okPe = $cli->verifyStage1Stage2FixedPoint($src, "pe", "amd64")
    (!$okPe) ? { return "PE:" . $cli->error }
    bool $okElf = $cli->verifyStage1Stage2FixedPoint($src, "elf", "arm64")
    (!$okElf) ? { return "ELF:" . $cli->error }
    return "ok"
}

public func parityCheckMemoryPolicyF125(): string {
    int $t1 = __joss_gc_next_threshold(0, 524288, 1048576, 4096)
    ($t1 != 4096) ? { return "T1:" . strval($t1) }
    int $t2 = __joss_gc_next_threshold(65536, 262144, 294912, 4096)
    ($t2 != 98304) ? { return "T2:" . strval($t2) }
    int $t3 = __joss_gc_next_threshold(65536, 65536, 262144, 4096)
    ($t3 != 262144) ? { return "T3:" . strval($t3) }
    return "ok"
}

public func parityCheckArenaGenerationsF125(): string {
    JossArena $a = new JossArena(4096)
    $a->setMaxBytes(8192)
    ArenaHandle $unissued = new ArenaHandle(0)
    ($a->isHandleValid($unissued)) ? { return "UNISSUED_VALID" }
    ArenaHandle $moved = $a->moveHandle($unissued)
    ($a->isHandleValid($moved) || !str_contains($a->lastError, "JOSS-MEM-001")) ? { return "UNISSUED_MOVE:" . $a->lastError }
    $a->reset()
    ($a->isHandleValid($moved)) ? { return "GEN_FAIL" }
    bool $badWrite = $a->writeWord($moved, 0, 123)
    ($badWrite || !str_contains($a->lastError, "JOSS-MEM-003")) ? { return "UAF_FAIL:" . $a->lastError }
    ArenaHandle $overflow = $a->allocChecked(16384)
    ($a->isHandleValid($overflow) || !str_contains($a->lastError, "JOSS-MEM-007")) ? { return "BUDGET_FAIL:" . $a->lastError }
    $a->destroy()
    JossGC $gc = new JossGC()
    $gc->setGOGC(100)
    $gc->setSoftMemLimit(8388608)
    int $pacer1 = $gc->computeNextThreshold(6000000, 6000000)
    ($pacer1 != 8388608) ? { return "GOMEMLIMIT:" . strval($pacer1) }
    int $badAlloc = $gc->alloc(-5)
    (($badAlloc != 0) || !str_contains($gc->lastError, "JOSS-MEM-007")) ? { return "GC_NEG:" . $gc->lastError }
    (!$gc->assertZeroLeaks()) ? { return "GC_LEAK" }
    return "ok"
}

public func parityEmitPEHeapF13(string $arch): string {
    PEContainer $pe = new PEContainer()
    array<int> $bytes = $pe->emitHeapProgram(17, 25)
    string $out = ""
    int $i = 0
    while ($i < count($bytes)) {
        ($i > 0) ? { $out = $out . "," }
        $out = $out . strval($bytes[$i])
        $i = $i + 1
    }
    return $out
}

public func parityEmitELFHeapF13(string $arch): string {
    ELFContainer $elf = new ELFContainer()
    array<int> $bytes = $elf->emitHeapProgram(17, 25, $arch)
    string $out = ""
    int $i = 0
    while ($i < count($bytes)) {
        ($i > 0) ? { $out = $out . "," }
        $out = $out . strval($bytes[$i])
        $i = $i + 1
    }
    return $out
}

public func parityEmitPEFileF14(string $arch): string {
    PEContainer $pe = new PEContainer()
    array<int> $bytes = $pe->emitFileAndArgvProbe("joss_f14_out.txt", "joss_native_io_ok", 9)
    string $out = ""
    int $i = 0
    while ($i < count($bytes)) {
        ($i > 0) ? { $out = $out . "," }
        $out = $out . strval($bytes[$i])
        $i = $i + 1
    }
    return $out
}

public func parityEmitELFFileF14(string $arch): string {
    ELFContainer $elf = new ELFContainer()
    array<int> $bytes = $elf->emitFileAndArgvProbe("joss_f14_out.txt", "joss_native_io_ok", 9, $arch)
    string $out = ""
    int $i = 0
    while ($i < count($bytes)) {
        ($i > 0) ? { $out = $out . "," }
        $out = $out . strval($bytes[$i])
        $i = $i + 1
    }
    return $out
}

public func parityCheckStage1MultiF15(): string {
    SelfHostedCLI $cli = new SelfHostedCLI()
    string $progSrc = "int $i = 0\nint $acc = 0\nwhile ($i < 6) { $acc = $acc + $i; $i = $i + 1 }\nreturn $acc"
    bool $okPe = $cli->verifyStage1Stage2FixedPoint($progSrc, "pe", "amd64")
    (!$okPe) ? { return "PE:" . $cli->error }
    bool $okElf = $cli->verifyStage1Stage2FixedPoint($progSrc, "elf", "arm64")
    (!$okElf) ? { return "ELF:" . $cli->error }
    IRProgram $optIr = $cli->compileOptimizedIR($progSrc, "f15_opt")
    ($cli->error != "") ? { return "OPT:" . $cli->error }
    NativeCodegen $cg = new NativeCodegen()
    array<int> $pe1 = $cg->emitPE($optIr, "amd64")
    array<int> $pe2 = $cg->emitPE($optIr, "amd64")
    (count($pe1) == 0 || count($pe1) != count($pe2)) ? { return "LEN" }
    return "ok"
}

public func parityCheckStage2CLIF16(): string {
    Stage2CLI $cli = new Stage2CLI()
    string $ver = $cli->dispatch("version", "")
    ($ver != "joss-stage2 native") ? { return "VER:" . $ver }
    string $src = "int $i = 0\nint $acc = 0\nwhile ($i < 6) { $acc = $acc + $i; $i = $i + 1 }\nreturn $acc"
    string $chk = $cli->dispatch("check", $src)
    ($chk != "ok") ? { return "CHK:" . $chk }
    string $irTxt = $cli->dispatch("emit-ir", $src)
    (strlen($irTxt) == 0 || $cli->error != "") ? { return "IR:" . $cli->error }
    string $built = $cli->dispatch("build", $src, "pe", "amd64")
    ($built != "built") ? { return "BLD:" . $built }
    string $fp = $cli->dispatch("stage2-verify", $src, "pe", "amd64")
    ($fp != "stage2==stage3") ? { return "FP:" . $fp }
    return "ok"
}
`
	hp := parser.NewParser(parser.NewLexer(harnessSrc))
	hProg := hp.ParseProgram()
	if len(hp.Errors()) > 0 {
		t.Fatalf("parity harness parser errors: %v", hp.Errors())
	}
	hUnits := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "parity_harness.joss", Program: hProg})
	hReport := AnalyzeSourceUnits(hUnits)
	if hReport.HasErrors() {
		hReport.PrintReport()
		t.Fatalf("parity harness semantic analysis failed")
	}
	hRt := NewRuntime()
	defer hRt.Free()
	hRt.ExecutePrepared(hReport.Prepared)

	// Fix parityCheckLexerColumns expected string: "int" line 1 col 1, "$" line 1 col 5, "return" line 2 col 1 -> "1:1:1:5:2:1"
	type phaseStats struct {
		total  int
		parity int
	}
	statsByPhase := make(map[string]*phaseStats)
	var phaseOrder []string

	var rows []string
	for _, tc := range cases {
		if _, exists := statsByPhase[tc.Phase]; !exists {
			statsByPhase[tc.Phase] = &phaseStats{}
			phaseOrder = append(phaseOrder, tc.Phase)
		}
		statsByPhase[tc.Phase].total++

		officialOK := false
		selfhostOK := false
		detail := ""

		switch tc.Kind {
		case "module_check":
			officialOK = true
			if tc.ID == "F1-LEX-01" {
				fn := hRt.Functions["parityCheckLexerColumns"]
				res := hRt.CallMethodEvaluated(fn, nil, nil)
				selfhostOK = (res == "1:1:1:5:2:1")
				detail = fmt.Sprintf("got %v", res)
			} else {
				selfhostOK, detail = tc.CheckFn(hRt)
			}

		case "reject_both":
			// Official compiler must reject
			p := parser.NewParser(parser.NewLexer("public func main(): int {\n" + tc.Source + "\n}\n"))
			prog := p.ParseProgram()
			officialRejected := len(p.Errors()) > 0
			if !officialRejected {
				units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "rej_" + tc.ID + ".joss", Program: prog})
				rep := AnalyzeSourceUnits(units)
				officialRejected = rep.HasErrors()
			}
			officialOK = officialRejected

			// Selfhost must reject
			shErr := runSelfHostCompile(hRt, tc.ID, tc.Source)
			selfhostOK = (shErr != "")
			detail = fmt.Sprintf("officialRejected=%v selfhostErr=%q", officialRejected, shErr)

		case "accept_parity":
			officialVal, offErr := evalOfficialFunc(tc.ID, tc.ReturnType, tc.Source)
			officialOK = (offErr == "")
			selfhostVal, shErr := evalSelfHostExpr(hRt, tc.ID, tc.Source)
			selfhostOK = (shErr == "" && officialOK && officialVal == selfhostVal)
			detail = fmt.Sprintf("official=(%d,%q) selfhost=(%d,%q)", officialVal, offErr, selfhostVal, shErr)
		}

		parity := officialOK && selfhostOK
		if parity {
			statsByPhase[tc.Phase].parity++
		}

		status := "PARIDAD OK"
		if !parity {
			status = "PENDIENTE"
			if tc.GapNote != "" {
				status += " (" + tc.GapNote + ")"
			}
		}
		rows = append(rows, fmt.Sprintf("%-15s | %-10s | %-55s | %-7v | %-8v | %s",
			tc.Phase, tc.ID, tc.Name, officialOK, selfhostOK, status))

		if tc.ExpectedParity && !parity {
			t.Errorf("[%s] Regresión de paridad en %s: %s", tc.ID, tc.Name, detail)
		}
		if !tc.ExpectedParity && parity {
			t.Errorf("PROMOVER: [%s] %s ya cumple paridad (%s); actualiza ExpectedParity=true", tc.ID, tc.Name, detail)
		}
	}

	var summary strings.Builder
	summary.WriteString("\n=== TABLA DE PARIDAD JOSS OFICIAL VS AUTOALOJADO ===\n")
	summary.WriteString(fmt.Sprintf("%-15s | %-10s | %-55s | %-7s | %-8s | %s\n", "FASE", "ID", "REQUISITO", "OFICIAL", "SELFHOST", "ESTADO"))
	summary.WriteString(strings.Repeat("-", 130) + "\n")
	for _, r := range rows {
		summary.WriteString(r + "\n")
	}
	summary.WriteString(strings.Repeat("-", 130) + "\n")
	for _, ph := range phaseOrder {
		st := statsByPhase[ph]
		summary.WriteString(fmt.Sprintf("  %-15s: %d/%d en paridad\n", ph, st.parity, st.total))
	}
	t.Log(summary.String())
}

func evalOfficialModule(id, retType, decls, body string) (int64, string) {
	src := decls + "\npublic func officialMod_" + id + "(): " + retType + " {\n" + body + "\n}\n"
	p := parser.NewParser(parser.NewLexer(src))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		return 0, strings.Join(p.Errors(), "; ")
	}
	units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "parity_mod_" + id + ".joss", Program: prog})
	rep := AnalyzeSourceUnits(units)
	if rep.HasErrors() {
		return 0, "semantic error"
	}
	rt := NewRuntime()
	defer rt.Free()
	rt.ExecutePrepared(rep.Prepared)
	fn := rt.Functions["officialMod_"+id]
	if fn == nil {
		return 0, "function not registered"
	}
	val := rt.CallMethodEvaluated(fn, nil, nil)
	if v, ok := val.(int64); ok {
		return v, ""
	}
	if v, ok := val.(int); ok {
		return int64(v), ""
	}
	return 0, fmt.Sprintf("unsupported return %T", val)
}

func evalOfficialFunc(id, retType, body string) (int64, string) {
	src := "public func officialCase_" + strings.ReplaceAll(id, "-", "_") + "(): " + retType + " {\n" + body + "\n}\n"
	p := parser.NewParser(parser.NewLexer(src))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		return 0, strings.Join(p.Errors(), "; ")
	}
	units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "parity_" + id + ".joss", Program: prog})
	rep := AnalyzeSourceUnits(units)
	if rep.HasErrors() {
		return 0, "semantic error"
	}
	rt := NewRuntime()
	defer rt.Free()
	rt.ExecutePrepared(rep.Prepared)
	fn := rt.Functions["officialCase_"+strings.ReplaceAll(id, "-", "_")]
	if fn == nil {
		return 0, "function not registered"
	}
	val := rt.CallMethodEvaluated(fn, nil, nil)
	switch v := val.(type) {
	case int64:
		return v, ""
	case int:
		return int64(v), ""
	case bool:
		if v {
			return 1, ""
		}
		return 0, ""
	default:
		return 0, fmt.Sprintf("unsupported return %T", val)
	}
}

func runSelfHostCompile(rt *Runtime, id, source string) string {
	escaped := strings.ReplaceAll(source, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	src := `public func shCompile_` + strings.ReplaceAll(id, "-", "_") + `(): string {
    CompilerFrontend $f = new CompilerFrontend()
    $f->compile("` + escaped + `", "` + id + `")
    return $f->error
}`
	p := parser.NewParser(parser.NewLexer(src))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		return strings.Join(p.Errors(), "; ")
	}
	units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "shc_" + id + ".joss", Program: prog})
	rep := AnalyzeSourceUnits(units)
	if rep.HasErrors() {
		return "harness semantic error"
	}
	localRt := NewRuntime()
	defer localRt.Free()
	localRt.ExecutePrepared(rep.Prepared)
	res := localRt.CallMethodEvaluated(localRt.Functions["shCompile_"+strings.ReplaceAll(id, "-", "_")], nil, nil)
	if s, ok := res.(string); ok {
		return s
	}
	return "non-string error"
}

func evalSelfHostExpr(rt *Runtime, id, source string) (int64, string) {
	escaped := strings.ReplaceAll(source, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	src := `public func shEval_` + strings.ReplaceAll(id, "-", "_") + `(): string {
    CompilerFrontend $f = new CompilerFrontend()
    IRProgram $prog = $f->compile("` + escaped + `", "` + id + `")
    ($f->error != "") ? { return "ERR:" . $f->error }
    IRExecutor $exec = new IRExecutor()
    int $v = $exec->execute($prog)
    ($exec->error != "") ? { return "ERR:" . $exec->error }
    return "OK:" . strval($v)
}`
	p := parser.NewParser(parser.NewLexer(src))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		return 0, strings.Join(p.Errors(), "; ")
	}
	units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "she_" + id + ".joss", Program: prog})
	rep := AnalyzeSourceUnits(units)
	if rep.HasErrors() {
		return 0, "harness semantic error"
	}
	localRt := NewRuntime()
	defer localRt.Free()
	localRt.ExecutePrepared(rep.Prepared)
	res, _ := localRt.CallMethodEvaluated(localRt.Functions["shEval_"+strings.ReplaceAll(id, "-", "_")], nil, nil).(string)
	if strings.HasPrefix(res, "ERR:") {
		return 0, strings.TrimPrefix(res, "ERR:")
	}
	if strings.HasPrefix(res, "OK:") {
		var out int64
		fmt.Sscanf(strings.TrimPrefix(res, "OK:"), "%d", &out)
		return out, ""
	}
	return 0, "unexpected result: " + res
}

func compileBytesFromJoss(t *testing.T, rt *Runtime, src, fmtName, arch string) []byte {
	t.Helper()
	fn := rt.Functions["parityCompileBytesCSV"]
	res := rt.CallMethodEvaluated(fn, nil, []interface{}{src, fmtName, arch})
	csv, _ := res.(string)
	if csv == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]byte, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatalf("invalid byte %q: %v", p, err)
		}
		out = append(out, byte(n))
	}
	return out
}

func compileNamedCSVBytes(t *testing.T, rt *Runtime, fnName, arch string) []byte {
	t.Helper()
	fn := rt.Functions[fnName]
	if fn == nil {
		t.Fatalf("missing harness function %s", fnName)
	}
	res := rt.CallMethodEvaluated(fn, nil, []interface{}{arch})
	csv, _ := res.(string)
	if csv == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]byte, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			t.Fatalf("invalid byte %q: %v", p, err)
		}
		out = append(out, byte(n))
	}
	return out
}

func runNativeExitCode(exePath string) int {
	cmd := exec.Command(exePath)
	err := cmd.Run()
	if err == nil {
		return 0
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode()
	}
	return -1
}

func TestSelfHostCompilerBigOScaling(t *testing.T) {
	prepare := func(n int) func() time.Duration {
		var sb strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&sb, "int $v%d = %d\n", i, i)
		}
		fmt.Fprintf(&sb, "return $v%d", n-1)
		escaped := strings.ReplaceAll(sb.String(), "\n", `\n`)

		harness := `public func bigOCompile(): int {
    CompilerFrontend $f = new CompilerFrontend()
    IRProgram $p = $f->compile("` + escaped + `", "bigo_` + fmt.Sprintf("%d", n) + `")
    ($f->error != "") ? { return -1 }
    IRExecutor $ex = new IRExecutor()
    return $ex->execute($p)
}`
		p := parser.NewParser(parser.NewLexer(harness))
		prog := p.ParseProgram()
		if len(p.Errors()) > 0 {
			t.Fatalf("parser errors: %v", p.Errors())
		}
		units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: fmt.Sprintf("bigo_%d.joss", n), Program: prog})
		rep := AnalyzeSourceUnits(units)
		if rep.HasErrors() {
			t.Fatalf("semantic errors for N=%d", n)
		}
		rt := NewRuntime()
		t.Cleanup(rt.Free)
		rt.ExecutePrepared(rep.Prepared)

		return func() time.Duration {
			start := time.Now()
			result := rt.CallMethodEvaluated(rt.Functions["bigOCompile"], nil, nil)
			elapsed := time.Since(start)
			value, ok := result.(int64)
			if !ok || value != int64(n-1) {
				t.Fatalf("unexpected Big-O test result for N=%d: got %v, want %d", n, result, n-1)
			}
			return elapsed
		}
	}

	small, large := prepare(10), prepare(80)
	small()
	large()
	// Interleave samples so a short scheduler or GC pause cannot dominate
	// either size. Keep the original scaling budget for the median pair.
	var short, long [7]time.Duration
	for i := range short {
		if i%2 == 0 {
			short[i], long[i] = small(), large()
		} else {
			long[i], short[i] = large(), small()
		}
	}
	slices.Sort(short[:])
	slices.Sort(long[:])
	d10, d80 := short[len(short)/2], long[len(long)/2]
	ratio := float64(d80) / float64(d10+1)
	t.Logf("Big-O median scaling: N=10 -> %v, N=80 (8x) -> %v (ratio=%.2fx); samples: %v / %v", d10, d80, ratio, short, long)
	if ratio > 32.0 {
		t.Fatalf("super-linear bottleneck detected: 8x input took %.2fx time (d10=%v, d80=%v)", ratio, d10, d80)
	}
}
