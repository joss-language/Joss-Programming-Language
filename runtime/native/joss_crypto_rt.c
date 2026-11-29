//go:build ignore
#define JOSS_USE_RAW_POLICY_MACROS 1
#include "joss_rt.h"
#include "joss_crypto_primitives.inc"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#if defined(JOSS_HAS_RUST_RT)

static const char* crypto_cstr(const char* s) {
    if (!s) return "";
    size_t blen = 0;
    const uint8_t* bdata = joss_bytes_unwrap(s, &blen);
    if (bdata) return (const char*)bdata;
    uintptr_t u = (uintptr_t)s;
    int64_t v = (int64_t)u;
    if (joss_is_boxed_ptr(v) || u < JOSS_MIN_PTR_ADDR || (u >> JOSS_PTR_VA_BITS) != 0) {
        const char* r = joss_strval(v);
        return r ? r : "";
    }
    return s;
}

static void bytes_to_hex(const uint8_t* in, size_t len, char* out) {
    static const char hex[] = "0123456789abcdef";
    for (size_t i = 0; i < len; i++) {
        out[i * 2]     = hex[(in[i] >> 4) & 0x0F];
        out[i * 2 + 1] = hex[in[i] & 0x0F];
    }
    out[len * 2] = '\0';
}

extern void    joss_rs_sha256(const uint8_t* data, size_t len, uint8_t out[32]);
extern int64_t joss_rs_csprng_bytes(uint8_t* out, size_t len);
extern void    joss_rs_pbkdf2_sha256(const uint8_t* pass, size_t pass_len, const uint8_t* salt, size_t salt_len, uint32_t iterations, uint8_t out[32]);
extern int64_t joss_rs_password_verify_pbkdf2(const char* hash, const char* password);
extern ptrdiff_t joss_rs_jwt_sign(const char* payload, const char* secret, char* out_buf, size_t out_cap);
extern int64_t joss_rs_jwt_verify(const char* token, const char* secret);
extern int64_t joss_rs_totp_generate(const char* secret, int64_t unix_time, char* out7);
extern int64_t joss_rs_totp_verify(const char* secret, const char* code, int64_t unix_time);

const char* joss_sha256(const char* s) {
    size_t slen = 0;
    const uint8_t* ptr = joss_bytes_unwrap(s, &slen);
    if (!ptr) {
        s = crypto_cstr(s);
        ptr = (const uint8_t*)s;
        slen = strlen(s);
    }
    uint8_t digest[32];
    joss_rs_sha256(ptr, slen, digest);
    char* out = (char*)joss_req_alloc(65);
    if (!out) return "";
    bytes_to_hex(digest, 32, out);
    return out;
}

const char* joss_random_hex(int64_t num_bytes) {
    if (num_bytes <= 0) num_bytes = 16;
    if (num_bytes > 256) num_bytes = 256;
    uint8_t buf[256];
    if (!joss_rs_csprng_bytes(buf, (size_t)num_bytes)) {
        joss_panic("JOSS-CRYPTO-001: Rust CSPRNG failed");
    }
    char* out = (char*)joss_req_alloc((size_t)num_bytes * 2 + 1);
    if (!out) return "";
    bytes_to_hex(buf, (size_t)num_bytes, out);
    return out;
}

const char* joss_password_hash(const char* password) {
    password = crypto_cstr(password);
    const uint32_t iterations = 100000U;
    uint8_t salt[16];
    uint8_t dk[32];
    if (!joss_rs_csprng_bytes(salt, sizeof(salt))) {
        joss_panic("JOSS-CRYPTO-001: Rust CSPRNG salt generation failed");
    }
    joss_rs_pbkdf2_sha256((const uint8_t*)password, strlen(password), salt, sizeof(salt), iterations, dk);
    char salt_hex[33], dk_hex[65];
    bytes_to_hex(salt, sizeof(salt), salt_hex);
    bytes_to_hex(dk, sizeof(dk), dk_hex);
    char* out = (char*)joss_req_alloc(140);
    if (!out) return "";
    snprintf(out, 140, "$pbkdf2-sha256$%u$%s$%s", iterations, salt_hex, dk_hex);
    return out;
}

int64_t joss_password_verify(const char* hash, const char* password) {
    hash = crypto_cstr(hash);
    password = crypto_cstr(password);
    if (!hash[0]) return 0;
    if (hash[0] == '$' && hash[1] == '2' &&
        (hash[2] == 'a' || hash[2] == 'b' || hash[2] == 'y') &&
        hash[3] == '$') {
        return joss_prim_bcrypt_verify(hash, password);
    }
    return joss_rs_password_verify_pbkdf2(hash, password);
}

const char* joss_jwt_sign(const char* payload_json, const char* secret) {
    payload_json = crypto_cstr(payload_json);
    if (!payload_json[0]) payload_json = "{}";
    secret = crypto_cstr(secret);
    size_t cap = strlen(payload_json) * 2 + 256;
    char* out = (char*)joss_req_alloc(cap);
    if (!out) return "";
    if (joss_rs_jwt_sign(payload_json, secret, out, cap) < 0) return "";
    return out;
}

int64_t joss_jwt_verify(const char* token, const char* secret) {
    token = crypto_cstr(token);
    secret = crypto_cstr(secret);
    return joss_rs_jwt_verify(token, secret);
}

const char* joss_totp_generate(const char* base32_secret, int64_t unix_time) {
    base32_secret = crypto_cstr(base32_secret);
    char* out = (char*)joss_req_alloc(7);
    if (!out) return "000000";
    if (!joss_rs_totp_generate(base32_secret, unix_time, out)) return "000000";
    return out;
}

int64_t joss_totp_verify(const char* base32_secret, const char* code, int64_t unix_time) {
    base32_secret = crypto_cstr(base32_secret);
    code = crypto_cstr(code);
    return joss_rs_totp_verify(base32_secret, code, unix_time);
}

#else
/* All cryptographic primitives are provided by the Rust staticlib runtime (`runtime/rust/src/crypto.rs`, `jwt_totp.rs`). */
const char* joss_sha256(const char* s) { (void)s; return ""; }
const char* joss_random_hex(int64_t num_bytes) { (void)num_bytes; return ""; }
const char* joss_password_hash(const char* password) { (void)password; return ""; }
int64_t joss_password_verify(const char* hash, const char* password) { (void)hash; (void)password; return 0; }
const char* joss_jwt_sign(const char* payload_json, const char* secret) { (void)payload_json; (void)secret; return ""; }
int64_t joss_jwt_verify(const char* token, const char* secret) { (void)token; (void)secret; return 0; }
const char* joss_totp_generate(const char* base32_secret, int64_t unix_time) { (void)base32_secret; (void)unix_time; return "000000"; }
int64_t joss_totp_verify(const char* base32_secret, const char* code, int64_t unix_time) { (void)base32_secret; (void)code; (void)unix_time; return 0; }
#endif
