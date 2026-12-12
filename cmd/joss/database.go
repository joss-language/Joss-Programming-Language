package main

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/i18n"
)

func changeDatabaseEngine(target string) error {
	return changeConfiguredDatabase(target, false)
}

func changeDatabaseMigrate() error {
	return changeConfiguredDatabase("", true)
}

func changeConfiguredDatabase(target string, migrate bool) error {
	envFile := GetEnvFile()
	if strings.HasSuffix(envFile, ".enc") || strings.HasSuffix(envFile, ".json") {
		return fmt.Errorf("el cambio de motor requiere un archivo de entorno de tipo clave=valor")
	}
	before, err := os.ReadFile(envFile)
	if err != nil {
		return fmt.Errorf("leyendo la configuración de la base: %w", err)
	}
	source := readEnvFile(envFile)
	current := databaseChangeDriver(firstConfigured(source, "DB", "DB_MOTOR", "DB_CONNECTION", "DB_DRIVER"))
	if current == "" {
		current = "mysql"
		if migrate || firstConfigured(source, "DB_DATABASE", "DB_PATH") != "" {
			current = "sqlite"
		}
	}
	if migrate {
		target = firstConfigured(source, "DEST_DB", "TARGET_DB")
		if target == "" {
			target = "sqlite"
			if current == "sqlite" {
				target = "mysql"
			}
		}
	}
	target = databaseChangeDriver(target)
	if !isChangeDatabaseDriver(current) || !isChangeDatabaseDriver(target) {
		return fmt.Errorf("motores de origen y destino no compatibles: %q y %q", current, target)
	}
	if !migrate && target == current {
		fmt.Println(i18n.Tr("dbAlreadyEngine", i18n.M{"target": target}))
		return nil
	}
	source["DB"] = current
	destination, updates := databaseDestinationEnv(source, target)
	if current == target && sameDatabaseDestination(source, destination) {
		return fmt.Errorf("el origen y el destino deben ser bases de datos diferentes")
	}
	for _, value := range updates {
		if strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("la configuración del destino contiene un valor de varias líneas")
		}
	}

	directory, err := os.MkdirTemp("", "joss-grandb-transfer-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	snapshot := filepath.Join(directory, "rows.ndjson")
	source["JOSS_DB_TRANSFER_FILE"] = snapshot
	destination["JOSS_DB_TRANSFER_FILE"] = snapshot

	fmt.Printf("%s: %s\n", i18n.Tr("dbOrigin"), current)
	fmt.Printf("%s: %s\n", i18n.Tr("dbDestination"), target)
	const exportSource = "print(\"JOSS_DB_TRANSFER_COUNT=\" . strval(JossDatabaseTransfer::writeSnapshot(env(\"JOSS_DB_TRANSFER_FILE\", \"\"), env(\"PREFIX\", env(\"DB_PREFIX\", \"\")))))"
	exported, err := runDatabaseTransfer("<change-db-export>", exportSource, source)
	if err != nil {
		return err
	}
	if err := prepareDestinationSchema(target, destination); err != nil {
		return err
	}
	const importSource = "print(\"JOSS_DB_TRANSFER_COUNT=\" . strval(JossDatabaseTransfer::restoreSnapshot(env(\"JOSS_DB_TRANSFER_FILE\", \"\"))))"
	imported, err := runDatabaseTransfer("<change-db-import>", importSource, destination)
	if err != nil {
		return err
	}
	if exported != imported {
		return fmt.Errorf("GranDB exportó %d filas y el destino confirmó %d", exported, imported)
	}
	if err := updateDatabaseEnv(envFile, before, updates); err != nil {
		return fmt.Errorf("se copiaron los datos al destino, pero no se pudo cambiar la configuración: %w", err)
	}
	fmt.Println(i18n.Tr("dbMigratedRows", i18n.M{"count": imported}))
	fmt.Println(i18n.Tr("dbMigrationCompleted", i18n.M{"file": envFile}))
	return nil
}

