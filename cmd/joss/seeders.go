package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/i18n"
	"github.com/jossecurity/joss/pkg/parser"
)

func runSeeders() {
	fmt.Println(i18n.Tr("seedersRunning"))

	defer func() {
		if r := recover(); r != nil {
			fmt.Println()
			fmt.Println(i18n.Tr("seedersExecError", i18n.M{"error": r}))
			os.Exit(1)
		}
	}()

	rt := core.NewRuntime()
	if err := rt.LoadEnv(nil); err != nil {
		panic(err)
	}

	if rt.GetDB() == nil {
		fmt.Println(i18n.Tr("dbConnError"))
		return
	}

	files, err := filepath.Glob("app/database/seeders/*.joss")
	if err != nil {
		fmt.Println(i18n.Tr("seedersSearchError", i18n.M{"error": err}))
		return
	}
	if len(files) == 0 {
		fmt.Println(i18n.Tr("seedersNotFound"))
		return
	}

	count := 0
	for _, file := range files {
		fmt.Println(i18n.Tr("seederItem", i18n.M{"name": filepath.Base(file)}))
		data, err := os.ReadFile(file)
		if err != nil {
			fmt.Println(i18n.Tr("seederReadError", i18n.M{"file": file, "error": err}))
			continue
		}

		l := parser.NewLexer(string(data))
		p := parser.NewParser(l)
		program := p.ParseProgram()
		if len(p.Errors()) != 0 {
			fmt.Println(i18n.Tr("seederParseError", i18n.M{"file": file}))
			for _, msg := range p.Errors() {
				fmt.Printf("\t%s\n", msg)
			}
			continue
		}

		var seederClass *parser.ClassStatement
		for _, stmt := range program.Statements {
			if classStmt, ok := stmt.(*parser.ClassStatement); ok {
				seederClass = classStmt
				break
			}
		}

		if seederClass == nil {
			if _, _, exitCode, execErr := executeInlineSourceNative(file, string(data), false); execErr != nil || exitCode != 0 {
				fmt.Printf("Error ejecutando seeder nativo %s: %v\n", file, execErr)
				continue
			}
			count++
			continue
		}

		var runMethod *parser.MethodStatement
		for _, stmt := range seederClass.Body.Statements {
			if method, ok := stmt.(*parser.MethodStatement); ok && method.Name.Value == "run" {
				runMethod = method
				break
			}
		}
		if runMethod == nil {
			fmt.Println(i18n.Tr("seederMissingRun", i18n.M{"class": seederClass.Name.Value}))
			continue
		}

		wrapped := string(data) + fmt.Sprintf("\nvar $__joss_seeder = new %s();\n$__joss_seeder->run();\n", seederClass.Name.Value)
		if _, _, exitCode, execErr := executeInlineSourceNative(file, wrapped, false); execErr != nil || exitCode != 0 {
			fmt.Printf("Error ejecutando seeder nativo %s: %v\n", file, execErr)
			continue
		}
		count++
	}

	fmt.Println(i18n.Tr("seedersCompleted", i18n.M{"count": count}))

}
