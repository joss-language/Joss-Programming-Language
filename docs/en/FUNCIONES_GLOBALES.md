# Global functions

[Index](README.md) · Before: [functions](FUNCIONES.md) · [Native classes](MODULOS_NATIVOS.md)

These functions are provided by the runtime or the Joss Standard Library, without extra packages or installation. `now()` is implemented in `std/date/` and shares its semantics between the interpreter and native compilation.
The signature on this page describes the usage supported by the dispatcher;not all
the parameters are published to the analyzer.`[x]` indicates one optional
argument and `...` indicates multiple arguments.They are not characters you should copy.

Families share examples at the end.Function aliases like
`doubleval` still exist;this does not restore the deleted source type
`double` .The returns declared for tooling can be consulted in the
[generated catalog](CATALOGO_NATIVO.md) ;The runtime result is described below.

## Conversion and queries of type

|Signature |Result and limits |Example |
|---|---|---|
|`intval(valor)` |Whole;truncate float/decimal, bool set to 0/1;invalid or absent gives 0. |`intval("12")` → 12 |
|`floatval(valor)` , `doubleval(valor)` |Approximate float;invalid gives 0. |`floatval("1.5")` |
|`decimal([valor])` |Decimal from number/text/bool;invalid or null gives zero.Textual suffixes m/M/d/D are trimmed.|`decimal("1.25")` |
|`strval(valor)` |Text by Go format, null gives empty text.It is not JSON.|`strval(12)` |
| `boolval(valor)` | Returns `bool` using the same rules as conditions. Both signs of zero and empty collections are false. The string `"0"` is true. | `boolval("")` → false |
|`is_numeric(valor)` |Bool: number or text interpretable as float/decimal.It does not validate a domain such as “age”.|`is_numeric("12")` |
|`is_int(valor)` , `is_integer(valor)` |Bool;integer, without converting strings.|`is_int("12")` → false |
|`is_float(valor)` , `is_double(valor)` |Bool;float, unconverted.|`is_float(1.5)` |
|`is_decimal(valor)` |Bool;concrete decimal.|`is_decimal(1m)` |
|`is_string(valor)` |Bool;specific text.|`is_string("a")` |
|`is_array(valor)` |Bool;array/slice, not map.|`is_array([1])` |
|`is_null(valor)` |Bool;absence of value;no argument also true.|`is_null(null)` |
| `isset(expresiones...)` | Checks whether variables, array indices and map keys exist. A binding with the value `null`, `false` or `0` is present. Evaluation stops at the first missing entry. | `isset($nombre)` |
|`empty(expresion)` |Special form: true if it does not exist or if the value is false according to runtime rules.|`empty($ausente)` |

In native execution, `intval`, `floatval` and `doubleval` accept surrounding Unicode whitespace, a sign and a decimal exponent. For example, `intval(" +1.5e2 ")` returns `150` and `intval("12abc")` returns `0`. The parser reads signed 64-bit integers exactly. Conversion to float retains up to 18 significant digits and may round differently for longer inputs. Hexadecimal text, `NaN` and `Inf` return `0`.

For a `float` outside the signed 64-bit integer range, `intval` returns `-9223372036854775808` on both architectures. For values within range, it truncates toward zero.

Explicit conversions are permissive;They are not a substitute for validation.
For exact conditions compare against `0` , `null` or `""` depending on what
you need.See [types](SISTEMA_TIPOS.md) and [syntax](SINTAXIS.md) .

## Functional arrays, maps and collections

