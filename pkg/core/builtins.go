package core

import (
	"sync"

	"github.com/jossecurity/joss/pkg/typesystem"
)

type builtinDomain uint8

const (
	builtinCollections builtinDomain = iota
	builtinAsync
	builtinDate
	builtinIO
	builtinSerialization
	builtinString
)

type builtinDefinition struct {
	name       string
	domain     builtinDomain
	returnType typesystem.Type
}

func builtinGroup(domain builtinDomain, returnKind typesystem.Kind, names ...string) []builtinDefinition {
	definitions := make([]builtinDefinition, 0, len(names))
	for _, name := range names {
		definitions = append(definitions, builtinDefinition{name: name, domain: domain, returnType: typesystem.Type{Kind: returnKind}})
	}
	return definitions
}

func joinBuiltinGroups(groups ...[]builtinDefinition) []builtinDefinition {
	var definitions []builtinDefinition
	for _, group := range groups {
		definitions = append(definitions, group...)
	}
	return definitions
}

// builtinDefinitions is the canonical global-function catalog. Each name is
// declared once together with the metadata needed by runtime dispatch and
// semantic analysis.
var builtinDefinitions = joinBuiltinGroups(
	builtinGroup(builtinCollections, typesystem.Bool,
		"isset", "empty", "boolval", "is_string", "is_numeric", "is_int", "is_integer", "is_float", "is_double", "is_decimal",
		"is_array", "is_map", "is_null", "in_array", "array_key_exists", "any", "all"),
	builtinGroup(builtinCollections, typesystem.Void, "map_delete"),
	builtinGroup(builtinCollections, typesystem.Int, "intval", "len", "count", "__joss_value_kind"),
	builtinGroup(builtinCollections, typesystem.Float, "floatval", "doubleval"),
	builtinGroup(builtinCollections, typesystem.Decimal, "decimal"),
	builtinGroup(builtinCollections, typesystem.String, "strval"),
	builtinGroup(builtinCollections, typesystem.Array,
		"keys", "array_keys", "values", "array_values", "merge", "array_merge", "array_slice",
		"array_unique", "array_reverse", "array_column", "array_fill", "map", "filter"),
	builtinGroup(builtinCollections, typesystem.Mixed,
		"end", "append", "array_push", "array_pop", "array_shift", "reduce", "find", "sum"),

	builtinGroup(builtinAsync, typesystem.Mixed, "async", "await", "make_chan", "close", "send", "recv"),
	builtinGroup(builtinAsync, typesystem.Void, "cancel", "check_cancellation"),

	builtinGroup(builtinDate, typesystem.Int, "time"),
	builtinGroup(builtinDate, typesystem.Int, "__joss_local_utc_offset"),
	builtinGroup(builtinDate, typesystem.Float, "microtime"),
	builtinGroup(builtinDate, typesystem.String, "date", "gmdate"),
	builtinGroup(builtinDate, typesystem.Mixed, "strtotime", "sleep", "usleep"),

	builtinGroup(builtinIO, typesystem.Void, "__joss_cron_invoke", "__joss_http_request_begin", "__joss_http_request_end", "__joss_http_serve_concurrent", "__joss_http_parse_multipart", "__joss_flash_put"),
	builtinGroup(builtinIO, typesystem.Bool, "file_exists", "is_dir", "is_file", "toon_verify", "__joss_arena_is_active", "__joss_zip_extract"),
	builtinGroup(builtinIO, typesystem.String, "env", "config", "view", "toon_encode", "__joss_http_dispatch", "__joss_http_append_header", "__joss_get_embedded_asset", "__joss_socket_peer_ip", "__joss_http_check_middleware", "__joss_session_last_error", "__joss_tcp_read", "__joss_tcp_read_line"),
	builtinGroup(builtinIO, typesystem.Map, "__joss_session_load", "__joss_jwt_parse_verified"),
	[]builtinDefinition{{name: "json", domain: builtinIO, returnType: typesystem.Type{Kind: typesystem.Class, Name: "WebResponse"}}},
	builtinGroup(builtinIO, typesystem.Array, "__joss_db_query", "__joss_db_get_table"),
	[]builtinDefinition{
		{name: "__joss_timezone_data", domain: builtinIO, returnType: typesystem.Type{Kind: typesystem.Array, Element: &typesystem.Type{Kind: typesystem.Int}}},
		{name: "__joss_file_get_bytes", domain: builtinIO, returnType: typesystem.Type{Kind: typesystem.Array, Element: &typesystem.Type{Kind: typesystem.Int}}},
	},
	builtinGroup(builtinIO, typesystem.Int, "__joss_db_execute", "__joss_rate_limit_check", "__joss_session_save", "__joss_session_destroy", "__joss_tcp_write", "__joss_tcp_close", "__joss_syscall", "__joss_socket_send_raw"),
	builtinGroup(builtinIO, typesystem.Bool, "__joss_db_set_table", "__joss_db_is_connected"),
	builtinGroup(builtinIO, typesystem.Mixed,
		"__joss_tcp_connect", "back", "response", "request", "session", "redirect", "file_get_contents", "file_put_contents", "unlink",
		"file_delete", "mkdir", "toon_decode", "hive_read_box", "run", "__joss_http_read_request", "__joss_http_inject_header"),
	[]builtinDefinition{{name: "__joss_socket_recv_bytes", domain: builtinIO, returnType: typesystem.Parse("array<int>")}},
	builtinGroup(builtinIO, typesystem.Int, "__joss_socket_send_bytes"),

	builtinGroup(builtinSerialization, typesystem.Bool, "json_verify"),
	builtinGroup(builtinSerialization, typesystem.String, "json_encode"),
	builtinGroup(builtinSerialization, typesystem.Mixed, "json_decode"),

	builtinGroup(builtinString, typesystem.Int, "strlen", "rand", "ord", "__joss_string_byte_at", "__joss_string_size", "__joss_view_load", "__joss_binary_length", "__joss_bit_and", "__joss_bit_or", "__joss_bit_xor"),
	[]builtinDefinition{{name: "strpos", domain: builtinString, returnType: typesystem.Parse("int|bool")}},
	builtinGroup(builtinString, typesystem.Float, "round", "abs"),
	builtinGroup(builtinString, typesystem.Int, "floor", "ceil"),
	builtinGroup(builtinString, typesystem.Bool, "password_verify", "jwt_verify", "totp_verify"),
	builtinGroup(builtinString, typesystem.String,
		"__joss_byte_string", "__joss_view_copy",
		"html_escape", "__", "csrf_field", "strtolower", "strtoupper",
		"trim", "ltrim", "rtrim", "substr", "md5", "sha1", "sha256", "base64_encode",
		"base64_decode", "ucfirst", "lcfirst", "ucwords", "str_pad", "rsa_sign_sha256", "sha256_base64", "sha1_base64",
		"password_hash", "jwt_sign", "totp_generate",
		"chr", "urlencode", "urldecode", "rawurlencode", "rawurldecode"),
	builtinGroup(builtinString, typesystem.Mixed, "print", "echo", "cout", "cerr", "printf", "min", "max"),
)

var (
	builtinNamesOnce sync.Once
	builtinNamesMap  map[string]builtinDefinition
)

func initBuiltinMap() {
	builtinNamesOnce.Do(func() {
		builtinNamesMap = make(map[string]builtinDefinition, len(builtinDefinitions))
		for _, definition := range builtinDefinitions {
			if _, duplicate := builtinNamesMap[definition.name]; duplicate {
				panic("duplicate builtin definition: " + definition.name)
			}
			builtinNamesMap[definition.name] = definition
		}
	})
}

func builtinDefinitionFor(name string) (builtinDefinition, bool) {
	initBuiltinMap()
	definition, exists := builtinNamesMap[name]
	return definition, exists
}

// IsBuiltin returns true if the function name is a core built-in function in Joss.
func IsBuiltin(name string) bool {
	_, exists := builtinDefinitionFor(name)
	return exists
}

// GetBuiltinFunctionNames returns a copy of all built-in function names.
func GetBuiltinFunctionNames() []string {
	result := make([]string, 0, len(builtinDefinitions))
	for _, definition := range builtinDefinitions {
		result = append(result, definition.name)
	}
	return result
}
