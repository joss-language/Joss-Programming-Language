package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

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
	executed := rt.GetExecutedMigrations()
	batch := rt.GetNextBatch()
	count := 0

	// 4. Execute pending migrations
	for _, file := range files {
		filename := filepath.Base(file)
		if executed[filename] {
			continue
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
				// Schema migrations require the complete C11 database runtime, so
				// bypass the Tier-1 in-memory emitter and execute through LLVM.
				_, nativeStderr, exitCode, execErr := executeInlineSourceNative(file, wrapped, true)
				if execErr != nil || exitCode != 0 {
					return fmt.Errorf("ejecutando migracion nativa %s (exit=%d): %v\n%s", filename, exitCode, execErr, nativeStderr)
				}
				// Never mark a migration as applied unless its schema effect is
				// observable in the connected database. Native execution can return
				// exit 0 even when a Schema callback was not lowered.
				if upMethod.Body != nil && strings.Contains(upMethod.Body.String(), "Schema::create(") {
					migrationStem := strings.TrimSuffix(filename, filepath.Ext(filename))
					if sep := strings.IndexByte(migrationStem, '_'); sep >= 0 {
						migrationStem = migrationStem[sep+1:]
					}
					logicalTable, tableErr := migrationTableName(migrationStem)
					if tableErr != nil {
						return fmt.Errorf("resolviendo tabla de migracion %s: %w", filename, tableErr)
					}
					if exists, ok := rt.ExecuteSchemaHasTable(logicalTable); !ok || !exists {
						return fmt.Errorf("la migracion %s termino sin crear la tabla %q; salida nativa: %s", filename, logicalTable, nativeStderr)
					}
				}
			} else {
				return fmt.Errorf("la migracion %s no define up()", filename)
			}

		} else {
			return fmt.Errorf("la migracion %s no define una clase", filename)
		}

		if err := rt.LogMigration(filename, batch); err != nil {
			return fmt.Errorf("registrando migracion %s: %w", filename, err)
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
