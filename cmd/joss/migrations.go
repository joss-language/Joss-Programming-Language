package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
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
	return performProjectMigrations(rt, false)
}

func performProjectMigrations(rt *core.Runtime, nativeLedger bool) error {
	// 2. Find migration files
	files, err := filepath.Glob("app/database/migrations/*.joss")
	if err != nil {
		return fmt.Errorf("buscando migraciones: %w", err)
	}

	if len(files) == 0 {
		if nativeLedger {
			if err := ensureNativeFrameworkSchema(rt); err != nil {
				return err
			}
		}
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
		// Bootstrap and query the ledger in one image. Neither needs app/ or plugins.
		const ledger = `FrameworkSchema::ensure()
print(JSON::stringify(FrameworkSchema::migrationLedger()))`
		stdout, stderr, exit, err := executeInlineSourceNativeAnalyzed("<framework-schema-ledger>", ledger, true, env, rt.AnalyzeSourceUnits)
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

	// Compile ordinary class-only migrations together. Files containing
	// top-level statements must keep their original entrypoint semantics.
	if nativeLedger {
		var pending []string
		for _, file := range files {
			if !executed[filepath.Base(file)] {
				pending = append(pending, file)
			}
		}
		if len(pending) > 1 {
			if source, names, ok := migrationBatchSource(pending); ok {
				return runMigrationBatch(source, pending, names, batch, env)
			}
		}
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

func migrationBatchSource(files []string) (string, []string, bool) {
	var body strings.Builder
	names := make([]string, 0, len(files))
	body.WriteString(`string $__joss_step = env("JOSS_MIGRATION_STEP", "")
string $__joss_file = env("JOSS_MIGRATION_FILE", "")
int $__joss_batch = intval(env("JOSS_MIGRATION_BATCH", "0"))
guard ($__joss_file != "" && $__joss_batch > 0) : { throw "Invalid migration batch" }
bool $__joss_ran = false
`)
	for i, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", nil, false
		}
		p := parser.NewParser(parser.NewLexer(string(data)))
		prog := p.ParseProgram()
		if len(p.Errors()) != 0 || len(prog.Statements) != 1 {
			return "", nil, false
		}
		class, ok := prog.Statements[0].(*parser.ClassStatement)
		if !ok || class.Name == nil || class.Body == nil {
			return "", nil, false
		}
		found := false
		for _, statement := range class.Body.Statements {
			if method, ok := statement.(*parser.MethodStatement); ok && method.Name.Value == "up" {
				found = true
				break
			}
		}
		if !found {
			return "", nil, false
		}
		names = append(names, class.Name.Value)
		fmt.Fprintf(&body, `($__joss_step == "%d") ? {
    var $__joss_mig%d = new %s()
    $__joss_mig%d->up()
    FrameworkSchema::recordMigration($__joss_file, $__joss_batch)
    $__joss_ran = true
}
`, i, i, class.Name.Value, i)
	}
	body.WriteString(`guard ($__joss_ran) : { throw "Unknown migration step" }`)
	return body.String(), names, true
}

func runMigrationBatch(source string, files, names []string, batch int, env map[string]string) error {
	_, stderr, exit, err := executeInlineNativePlan("<migration-batch>", source, true, env, core.AnalyzeSourceUnits, func(run func(map[string]string) (string, string, int, error)) (string, string, int, error) {
		for i, file := range files {
			name := filepath.Base(file)
			fmt.Println(i18n.Tr("migrateItem", i18n.M{"name": name, "batch": batch}))
			fmt.Println(i18n.Tr("migrateRunningUp", i18n.M{"class": names[i]}))
			env["JOSS_MIGRATION_STEP"] = strconv.Itoa(i)
			env["JOSS_MIGRATION_FILE"] = name
			env["JOSS_MIGRATION_BATCH"] = strconv.Itoa(batch)
			_, stderr, exit, err := run(env)
			if err != nil || exit != 0 {
				return "", stderr, exit, fmt.Errorf("migration %s (exit=%d): %v", name, exit, err)
			}
		}
		return "", "", 0, nil
	})
	if err != nil || exit != 0 {
		return fmt.Errorf("migration batch (exit=%d): %v%s", exit, err, stderr)
	}
	fmt.Println(i18n.Tr("migrateCompleted"))
	return nil
}
