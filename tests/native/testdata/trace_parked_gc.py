"""Trace large GC roots in a disposable checkout, never in a release build."""
from pathlib import Path
import sys


def replace(source, old, new, count=1):
    if source.count(old) != count:
        raise RuntimeError(f"GC probe anchor changed: {old}")
    return source.replace(old, new)


root = Path(sys.argv[1]).resolve()
output = Path(sys.argv[2]).resolve()
if (root / ".git").exists() or root == Path.cwd().resolve():
    raise RuntimeError("Expected an isolated source archive")
gc = root / "std/mem/gc.joss"
source = gc.read_text(encoding="utf8")
anchor = "private func __joss_gc_native_scan("
source = replace(source, anchor, """public class ProbeRoot {
    public static int $origin = 0
    public static int $index = 0
    public static int $span = 0
    public static int $offset = 0
    public static int $delta = 0
}

""" + anchor)
anchor = "            $tail = __joss_gc_native_enqueue($headers, $count, $candidate, $tail)"
source = replace(source, anchor, """            int $old = $tail
""" + anchor + """
            ($tail > $old && ProbeRoot::$origin == 0) ? {
                int $obj = __joss_mem_read_word($headers + ($count + $old) * 8)
                (__joss_mem_read_word($obj + 8) >= 2097152) ? {
                    ProbeRoot::$origin = ProbeRoot::$index
                    ProbeRoot::$offset = $end - $start
                    ProbeRoot::$delta = $candidate - $obj
                }
            }""")
anchor = "    int $tail = 0\n    while ($ranges < $rangeEnd)"
source = replace(source, anchor, """    ProbeRoot::$index = 0
    ProbeRoot::$origin = 0
""" + anchor)
anchor = "        $tail = __joss_gc_native_scan($headers, $count, $low, $high, $tail)"
source = replace(source, anchor, """        ProbeRoot::$index = ProbeRoot::$index + 1
        ProbeRoot::$span = $high - $low
""" + anchor, 2)
anchor = "        $tail = __joss_gc_native_scan($headers, $count, $start, $start + $bytes, $tail)"
source = replace(source, anchor, """        ProbeRoot::$index = 6
""" + anchor)
gc.write_text(source, encoding="utf8")
tests = (root / "tests/native/differential_test.go").read_text(encoding="utf8")
for case in ["ParkedStackHomes", "ParkedExceptionLifetime"]:
    probe = tests.split("func TestDifferential_" + case + "(")[1].split("`")[1]
    anchor = '    cerr("parked live bytes="'
    probe = replace(probe, anchor, """    cerr("root range=" . strval(ProbeRoot::$origin) . " distance from end=" . strval(ProbeRoot::$offset) . " payload offset=" . strval(ProbeRoot::$delta) . " worker span=" . strval(ProbeRoot::$span))
""" + anchor)
    (output / (case + ".joss")).write_text(probe, encoding="utf8")