func runDatabaseTransfer(unit, program string, env map[string]string) (int, error) {
	stdout, stderr, exitCode, err := executeInlineSourceNativeWithEnv(unit, program, true, env)
	if err != nil {
		return 0, err
	}
	if exitCode != 0 {
		return 0, fmt.Errorf("%s terminó con código %d: %s", unit, exitCode, strings.TrimSpace(stderr+"\n"+stdout))
	}
	for _, line := range strings.Split(stdout, "\n") {
		if value, found := strings.CutPrefix(strings.TrimSpace(line), "JOSS_DB_TRANSFER_COUNT="); found {
			if count, err := strconv.Atoi(value); err == nil && count >= 0 {
				return count, nil
			}
		}
	}
	return 0, fmt.Errorf("%s no confirmó el número de filas", unit)
}

func databaseChangeDriver(driver string) string {
	switch name := strings.ToLower(strings.TrimSpace(driver)); name {
	case "mariadb":
		return "mysql"
	case "postgresql", "pgsql", "pgx":
		return "postgres"
	case "sqlserver", "mssql", "mssqlserver", "odbc":
		return "sqlsrv"
	case "sqlite3":
		return "sqlite"
	default:
		return name
	}
}

func isChangeDatabaseDriver(driver string) bool {
	return driver == "mysql" || driver == "postgres" || driver == "sqlsrv" || driver == "sqlite"
}

func firstConfigured(env map[string]string, keys ...string) string {
	for _, key := range keys {
		if value := env[key]; value != "" {
			return value
		}
	}
	return ""
}

func databaseDestinationEnv(source map[string]string, target string) (map[string]string, map[string]string) {
	dest := maps.Clone(source)
	updates := map[string]string{"DB": target}
	for _, key := range []string{"DB_HOST", "DB_PORT", "DB_USER", "DB_USERNAME", "DB_PASS", "DB_PASSWORD", "DB_NAME", "DB_DATABASE", "DB_PATH", "DB_SSLMODE", "DB_SSLROOTCERT", "DB_ENCRYPT", "DB_MYSQL_RSA_MODULUS_FILE"} {
		if value, ok := source["DEST_"+key]; ok {
			updates[key] = value
		}
	}
	if user := firstConfigured(updates, "DB_USER", "DB_USERNAME"); user != "" {
		updates["DB_USER"] = user
		updates["DB_USERNAME"] = user
	}
	for _, passwordKey := range []string{"DB_PASS", "DB_PASSWORD"} {
		if password, ok := updates[passwordKey]; ok {
			updates["DB_PASS"] = password
			updates["DB_PASSWORD"] = password
			break
		}
	}
	if target == "sqlite" {
		path := firstConfigured(updates, "DB_DATABASE", "DB_PATH", "DB_NAME")
		if path == "" {
			path = "database.sqlite"
		}
		updates["DB_DATABASE"] = path
		updates["DB_PATH"] = path
	} else if name := firstConfigured(updates, "DB_NAME", "DB_DATABASE"); name != "" {
		updates["DB_NAME"] = name
		updates["DB_DATABASE"] = name
	}
	maps.Copy(dest, updates)
	return dest, updates
}

func sameDatabaseDestination(source, destination map[string]string) bool {
	if source["DB"] == "sqlite" {
		abs := func(env map[string]string) string {
			path := firstConfigured(env, "DB_DATABASE", "DB_PATH")
			if path == "" {
				path = "database.sqlite"
			}
			resolved, _ := filepath.Abs(path)
			return resolved
		}
		from, to := abs(source), abs(destination)
		fromInfo, fromErr := os.Stat(from)
		toInfo, toErr := os.Stat(to)
		return from == to || (fromErr == nil && toErr == nil && os.SameFile(fromInfo, toInfo))
	}
	return source["DB_HOST"] == destination["DB_HOST"] &&
		source["DB_PORT"] == destination["DB_PORT"] &&
		firstConfigured(source, "DB_NAME", "DB_DATABASE") == firstConfigured(destination, "DB_NAME", "DB_DATABASE")
}

