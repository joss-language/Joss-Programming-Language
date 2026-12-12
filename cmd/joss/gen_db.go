package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

var databaseIdentifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validateDatabaseIdentifier(name string) error {
	if !databaseIdentifierPattern.MatchString(name) {
		return fmt.Errorf("identificador de base de datos invalido: %q", name)
	}
	return nil
}

type crudSchema struct {
	env map[string]string
}

func (schema crudSchema) columns(tableName string) ([]ColumnSchema, error) {
	if err := validateDatabaseIdentifier(tableName); err != nil {
		return nil, err
	}
	schema.env["JOSS_CRUD_TABLE"] = tableName
	const marker = "JOSS_CRUD_COLUMNS="
	stdout, stderr, code, err := executeInlineSourceNativeWithEnv(
		"<crud-columns>", "print(\"JOSS_CRUD_COLUMNS=\" . json_encode(__joss_crud_columns(env(\"JOSS_CRUD_TABLE\", \"\"))))", true, schema.env,
	)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("la inspección nativa terminó con código %d: %s", code, strings.TrimSpace(stderr+"\n"+stdout))
	}
	for _, line := range strings.Split(stdout, "\n") {
		data, found := strings.CutPrefix(strings.TrimSpace(line), marker)
		if !found {
			continue
		}
		var cols []ColumnSchema
		if err := json.Unmarshal([]byte(data), &cols); err != nil {
			return nil, fmt.Errorf("metadatos devueltos por GranDB: %w", err)
		}
		for _, col := range cols {
			if err := validateDatabaseIdentifier(col.Name); err != nil {
				return nil, err
			}
		}
		return cols, nil
	}
	return nil, fmt.Errorf("GranDB no devolvió metadatos de la tabla %q", tableName)
}

func (schema crudSchema) displayColumn(tableName string) (string, bool, error) {
	cols, err := schema.columns(tableName)
	if err != nil {
		return "", false, err
	}
	if len(cols) == 0 {
		return "", false, nil
	}

	candidates := []string{"name", "title", "username", "email", "first_name", "last_name", "description", "slug", "code"}
	for _, candidate := range candidates {
		for _, col := range cols {
			if col.Name == candidate {
				return candidate, true, nil
			}
		}
	}

	for _, col := range cols {
		lowerType := strings.ToLower(col.Type)
		if strings.Contains(lowerType, "char") || strings.Contains(lowerType, "text") {
			return col.Name, true, nil
		}
	}

	return "id", true, nil
}
