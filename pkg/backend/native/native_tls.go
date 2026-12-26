package native

// Only this fixed set of OpenSSL symbols is available to the Joss socket owner.
var tlsBoundSymbols = [...]struct {
	name    string
	offset  uint32
	attempt string
}{
	{"SSL_read", 32, "joss_tls_try_read"}, {"SSL_write", 40, "joss_tls_try_write"},
	{"SSL_shutdown", 48, ""}, {"SSL_free", 56, ""}, {"SSL_CTX_free", 64, ""},
	{"SSL_get_error", 72, "joss_tls_error"}, {"SSL_connect", 88, "joss_tls_try_connect"},
}

// args counts arguments after the library handle. A void operation reports
// whether it was resolved and invoked. Missing symbols always return zero.
var tlsPhysicalCalls = [...]struct {
	label, symbol string
	args          int
	result        string
}{
	{"joss_tls_method", "TLS_client_method", 0, "ptr"},
	{"joss_tls_context", "SSL_CTX_new", 1, "ptr"},
	{"joss_tls_trust", "SSL_CTX_set_default_verify_paths", 1, "int"},
	{"joss_tls_verify", "SSL_CTX_set_verify", 2, "void"},
	{"joss_tls_session", "SSL_new", 1, "ptr"},
	{"joss_tls_sni", "SSL_ctrl", 2, "int"},
	{"joss_tls_hostname", "SSL_set1_host", 2, "int"},
	{"joss_tls_fd", "SSL_set_fd", 2, "int"},
}

func tlsLibraryCandidates(target Target) []string {
	switch target.OS {
	case "windows":
		arch := "x64"
		if target.Arch == "arm64" {
			arch = "arm64"
		}
		return []string{"libssl-3-" + arch + ".dll", "libssl-3.dll", "libssl-4-" + arch + ".dll", "libssl-4.dll"}
	case "darwin":
		return []string{
			"/opt/homebrew/opt/openssl@3/lib/libssl.3.dylib",
			"/usr/local/opt/openssl@3/lib/libssl.3.dylib",
			"/opt/homebrew/opt/openssl@4/lib/libssl.4.dylib",
			"/usr/local/opt/openssl@4/lib/libssl.4.dylib",
			"/usr/lib/libssl.dylib",
		}
	default:
		return []string{"libssl.so.3", "libssl.so.4", "libssl.so.1.1", "libssl.so"}
	}
}