|Signature |Result, mutation and errors |Example |
|---|---|---|
|`len(array|map)`, `count(array|map)` |Number of collection elements. Use `strlen` for text. |`count([2,3])` → 2 |
|`keys(map)` , `array_keys(map)` |Array of keys without guaranteed order;invalid gives [].|`keys({"a":1})` |
|`values(map)` , `array_values(map)` |Array of values ​​without guaranteed order;invalid gives [].|`values({"a":1})` |
|`explode(separador, texto)` |Array of segments; requires two strings and rejects incompatible types during analysis.|`explode(",", "a,b")` |
|`append(array, elemento)` |Return expanded array;reassigns the result.Invalid gives null.|`$a = append($a, 2)` |
|`merge(array1, array2)` |New container with both sequences;invalid gives null.|`merge([1],[2])` |
|`array_merge(primero, otros...)` |Concatenated array or combined map according to first argument;last keys win.Ignore following of other types;invalid gives [].|`array_merge({"a":1},{"a":2})` |
|`array_push(array, elementos...)` |Expanded Array;does not return length.Reassign.Invalid gives null.|`$a = array_push($a,2,3)` |
|`end(array)` , `array_pop(array)` |Last element or null.**They do not reduce the array**.|`array_pop([1,2])` → 2 |
|`array_shift(array)` |First element or null.**Does not reduce the array**.|`array_shift([1,2])` → 1 |
|`array_slice(array,inicio,[longitud])` |Surface view;negatives relative to the end;out gives [].Share storage.|`array_slice([1,2,3],1)` |
|`array_unique(array)` |New array, equality by textual representation;you can merge values ​​of different types.|`array_unique([1,1,2])` |
|`array_fill(inicio_o_longitud, cantidad_o_valor, [valor])` |New array filled with the indicated value.Accept `(longitud, valor)` or `(inicio, cantidad, valor)` .Invalid gives [].|`array_fill(3, "x")` → `["x","x","x"]` |
|`array_reverse(array)` |new array inverted;invalid gives [].|`array_reverse([1,2])` |
|`array_column(array,clave)` |Values ​​of that key in map elements;omits other missing elements/keys.|`array_column([{"id":1}],"id")` |
|`in_array(valor,array)` |Bool;in Joss arrays it supports deep or textual equality.|`in_array(1,["1"])` → true |
|`array_key_exists(clave,map)` |existence bool;not to be confused with non-null value.|`array_key_exists("a",{"a":null})` |
| `map_delete(map, clave)` | Removes a key from the shared map; does nothing when the map is null or the key does not exist. | `map_delete($datos, "temporal")` |
|`map(array, closure)` |Returns a new array applying `closure` to each element.|`map([1,2], func(int $x): int { return $x * 2 })` |
|`filter(array, closure)` |Returns a new array with the elements where `closure` returns true.|`filter([1,2,3], func(int $x): bool { return $x > 1 })` |
|`sum(array)` |Numerical sum of the elements;preserves `decimal` , checks integer overflow and rejects mixing `float` with `decimal` ( `JOSS-ARITH-003` ).|`sum([10, 20, 30])` → 60 |

## Text and format

|Signature |Result and limits |Example |
|---|---|---|
|`print(valores...)` , `echo(valores...)` |They print each argument with a line break;return null.|`print("Hola")` |
|`printf(formato,valores...)` |Go format, no implicit jump;return null.|`printf("%s: %d\\n","Edad",20)` |

<!-- joss-run: ["null"] -->
```joss
echo null;
```
|`strlen(texto)` |Number of Unicode points;null gives 0. |`strlen("é")` → 1 |
|`str_contains(texto,parte)` |Bool;requires two strings.|`str_contains("casa","as")` |
|`str_starts_with(texto,prefijo)` |Prefix bool.|`str_starts_with("abc","a")` |
|`str_ends_with(texto,sufijo)` |Postfix bool.|`str_ends_with("abc","c")` |
|`str_replace(buscar,reemplazo,texto)` |Replaces all matches.|`str_replace("a","o","casa")` |
|`strtolower(texto)` |Unicode lowercase.|`strtolower("HOLA")` |
|`strtoupper(texto)` |Unicode uppercase.|`strtoupper("hola")` |
|`ucfirst(texto)` , `lcfirst(texto)` |Change Unicode first point to upper/lower case.|`ucfirst("hola")` |
|`ucwords(texto)` |Capitalization according to Go strings.Title;not linguistic analysis.|`ucwords("hola mundo")` |
|`trim(texto,[conjunto])` |Removes Unicode spaces or characters from the set at ends.|`trim(" hola ")` |
|`ltrim(texto,[conjunto])` , `rtrim(texto,[conjunto])` |Trim at one end;default ASCII spaces.|`ltrim(" hola")` |
|`substr(texto,inicio,[longitud])` |Unicode Points;negatives relative to the end;out gives "".|`substr("abc",-2)` → bc |
|`strpos(texto,parte)` |Position in Unicode points or false if missing.Zero is a valid match.|`strpos("abc","a")` → 0 |
|`implode(separador,array)` |Converts array items to text and joins them; requires a string and an array.|`implode("-",[1,2])` |
|`str_pad(texto,longitud,[relleno])` |Adds padding to the right by **bytes**, default space.Empty filling can cause panic;do not use.|`str_pad("7",3,"0")` → 700 |
|`str_repeat(texto,cantidad)` |Repeated text;Negative equals zero.|`str_repeat("a",3)` |
|`str_random([longitud])` |Non-cryptographic alphanumeric text, 16 by default; zero or negative returns empty text. Do not use for tokens or secrets.|`str_random(8)` |
|`html_escape(valor)` |Escapes &, <, > and quotes for HTML;null gives "".|`html_escape("<b>")` |
|`md5(texto)` , `sha1(texto)` , `sha256(texto)` |hexadecimal digest of bytes;no encryption or password hashing.|`sha256("dato")` |
|`base64_encode(texto)` |Base64 text, without cryptographic secret.|`base64_encode("a")` → YQ== |
|`base64_decode(texto)` |Byte string or false if invalid.|`base64_decode("YQ==")` |

