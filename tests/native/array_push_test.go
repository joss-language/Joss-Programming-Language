package native_test

import (
	"strings"
	"testing"
)

const arrayPushProbe = `
array<int> $base = [1, 2]
array<int> $withoutArguments = $base->push()
$withoutArguments[0] = 42
print($withoutArguments[0])
print($withoutArguments->length())
print($base->length())

array<int> $many = $base->push(3, 4, 5, 6, 7, 8, 9, 10, 11, 12)
print($many->length())
print($many[0])
print($many[1])
print($many[2])
print($many[3])
print($many[4])
print($many[5])
print($many[6])
print($many[7])
print($many[8])
print($many[9])
print($many[10])
print($many[11])
print($base->length())
print($base[0])
print($base[1])

array<string> $words = ["red"]
array<string> $moreWords = $words->push("green", "blue", "yellow")
print($moreWords->length())
print($moreWords[0])
print($moreWords[1])
print($moreWords[2])
print($moreWords[3])
print($words->length())
print($words[0])
`

const arrayPushExpected = `
42
2
2
12
1
2
3
4
5
6
7
8
9
10
11
12
2
1
2
4
red
green
blue
yellow
1
red`

func TestDifferential_ArrayPushPrimitive(t *testing.T) {
	want := strings.TrimSpace(strings.ReplaceAll(arrayPushExpected, "\r\n", "\n"))

	interpreterOutput, ok, detail := runInterpreter(t, arrayPushProbe)
	gotInterpreter := strings.TrimSpace(strings.ReplaceAll(interpreterOutput, "\r\n", "\n"))
	if !ok {
		t.Fatalf("interpreter failed: %s", detail)
	}
	if gotInterpreter != want {
		t.Fatalf("interpreter output %q, want %q", gotInterpreter, want)
	}

	nativeOutput, exitCode, err := compileAndRunNative(t, arrayPushProbe, "array_push_primitive")
	gotNative := strings.TrimSpace(strings.ReplaceAll(nativeOutput, "\r\n", "\n"))
	if err != nil || exitCode != 0 {
		t.Fatalf("native failed: output %q, exit %d, error %v", gotNative, exitCode, err)
	}
	if gotNative != want {
		t.Fatalf("native output %q, want %q", gotNative, want)
	}
}

func TestDifferential_ManagedArrayGrowth(t *testing.T) {
	const source = `
array<int> $values = []
array<string> $names = []
int $i = 0
while ($i < 1025) {
    $values[] = $i * 3
    $names[] = "v" . strval($i)
    $i++
}
print(count($values))
print($values[64])
print($values[1024])
print($names[256])
print($names[1024])
print(array_pop($values))
print(count($values))
`
	assertDifferential(t, "managed_array_growth", source)
}

func TestDifferential_ArrayFill(t *testing.T) {
	assertDifferential(t, "array_fill", `
print(json_encode(array_fill(3,"x")))
print(json_encode(array_fill(2, 3, 42)))
print(json_encode(array_fill(0,2,false)))
print(json_encode(array_fill(1,1,null)))
print(count(array_fill(-1, 2, "bad")))
print(count(array_fill(3, 0, 5)))
print(count(array_fill(260, 7)))
print(count(array_fill(9223372036854775807, 2, "overflow")))
print(count(array_fill("invalid", 4)))
print(count(array_fill(2)))
print(count(array_fill(1,2,3,4)))
`)
}

func TestDifferential_ManagedArrayIndices(t *testing.T) {
	assertDifferential(t, "managed_array_indices", `
array<int> $items = []
int $i = 0
while ($i < 300) {
    $items[] = $i
    $i++
}
$items[257] = 900
mixed $index = 257
print($items[$index])
$items[$index] = 901
print($items[257])
print($items[299])
print(count($items))
array<string> $names = ["azul", "verde"]
$names[1] = "café"
print($names[1])
mixed $map = {"v": "hola"}
print($map["v"])
$map["v"] = "ok"
print($map["v"])
`)
}
