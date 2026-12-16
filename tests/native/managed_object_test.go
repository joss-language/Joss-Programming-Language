package native_test

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeManagedObjectsMigration(t *testing.T) {
	source := []byte(`public class Counter {
    public int $value = 10;

    public func add(int $delta): int {
        $this->value = $this->value + $delta;
        return $this->value;
    }
}

public class FastCounter extends Counter {
    public func addTwice(int $delta): int {
        return $this->add($delta) + $this->add($delta);
    }
}

FastCounter $counter = new FastCounter();
echo $counter->addTwice(1);
echo $counter->value;

map<string, string> $values = {"empty": ""};
echo ($values["empty"] === "");
echo ($values["missing"] === "");
`)
	assertManagedOutput(t, source, "23\n12\ntrue\ntrue\n")
}

func assertManagedOutput(t *testing.T, source []byte, want string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), source, 0600); err != nil {
		t.Fatal(err)
	}

	nativeOut, nativeErr := jitAndAOTStreams(t, wbBuildJossCLI(t), dir)

	if nativeOut != want || nativeErr != "" {
		t.Fatalf("managed objects stdout=%q stderr=%q", nativeOut, nativeErr)
	}
}

func TestNativeManagedTypedAndMixedFields(t *testing.T) {
	source := []byte(`struct Pair { int first, int second }
public func readFirst(mixed $item): int { return $item->first; }
public func writeFirst(mixed $item): void { $item->first = 29; }
public class Sample {
    public int $value = 17;
}
public func readValue(mixed $item): int {
    return $item->value;
}
public func writeValue(mixed $item): void {
    $item->value = 35;
}
Pair $pair = new Pair(12, 7);
echo readFirst($pair);
writeFirst($pair);
echo $pair->first;
echo $pair->second;
Sample $s = new Sample();
echo $s->value;
echo readValue($s);
writeValue($s);
echo $s->value;
$s->value = 49;
echo readValue($s);
`)
	assertManagedOutput(t, source, "12\n29\n7\n17\n17\n35\n49\n")
}

func TestNativeManagedScalarFields(t *testing.T) {
	assertManagedOutput(t, []byte(`public class MixedCell {
    public int $number = 0;
    public bool $flag = false;
}
public func change(mixed $recv,mixed $input): void {
    $recv->number = $input;
}
public func show(mixed $recv): void {
    echo $recv->number;
    echo $recv->flag;
}
MixedCell $cell = new MixedCell();
show($cell);
change($cell, 42);
echo $cell->number;
try {
    change($cell, true);
    echo "invalid";
} catch ($e) {
    echo $cell->number;
}
try {
    show(42);
    echo "invalid";
} catch ($e) {
    echo "scalar";
}
try {
    show([1, 2]);
    echo "invalid";
} catch ($e) {
    echo "array";
}
`), "0\nfalse\n42\n42\nscalar\narray\n")
}

func TestNativeExceptionOwner(t *testing.T) {
	assertManagedOutput(t, []byte(`public func main(): int {
    var $err = new Exception("hola", 73);
    echo $err->getMessage();
    echo $err->getCode();
    var $empty = new Exception();
    echo ($empty->getMessage() === "");
    echo $empty->getCode();
    return 0;
}
`), "hola\n73\ntrue\n0\n")
}
