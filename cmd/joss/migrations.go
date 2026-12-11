package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/i18n"
	"github.com/jossecurity/joss/pkg/parser"
)

func runMigrations() {
	fmt.Println(i18n.Tr("migrateStarting"))
	if err := prepareServerDatabase(); err != nil {
		fmt.Println(i18n.Tr("migrateRunError", i18n.M{"error": err}))
		os.Exit(1)
	}
}

func performMigrations(rt *core.Runtime) error {
	return performProjectMigrations(rt, false)
}

func performProjectMigrations(rt *core.Runtime, nativeLedger bool) error {
	// 2. Find migration files
	files, err := filepath.Glob("app/database/migrations/*.joss")
	if err != nil {
		return fmt.Errorf("buscando migraciones: %w", err)
	}

	if len(files) == 0 {
		fmt.Println(i18n.Tr("migrateNoneFound"))
		return nil
	}

	// 3. Get executed migrations
	var executed map[string]bool
	batch := 0
	count := 0
	env := maps.Clone(rt.Env)
	env["JOSS_VERIFY_MIGRATION_SCHEMA"] = "1"
	if nativeLedger {
		const ledger = `print(JSON::stringify(FrameworkSchema::migrationLedger()))`
		stdout, stderr, exit, err := executeInlineSourceNativeWithEnv("migration_ledger.joss", ledger, true, env)
		if err != nil || exit != 0 {
			return fmt.Errorf("no se pudo leer el registro nativo de migraciones (exit=%d): %v%s", exit, err, stderr)
		}
		var state struct {
			Applied   map[string]bool `json:"applied"`
			NextBatch int             `json:"next_batch"`
		}
		if err := json.Unmarshal([]byte(stdout), &state); err != nil {
			return fmt.Errorf("respuesta inválida del registro nativo de migraciones: %w", err)
		}
		executed, batch = state.Applied, state.NextBatch
	} else {
		executed = rt.GetExecutedMigrations()
	}

	// 4. Execute pending migrations
	for _, file := range files {
		filename := filepath.Base(file)
		if executed[filename] {
			continue
		}
		if count == 0 && !nativeLedger {
			batch = rt.GetNextBatch()
		}

		fmt.Println(i18n.Tr("migrateItem", i18n.M{"name": filename, "batch": batch}))

		data, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("leyendo %s: %w", file, err)
		}

		l := parser.NewLexer(string(data))
		p := parser.NewParser(l)
		program := p.ParseProgram()

		if len(p.Errors()) != 0 {
			return fmt.Errorf("parseando %s: %v", file, p.Errors())
		}

		// Find the migration class and execute 'up' natively
		var migrationClass *parser.ClassStatement
		for _, stmt := range program.Statements {
			if classStmt, ok := stmt.(*parser.ClassStatement); ok {
				migrationClass = classStmt
				break
			}
		}

		if migrationClass != nil {
			// Find 'up' method
			var upMethod *parser.MethodStatement
			for _, stmt := range migrationClass.Body.Statements {
				if method, ok := stmt.(*parser.MethodStatement); ok {
					if method.Name.Value == "up" {
						upMethod = method
						break
					}
				}
			}

			if upMethod != nil {
				fmt.Println(i18n.Tr("migrateRunningUp", i18n.M{"class": migrationClass.Name.Value}))
				wrapped := string(data) + fmt.Sprintf("\nvar $__joss_mig = new %s();\n$__joss_mig->up();\n", migrationClass.Name.Value)
				if nativeLedger {
					wrapped += fmt.Sprintf("\nFrameworkSchema::recordMigration(%q, %d);\n", filename, batch)
				}
				_, nativeStderr, exitCode, execErr := executeInlineSourceNativeWithEnv(file, wrapped, true, env)
				if execErr != nil {
					return fmt.Errorf("ejecutando migracion nativa %s (exit=%d): %w\n%s", filename, exitCode, execErr, nativeStderr)
				}
				if exitCode != 0 {
					return fmt.Errorf("la migracion nativa %s terminó con código %d\n%s", filename, exitCode, nativeStderr)
				}
			} else {
				return fmt.Errorf("la migracion %s no define up()", filename)
			}

		} else {
			return fmt.Errorf("la migracion %s no define una clase", filename)
		}

		if !nativeLedger {
			if err := rt.LogMigration(filename, batch); err != nil {
				return fmt.Errorf("registrando migracion %s: %w", filename, err)
			}
		}
		count++
	}

	if count == 0 {
		fmt.Println(i18n.Tr("migrateNoPending"))
	} else {
		fmt.Println(i18n.Tr("migrateCompleted"))
	}
	return nil
}
