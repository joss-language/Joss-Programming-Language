package core

import (
	"strings"
	"testing"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

func TestSelfHostedFrontendExecutesThroughJossRuntime(t *testing.T) {
	source := `
public func compileDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("int $x = 7; return $x + 5", "demo")
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $image = $codegen->emit($program)
    NativeImage $armImage = $codegen->emitForArchitecture($program, "aarch64")
    return $program->dump() . "|" . $image->architecture . ":" . strval($image->size()) . ":" . strval($image->byte(0)) . ":" . strval($image->byte(5)) . "|" . $armImage->architecture . ":" . strval($armImage->size()) . ":" . strval($armImage->byte(0)) . ":" . strval($armImage->byte(7))
}

public func parseDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("return 7")
    array<CompilerToken> $tokens = $lexer->tokenize()
    string $debug = ""
    foreach ($tokens as $token) {
        $debug = $debug . "[" . $token->kind . ":" . $token->lexeme . "]"
    }
    CompilerParser $parser = new CompilerParser($tokens)
    return $debug . "=" . strval($parser->parseReturnValue())
}

public func fullLexerDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("/* header */ public func f(string $s): string { return \"a\\nb\"; } // tail")
    array<CompilerToken> $tokens = $lexer->tokenize()
    return $lexer->error . ":" . $tokens[0]->kind . ":" . $tokens[0]->lexeme . ":" . $tokens[5]->lexeme . ":" . $tokens[12]->kind
}

public func canonicalLexerDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("# comment\npublic 'ok' $default 100M function")
    array<CompilerToken> $tokens = $lexer->tokenize()
    return $tokens[0]->kind . ":" . $tokens[1]->kind . ":" . $tokens[1]->lexeme . ":" . $tokens[3]->kind . ":" . $tokens[4]->kind . ":" . $tokens[5]->kind
}

public func parsePrecedenceDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("return 2 + 3 * 4")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    return strval($parser->parseReturnValue())
}

public func parseParenthesesDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("return (2 + 3) * 4")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    return strval($parser->parseReturnValue())
}

public func parseNegativeDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("return -7 + 5")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    return strval($parser->parseReturnValue()) . ":" . $parser->operations[0]->left
}

public func parseBooleanDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("return true")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    return strval($parser->parseReturnValue()) . ":" . $parser->lastOperandText()
}

public func parseBooleanLocalDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("bool $flag = true; return $flag")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    return strval($parser->parseReturnValue()) . ":" . $parser->lastOperandText()
}

public func typedBooleanIRDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("bool $flag = true; return $flag", "typed_bool")
    return $program->dump()
}

public func comparisonDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 7 >= 3", "comparison")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size()) . ":" . $program->functions[0]->blocks[0]->instructions[0]->opcode
}

public func logicalNotDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return !false", "logical_not")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size()) . ":" . $program->functions[0]->blocks[0]->instructions[0]->opcode
}

public func ternaryDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 2 < 3 ? 17 : 29", "ternary")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size()) . ":" . $program->functions[0]->blocks[0]->instructions[1]->opcode
}

public func ternaryFalseDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 0 ? 17 : 29", "ternary_false")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size())
}

public func expressionInitializerDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("int $x = 2 + 3; return $x * 4", "initializer")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size()) . ":" . $program->functions[0]->blocks[0]->instructions[1]->operands[0]
}

public func reassignmentDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("int $x = 2; $x = $x + 3; return $x * 4", "reassignment")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size()) . ":" . $program->functions[0]->blocks[0]->instructions[1]->operands[0]
}

public func typeSafetyDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("bool $flag = 1; return $flag")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    $parser->parseReturnValue()
    return $parser->error
}

public func constSafetyDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("const int $limit = 4; $limit = 5; return $limit")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    $parser->parseReturnValue()
    return $parser->error
}

public func decimalSafetyDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("return 1.5")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    $parser->parseReturnValue()
    return $parser->error
}

public func unaryPlusDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    $frontend->compile("return +7", "unary_plus")
    return ($frontend->error != "") ? "rejected" : "accepted"
}

public func loopSafetyDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("int $i = 0; foreach ([1] as $x) { $i = $i + 1 } return $i")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    $parser->parseReturnValue()
    return $parser->error
}

public func callSafetyDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("helper(); return 1")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    $parser->parseReturnValue()
    return $parser->error
}

public func shiftDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 3 << 2", "shift")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size()) . ":" . $program->functions[0]->blocks[0]->instructions[0]->opcode
}

public func bitwiseDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    $frontend->compile("return (12 & 10) | 1", "bitwise")
    return ($frontend->error != "") ? "rejected" : "accepted"
}

public func bitwiseNotDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    $frontend->compile("return ~5", "bitwise_not")
    return ($frontend->error != "") ? "rejected" : "accepted"
}

public func ifElseRejectionDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    $frontend->compile("if (true) { return 1 } else { return 2 }", "if_else")
    return $frontend->error
}

public func precedenceSumShiftDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 1 + 2 << 1", "sum_shift")
    IRExecutor $executor = new IRExecutor()
    return strval($executor->execute($program))
}

public func precedenceCompareEqualsDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 1 < 2 == true", "cmp_eq")
    IRExecutor $executor = new IRExecutor()
    return strval($executor->execute($program))
}

public func varInferredDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("var $x = 2 + 3; return $x * 4", "var_inferred")
    IRExecutor $executor = new IRExecutor()
    return strval($executor->execute($program))
}

public func constInferredSafetyDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("const $limit = 4; $limit = 5; return $limit")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    $parser->parseReturnValue()
    return $parser->error
}

public func blockConditionalDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("(2 < 3) ? { return 17 } : { return 29 }", "block_cond")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size()) . ":" . $program->functions[0]->blocks[0]->instructions[1]->opcode
}

public func nestedBlockConditionalDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("(0) ? { return 1 } : (2 < 3) ? { return 2 } : { return 3 }", "nested_block_cond")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size())
}

public func logicalCompoundDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return (2 < 3) && (5 > 1) || false", "logical_compound")
    IRExecutor $executor = new IRExecutor()
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return strval($executor->execute($program)) . ":" . strval($x86->size()) . ":" . strval($arm->size()) . ":" . $program->functions[0]->blocks[0]->instructions[3]->opcode
}

public func parseNegativeLocalDemo(): string {
    CompilerLexer $lexer = new CompilerLexer("int $offset = -3; return $offset + 5")
    CompilerParser $parser = new CompilerParser($lexer->tokenize())
    return strval($parser->parseReturnValue()) . ":" . $parser->lastOperandText()
}

public func loweredExpressionDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 2 + 3 * 4", "lowered")
    return $program->dump()
}

public func binaryDemo(): string {
    BinaryWriter $writer = new BinaryWriter()
    $writer->u16(23117)
    $writer->u32(305419896)
    return strval($writer->bytes[0]) . ":" . strval($writer->bytes[1]) . ":" . strval($writer->bytes[2]) . ":" . strval($writer->bytes[5])
}

public func canonicalBytesDemo(): string {
    JossBytes $buffer = new JossBytes()
    $buffer->writeU32LE(305419896)
    return strval($buffer->readU8(0)) . ":" . strval($buffer->readU16LE(0)) . ":" . strval($buffer->readU32LE(0))
}

public func peDemo(): string {
    PEContainer $container = new PEContainer()
    array<int> $image = $container->emit([184, 0, 0, 0, 0, 195])
    return strval($image[0]) . ":" . strval($image[1]) . ":" . strval($image[64]) . ":" . strval($image[65]) . ":" . strval(count($image))
}

public func codegenPEDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 3", "pe_demo")
    NativeCodegen $codegen = new NativeCodegen()
    array<int> $image = $codegen->emitPE($program)
    return strval($image[0]) . ":" . strval($image[64]) . ":" . strval(count($image))
}

public func codegenPEArmDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 3", "pe_arm_demo")
    NativeCodegen $codegen = new NativeCodegen()
    array<int> $image = $codegen->emitPE($program, "aarch64")
    return strval($image[0]) . ":" . strval($image[4]) . ":" . strval($image[512]) . ":" . strval($image[513])
}

public func invalidArchitectureDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 3", "invalid_arch")
    NativeCodegen $codegen = new NativeCodegen()
    $codegen->emitForArchitecture($program, "mips64")
    return $codegen->error
}

public func driverArchitectureAliasDemo(): string {
    SelfHostedCompiler $compiler = new SelfHostedCompiler()
    array<int> $image = $compiler->compile("return 4", "pe", "windows-arm64")
    return (count($image) > 0 && $compiler->error == "") ? "ok" : $compiler->error
}

public func directContainerDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 3", "pe_direct")
    NativeCodegen $codegen = new NativeCodegen()
    array<int> $image = $codegen->emitPE($program)
    return strval($image[512]) . ":" . strval($image[517]) . ":" . strval($image[518])
}

public func elfDemo(): string {
    ELFContainer $container = new ELFContainer()
    array<int> $image = $container->emit([184, 0, 0, 0, 0, 195])
    return strval($image[0]) . ":" . strval($image[1]) . ":" . strval($image[4]) . ":" . strval(count($image))
}

public func machoDemo(): string {
    MachOContainer $container = new MachOContainer()
    array<int> $image = $container->emit([195], "arm64")
    return strval($image[0]) . ":" . strval($image[1]) . ":" . strval($image[4]) . ":" . strval(count($image))
}

public func unixEntryDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 12", "unix_demo")
    NativeCodegen $codegen = new NativeCodegen()
    array<int> $x86 = $codegen->emitUnixText($program, "amd64")
    array<int> $arm = $codegen->emitUnixText($program, "aarch64")
    return strval($x86[0]) . ":" . strval($x86[5]) . ":" . strval($x86[11]) . ":" . strval($arm[0]) . ":" . strval($arm[8])
}

public func darwinEntryDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 12", "darwin_demo")
    NativeCodegen $codegen = new NativeCodegen()
    array<int> $x86 = $codegen->emitDarwinText($program, "amd64")
    array<int> $arm = $codegen->emitDarwinText($program, "aarch64")
    return strval($x86[0]) . ":" . strval($x86[5]) . ":" . strval($x86[11]) . ":" . strval($arm[0]) . ":" . strval($arm[8])
}

public func windowsImportDemo(): string {
    PEContainer $container = new PEContainer()
    array<int> $image = $container->emitExit(12)
    return strval($image[0]) . ":" . strval($image[64]) . ":" . strval($image[512]) . ":" . strval($image[1024]) . ":" . strval(count($image))
}

public func driverDemo(): string {
    SelfHostedCompiler $compiler = new SelfHostedCompiler()
    array<int> $image = $compiler->compile("return 4", "elf", "amd64")
    return strval($image[0]) . ":" . strval($image[4096])
}

public func verifierDemo(): string {
    IRProgram $program = new IRProgram("invalid")
    IRFunction $function = new IRFunction("broken", "int")
    IRBlock $block = $function->blocks[0]
    $block->add("wat", "%t0", [1, 2])
    $block->terminate("return", [0])
    $program->addFunction($function)
    IRVerifier $verifier = new IRVerifier()
    return $verifier->verify($program) ? "bad" : $verifier->error
}

public func verifierTerminatorContractDemo(): string {
    IRProgram $program = new IRProgram("invalid_terminator")
    IRFunction $function = new IRFunction("broken", "int")
    IRBlock $block = $function->blocks[0]
    $block->terminate("return_extra", [1])
    $program->addFunction($function)
    IRVerifier $verifier = new IRVerifier()
    return $verifier->verify($program) ? "bad" : $verifier->error
}

public func typedVerifierDemo(): string {
    IRProgram $program = new IRProgram("typed_invalid")
    IRFunction $function = new IRFunction("broken", "int")
    IRBlock $block = $function->blocks[0]
    $block->add("add", "%t0", ["oops", 1])
    $block->terminate("return", [0])
    $program->addFunction($function)
    IRVerifier $verifier = new IRVerifier()
    return $verifier->verify($program) ? "bad" : $verifier->error
}

public func executorDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("return 7 + 5", "executor_demo")
    IRExecutor $executor = new IRExecutor()
    return strval($executor->execute($program))
}

public func executorTempDemo(): string {
    IRProgram $program = new IRProgram("temp_demo")
    IRFunction $function = new IRFunction("main", "int")
    IRBlock $block = $function->blocks[0]
    $block->add("add", "%t0", [7, 5])
    $block->terminate("return", ["%t0"])
    $program->addFunction($function)
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $image = $codegen->emit($program)
    return strval($image->byte(0)) . ":" . strval($image->byte(1)) . ":" . strval($image->byte(5))
}

public func executorBranchDemo(): string {
    IRProgram $program = new IRProgram("branch_demo")
    IRFunction $function = new IRFunction("main", "int")
    IRBlock $entry = $function->blocks[0]
    IRBlock $yes = $function->newBlock("yes")
    IRBlock $no = $function->newBlock("no")
    $entry->terminate("branch", [1, $yes->label, $no->label])
    $yes->terminate("return", [7])
    $no->terminate("return", [9])
    $program->addFunction($function)
    IRExecutor $executor = new IRExecutor()
    return strval($executor->execute($program))
}

public func backendRejectsCFGDemo(): string {
    IRProgram $program = new IRProgram("branch_backend")
    IRFunction $function = new IRFunction("main", "int")
    IRBlock $entry = $function->blocks[0]
    IRBlock $yes = $function->newBlock("yes")
    IRBlock $no = $function->newBlock("no")
    $entry->terminate("branch", [1, $yes->label, $no->label])
    $yes->terminate("return", [7])
    $no->terminate("return", [9])
    $program->addFunction($function)
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $image = $codegen->emit($program)
    NativeImage $armImage = $codegen->emitForArchitecture($program, "aarch64")
    return strval($image->byte(0)) . ":" . strval($image->byte(1)) . ":" . strval($image->byte(5)) . ":" . strval($armImage->byte(0))
}

public func backendSSABranchDemo(): string {
    IRProgram $program = new IRProgram("ssa_branch_backend")
    IRFunction $function = new IRFunction("main", "int")
    IRBlock $entry = $function->blocks[0]
    IRBlock $yes = $function->newBlock("yes")
    IRBlock $no = $function->newBlock("no")
    $entry->add("sub", "%condition", [1, 1])
    $entry->terminate("branch", ["%condition", $yes->label, $no->label])
    $yes->terminate("return", [7])
    $no->terminate("return", [9])
    $program->addFunction($function)
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $x86 = $codegen->emit($program)
    NativeImage $arm = $codegen->emitForArchitecture($program, "aarch64")
    return (count($x86->bytes) > 0 && count($arm->bytes) > 0 && $codegen->error == "") ? "ok" : $codegen->error
}

public func invalidDriverDemo(): string {
    SelfHostedCompiler $compiler = new SelfHostedCompiler()
    array<int> $image = $compiler->compile("return", "elf", "amd64")
    return strval(count($image)) . ":" . $compiler->error
}

public func ssaVerifierDemo(): string {
    IRProgram $program = new IRProgram("ssa_invalid")
    IRFunction $function = new IRFunction("main", "int")
    IRBlock $block = $function->blocks[0]
    $block->add("add", "%t0", ["%missing", 1])
    $block->terminate("return", [0])
    $program->addFunction($function)
    IRVerifier $verifier = new IRVerifier()
    return $verifier->verify($program) ? "bad" : $verifier->error
}

public func cfgVerifierDemo(): string {
    IRProgram $program = new IRProgram("cfg")
    IRFunction $function = new IRFunction("main", "int")
    IRBlock $entry = $function->blocks[0]
    IRBlock $left = $function->newBlock("left")
    IRBlock $right = $function->newBlock("right")
    IRBlock $merge = $function->newBlock("merge")
    $entry->terminate("branch", [1, $left->label, $right->label])
    $left->add("add", "%t0", [1, 2])
    $left->terminate("jump", [$merge->label])
    $right->terminate("jump", [$merge->label])
    $merge->terminate("return", ["%t0"])
    $program->addFunction($function)
    IRVerifier $verifier = new IRVerifier()
    return $verifier->verify($program) ? "bad" : $verifier->error
}
`
	p := parser.NewParser(parser.NewLexer(source))
	program := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("test source parser errors: %v", p.Errors())
	}
	units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "selfhost_compiler_test.joss", Program: program})
	report := AnalyzeSourceUnits(units)
	if report.HasErrors() {
		report.PrintReport()
		t.Fatalf("self-hosted compiler source failed semantic analysis")
	}
	runtime := NewRuntime()
	defer runtime.Free()
	runtime.ExecutePrepared(report.Prepared)
	fn := runtime.Functions["compileDemo"]
	if fn == nil {
		t.Fatal("compileDemo was not registered")
	}
	parseFn := runtime.Functions["parseDemo"]
	if parsed := runtime.CallMethodEvaluated(parseFn, nil, nil); !strings.HasSuffix(parsed.(string), "=7") {
		t.Fatalf("self-hosted parser returned %v, want tokenized return 7", parsed)
	}
	fullLexerFn := runtime.Functions["fullLexerDemo"]
	if result := runtime.CallMethodEvaluated(fullLexerFn, nil, nil); result != ":keyword:public:$:string" {
		t.Fatalf("self-hosted full lexer returned %v", result)
	}
	canonicalLexerFn := runtime.Functions["canonicalLexerDemo"]
	if result := runtime.CallMethodEvaluated(canonicalLexerFn, nil, nil); result != "keyword:string:ok:identifier:decimal:illegal" {
		t.Fatalf("self-hosted lexer drifted from canonical rules: %v", result)
	}
	precedenceFn := runtime.Functions["parsePrecedenceDemo"]
	if result := runtime.CallMethodEvaluated(precedenceFn, nil, nil); result != "14" {
		t.Fatalf("self-hosted Pratt precedence returned %v, want 14", result)
	}
	parenthesesFn := runtime.Functions["parseParenthesesDemo"]
	if result := runtime.CallMethodEvaluated(parenthesesFn, nil, nil); result != "20" {
		t.Fatalf("self-hosted Pratt parentheses returned %v, want 20", result)
	}
	negativeFn := runtime.Functions["parseNegativeDemo"]
	if result := runtime.CallMethodEvaluated(negativeFn, nil, nil); result != "-2:-7" {
		t.Fatalf("self-hosted parser rejected unary negative: %v", result)
	}
	booleanFn := runtime.Functions["parseBooleanDemo"]
	if result := runtime.CallMethodEvaluated(booleanFn, nil, nil); result != "1:1" {
		t.Fatalf("self-hosted parser rejected boolean literal: %v", result)
	}
	booleanLocalFn := runtime.Functions["parseBooleanLocalDemo"]
	if result := runtime.CallMethodEvaluated(booleanLocalFn, nil, nil); result != "1:1" {
		t.Fatalf("self-hosted parser rejected boolean local: %v", result)
	}
	typedBooleanFn := runtime.Functions["typedBooleanIRDemo"]
	if result := runtime.CallMethodEvaluated(typedBooleanFn, nil, nil).(string); !strings.Contains(result, "func @main -> bool") || !strings.Contains(result, "return 1") {
		t.Fatalf("self-hosted IR lost boolean return type: %v", result)
	}
	comparisonFn := runtime.Functions["comparisonDemo"]
	if result := runtime.CallMethodEvaluated(comparisonFn, nil, nil); result != "1:23:28:ge" {
		t.Fatalf("self-hosted comparison did not execute natively: %v", result)
	}
	logicalNotFn := runtime.Functions["logicalNotDemo"]
	if result := runtime.CallMethodEvaluated(logicalNotFn, nil, nil); result != "1:9:12:not" {
		t.Fatalf("self-hosted logical not did not execute natively: %v", result)
	}
	ternaryFn := runtime.Functions["ternaryDemo"]
	if result := runtime.CallMethodEvaluated(ternaryFn, nil, nil); result != "17:46:48:select" {
		t.Fatalf("self-hosted ternary did not execute natively: %v", result)
	}
	ternaryFalseFn := runtime.Functions["ternaryFalseDemo"]
	if result := runtime.CallMethodEvaluated(ternaryFalseFn, nil, nil); result != "29:29:28" {
		t.Fatalf("self-hosted ternary false branch failed: %v", result)
	}
	initializerFn := runtime.Functions["expressionInitializerDemo"]
	if result := runtime.CallMethodEvaluated(initializerFn, nil, nil); result != "20:29:48:%t0" {
		t.Fatalf("self-hosted expression initializer lost SSA value: %v", result)
	}
	reassignmentFn := runtime.Functions["reassignmentDemo"]
	if result := runtime.CallMethodEvaluated(reassignmentFn, nil, nil); result != "20:29:48:%t0" {
		t.Fatalf("self-hosted reassignment lost SSA value: %v", result)
	}
	typeSafetyFn := runtime.Functions["typeSafetyDemo"]
	if result := runtime.CallMethodEvaluated(typeSafetyFn, nil, nil); result != "tipo incompatible en declaración de flag" {
		t.Fatalf("self-hosted parser accepted incompatible scalar type: %v", result)
	}
	constSafetyFn := runtime.Functions["constSafetyDemo"]
	if result := runtime.CallMethodEvaluated(constSafetyFn, nil, nil); result != "no se puede reasignar la constante limit" {
		t.Fatalf("self-hosted parser allowed constant reassignment: %v", result)
	}
	decimalSafetyFn := runtime.Functions["decimalSafetyDemo"]
	if result := runtime.CallMethodEvaluated(decimalSafetyFn, nil, nil); result != "literal decimal no soportado por el frontend escalar" {
		t.Fatalf("self-hosted parser silently truncated decimal literal: %v", result)
	}
	unaryPlusFn := runtime.Functions["unaryPlusDemo"]
	if result := runtime.CallMethodEvaluated(unaryPlusFn, nil, nil); result != "rejected" {
		t.Fatalf("self-hosted parser accepted non-Joss unary plus: %v", result)
	}
	loopSafetyFn := runtime.Functions["loopSafetyDemo"]
	if result := runtime.CallMethodEvaluated(loopSafetyFn, nil, nil); result != "control de flujo iterativo requiere lowering CFG" {
		t.Fatalf("self-hosted parser silently accepted unsupported loop: %v", result)
	}
	callSafetyFn := runtime.Functions["callSafetyDemo"]
	if result := runtime.CallMethodEvaluated(callSafetyFn, nil, nil); result != "llamadas a funciones requieren lowering de call" {
		t.Fatalf("self-hosted parser silently accepted unsupported call: %v", result)
	}
	shiftFn := runtime.Functions["shiftDemo"]
	if result := runtime.CallMethodEvaluated(shiftFn, nil, nil); result != "12:17:28:shl" {
		t.Fatalf("self-hosted shift did not execute natively: %v", result)
	}
	bitwiseFn := runtime.Functions["bitwiseDemo"]
	if result := runtime.CallMethodEvaluated(bitwiseFn, nil, nil); result != "rejected" {
		t.Fatalf("self-hosted parser accepted non-Joss bitwise operators: %v", result)
	}
	bitwiseNotFn := runtime.Functions["bitwiseNotDemo"]
	if result := runtime.CallMethodEvaluated(bitwiseNotFn, nil, nil); result != "rejected" {
		t.Fatalf("self-hosted parser accepted non-Joss bitwise not: %v", result)
	}
	ifElseFn := runtime.Functions["ifElseRejectionDemo"]
	if result := runtime.CallMethodEvaluated(ifElseFn, nil, nil); result != "if/else no es sintaxis de Joss" {
		t.Fatalf("self-hosted parser did not reject if/else: %v", result)
	}
	sumShiftFn := runtime.Functions["precedenceSumShiftDemo"]
	if result := runtime.CallMethodEvaluated(sumShiftFn, nil, nil); result != "6" {
		t.Fatalf("self-hosted precedence SUM > SHIFT failed: got %v, want 6", result)
	}
	cmpEqFn := runtime.Functions["precedenceCompareEqualsDemo"]
	if result := runtime.CallMethodEvaluated(cmpEqFn, nil, nil); result != "1" {
		t.Fatalf("self-hosted precedence LESSGREATER > EQUALS failed: got %v, want 1", result)
	}
	varInferredFn := runtime.Functions["varInferredDemo"]
	if result := runtime.CallMethodEvaluated(varInferredFn, nil, nil); result != "20" {
		t.Fatalf("self-hosted var inference failed: got %v, want 20", result)
	}
	constInferredFn := runtime.Functions["constInferredSafetyDemo"]
	if result := runtime.CallMethodEvaluated(constInferredFn, nil, nil); result != "no se puede reasignar la constante limit" {
		t.Fatalf("self-hosted const inference allowed reassignment: %v", result)
	}
	blockCondFn := runtime.Functions["blockConditionalDemo"]
	if result := runtime.CallMethodEvaluated(blockCondFn, nil, nil); result != "17:46:48:select" {
		t.Fatalf("self-hosted canonical block conditional failed: %v", result)
	}
	nestedBlockCondFn := runtime.Functions["nestedBlockConditionalDemo"]
	if result := runtime.CallMethodEvaluated(nestedBlockCondFn, nil, nil); result != "2:69:68" {
		t.Fatalf("self-hosted nested block conditional failed: %v", result)
	}
	logicalCompoundFn := runtime.Functions["logicalCompoundDemo"]
	if result := runtime.CallMethodEvaluated(logicalCompoundFn, nil, nil); result != "1:62:88:logic_or" {
		t.Fatalf("self-hosted logical operators did not execute natively: %v", result)
	}
	negativeLocalFn := runtime.Functions["parseNegativeLocalDemo"]
	if result := runtime.CallMethodEvaluated(negativeLocalFn, nil, nil); result != "2:%t0" {
		t.Fatalf("self-hosted parser rejected negative local: %v", result)
	}
	loweredFn := runtime.Functions["loweredExpressionDemo"]
	if result := runtime.CallMethodEvaluated(loweredFn, nil, nil).(string); !strings.Contains(result, "%t0 = mul 3 4") || !strings.Contains(result, "%t1 = add 2 %t0") || !strings.Contains(result, "return %t1") {
		t.Fatalf("self-hosted lowering lost nested operation: %v", result)
	}
	result, ok := runtime.CallMethodEvaluated(fn, nil, nil).(string)
	if !ok || !strings.Contains(result, "; Joss Native IR: demo") || !strings.Contains(result, "add 7 5") || !strings.Contains(result, "return %t0") || !strings.Contains(result, "x86_64:17:184:80") || !strings.Contains(result, "aarch64:28:7:184") {
		t.Fatalf("self-hosted frontend produced unexpected IR: %v", result)
	}
	binaryFn := runtime.Functions["binaryDemo"]
	if binary := runtime.CallMethodEvaluated(binaryFn, nil, nil); binary != "77:90:120:18" {
		t.Fatalf("self-hosted binary writer returned %v", binary)
	}
	canonicalBytesFn := runtime.Functions["canonicalBytesDemo"]
	if bytes := runtime.CallMethodEvaluated(canonicalBytesFn, nil, nil); bytes != "120:22136:305419896" {
		t.Fatalf("canonical Joss byte runtime returned %v", bytes)
	}
	peFn := runtime.Functions["peDemo"]
	if pe := runtime.CallMethodEvaluated(peFn, nil, nil); pe != "77:90:80:69:1024" {
		t.Fatalf("self-hosted PE container returned %v", pe)
	}
	codegenPEFn := runtime.Functions["codegenPEDemo"]
	if pe := runtime.CallMethodEvaluated(codegenPEFn, nil, nil); pe != "77:80:1536" {
		t.Fatalf("self-hosted codegen PE returned %v", pe)
	}
	codegenPEArmFn := runtime.Functions["codegenPEArmDemo"]
	if pe := runtime.CallMethodEvaluated(codegenPEArmFn, nil, nil); pe != "77:0:3:0" {
		t.Fatalf("self-hosted AArch64 PE codegen returned %v", pe)
	}
	invalidArchFn := runtime.Functions["invalidArchitectureDemo"]
	if result := runtime.CallMethodEvaluated(invalidArchFn, nil, nil); result != "arquitectura no soportada: mips64" {
		t.Fatalf("self-hosted backend accepted unknown architecture: %v", result)
	}
	driverAliasFn := runtime.Functions["driverArchitectureAliasDemo"]
	if result := runtime.CallMethodEvaluated(driverAliasFn, nil, nil); result != "ok" {
		t.Fatalf("self-hosted driver did not normalize target alias: %v", result)
	}
	directContainerFn := runtime.Functions["directContainerDemo"]
	if direct := runtime.CallMethodEvaluated(directContainerFn, nil, nil); direct != "184:137:193" {
		t.Fatalf("PE container did not preserve direct SSA text: %v", direct)
	}
	elfFn := runtime.Functions["elfDemo"]
	if elf := runtime.CallMethodEvaluated(elfFn, nil, nil); elf != "127:69:2:8192" {
		t.Fatalf("self-hosted ELF container returned %v", elf)
	}
	machoFn := runtime.Functions["machoDemo"]
	if macho := runtime.CallMethodEvaluated(machoFn, nil, nil); macho != "207:250:12:8192" {
		t.Fatalf("self-hosted Mach-O container returned %v", macho)
	}
	unixFn := runtime.Functions["unixEntryDemo"]
	if unix := runtime.CallMethodEvaluated(unixFn, nil, nil); unix != "184:137:0:12:1" {
		t.Fatalf("self-hosted Unix entrypoint returned %v", unix)
	}
	darwinFn := runtime.Functions["darwinEntryDemo"]
	if darwin := runtime.CallMethodEvaluated(darwinFn, nil, nil); darwin != "184:137:2:12:1" {
		t.Fatalf("self-hosted Darwin entrypoint returned %v", darwin)
	}
	windowsFn := runtime.Functions["windowsImportDemo"]
	if windows := runtime.CallMethodEvaluated(windowsFn, nil, nil); windows != "77:80:185:86:1536" {
		t.Fatalf("self-hosted Windows import container returned %v", windows)
	}
	driverFn := runtime.Functions["driverDemo"]
	if driver := runtime.CallMethodEvaluated(driverFn, nil, nil); driver != "127:184" {
		t.Fatalf("self-hosted compiler driver returned %v", driver)
	}
	verifierFn := runtime.Functions["verifierDemo"]
	if verifier := runtime.CallMethodEvaluated(verifierFn, nil, nil); verifier != "opcode desconocido: wat" {
		t.Fatalf("self-hosted IR verifier returned %v", verifier)
	}
	terminatorFn := runtime.Functions["verifierTerminatorContractDemo"]
	if result := runtime.CallMethodEvaluated(terminatorFn, nil, nil); result != "terminador desconocido en: entry" {
		t.Fatalf("self-hosted IR verifier accepted malformed terminator: %v", result)
	}
	typedVerifierFn := runtime.Functions["typedVerifierDemo"]
	if result := runtime.CallMethodEvaluated(typedVerifierFn, nil, nil); result != "operando entero requerido: add" {
		t.Fatalf("self-hosted IR verifier accepted non-integer operand: %v", result)
	}
	executorFn := runtime.Functions["executorDemo"]
	if result := runtime.CallMethodEvaluated(executorFn, nil, nil); result != "12" {
		t.Fatalf("self-hosted IR executor returned %v", result)
	}
	executorTempFn := runtime.Functions["executorTempDemo"]
	if result := runtime.CallMethodEvaluated(executorTempFn, nil, nil); result != "184:7:80" {
		t.Fatalf("native codegen did not consume IR temporary: %v", result)
	}
	branchFn := runtime.Functions["executorBranchDemo"]
	if result := runtime.CallMethodEvaluated(branchFn, nil, nil); result != "7" {
		t.Fatalf("self-hosted executor did not follow CFG branch: %v", result)
	}
	backendCFGFn := runtime.Functions["backendRejectsCFGDemo"]
	if result := runtime.CallMethodEvaluated(backendCFGFn, nil, nil); result != "184:7:195:7" {
		t.Fatalf("self-hosted backend did not emit constant CFG branch: %v", result)
	}
	ssaBranchFn := runtime.Functions["backendSSABranchDemo"]
	if result := runtime.CallMethodEvaluated(ssaBranchFn, nil, nil); result != "ok" {
		t.Fatalf("self-hosted backend did not emit SSA CFG branch: %v", result)
	}
	invalidFn := runtime.Functions["invalidDriverDemo"]
	if result := runtime.CallMethodEvaluated(invalidFn, nil, nil); result != "0:return requiere un entero" {
		t.Fatalf("self-hosted driver did not propagate parser error: %v", result)
	}
	ssaFn := runtime.Functions["ssaVerifierDemo"]
	if result := runtime.CallMethodEvaluated(ssaFn, nil, nil); result != "temporal no definido: %missing" {
		t.Fatalf("self-hosted verifier did not reject undefined SSA temp: %v", result)
	}
	cfgFn := runtime.Functions["cfgVerifierDemo"]
	if result := runtime.CallMethodEvaluated(cfgFn, nil, nil); result != "definición no domina uso: %t0" {
		t.Fatalf("self-hosted verifier did not reject non-dominating SSA temp: %v", result)
	}
}