func updateDatabaseEnv(path string, original []byte, values map[string]string) error {
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, original) {
		return fmt.Errorf("la configuración cambió durante la migración")
	}
	backup := fmt.Sprintf("%s.bak.%d", path, time.Now().UnixNano())
	if err := os.WriteFile(backup, original, 0600); err != nil {
		return err
	}
	lines := strings.Split(strings.ReplaceAll(string(original), "\r\n", "\n"), "\n")
	updated := make(map[string]bool, len(values))
	for i, line := range lines {
		key, _, found := strings.Cut(strings.TrimSpace(line), "=")
		if value, ok := values[strings.TrimSpace(key)]; found && ok {
			key = strings.TrimSpace(key)
			lines[i] = key + "=" + value
			updated[key] = true
		}
	}
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if !updated[key] {
			lines = append(lines, key+"="+values[key])
		}
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".joss-db-env-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, writeErr := temp.WriteString(strings.Join(lines, "\n") + "\n")
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func prepareDestinationSchema(target string, envMap map[string]string) error {
	fmt.Println(i18n.Tr("dbPreparingDestSchema"))
	rt := core.NewRuntimeWithoutPlugins()
	defer rt.Free()
	rt.Env = make(map[string]string, len(envMap)+1)
	for key, value := range envMap {
		rt.Env[key] = value
	}
	rt.Env["DB"] = target

	if err := ensureNativeFrameworkSchema(rt); err != nil {
		return fmt.Errorf("preparando esquema del destino: %w", err)
	}
	if err := performProjectMigrations(rt, true); err != nil {
		return fmt.Errorf("ejecutando migraciones del destino: %w", err)
	}
	return nil
}

func changeDatabasePrefix(newPrefix string) error {
	if err := validateDatabaseIdentifier(newPrefix); err != nil {
		return err
	}
	envFile := GetEnvFile()
	envMap := readEnvFile(envFile)
	currentPrefix := envMap["PREFIX"]
	if currentPrefix == "" {
		currentPrefix = envMap["DB_PREFIX"]
	}
	if currentPrefix == "" {
		currentPrefix = "js_"
	}
	if currentPrefix == newPrefix {
		fmt.Println("El prefijo ya es " + newPrefix)
		return nil
	}
	if _, err := os.Stat(envFile); err != nil {
		return fmt.Errorf("archivo de entorno para el cambio de prefijo: %w", err)
	}

	envMap["JOSS_DB_OLD_PREFIX"] = currentPrefix
	envMap["JOSS_DB_NEXT_PREFIX"] = newPrefix
	const marker = "JOSS_DB_PREFIX_COUNT="
	const source = "print(\"JOSS_DB_PREFIX_COUNT=\" . strval(__joss_schema_change_prefix(env(\"JOSS_DB_OLD_PREFIX\", \"\"), env(\"JOSS_DB_NEXT_PREFIX\", \"\"))))"
	stdout, stderr, code, err := executeInlineSourceNativeWithEnv("<change-db-prefix>", source, true, envMap)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("GranDB terminó con código %d: %s", code, strings.TrimSpace(stderr+"\n"+stdout))
	}
	count := ""
	for _, line := range strings.Split(stdout, "\n") {
		if value, found := strings.CutPrefix(strings.TrimSpace(line), marker); found {
			count = value
			break
		}
	}
	if count == "" {
		return fmt.Errorf("GranDB no confirmó el cambio de prefijo")
	}

	for _, key := range []string{"PREFIX", "DB_PREFIX"} {
		if err := core.UpdateEnvFile(envFile, key, newPrefix); err != nil {
			return fmt.Errorf("las tablas se renombraron, pero falló la actualización de %s: %w", key, err)
		}
	}
	fmt.Println(i18n.Tr("dbUpdatingSourceCodePrefix"))
	updateSourceCodePrefix(currentPrefix, newPrefix)
	fmt.Println(i18n.Tr("dbPrefixTablesRenamed", i18n.M{"count": count}))
	return nil
}

func updateSourceCodePrefix(oldPrefix, newPrefix string) {
	dirs := []string{"app/models", "app/database/migrations"}
	for _, dir := range dirs {
		filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(path, ".joss") {
				return nil
			}
			content, err := os.ReadFile(path)
			if err == nil {
				strContent := string(content)
				newContent := strings.ReplaceAll(strContent, "\""+oldPrefix, "\""+newPrefix)
				newContent = strings.ReplaceAll(newContent, "'"+oldPrefix, "'"+newPrefix)
				if strContent != newContent {
					os.WriteFile(path, []byte(newContent), 0644)
				}
			}
			return nil
		})
	}
}