For passwords use the Auth contract.For characters perceived as
compound emojis, see [COLECCIONES.md](COLECCIONES.md) text units.

## Numbers and time

|Signature |Result and limits |Example |
|---|---|---|
| `round(numero,[precision])` | Returns a float and rounds ties away from zero. Precision defaults to 0 and ranges from −308 to 308. | `round(1.25,1)` → 1.3 |
| `floor(numero)`, `ceil(numero)` | Return an int rounded down or up. Both accept int and float. An out-of-range result raises `JOSS-ARITH-001`. | `floor(1.9)` → 1 |
| `abs(numero)` | Returns the absolute value of an int or float. The minimum integer raises `JOSS-ARITH-001`. | `abs(-2)` |
| `min(valores...)`, `max(valores...)` | Accept multiple values or an array. With no arguments they return `null`. They preserve a single empty array and keep the first value on ties. | `max([1,3,2])` |
| `rand([min,max])` | Returns an integer in the inclusive range using operating system entropy. With fewer than two bounds it uses 0..2147483647. If max ≤ min it returns min. An unavailable entropy source raises an error. | `rand(1,6)` |
|`time()` |Unix seconds as integer.|`time()` |
|`microtime([comoFloat])` |With true, float in seconds;by default text "fraction seconds".|`microtime(true)` |
|`date([formato,timestamp])` |Text;default Ymd H:i:s and current time.Timestamp supports number, text, or host time.Time value.|`date("Y-m-d",0)` |
|`now([formato[, días]])` |Local date text; default format `Y-m-d H:i:s`. The `días` argument shifts the calendar date while preserving local wall time across daylight-saving transitions. Offsets and abbreviations come from TZif parsed in Joss on Linux/macOS; Windows reads the offset from the system clock and synthesizes `UTC±HH:MM` for token `T`.|`now("H:i:s", 2)` |
|`strtotime(texto,[base])` |Unix integer or null if the text is not recognized.Recognizes RFC3339 with an explicit zone; dates without a zone use the base's local time zone.Limited parser of dates and displacements.|`strtotime("+1 day",0)` |
|`sleep(segundos)` , `usleep(microsegundos)` | Pause the current task and return null. Both accept int and float. Windows rounds positive waits up to the next millisecond. Zero or negative durations check for cancellation without waiting. |`sleep(0.01)` |

The supported tokens for `date()` and relative expressions are implemented in
[date_utils.go](../../pkg/core/date_utils.go) ; the `now()` formatter and TZif
parser live in `std/date/` .Not all of PHP's date grammar is incorporated.The
local time zone depends on system configuration;avoid local date output in
tests that must be identical on every machine.

## Files, serialization and processes