func TestSelfHostedFrontendMatchesOfficialJossCompiler(t *testing.T) {
	cases := []struct {
		name       string
		returnType string
		body       string
	}{
		{"precedence_mul", "int", "return 2 + 3 * 4"},
		{"precedence_cmp_add", "bool", "return 1 + 2 < 4 == true"},
		{"precedence_cmp_eq", "bool", "return 1 < 2 == true"},
		{"var_inferred", "int", "var $x = 2 + 3\nreturn $x * 4"},
		{"reassignment", "int", "int $x = 2\n$x = $x + 3\nreturn $x * 4"},
		{"const_inferred", "int", "const $k = 5\nreturn $k + 7"},
		{"ternary_expr", "int", "return 2 < 3 ? 17 : 29"},
		{"block_cond", "int", "(2 < 3) ? { return 17 } : { return 29 }"},
		{"nested_block_cond", "int", "(false) ? { return 1 } : (2 < 3) ? { return 2 } : { return 3 }"},
		{"logical_compound", "bool", "return (2 < 3) && (5 > 1) || false"},
		{"logical_not", "bool", "return !false"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			officialSrc := "public func officialMain(): " + tc.returnType + " {\n" + tc.body + "\n}\n"
			selfhostSrc := `
public func selfhostMain(): int {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile(` + "`" + tc.body + "`" + `, "` + tc.name + `")
    ($frontend->error != "") ? { return -999999 }
    IRExecutor $executor = new IRExecutor()
    return $executor->execute($program)
}
`
			// Note: Joss uses "..." string literals, escape newlines/quotes for selfhostSrc
			_ = selfhostSrc
			escapedBody := strings.ReplaceAll(tc.body, `\`, `\\`)
			escapedBody = strings.ReplaceAll(escapedBody, `"`, `\"`)
			escapedBody = strings.ReplaceAll(escapedBody, "\n", `\n`)
			harness := officialSrc + `
public func selfhostMain(): int {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("` + escapedBody + `", "` + tc.name + `")
    ($frontend->error != "") ? { return -999999 }
    IRExecutor $executor = new IRExecutor()
    return $executor->execute($program)
}
`
			p := parser.NewParser(parser.NewLexer(harness))
			program := p.ParseProgram()
			if len(p.Errors()) > 0 {
				t.Fatalf("official parser failed on %s: %v", tc.name, p.Errors())
			}
			units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "diff_" + tc.name + ".joss", Program: program})
			report := AnalyzeSourceUnits(units)
			if report.HasErrors() {
				report.PrintReport()
				t.Fatalf("official analyzer failed on %s", tc.name)
			}
			rt := NewRuntime()
			defer rt.Free()
			rt.ExecutePrepared(report.Prepared)

			officialVal := rt.CallMethodEvaluated(rt.Functions["officialMain"], nil, nil)
			selfhostVal := rt.CallMethodEvaluated(rt.Functions["selfhostMain"], nil, nil)

			var want int64
			switch v := officialVal.(type) {
			case int64:
				want = v
			case int:
				want = int64(v)
			case bool:
				if v {
					want = 1
				} else {
					want = 0
				}
			default:
				t.Fatalf("unexpected official result type %T (%v)", officialVal, officialVal)
			}
			got, ok := selfhostVal.(int64)
			if !ok {
				if gi, isInt := selfhostVal.(int); isInt {
					got = int64(gi)
				} else {
					t.Fatalf("unexpected selfhost result type %T (%v)", selfhostVal, selfhostVal)
				}
			}
			if got != want {
				t.Fatalf("differential mismatch for %q: selfhost=%d official=%d", tc.body, got, want)
			}
		})
	}
}