|Signature |Result and errors |Example |
|---|---|---|
|`file_exists(ruta)` |Bool;includes directories;false on stat error.|`file_exists("datos.json")` |
|`is_dir(ruta)` , `is_file(ruta)` |Bool;is_file means existing and not directory.|`is_dir("storage")` |
|`file_get_contents(ruta)` |Reads a local file. Preserves NUL bytes and returns an empty string for an empty file or null on failure.|`file_get_contents("datos.json")` |
|`file_put_contents(ruta,texto)` |Overwrite/create file;true or false.Don't create parents.|`file_put_contents("nota.txt","Hola")` |
|`unlink(ruta)` , `file_delete(ruta)` |Delete empty file or directory;success bool.|`unlink("nota.txt")` |
|`mkdir(ruta)` |Create parent including directories;bool.|`mkdir("storage/informes")` |
|`json_encode(valor)` |JSON with indentation according to JsonEncode;"" on error.|`json_encode({"ok":true})` |
|`json_decode(texto)` |Native value or null on error (also JSON null).Numbers are decoded to float.|`json_decode("[1,2]")` |
|`json_verify(texto)` |JSON syntax bool, not business structure bool.|`json_verify("{}")` |
|`toon_encode(valor)` |Simplified textual format of records;non-binary and non-complete escape.|`toon_encode([{"a":"b"}])` |
|`toon_decode(texto)` |Array of records of the subset or null.Textual values.|Use compatible encoder output.|
|`toon_verify(texto)` |Limited header/structure checking;not cryptographic integrity.|Do not use to validate hostile data.|
|`hive_read_box(ruta)` |Array of entries or null;print error.Partial Hive format reader.|Requires compatible Hive file.|
|`run(ruta,args...)` |Run .py with python or .php with php;combined output.Requires ALLOW_SYSTEM_RUN=true and executable installed.Failed print and return output/"";He doesn't always throw.|`run("script.py","dato")` |

Paths are relative to the working directory.Operations do not have
file sandbox.The complete example is in [purchasing report](PROYECTO_CONSOLA.md) .

## Web context, testing and concurrency

|Signature |Contract and availability |
|---|---|
| `env(clave,[default])`, `config(clave,[default])` | Checks the process environment and then the configuration loaded at startup. Native execution returns text. |
|`view(nombre,[datos])` |Delegate View::render;project template context.|
|`json(datos,[status])` |Delegates Response::json and returns WebResponse;**it is not serialization to string**.|
|`response(cuerpo,[status,mime,headers])` |Delegates Response::raw.|
|`redirect(url,[status])` , `back()` |redirect WebResponse;back uses request context.|
|`request([clave,default])` |Without key you get Request::all;with key Request::input.|
|`session([clave])` |No session object key or null;with key Session::get.It does not incorporate a console session.|
|`__(clave)` |Translation using current locale and i18n manager.|
|`csrf_field()` |_token field HTML using session;without it empty token.|
|`async { instrucciones }` |Syntax that creates Future and executes a closure in fork/goroutine.|
|`await(future)` |Waits and returns result;propagates failure.|
|`make_chan([capacidad])` |Channel;capacity 0 synchronizes transmitter and receiver.|
|`send(channel,valor)` |Send;can block, closed channel causes failure.Also channel << value.|
|`recv(channel)` |Receive;blocks until data/close;exhausted closure produces null.|
|`close(channel)` |Close;closing twice or sending after fails.|
|`Ok(valor)` , `Err(error)` |Constructors of type `Result<T, E>` for explicit return of success or failure.|
|`test(nombre, closure)` , `it(nombre, closure)` |Registers and runs a test case in files `*_test.joss` ( `joss test` ).|
|`assert(cond,[msg])` , `assertTrue(...)` , `assertFalse(...)` , `assertEqual(a,b)` , `assertNotEqual(a,b)` , `assertNull(v)` , `assertNotNull(v)` , `assertThrows(closure)` |Built-in native assertions for automated testing with `joss test`.|

See [HTTP and native classes](MODULOS_NATIVOS.md) , [views](VISTAS.md) and
[CONCURRENCIA.md](CONCURRENCIA.md) concurrency for examples with the necessary context.

##

Utilities Executable Example

<!-- joss-run: ["Ana", "3", "a-b", "true", "Hola", "2"] -->
```joss
print(ucfirst(trim(" ana ")))
print(strlen("sol"))
print(implode("-", ["a", "b"]))
print(array_key_exists("id", {"id": null}))
print(base64_decode(base64_encode("Hola")))
print(floor(2.8))
```

## Differences between metadata and implementation

Some signatures remain incomplete. `json` declares a string but returns WebResponse.
`microtime` declares a float but returns a string without true. `base64_decode` can
return false and `array_merge` can also return a map. Do not attribute these
errors to the user or force incompatible annotations to satisfy the catalog.
The [audit report](DOCUMENTATION_AUDIT.md) records this debt.

Sources: [catalog](../../pkg/core/builtins.go) ,
[arrays and conversions](../../pkg/core/builtins_array.go) ,
[texts](../../pkg/core/builtins_string.go) , [I/O](../../pkg/core/builtins_io.go) ,
[time](../../pkg/core/builtins_date.go) , [async](../../pkg/core/builtins_async.go) .
