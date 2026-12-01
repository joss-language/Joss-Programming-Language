//go:build ignore
#if defined(__APPLE__) && !defined(_DARWIN_C_SOURCE)
#define _DARWIN_C_SOURCE
#elif defined(__unix__)
#ifndef _GNU_SOURCE
#define _GNU_SOURCE
#endif
#ifndef _POSIX_C_SOURCE
#define _POSIX_C_SOURCE 200809L
#endif
#endif

#define JOSS_RAW_POLICY_IMPLEMENTATION 1
#include "joss_rt.h"
#include "joss_crypto_primitives.inc"

#include <inttypes.h>
#include <setjmp.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#if defined(_WIN32)
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>
#include <malloc.h>
#elif defined(__unix__) || defined(__APPLE__)
#include <pthread.h>
#endif
#if defined(__GLIBC__)
#include <malloc.h>
#elif defined(__APPLE__)
#include <malloc/malloc.h>
#endif

#if defined(__GLIBC__) && (defined(__GNUC__) || defined(__clang__))
__attribute__((constructor))
static void joss_tune_os_allocator(void) {
    /* Prevent glibc per-thread malloc arena explosion in multi-threaded HTTP servers
     * (default is 8*ncpu arenas -> 64-128 MB RSS fragmentation in Docker/Linux). */
    if (!getenv("MALLOC_ARENA_MAX")) {
        (void)mallopt(M_ARENA_MAX, 2);
    }
    if (!getenv("MALLOC_TRIM_THRESHOLD_")) {
        (void)mallopt(M_TRIM_THRESHOLD, 128 * 1024);
    }
    if (!getenv("MALLOC_MMAP_THRESHOLD_")) {
        (void)mallopt(M_MMAP_THRESHOLD, 128 * 1024);
    }
}
#endif

static void joss_os_trim_heap(void) {
#if defined(__GLIBC__)
    (void)malloc_trim(0);
#elif defined(__APPLE__)
    malloc_zone_pressure_relief(NULL, 0);
#elif defined(_WIN32)
    (void)_heapmin();
    (void)HeapCompact(GetProcessHeap(), 0);
#endif
}

static inline void joss_atomic_update_bounds(_Atomic(uintptr_t)* min_p, _Atomic(uintptr_t)* max_p, uintptr_t addr) {
    uintptr_t cur_min = atomic_load_explicit(min_p, memory_order_relaxed);
    while (addr < cur_min &&
           !atomic_compare_exchange_weak_explicit(min_p, &cur_min, addr, memory_order_release, memory_order_relaxed)) {
    }
    uintptr_t cur_max = atomic_load_explicit(max_p, memory_order_relaxed);
    while (addr > cur_max &&
           !atomic_compare_exchange_weak_explicit(max_p, &cur_max, addr, memory_order_release, memory_order_relaxed)) {
    }
}

#if defined(_WIN32)
static SRWLOCK g_joss_global_locks[JOSS_LOCK_COUNT] = { {0} };
void joss_global_lock(uint32_t slot) {
    if (slot < JOSS_LOCK_COUNT) {
        AcquireSRWLockExclusive(&g_joss_global_locks[slot]);
    }
}
void joss_global_unlock(uint32_t slot) {
    if (slot < JOSS_LOCK_COUNT) {
        ReleaseSRWLockExclusive(&g_joss_global_locks[slot]);
    }
}
#elif defined(__unix__) || defined(__APPLE__)
static pthread_mutex_t g_joss_global_locks[JOSS_LOCK_COUNT] = {
    PTHREAD_MUTEX_INITIALIZER, PTHREAD_MUTEX_INITIALIZER, PTHREAD_MUTEX_INITIALIZER, PTHREAD_MUTEX_INITIALIZER,
    PTHREAD_MUTEX_INITIALIZER, PTHREAD_MUTEX_INITIALIZER, PTHREAD_MUTEX_INITIALIZER, PTHREAD_MUTEX_INITIALIZER,
    PTHREAD_MUTEX_INITIALIZER, PTHREAD_MUTEX_INITIALIZER, PTHREAD_MUTEX_INITIALIZER
};
void joss_global_lock(uint32_t slot) {
    if (slot < JOSS_LOCK_COUNT) {
        pthread_mutex_lock(&g_joss_global_locks[slot]);
    }
}
void joss_global_unlock(uint32_t slot) {
    if (slot < JOSS_LOCK_COUNT) {
        pthread_mutex_unlock(&g_joss_global_locks[slot]);
    }
}
#else
void joss_global_lock(uint32_t slot) { (void)slot; }
void joss_global_unlock(uint32_t slot) { (void)slot; }
#endif

/* =========================================================================
 * Native Stack Trace (Zero-Cost Thread-Local Call Frame Stack)
 * ========================================================================= */
#define JOSS_MAX_CALL_DEPTH 128

typedef struct {
    const char* func;
    const char* file;
    int64_t     line;
} JossStackFrame;

#if defined(__STDC_VERSION__) && __STDC_VERSION__ >= 201112L
static _Thread_local JossStackFrame g_joss_trace_frames[JOSS_MAX_CALL_DEPTH];
static _Thread_local int            g_joss_trace_depth = 0;
#else
static __thread JossStackFrame g_joss_trace_frames[JOSS_MAX_CALL_DEPTH];
static __thread int            g_joss_trace_depth = 0;
#endif

void joss_trace_push(const char* func, const char* file, int64_t line) {
    if (g_joss_trace_depth < JOSS_MAX_CALL_DEPTH) {
        JossStackFrame* f = &g_joss_trace_frames[g_joss_trace_depth];
        f->func = func ? func : "<anonymous>";
        f->file = file ? file : "<native>";
        f->line = line;
    }
    g_joss_trace_depth++;
}

void joss_trace_pop(void) {
    if (g_joss_trace_depth > 0) {
        g_joss_trace_depth--;
    }
}

void joss_trace_set_line(int64_t line) {
    if (g_joss_trace_depth > 0 && g_joss_trace_depth <= JOSS_MAX_CALL_DEPTH) {
        g_joss_trace_frames[g_joss_trace_depth - 1].line = line;
    }
}

int64_t joss_trace_depth(void) {
    return (int64_t)g_joss_trace_depth;
}

void joss_trace_reset(void) {
    g_joss_trace_depth = 0;
}

void joss_print_stack_trace(void) {
    if (g_joss_trace_depth <= 0) return;
    fprintf(stderr, "Stack trace:\n");
    int top = g_joss_trace_depth < JOSS_MAX_CALL_DEPTH ? g_joss_trace_depth : JOSS_MAX_CALL_DEPTH;
    for (int i = top - 1; i >= 0; i--) {
        const JossStackFrame* f = &g_joss_trace_frames[i];
        if (f->line > 0) {
            fprintf(stderr, "  at %s (%s:%lld)\n",
                    f->func ? f->func : "<anonymous>",
                    f->file ? f->file : "<native>",
                    (long long)f->line);
        } else {
            fprintf(stderr, "  at %s (%s)\n",
                    f->func ? f->func : "<anonymous>",
                    f->file ? f->file : "<native>");
        }
    }
    if (g_joss_trace_depth > JOSS_MAX_CALL_DEPTH) {
        fprintf(stderr, "  ... (%d more frames omitted)\n", g_joss_trace_depth - JOSS_MAX_CALL_DEPTH);
    }
}

/* =========================================================================
 * Panic & Error Handling
 * ========================================================================= */
static void joss_unwind_if_trying(const char* msg);

void joss_panic(const char* msg) {
    joss_unwind_if_trying(msg);
    fprintf(stderr, "Panic: %s\n", msg ? msg : "(null)");
    joss_print_stack_trace();
    exit(1);
}

/* =========================================================================
 * Tagged Dynamic Values (JossBoxedValue)
 * ========================================================================= */
static _Atomic(uintptr_t) g_joss_box_min = UINTPTR_MAX;
static _Atomic(uintptr_t) g_joss_box_max = 0;

bool joss_is_boxed_ptr(int64_t val) {
    uintptr_t u = (uintptr_t)(uint64_t)val;
    if (u < JOSS_MIN_PTR_ADDR || (u & 7U) != 0) {
        return false;
    }
    uintptr_t mn = atomic_load_explicit(&g_joss_box_min, memory_order_relaxed);
    uintptr_t mx = atomic_load_explicit(&g_joss_box_max, memory_order_relaxed);
    if (u < mn || u > mx) {
        return false;
    }
    const JossBoxedValue* b = (const JossBoxedValue*)u;
    return (b->header >> 32) == JOSS_BOX_MAGIC;
}

typedef enum {
    JOSS_GC_ARRAY   = 1,
    JOSS_GC_MAP     = 2,
    JOSS_GC_NOMINAL = 3,
    JOSS_GC_BOX     = 4,
    JOSS_GC_RAW     = 5,
    JOSS_GC_STRUCT  = 6
} JossGCKind;

static bool  joss_req_is_active(void);
static bool  joss_gc_should_manage(void);
static void* joss_gc_alloc(uint32_t kind, size_t size);

typedef int64_t (*JossRawAllocatePolicy)(int64_t, int64_t);
typedef int64_t (*JossRawResizePolicy)(int64_t, int64_t, int64_t);
typedef int64_t (*JossRawReallocatePolicy)(int64_t, int64_t);
typedef void (*JossRawReleasePolicy)(int64_t);
static JossRawAllocatePolicy g_joss_raw_allocate_policy = NULL;
static JossRawResizePolicy g_joss_raw_resize_policy = NULL;
static JossRawReallocatePolicy g_joss_raw_reallocate_policy = NULL;
static JossRawReleasePolicy g_joss_raw_release_policy = NULL;
static void* joss_raw_allocate(size_t size, bool zeroed);
static void joss_raw_release(void* ptr);

void joss_raw_memory_set_policy(JossRawAllocatePolicy allocate_policy,
                                JossRawResizePolicy resize_policy,
                                JossRawReallocatePolicy reallocate_policy,
                                JossRawReleasePolicy release_policy) {
    g_joss_raw_allocate_policy = allocate_policy;
    g_joss_raw_resize_policy = resize_policy;
    g_joss_raw_reallocate_policy = reallocate_policy;
    g_joss_raw_release_policy = release_policy;
}

void* joss_policy_malloc(size_t size) {
    return joss_raw_allocate(size, false);
}

void* joss_policy_calloc(size_t count, size_t size) {
    if (size != 0 && count > SIZE_MAX / size) return NULL;
    return joss_raw_allocate(count * size, true);
}

void* joss_policy_realloc(void* ptr, size_t size) {
    size_t actual = size ? size : 1U;
    if (g_joss_raw_reallocate_policy) {
        return (void*)(uintptr_t)g_joss_raw_reallocate_policy((int64_t)(uintptr_t)ptr, (int64_t)actual);
    }
    return realloc(ptr, actual);
}

void joss_policy_free(void* ptr) {
    joss_raw_release(ptr);
}

static void* joss_raw_allocate(size_t size, bool zeroed) {
    size_t actual = size ? size : 1U;
    if (g_joss_raw_allocate_policy) {
        return (void*)(uintptr_t)g_joss_raw_allocate_policy((int64_t)actual, zeroed ? 1 : 0);
    }
    return zeroed ? calloc(1, actual) : malloc(actual);
}

static void* joss_raw_resize(void* ptr, size_t old_size, size_t new_size) {
    size_t actual = new_size ? new_size : 1U;
    if (g_joss_raw_resize_policy) {
        return (void*)(uintptr_t)g_joss_raw_resize_policy(
            (int64_t)(uintptr_t)ptr, (int64_t)old_size, (int64_t)actual);
    }
    return realloc(ptr, actual);
}

static void joss_raw_release(void* ptr) {
    if (!ptr) return;
    if (g_joss_raw_release_policy) {
        g_joss_raw_release_policy((int64_t)(uintptr_t)ptr);
        return;
    }
    free(ptr);
}

static JossBoxCreatePolicy g_joss_box_create_policy = NULL;
static JossUnboxPolicy     g_joss_box_unbox_policy = NULL;
static JossValueKindPolicy g_joss_box_kind_policy = NULL;

void joss_box_set_policy(JossBoxCreatePolicy create_policy, JossUnboxPolicy unbox_policy, JossValueKindPolicy kind_policy) {
    g_joss_box_create_policy = create_policy;
    g_joss_box_unbox_policy = unbox_policy;
    g_joss_box_kind_policy = kind_policy;
}

JossBoxedValue* joss_box_value(uint64_t tag, uint64_t payload) {
    if (g_joss_box_create_policy) {
        return (JossBoxedValue*)(uintptr_t)g_joss_box_create_policy((int64_t)tag, (int64_t)payload);
    }
    JossBoxedValue* box;
    if (__builtin_expect(joss_req_is_active(), 0)) {
        box = (JossBoxedValue*)joss_req_alloc(sizeof(JossBoxedValue));
    } else if (joss_gc_should_manage()) {
        box = (JossBoxedValue*)joss_gc_alloc(JOSS_GC_BOX, sizeof(JossBoxedValue));
    } else {
        box = (JossBoxedValue*)joss_raw_allocate(sizeof(JossBoxedValue), true);
    }
    if (!box) {
        joss_panic("out of memory boxing value");
    }
    box->header = (JOSS_BOX_MAGIC << 32) | (tag & 0xFFFFFFFFULL);
    box->payload = payload;
    joss_atomic_update_bounds(&g_joss_box_min, &g_joss_box_max, (uintptr_t)box);
    return box;
}

int64_t joss_unbox_value(int64_t val) {
    if (g_joss_box_unbox_policy) {
        return g_joss_box_unbox_policy(val);
    }
    if (!joss_is_boxed_ptr(val)) {
        return val;
    }
    const JossBoxedValue* b = (const JossBoxedValue*)(uintptr_t)(uint64_t)val;
    return (int64_t)b->payload;
}

JossBoxedValue* joss_box_i64(int64_t v) {
    if (joss_is_boxed_ptr(v)) {
        return (JossBoxedValue*)(uintptr_t)(uint64_t)v;
    }
    return joss_box_value(JOSS_TAG_INT, (uint64_t)v);
}

JossBoxedValue* joss_box_f64(double v) {
    uint64_t bits = 0;
    memcpy(&bits, &v, sizeof(bits));
    return joss_box_value(JOSS_TAG_FLOAT, bits);
}

JossBoxedValue* joss_box_bool(bool v) {
    return joss_box_value(JOSS_TAG_BOOL, v ? 1ULL : 0ULL);
}

int64_t joss_value_kind(int64_t value) {
    if (g_joss_box_kind_policy) {
        return g_joss_box_kind_policy(value);
    }
    if (value == 0) return 0; /* null */
    if (joss_is_arr_ptr(value)) return 6;
    if (joss_is_map_ptr(value)) return 7;
    if (joss_is_boxed_ptr(value)) {
        const JossBoxedValue* box = (const JossBoxedValue*)(uintptr_t)(uint64_t)value;
        switch ((uint32_t)(box->header & 0xFFFFFFFFULL)) {
            case JOSS_TAG_NULL: return 0;
            case JOSS_TAG_INT: return 1;
            case JOSS_TAG_FLOAT: return 2;
            case JOSS_TAG_BOOL: return 3;
            case JOSS_TAG_STRING:
            case JOSS_TAG_BYTES: return 4;
            default: return 8;
        }
    }
    uint64_t raw = (uint64_t)value;
    if (raw >= JOSS_MIN_PTR_ADDR && (raw >> JOSS_PTR_VA_BITS) == 0) return 4;
    return 1;
}

JossBoxedValue* joss_box_str(const char* s) {
    return joss_box_value(JOSS_TAG_STRING, (uint64_t)(uintptr_t)(s ? s : ""));
}

void* joss_bytes_new(const void* data, size_t len) {
    JossBytesBuf* buf = (JossBytesBuf*)joss_req_alloc(sizeof(JossBytesBuf) + len + 1);
    if (!buf) return NULL;
    buf->len = (uint64_t)len;
    if (data && len > 0) memcpy(buf->data, data, len);
    buf->data[len] = '\0';
    return (void*)(uintptr_t)joss_box_value(JOSS_TAG_BYTES, (uint64_t)(uintptr_t)buf);
}

const uint8_t* joss_bytes_unwrap(const void* val, size_t* out_len) {
    if (!val) return NULL;
    int64_t v = (int64_t)(uintptr_t)val;
    if (!joss_is_boxed_ptr(v)) return NULL;
    const JossBoxedValue* box = (const JossBoxedValue*)(uintptr_t)(uint64_t)v;
    if ((uint32_t)(box->header & 0xFFFFFFFFULL) != JOSS_TAG_BYTES) return NULL;
    const JossBytesBuf* buf = (const JossBytesBuf*)(uintptr_t)box->payload;
    if (!buf) return NULL;
    if (out_len) *out_len = (size_t)buf->len;
    return buf->data;
}

void* joss_closure_alloc(void* fn_ptr, void* env_map) {
    fn_ptr = (void*)(uintptr_t)joss_unbox_value((int64_t)(uintptr_t)fn_ptr);
    env_map = (void*)(uintptr_t)joss_unbox_value((int64_t)(uintptr_t)env_map);
    JossClosureBox* box = (JossClosureBox*)joss_req_alloc_zeroed(sizeof(JossClosureBox));
    if (!box) {
        joss_panic("out of memory allocating closure box");
    }
    box->header = (JOSS_BOX_MAGIC << 32) | (uint64_t)JOSS_TAG_CLOSURE;
    box->fn_ptr = fn_ptr;
    box->env_map = env_map;
    joss_atomic_update_bounds(&g_joss_box_min, &g_joss_box_max, (uintptr_t)box);
    if (fn_ptr && env_map) {
        joss_closure_env_set(fn_ptr, env_map);
    }
    return box;
}

void* joss_closure_prepare_call(void* callee) {
    uintptr_t u = (uintptr_t)callee;
    if ((uint64_t)u >= JOSS_MIN_PTR_ADDR && ((uint64_t)u >> JOSS_PTR_VA_BITS) == 0 && (u & 7U) == 0) {
        uint64_t header = 0;
        memcpy(&header, (const void*)u, sizeof(header));
        if ((header >> 32) == JOSS_BOX_MAGIC) {
            uint32_t tag = (uint32_t)(header & 0xFFFFFFFFULL);
            if (tag == JOSS_TAG_CLOSURE) {
                const JossClosureBox* box = (const JossClosureBox*)u;
                if (box->fn_ptr && box->env_map) {
                    joss_closure_env_set(box->fn_ptr, box->env_map);
                }
                return box->fn_ptr;
            }
            void* inner = (void*)(uintptr_t)joss_unbox_value((int64_t)u);
            if (inner && inner != callee) {
                return joss_closure_prepare_call(inner);
            }
            return inner;
        }
    }
    return (void*)(uintptr_t)joss_unbox_value((int64_t)u);
}

bool joss_is_not_null(int64_t v) {
    if (v == 0) {
        return false;
    }
    if (joss_is_boxed_ptr(v)) {
        const JossBoxedValue* box = (const JossBoxedValue*)(uintptr_t)(uint64_t)v;
        uint32_t tag = (uint32_t)(box->header & 0xFFFFFFFFULL);
        if (tag == JOSS_TAG_NULL) {
            return false;
        }
    }
    return true;
}

static bool joss_req_is_active(void);

static inline char* joss_tls_str_alloc(size_t n) {
    /* Allocation ownership belongs to the active Pure-Joss arena or Mini-GC.
     * joss_req_alloc retains only a bootstrap malloc fallback for the standalone
     * C ABI harness, before any Joss policy can be registered. */
    return (char*)joss_req_alloc(n ? n : 1);
}

const char* joss_i64_to_str(int64_t v) {
    char tmp[32];
    int neg = 0;
    uint64_t uv;
    if (v < 0) {
        neg = 1;
        uv = (uint64_t)(-(v + 1)) + 1ULL;
    } else {
        uv = (uint64_t)v;
    }
    int pos = 31;
    tmp[pos] = '\0';
    do {
        tmp[--pos] = (char)('0' + (uv % 10ULL));
        uv /= 10ULL;
    } while (uv > 0ULL);
    if (neg) tmp[--pos] = '-';
    size_t len = (size_t)(32 - pos);
    char* out = joss_tls_str_alloc(len);
    if (!out) return "0";
    memcpy(out, tmp + pos, len);
    return out;
}

const char* joss_f64_to_string(double d) {
    char* out = joss_tls_str_alloc(64);
    if (!out) return "0";
    snprintf(out, 64, "%.15g", d);
    if (strcmp(out, "-0") == 0) {
        out[0] = '0';
        out[1] = '\0';
    }
    return out;
}

/* =========================================================================
 * Arena Allocator + Per-Request Heap Tracker
 * ========================================================================= */
typedef int64_t (*JossArenaCreatePolicy)(int64_t);
typedef int64_t (*JossArenaAllocPolicy)(int64_t, int64_t);
typedef int64_t (*JossArenaResetPolicy)(int64_t);
typedef int64_t (*JossArenaUsedPolicy)(int64_t);
typedef void (*JossArenaDestroyPolicy)(int64_t);

static JossArenaCreatePolicy  g_joss_arena_create_policy = NULL;
static JossArenaAllocPolicy   g_joss_arena_alloc_policy = NULL;
static JossArenaResetPolicy   g_joss_arena_reset_policy = NULL;
static JossArenaUsedPolicy    g_joss_arena_used_policy = NULL;
static JossArenaDestroyPolicy g_joss_arena_destroy_policy = NULL;
typedef int64_t (*JossOwnedScopeCreatePolicy)(int64_t, int64_t);
typedef void (*JossOwnedScopeDestroyPolicy)(int64_t);
static JossOwnedScopeCreatePolicy g_joss_owned_scope_create_policy = NULL;
static JossOwnedScopeDestroyPolicy g_joss_owned_scope_destroy_policy = NULL;

void joss_arena_set_policy(JossArenaCreatePolicy create_policy,
                           JossArenaAllocPolicy alloc_policy,
                           JossArenaResetPolicy reset_policy,
                           JossArenaUsedPolicy used_policy,
                           JossArenaDestroyPolicy destroy_policy) {
    g_joss_arena_create_policy = create_policy;
    g_joss_arena_alloc_policy = alloc_policy;
    g_joss_arena_reset_policy = reset_policy;
    g_joss_arena_used_policy = used_policy;
    g_joss_arena_destroy_policy = destroy_policy;
}

void joss_owned_scope_set_policy(JossOwnedScopeCreatePolicy create_policy,
                                 JossOwnedScopeDestroyPolicy destroy_policy) {
    g_joss_owned_scope_create_policy = create_policy;
    g_joss_owned_scope_destroy_policy = destroy_policy;
}

JossArena* joss_arena_create(size_t initial_cap) {
    if (g_joss_arena_create_policy) {
        return (JossArena*)(uintptr_t)g_joss_arena_create_policy((int64_t)initial_cap);
    }
    joss_panic("arena requires the Pure Joss policy");
    return NULL;
}

void* joss_arena_alloc(JossArena* arena, size_t size) {
    if (g_joss_arena_alloc_policy) {
        return (void*)(uintptr_t)g_joss_arena_alloc_policy((int64_t)(uintptr_t)arena, (int64_t)size);
    }
    (void)arena;
    (void)size;
    joss_panic("arena allocation requires the Pure Joss policy");
    return NULL;
}

void joss_arena_reset(JossArena* arena) {
    if (g_joss_arena_reset_policy) {
        (void)g_joss_arena_reset_policy((int64_t)(uintptr_t)arena);
        return;
    }
    if (arena) joss_panic("arena reset requires the Pure Joss policy");
}

void joss_arena_destroy(JossArena* arena) {
    if (g_joss_arena_destroy_policy) {
        g_joss_arena_destroy_policy((int64_t)(uintptr_t)arena);
        return;
    }
    if (arena) joss_panic("arena destroy requires the Pure Joss policy");
}

size_t joss_arena_bytes_used(const JossArena* arena) {
    if (!arena) return 0;
    if (g_joss_arena_used_policy) {
        int64_t used = g_joss_arena_used_policy((int64_t)(uintptr_t)arena);
        return used > 0 ? (size_t)used : 0;
    }
    return 0;
}

#if defined(__STDC_VERSION__) && __STDC_VERSION__ >= 201112L
static _Thread_local JossArena* tls_req_arena = NULL;
static _Thread_local bool       tls_req_active = false;
#else
static __thread JossArena* tls_req_arena = NULL;
static __thread bool       tls_req_active = false;
#endif

static bool joss_req_is_active(void) {
    return tls_req_active && tls_req_arena != NULL;
}

bool joss_req_arena_is_active(void) {
    return joss_req_is_active();
}

bool joss_req_arena_pause(void) {
    bool prev = tls_req_active;
    tls_req_active = false;
    return prev;
}

void joss_req_arena_resume(bool prev_active) {
    tls_req_active = prev_active;
}

struct JossOwnedScope {
    JossArena* arena;
    JossArena* prev_arena;
    bool       prev_active;
};

JossOwnedScope* joss_owned_scope_begin(void) {
    JossOwnedScope* sc;
    if (g_joss_owned_scope_create_policy) {
        sc = (JossOwnedScope*)(uintptr_t)g_joss_owned_scope_create_policy(
            (int64_t)(uintptr_t)tls_req_arena, tls_req_active ? 1 : 0);
    } else {
        sc = (JossOwnedScope*)joss_raw_allocate(sizeof(JossOwnedScope), true);
        if (sc) {
            sc->arena = joss_arena_create(256);
            sc->prev_arena = tls_req_arena;
            sc->prev_active = tls_req_active;
        }
    }
    if (!sc || !sc->arena) joss_panic("out of memory creating owned scope");
    tls_req_arena = sc->arena;
    tls_req_active = true;
    return sc;
}

void joss_owned_scope_end(JossOwnedScope* scope) {
    if (!scope) return;
    tls_req_arena = scope->prev_arena;
    tls_req_active = scope->prev_active;
}

void joss_owned_scope_destroy(JossOwnedScope* scope) {
    if (!scope) return;
    if (g_joss_owned_scope_destroy_policy) {
        g_joss_owned_scope_destroy_policy((int64_t)(uintptr_t)scope);
        return;
    }
    if (scope->arena) {
        joss_arena_destroy(scope->arena);
        scope->arena = NULL;
    }
    joss_raw_release(scope);
}

void joss_req_arena_begin(void) {
    if (!tls_req_arena) {
        tls_req_arena = joss_arena_create(65536);
    }
    tls_req_active = true;
}

typedef void (*JossMemoryWatchdogPolicy)(void);
static JossMemoryWatchdogPolicy g_joss_memory_watchdog_policy = NULL;

void joss_memory_set_watchdog_policy(JossMemoryWatchdogPolicy policy) {
    g_joss_memory_watchdog_policy = policy;
}

static _Thread_local const char* tls_byte_at_str = NULL;
static _Thread_local size_t      tls_byte_at_len = 0;

void joss_req_arena_reset(void) {
    tls_byte_at_str = NULL;
    tls_byte_at_len = 0;
    bool shrunk = false;
    if (tls_req_arena) {
        if (joss_arena_bytes_used(tls_req_arena) > 262144U) {
            shrunk = true;
        }
        joss_arena_reset(tls_req_arena);
    }
    tls_req_active = false;
    static _Thread_local uint32_t tls_reset_count = 0;
    if (shrunk || (++tls_reset_count & 255U) == 0U) {
        joss_os_trim_heap();
    }
    if (g_joss_memory_watchdog_policy) g_joss_memory_watchdog_policy();
}

void joss_req_arena_release(void) {
    tls_byte_at_str = NULL;
    tls_byte_at_len = 0;
    if (tls_req_arena) {
        joss_arena_destroy(tls_req_arena);
        tls_req_arena = NULL;
    }
    tls_req_active = false;
    if (g_joss_memory_watchdog_policy) g_joss_memory_watchdog_policy();
}

size_t joss_req_arena_bytes_used(void) {
    if (!tls_req_arena) return 0;
    return joss_arena_bytes_used(tls_req_arena);
}

void* joss_req_alloc(size_t size) {
    if (tls_req_active && tls_req_arena) {
        return joss_arena_alloc(tls_req_arena, size);
    }
    if (joss_gc_should_manage()) {
        return joss_gc_alloc(JOSS_GC_RAW, size ? size : 1);
    }
    return joss_raw_allocate(size, false);
}

void* joss_req_alloc_zeroed(size_t size) {
    size_t sz = size ? size : 1;
    if (tls_req_active && tls_req_arena) {
        void* p = joss_arena_alloc(tls_req_arena, sz);
        if (p) memset(p, 0, sz);
        return p;
    }
    if (joss_gc_should_manage()) {
        return joss_gc_alloc(JOSS_GC_STRUCT, sz);
    }
    return joss_raw_allocate(sz, true);
}

static const char* unbox_cstr_rt(const char* s);

char* joss_req_strdup(const char* s) {
    s = unbox_cstr_rt(s);
    if (!s) s = "";
    size_t n = strlen(s);
    char* out = (char*)joss_req_alloc(n + 1);
    if (!out) joss_panic("out of memory duplicating string");
    memcpy(out, s, n + 1);
    return out;
}

/* =========================================================================
 * Bounds-Checked ByteBuffer & StringBuilder
 * ========================================================================= */
typedef int64_t (*JossBufferCreatePolicy)(int64_t);
typedef int64_t (*JossBufferGrowPolicy)(int64_t, int64_t);
typedef void (*JossBufferDestroyPolicy)(int64_t);
static JossBufferCreatePolicy g_joss_buffer_create_policy = NULL;
static JossBufferGrowPolicy g_joss_buffer_grow_policy = NULL;
static JossBufferDestroyPolicy g_joss_buffer_destroy_policy = NULL;

void joss_buffer_set_policy(JossBufferCreatePolicy create_policy,
                            JossBufferGrowPolicy grow_policy,
                            JossBufferDestroyPolicy destroy_policy) {
    g_joss_buffer_create_policy = create_policy;
    g_joss_buffer_grow_policy = grow_policy;
    g_joss_buffer_destroy_policy = destroy_policy;
}

JossByteBuffer* joss_buf_new(int64_t initial_cap) {
    if (initial_cap < 16) {
        initial_cap = 16;
    }
    if (g_joss_buffer_create_policy) {
        JossByteBuffer* buf = (JossByteBuffer*)(uintptr_t)g_joss_buffer_create_policy(initial_cap);
        if (!buf) joss_panic("out of memory creating Joss-owned ByteBuffer");
        return buf;
    }
    JossByteBuffer* buf = (JossByteBuffer*)joss_raw_allocate(sizeof(JossByteBuffer), true);
    if (!buf) {
        joss_panic("out of memory creating ByteBuffer");
    }
    buf->data = (uint8_t*)joss_raw_allocate((size_t)initial_cap, true);
    if (!buf->data) {
        joss_raw_release(buf);
        joss_panic("out of memory allocating ByteBuffer data");
    }
    buf->cap = initial_cap;
    buf->len = 0;
    return buf;
}

void joss_buf_free(JossByteBuffer* buf) {
    if (!buf) {
        return;
    }
    if (g_joss_buffer_destroy_policy) {
        g_joss_buffer_destroy_policy((int64_t)(uintptr_t)buf);
        return;
    }
    joss_raw_release(buf->data);
    buf->data = NULL;
    buf->len = 0;
    buf->cap = 0;
    joss_raw_release(buf);
}

int64_t joss_buf_len(const JossByteBuffer* buf) {
    return buf ? buf->len : 0;
}

uint8_t joss_buf_get(const JossByteBuffer* buf, int64_t idx) {
    if (!buf || idx < 0 || idx >= buf->len) {
        joss_panic("ByteBuffer index out of bounds");
    }
    return buf->data[idx];
}

void joss_buf_set(JossByteBuffer* buf, int64_t idx, uint8_t val) {
    if (!buf || idx < 0 || idx >= buf->len) {
        joss_panic("ByteBuffer index out of bounds");
    }
    buf->data[idx] = val;
}

static void joss_buf_ensure(JossByteBuffer* buf, int64_t extra) {
    if (!buf) {
        joss_panic("null ByteBuffer");
    }
    if (extra <= 0) {
        return;
    }
    if (buf->len + extra <= buf->cap) {
        return;
    }
    int64_t new_cap = buf->cap > 0 ? buf->cap * 2 : 16;
    while (new_cap < buf->len + extra) {
        new_cap *= 2;
    }
    if (g_joss_buffer_grow_policy) {
        if (!g_joss_buffer_grow_policy((int64_t)(uintptr_t)buf, new_cap)) {
            joss_panic("out of memory growing Joss-owned ByteBuffer");
        }
        return;
    }
    uint8_t* next = (uint8_t*)joss_raw_resize(buf->data, (size_t)buf->cap, (size_t)new_cap);
    if (!next) {
        joss_panic("out of memory growing ByteBuffer");
    }
    buf->data = next;
    buf->cap = new_cap;
}

void joss_buf_append_byte(JossByteBuffer* buf, uint8_t val) {
    joss_buf_ensure(buf, 1);
    buf->data[buf->len++] = val;
}

void joss_buf_append_bytes(JossByteBuffer* buf, const uint8_t* data, int64_t len) {
    if (len <= 0 || !data) {
        return;
    }
    joss_buf_ensure(buf, len);
    memcpy(buf->data + buf->len, data, (size_t)len);
    buf->len += len;
}

static const char* unbox_cstr_rt(const char* s);

void joss_buf_append_cstr(JossByteBuffer* buf, const char* s) {
    s = unbox_cstr_rt(s);
    if (!s) return;
    joss_buf_append_bytes(buf, (const uint8_t*)s, (int64_t)strlen(s));
}

char* joss_buf_to_cstr(const JossByteBuffer* buf) {
    int64_t n = buf ? buf->len : 0;
    char* out = (char*)joss_raw_allocate((size_t)n + 1, false);
    if (!out) {
        joss_panic("out of memory converting ByteBuffer to string");
    }
    if (n > 0 && buf && buf->data) {
        memcpy(out, buf->data, (size_t)n);
    }
    out[n] = '\0';
    return out;
}

JossByteSlice joss_buf_as_slice(const JossByteBuffer* buf) {
    JossByteSlice s;
    s.data = buf ? buf->data : NULL;
    s.len = buf ? buf->len : 0;
    return s;
}

JossStringBuilder* joss_sb_new(void) {
    return joss_buf_new(64);
}

void joss_sb_append(JossStringBuilder* sb, const char* s) {
    size_t blen = 0;
    const uint8_t* bdata = joss_bytes_unwrap(s, &blen);
    if (bdata) {
        if (blen > 0) joss_buf_append_bytes(sb, bdata, (int64_t)blen);
        return;
    }
    s = unbox_cstr_rt(s);
    if (!s) {
        return;
    }
    joss_buf_append_bytes(sb, (const uint8_t*)s, (int64_t)strlen(s));
}

void joss_sb_append_i64(JossStringBuilder* sb, int64_t v) {
    char tmp[32];
    int n = snprintf(tmp, sizeof(tmp), "%" PRId64, v);
    if (n > 0) {
        joss_buf_append_bytes(sb, (const uint8_t*)tmp, (int64_t)n);
    }
}

char* joss_sb_to_string(const JossStringBuilder* sb) {
    return joss_buf_to_cstr(sb);
}

char* joss_sb_to_req_string(const JossStringBuilder* sb) {
    int64_t n = sb ? sb->len : 0;
    char* out = (char*)joss_req_alloc((size_t)n + 1);
    if (!out) {
        joss_panic("out of memory converting StringBuilder to request string");
    }
    if (n > 0 && sb && sb->data) {
        memcpy(out, sb->data, (size_t)n);
    }
    out[n] = '\0';
    return out;
}

void joss_sb_free(JossStringBuilder* sb) {
    joss_buf_free(sb);
}

/* =========================================================================
 * Core Printing & Strings
 * ========================================================================= */
void joss_print_i64(int64_t v) {
    printf("%" PRId64 "\n", v);
    fflush(stdout);
}

void joss_print_f64(double v) {
    printf("%g\n", v);
    fflush(stdout);
}

void joss_print_bool(bool v) {
    printf("%s\n", v ? "true" : "false");
    fflush(stdout);
}

const char* joss_strval(int64_t v) {
    if (joss_is_arr_ptr(v)) return "[Array]";
    if (joss_is_map_ptr(v)) return "[Map]";
    if (joss_is_boxed_ptr(v)) {
        const JossBoxedValue* box = (const JossBoxedValue*)(uintptr_t)(uint64_t)v;
        uint32_t tag = (uint32_t)(box->header & 0xFFFFFFFFULL);
        if (tag == JOSS_TAG_BYTES) {
            return (const char*)(uintptr_t)v;
        }
        if (tag == JOSS_TAG_STRING) {
            uint64_t p = box->payload;
            if (p < 0x10000ULL || (int64_t)p < 0) return "";
            return (const char*)(uintptr_t)p;
        }
        if (tag == JOSS_TAG_BOOL) return box->payload ? "true" : "false";
        if (tag == JOSS_TAG_NULL) return "";
        if (tag == JOSS_TAG_INT) {
            return joss_i64_to_str((int64_t)box->payload);
        }
        if (tag == JOSS_TAG_FLOAT) {
            double d = 0.0;
            memcpy(&d, &box->payload, sizeof(d));
            return joss_f64_to_string(d);
        }
        if (tag == JOSS_TAG_CLOSURE) {
            return "[Closure]";
        }
    }
    uint64_t u = (uint64_t)v;
    if (u >= JOSS_MIN_PTR_ADDR && (u >> JOSS_PTR_VA_BITS) == 0) {
        return (const char*)(uintptr_t)u;
    }
    return joss_i64_to_str(v);
}

const char* joss_to_string(int64_t v) {
    return joss_strval(v);
}

static const char* unbox_cstr_rt(const char* s) {
    if (!s) return NULL;
    size_t blen = 0;
    const uint8_t* bdata = joss_bytes_unwrap(s, &blen);
    if (bdata) return (const char*)bdata;
    uintptr_t u = (uintptr_t)s;
    int64_t v = (int64_t)u;
    if (joss_is_boxed_ptr(v)) {
        return joss_strval(v);
    }
    if (u < 0x10000ULL || (u >> JOSS_PTR_VA_BITS) != 0) {
        return joss_strval(v);
    }
    return s;
}

static void joss_ensure_utf8_console(void) {
#if defined(_WIN32)
    static volatile LONG g_utf8_inited = 0;
    if (InterlockedCompareExchange(&g_utf8_inited, 1, 0) == 0) {
        SetConsoleOutputCP(CP_UTF8);
        SetConsoleCP(CP_UTF8);
        HANDLE hOut = GetStdHandle(STD_OUTPUT_HANDLE);
        if (hOut != INVALID_HANDLE_VALUE && hOut != NULL) {
            DWORD mode = 0;
            if (GetConsoleMode(hOut, &mode)) {
                SetConsoleMode(hOut, mode | 0x0004);
            }
        }
    }
#endif
}

#if defined(_WIN32) && (defined(__GNUC__) || defined(__clang__))
__attribute__((constructor))
static void joss_win32_utf8_ctor(void) {
    joss_ensure_utf8_console();
}
#endif

void joss_print_string(const char* s) {
    joss_ensure_utf8_console();
    s = unbox_cstr_rt(s);
    if (!s) return;
    printf("%s\n", s);
    fflush(stdout);
}

void joss_print_mixed(int64_t val) {
    if (joss_is_boxed_ptr(val)) {
        const JossBoxedValue* box = (const JossBoxedValue*)(uintptr_t)(uint64_t)val;
        uint32_t tag = (uint32_t)(box->header & 0xFFFFFFFFULL);
        switch (tag) {
            case JOSS_TAG_NULL:
                return;
            case JOSS_TAG_INT:
                joss_print_i64((int64_t)box->payload);
                return;
            case JOSS_TAG_FLOAT: {
                double d = 0.0;
                memcpy(&d, &box->payload, sizeof(d));
                joss_print_f64(d);
                return;
            }
            case JOSS_TAG_BOOL:
                joss_print_bool(box->payload != 0);
                return;
            case JOSS_TAG_STRING:
                joss_print_string((const char*)(uintptr_t)box->payload);
                return;
            case JOSS_TAG_BYTES:
                joss_print_string((const char*)(uintptr_t)val);
                return;
            default:
                joss_print_i64((int64_t)box->payload);
                return;
        }
    }
    uint64_t u = (uint64_t)val;
    if (u == 0 || u < JOSS_MIN_PTR_ADDR || (u >> JOSS_PTR_VA_BITS) != 0) {
        joss_print_i64(val);
        return;
    }
    joss_print_string((const char*)(uintptr_t)u);
}

char* joss_str_concat(const char* a, const char* b) {
    size_t bla = 0, blb = 0;
    const uint8_t* bda = joss_bytes_unwrap(a, &bla);
    const uint8_t* bdb = joss_bytes_unwrap(b, &blb);
    if (bda || bdb) {
        if (!bda) {
            a = unbox_cstr_rt(a);
            bda = (const uint8_t*)a;
            bla = a ? strlen(a) : 0;
        }
        if (!bdb) {
            b = unbox_cstr_rt(b);
            bdb = (const uint8_t*)b;
            blb = b ? strlen(b) : 0;
        }
        char* tmp = (char*)joss_raw_allocate(bla + blb + 1, false);
        if (!tmp) joss_panic("out of memory in binary string concat");
        if (bla > 0 && bda) memcpy(tmp, bda, bla);
        if (blb > 0 && bdb) memcpy(tmp + bla, bdb, blb);
        tmp[bla + blb] = '\0';
        void* boxed = joss_bytes_new(tmp, bla + blb);
        joss_raw_release(tmp);
        return (char*)boxed;
    }
    a = unbox_cstr_rt(a);
    b = unbox_cstr_rt(b);
    size_t la = a ? strlen(a) : 0;
    size_t lb = b ? strlen(b) : 0;
    char* out = (char*)joss_req_alloc(la + lb + 1);
    if (!out) {
        joss_panic("out of memory in string concat");
    }
    if (la > 0) memcpy(out, a, la);
    if (lb > 0) memcpy(out + la, b, lb);
    out[la + lb] = '\0';
    return out;
}

/* =========================================================================
 * Dynamic Arrays
 * ========================================================================= */
#define JOSS_ARR_MAGIC 0xA11A4001A11A4001ULL
#define JOSS_MAP_MAGIC 0x4A0550024A055002ULL

static _Atomic(uintptr_t) g_joss_arr_min = UINTPTR_MAX;
static _Atomic(uintptr_t) g_joss_arr_max = 0;
static _Atomic(uintptr_t) g_joss_map_min = UINTPTR_MAX;
static _Atomic(uintptr_t) g_joss_map_max = 0;

typedef struct {
    uint64_t magic;
    int64_t  len;
    int64_t  cap;
    int64_t* items;
} JossArray;

static JossArrayCreatePolicy g_joss_array_create_policy = NULL;
static JossArrayPushPolicy   g_joss_array_push_policy = NULL;
static JossArrayGetPolicy    g_joss_array_get_policy = NULL;
static JossArraySetPolicy    g_joss_array_set_policy = NULL;
static JossArrayLenPolicy    g_joss_array_len_policy = NULL;
static JossArrayPopPolicy    g_joss_array_pop_policy = NULL;

void joss_array_set_policy(JossArrayCreatePolicy create_policy,
                          JossArrayPushPolicy push_policy,
                          JossArrayGetPolicy get_policy,
                          JossArraySetPolicy set_policy,
                          JossArrayLenPolicy len_policy,
                          JossArrayPopPolicy pop_policy) {
    g_joss_array_create_policy = create_policy;
    g_joss_array_push_policy = push_policy;
    g_joss_array_get_policy = get_policy;
    g_joss_array_set_policy = set_policy;
    g_joss_array_len_policy = len_policy;
    g_joss_array_pop_policy = pop_policy;
}

void* joss_arr_new(int64_t initial_cap) {
    if (g_joss_array_create_policy) {
        return (void*)(uintptr_t)g_joss_array_create_policy(initial_cap);
    }
    if (initial_cap < 8) initial_cap = 8;
    JossArray* a;
    if (__builtin_expect(joss_req_is_active(), 0)) {
        a = (JossArray*)joss_req_alloc(sizeof(JossArray));
        memset(a, 0, sizeof(JossArray));
    } else if (joss_gc_should_manage()) {
        a = (JossArray*)joss_gc_alloc(JOSS_GC_ARRAY, sizeof(JossArray));
    } else {
        a = (JossArray*)joss_raw_allocate(sizeof(JossArray), true);
    }
    if (!a) joss_panic("out of memory allocating array");
    a->magic = JOSS_ARR_MAGIC;
    a->cap = initial_cap;
    a->items = joss_req_is_active()
        ? (int64_t*)joss_req_alloc_zeroed((size_t)initial_cap * sizeof(int64_t))
        : (int64_t*)joss_raw_allocate((size_t)initial_cap * sizeof(int64_t), true);
    if (!a->items) joss_panic("out of memory allocating array items");
    joss_atomic_update_bounds(&g_joss_arr_min, &g_joss_arr_max, (uintptr_t)a);
    return a;
}

static void arr_grow(JossArray* a) {
    int64_t new_cap = a->cap > 0 ? a->cap * 2 : 8;
    int64_t* next;
    if (joss_req_is_active()) {
        next = (int64_t*)joss_req_alloc_zeroed((size_t)new_cap * sizeof(int64_t));
        if (next && a->items && a->len > 0) {
            memcpy(next, a->items, (size_t)a->len * sizeof(int64_t));
        }
    } else {
        next = (int64_t*)joss_raw_resize(a->items, (size_t)a->cap * sizeof(int64_t), (size_t)new_cap * sizeof(int64_t));
    }
    if (!next) joss_panic("out of memory growing array");
    a->items = next;
    a->cap = new_cap;
}

static void* unbox_ptr(void* p) {
    if (!p) return NULL;
    return (void*)(uintptr_t)joss_unbox_value((int64_t)(uintptr_t)p);
}

static const char* unbox_cstr(const char* s) {
    return unbox_cstr_rt(s);
}

void joss_arr_push_i64(void* arr, int64_t val) {
    if (g_joss_array_push_policy) {
        g_joss_array_push_policy((int64_t)(uintptr_t)arr, val);
        return;
    }
    if (!arr) joss_panic("null array");
    JossArray* a = (JossArray*)arr;
    if (__builtin_expect(a->magic != JOSS_ARR_MAGIC, 0)) {
        a = (JossArray*)unbox_ptr(arr);
        if (!a) joss_panic("null array");
    }
    if (__builtin_expect(a->len >= a->cap, 0)) arr_grow(a);
    a->items[a->len++] = val;
}

void joss_arr_push_str(void* arr, const char* val) {
    joss_arr_push_i64(arr, (int64_t)(uintptr_t)(val ? val : ""));
}

int64_t joss_arr_get_i64(void* arr, int64_t idx) {
    if (g_joss_array_get_policy) {
        return g_joss_array_get_policy((int64_t)(uintptr_t)arr, idx);
    }
    if (!arr) return 0;
    JossArray* a = (JossArray*)arr;
    if (__builtin_expect(a->magic == JOSS_ARR_MAGIC, 1)) {
        if (__builtin_expect((uint64_t)idx >= JOSS_MIN_PTR_ADDR, 0)) {
            idx = joss_unbox_value(idx);
        }
        if (__builtin_expect((uint64_t)idx < (uint64_t)a->len, 1)) {
            return a->items[idx];
        }
        return 0;
    }
    arr = unbox_ptr(arr);
    if (!arr) return 0;
    if (joss_is_map_ptr((int64_t)(uintptr_t)arr)) {
        const char* k = unbox_cstr((const char*)(uintptr_t)idx);
        return joss_map_get_i64(arr, k);
    }
    if (!joss_is_arr_ptr((int64_t)(uintptr_t)arr)) return 0;
    idx = joss_unbox_value(idx);
    a = (JossArray*)arr;
    if (idx < 0 || idx >= a->len) return 0;
    return a->items[idx];
}

const char* joss_arr_get_str(void* arr, int64_t idx) {
    int64_t v = joss_arr_get_i64(arr, idx);
    if (v == 0) return "";
    int64_t u = joss_unbox_value(v);
    if (joss_is_arr_ptr(u) || joss_is_map_ptr(u)) return (const char*)(uintptr_t)u;
    return joss_strval(v);
}

void joss_arr_set_i64(void* arr, int64_t idx, int64_t val) {
    if (g_joss_array_set_policy) {
        g_joss_array_set_policy((int64_t)(uintptr_t)arr, idx, val);
        return;
    }
    if (!arr) return;
    JossArray* a = (JossArray*)arr;
    if (__builtin_expect(a->magic == JOSS_ARR_MAGIC, 1)) {
        if (__builtin_expect((uint64_t)idx >= JOSS_MIN_PTR_ADDR, 0)) {
            idx = joss_unbox_value(idx);
        }
        if (__builtin_expect(idx < 0, 0)) return;
        if (__builtin_expect(idx >= a->cap, 0)) {
            while (idx >= a->cap) arr_grow(a);
        }
        if (idx >= a->len) a->len = idx + 1;
        a->items[idx] = val;
        return;
    }
    arr = unbox_ptr(arr);
    if (!arr) return;
    if (joss_is_map_ptr((int64_t)(uintptr_t)arr)) {
        const char* k = unbox_cstr((const char*)(uintptr_t)idx);
        joss_map_set_i64(arr, k, val);
        return;
    }
    if (!joss_is_arr_ptr((int64_t)(uintptr_t)arr)) return;
    idx = joss_unbox_value(idx);
    a = (JossArray*)arr;
    if (idx < 0) return;
    while (idx >= a->cap) arr_grow(a);
    if (idx >= a->len) a->len = idx + 1;
    a->items[idx] = val;
}

void joss_arr_set_str(void* arr, int64_t idx, const char* val) {
    joss_arr_set_i64(arr, idx, (int64_t)(uintptr_t)(val ? val : ""));
}

int64_t joss_arr_len(void* arr) {
    if (g_joss_array_len_policy) {
        return g_joss_array_len_policy((int64_t)(uintptr_t)arr);
    }
    arr = unbox_ptr(arr);
    if (!arr) return 0;
    if (joss_is_map_ptr((int64_t)(uintptr_t)arr)) {
        return joss_map_len(arr);
    }
    if (!joss_is_arr_ptr((int64_t)(uintptr_t)arr)) return 0;
    JossArray* a = (JossArray*)arr;
    return a->len;
}

void* joss_arr_push_ret(void* arr, int64_t val) {
    arr = unbox_ptr(arr);
    if (!arr) {
        arr = joss_arr_new(4);
    }
    joss_arr_push_i64(arr, val);
    return arr;
}

int64_t joss_array_pop(void* arr) {
    if (g_joss_array_pop_policy) {
        return g_joss_array_pop_policy((int64_t)(uintptr_t)arr);
    }
    arr = unbox_ptr(arr);
    if (!joss_is_arr_ptr((int64_t)(uintptr_t)arr)) return 0;
    JossArray* a = (JossArray*)arr;
    if (!a || a->len <= 0) return 0;
    return a->items[a->len - 1];
}

/* =========================================================================
 * Associative Maps & Dynamic Objects
 * ========================================================================= */
#define JOSS_MAP_INLINE_CAP 4

typedef struct {
    char*    key;
    uint32_t hash;
    uint8_t  deleted;
    uint8_t  key_owned;
    int64_t  val;
} JossMapEntry;

typedef struct {
    uint64_t      magic;
    const char*   class_name;
    int64_t       count;
    int32_t       entry_len;
    int32_t       entry_cap;
    int32_t       slot_cap;
    int32_t       slot_used;
    JossMapEntry* entries;
    int32_t*      slots; /* -1 = empty, -2 = tombstone, >= 0 = index in entries */
    JossMapEntry  inline_entries[JOSS_MAP_INLINE_CAP];
} JossMap;

static inline JossMap* joss_map_alloc_raw(void) {
    JossMap* m;
    if (joss_req_is_active()) {
        m = (JossMap*)joss_req_alloc_zeroed(sizeof(JossMap));
    } else if (joss_gc_should_manage()) {
        m = (JossMap*)joss_gc_alloc(JOSS_GC_MAP, sizeof(JossMap));
    } else {
        m = (JossMap*)joss_req_alloc_zeroed(sizeof(JossMap));
    }
    if (!m) joss_panic("out of memory allocating map");
    joss_atomic_update_bounds(&g_joss_map_min, &g_joss_map_max, (uintptr_t)m);
    return m;
}

static inline uint32_t fnv1a_hash(const char* s) {
    uint32_t h = 2166136261U;
    if (!s) return h;
    while (*s) {
        h ^= (uint8_t)(*s++);
        h *= 16777619U;
    }
    return h;
}

static void joss_map_rehash(JossMap* m, int32_t new_slot_cap) {
    if (new_slot_cap < 16) new_slot_cap = 16;
    if (m->entries == m->inline_entries) {
        int32_t ncap = 16;
        JossMapEntry* heap_e = joss_req_is_active()
            ? (JossMapEntry*)joss_req_alloc_zeroed((size_t)ncap * sizeof(JossMapEntry))
            : (JossMapEntry*)joss_raw_allocate((size_t)ncap * sizeof(JossMapEntry), false);
        if (!heap_e) joss_panic("out of memory promoting map entries");
        if (m->entry_len > 0) {
            memcpy(heap_e, m->inline_entries, (size_t)m->entry_len * sizeof(JossMapEntry));
        }
        m->entries = heap_e;
        m->entry_cap = ncap;
    }
    int32_t* new_slots = joss_req_is_active()
        ? (int32_t*)joss_req_alloc((size_t)new_slot_cap * sizeof(int32_t))
        : (int32_t*)joss_raw_allocate((size_t)new_slot_cap * sizeof(int32_t), false);
    if (!new_slots) joss_panic("out of memory rehashing map");
    for (int32_t i = 0; i < new_slot_cap; i++) new_slots[i] = -1;

    uint32_t mask = (uint32_t)(new_slot_cap - 1);
    int32_t live = 0;
    for (int32_t i = 0; i < m->entry_len; i++) {
        if (m->entries[i].deleted) continue;
        if (live != i) m->entries[live] = m->entries[i];
        if (m->entries[live].hash == 0 && m->entries[live].key) {
            m->entries[live].hash = fnv1a_hash(m->entries[live].key);
        }
        uint32_t pos = m->entries[live].hash & mask;
        while (new_slots[pos] >= 0) {
            pos = (pos + 1U) & mask;
        }
        new_slots[pos] = live;
        live++;
    }
    if (m->slots) {
        if (!joss_req_is_active()) joss_raw_release(m->slots);
    }
    m->slots = new_slots;
    m->slot_cap = new_slot_cap;
    m->entry_len = live;
    m->slot_used = live;
    m->count = live;
}

static JossMapCreatePolicy g_joss_map_create_policy = NULL;
static JossMapSetPolicy    g_joss_map_set_policy = NULL;
static JossMapGetPolicy    g_joss_map_get_policy = NULL;
static JossMapDeletePolicy g_joss_map_delete_policy = NULL;
static JossMapLenPolicy    g_joss_map_len_policy = NULL;

void joss_map_set_policy(JossMapCreatePolicy create_policy,
                         JossMapSetPolicy set_policy,
                         JossMapGetPolicy get_policy,
                         JossMapDeletePolicy delete_policy,
                         JossMapLenPolicy len_policy) {
    g_joss_map_create_policy = create_policy;
    g_joss_map_set_policy = set_policy;
    g_joss_map_get_policy = get_policy;
    g_joss_map_delete_policy = delete_policy;
    g_joss_map_len_policy = len_policy;
}

void* joss_map_new(void) {
    if (g_joss_map_create_policy) {
        return (void*)(uintptr_t)g_joss_map_create_policy();
    }
    JossMap* m = joss_map_alloc_raw();
    m->magic = JOSS_MAP_MAGIC;
    m->class_name = NULL;
    m->count = 0;
    m->entry_len = 0;
    m->entry_cap = JOSS_MAP_INLINE_CAP;
    m->slot_cap = 0;
    m->slot_used = 0;
    m->entries = m->inline_entries;
    m->slots = NULL;
    return m;
}

static inline void joss_map_set_internal(JossMap* m, const char* key, int64_t val, uint8_t dup_key) {
    if (m->slot_cap == 0) {
        /* Inline small-map / small-object fast path (<= 4 entries, zero malloc/hash) */
        for (int32_t i = 0; i < m->entry_len; i++) {
            JossMapEntry* e = &m->entries[i];
            if (!e->deleted && (e->key == key || strcmp(e->key, key) == 0)) {
                e->val = val;
                return;
            }
        }
        if (m->entry_len < JOSS_MAP_INLINE_CAP) {
            int32_t idx = m->entry_len++;
            uint8_t own = (dup_key && !joss_req_is_active() && !joss_gc_should_manage()) ? 1 : 0;
            m->entries[idx].key = dup_key ? joss_req_strdup(key) : (char*)key;
            m->entries[idx].hash = 0;
            m->entries[idx].deleted = 0;
            m->entries[idx].key_owned = own;
            m->entries[idx].val = val;
            m->count++;
            return;
        }
        joss_map_rehash(m, 32);
    } else if ((m->slot_used + 1) * 10 >= m->slot_cap * 7 ||
               (m->entry_len >= m->entry_cap && m->count * 2 < m->entry_len)) {
        int32_t target = (m->count * 2 >= m->slot_cap) ? (m->slot_cap * 2) : m->slot_cap;
        joss_map_rehash(m, target);
    }

    uint32_t h = fnv1a_hash(key);
    uint32_t mask = (uint32_t)(m->slot_cap - 1);
    uint32_t pos = h & mask;
    int32_t first_tomb = -1;

    for (;;) {
        int32_t idx = m->slots[pos];
        if (idx == -1) {
            uint32_t insert_pos = (first_tomb >= 0) ? (uint32_t)first_tomb : pos;
            if (m->entry_len >= m->entry_cap) {
                int32_t ncap = m->entry_cap * 2;
                JossMapEntry* ne;
                if (joss_req_is_active()) {
                    ne = (JossMapEntry*)joss_req_alloc_zeroed((size_t)ncap * sizeof(JossMapEntry));
                    if (ne && m->entries && m->entry_len > 0) {
                        memcpy(ne, m->entries, (size_t)m->entry_len * sizeof(JossMapEntry));
                    }
                } else {
                    ne = (JossMapEntry*)joss_raw_resize(m->entries, (size_t)m->entry_cap * sizeof(JossMapEntry), (size_t)ncap * sizeof(JossMapEntry));
                }
                if (!ne) joss_panic("out of memory growing map entries");
                m->entries = ne;
                m->entry_cap = ncap;
            }
            int32_t new_idx = m->entry_len++;
            uint8_t own = (dup_key && !joss_req_is_active() && !joss_gc_should_manage()) ? 1 : 0;
            m->entries[new_idx].key = dup_key ? joss_req_strdup(key) : (char*)key;
            m->entries[new_idx].hash = h;
            m->entries[new_idx].deleted = 0;
            m->entries[new_idx].key_owned = own;
            m->entries[new_idx].val = val;
            m->slots[insert_pos] = new_idx;
            if (first_tomb < 0) m->slot_used++;
            m->count++;
            return;
        }
        if (idx == -2) {
            if (first_tomb < 0) first_tomb = (int32_t)pos;
        } else {
            JossMapEntry* e = &m->entries[idx];
            if (e->key == key || (e->hash == h && strcmp(e->key, key) == 0)) {
                e->val = val;
                return;
            }
        }
        pos = (pos + 1U) & mask;
    }
}

static inline int64_t joss_map_get_internal(JossMap* m, const char* key) {
    if (m->count == 0) return 0;
    if (m->slot_cap == 0) {
        for (int32_t i = 0; i < m->entry_len; i++) {
            JossMapEntry* e = &m->entries[i];
            if (!e->deleted && (e->key == key || strcmp(e->key, key) == 0)) {
                return e->val;
            }
        }
        return 0;
    }
    uint32_t h = fnv1a_hash(key);
    uint32_t mask = (uint32_t)(m->slot_cap - 1);
    uint32_t pos = h & mask;
    for (;;) {
        int32_t idx = m->slots[pos];
        if (idx == -1) return 0;
        if (idx >= 0) {
            JossMapEntry* e = &m->entries[idx];
            if (e->key == key || (e->hash == h && strcmp(e->key, key) == 0)) {
                return e->val;
            }
        }
        pos = (pos + 1U) & mask;
    }
}

void joss_map_set_i64(void* mp, const char* key, int64_t val) {
    if (g_joss_map_set_policy) {
        g_joss_map_set_policy((int64_t)(uintptr_t)mp, (int64_t)(uintptr_t)key, val);
        return;
    }
    if (!mp || !key) return;
    JossMap* m = (JossMap*)mp;
    if (__builtin_expect(m->magic != JOSS_MAP_MAGIC, 0)) {
        mp = unbox_ptr(mp);
        if (!mp || !joss_is_map_ptr((int64_t)(uintptr_t)mp)) return;
        m = (JossMap*)mp;
    }
    if (__builtin_expect(joss_is_boxed_ptr((int64_t)(uintptr_t)key), 0)) {
        key = unbox_cstr(key);
        if (!key) return;
    }
    joss_map_set_internal(m, key, val, 1);
}

int64_t joss_map_get_i64(void* mp, const char* key) {
    if (g_joss_map_get_policy) {
        return g_joss_map_get_policy((int64_t)(uintptr_t)mp, (int64_t)(uintptr_t)key);
    }
    if (!mp || !key) return 0;
    JossMap* m = (JossMap*)mp;
    if (__builtin_expect(m->magic == JOSS_MAP_MAGIC, 1)) {
        if (__builtin_expect(joss_is_boxed_ptr((int64_t)(uintptr_t)key), 0)) {
            key = unbox_cstr(key);
            if (!key) return 0;
        }
        return joss_map_get_internal(m, key);
    }
    mp = unbox_ptr(mp);
    if (!mp) return 0;
    if (joss_is_arr_ptr((int64_t)(uintptr_t)mp)) {
        return joss_arr_get_i64(mp, joss_intval((int64_t)(uintptr_t)key));
    }
    if (!joss_is_map_ptr((int64_t)(uintptr_t)mp)) return 0;
    key = unbox_cstr(key);
    if (!key) return 0;
    return joss_map_get_internal((JossMap*)mp, key);
}

void joss_map_set_str(void* mp, const char* key, const char* val) {
    joss_map_set_i64(mp, key, (int64_t)(uintptr_t)(val ? val : ""));
}

const char* joss_map_get_str(void* mp, const char* key) {
    int64_t v = joss_map_get_i64(mp, key);
    if (v == 0) return "";
    int64_t u = joss_unbox_value(v);
    if (joss_is_arr_ptr(u) || joss_is_map_ptr(u)) return (const char*)(uintptr_t)u;
    return joss_strval(v);
}

void joss_map_delete_i64(void* mp, const char* key) {
    if (g_joss_map_delete_policy) {
        g_joss_map_delete_policy((int64_t)(uintptr_t)mp, (int64_t)(uintptr_t)key);
        return;
    }
    mp = unbox_ptr(mp);
    key = unbox_cstr(key);
    if (!mp || !key || !joss_is_map_ptr((int64_t)(uintptr_t)mp)) return;
    JossMap* m = (JossMap*)mp;
    if (m->count == 0) return;
    if (m->slot_cap == 0) {
        for (int32_t i = 0; i < m->entry_len; i++) {
            JossMapEntry* e = &m->entries[i];
            if (!e->deleted && (e->key == key || strcmp(e->key, key) == 0)) {
                if (e->key_owned) joss_raw_release(e->key);
                e->key = NULL;
                e->deleted = 1;
                m->count--;
                return;
            }
        }
        return;
    }

    uint32_t h = fnv1a_hash(key);
    uint32_t mask = (uint32_t)(m->slot_cap - 1);
    uint32_t pos = h & mask;
    for (;;) {
        int32_t idx = m->slots[pos];
        if (idx == -1) return;
        if (idx >= 0) {
            JossMapEntry* e = &m->entries[idx];
            if (e->key == key || (e->hash == h && strcmp(e->key, key) == 0)) {
                if (e->key_owned) joss_raw_release(e->key);
                e->key = NULL;
                e->deleted = 1;
                m->slots[pos] = -2;
                m->count--;
                return;
            }
        }
        pos = (pos + 1U) & mask;
    }
}

/* =========================================================================
 * Nominal Flat-Slot Objects (Compile-Time Fixed Offset Layout)
 * ========================================================================= */
#define JOSS_NOMINAL_MAGIC 0x4A4F534E4F424A31ULL /* "JOSNOBJ1" */

typedef struct JossNominalObj {
    uint64_t           magic;        /* offset 0 */
    const char*        class_name;   /* offset 8 */
    int64_t            num_fields;   /* offset 16 */
    const char* const* field_names;  /* offset 24 */
    void*              overflow_map; /* offset 32 */
    int64_t            fields[];     /* offset 40 */
} JossNominalObj;

static _Atomic(uintptr_t) g_joss_nom_min = UINTPTR_MAX;
static _Atomic(uintptr_t) g_joss_nom_max = 0;

static inline JossNominalObj* joss_nom_alloc_raw(size_t bytes) {
    size_t aligned = (bytes + 7U) & ~((size_t)7U);
    if (__builtin_expect(joss_req_is_active(), 0)) {
        JossNominalObj* o = (JossNominalObj*)joss_req_alloc(aligned);
        memset(o, 0, aligned);
        joss_atomic_update_bounds(&g_joss_nom_min, &g_joss_nom_max, (uintptr_t)o);
        return o;
    }
    if (joss_gc_should_manage()) {
        JossNominalObj* o = (JossNominalObj*)joss_gc_alloc(JOSS_GC_NOMINAL, aligned);
        joss_atomic_update_bounds(&g_joss_nom_min, &g_joss_nom_max, (uintptr_t)o);
        return o;
    }
    JossNominalObj* o = (JossNominalObj*)joss_req_alloc_zeroed(aligned);
    if (!o) joss_panic("out of memory allocating nominal object");
    joss_atomic_update_bounds(&g_joss_nom_min, &g_joss_nom_max, (uintptr_t)o);
    return o;
}

static JossNominalNewPolicy     g_joss_nominal_new_policy = NULL;
static JossNominalGetSlotPolicy g_joss_nominal_get_policy = NULL;
static JossNominalSetSlotPolicy g_joss_nominal_set_policy = NULL;
static JossNominalIsPtrPolicy   g_joss_nominal_is_ptr_policy = NULL;

void joss_nominal_set_policy(JossNominalNewPolicy new_policy,
                             JossNominalGetSlotPolicy get_policy,
                             JossNominalSetSlotPolicy set_policy,
                             JossNominalIsPtrPolicy is_ptr_policy) {
    g_joss_nominal_new_policy = new_policy;
    g_joss_nominal_get_policy = get_policy;
    g_joss_nominal_set_policy = set_policy;
    g_joss_nominal_is_ptr_policy = is_ptr_policy;
}

void* joss_nominal_obj_new(const char* class_name, int64_t num_fields, const char* const* field_names) {
    if (g_joss_nominal_new_policy) {
        return (void*)(uintptr_t)g_joss_nominal_new_policy((int64_t)(uintptr_t)class_name, num_fields, (int64_t)(uintptr_t)field_names);
    }
    if (num_fields < 0) num_fields = 0;
    size_t bytes = sizeof(JossNominalObj) + (size_t)num_fields * sizeof(int64_t);
    JossNominalObj* o = joss_nom_alloc_raw(bytes);
    o->magic = JOSS_NOMINAL_MAGIC;
    o->class_name = class_name;
    o->num_fields = num_fields;
    o->field_names = field_names;
    o->overflow_map = NULL;
    return o;
}

bool joss_is_nominal_ptr(int64_t v) {
    if (g_joss_nominal_is_ptr_policy) {
        return g_joss_nominal_is_ptr_policy(v);
    }
    uintptr_t u = (uintptr_t)(uint64_t)v;
    if (u < JOSS_MIN_PTR_ADDR || (u & 7U) != 0) return false;
    uintptr_t mn = atomic_load_explicit(&g_joss_nom_min, memory_order_relaxed);
    uintptr_t mx = atomic_load_explicit(&g_joss_nom_max, memory_order_relaxed);
    if (u < mn || u > mx) return false;
    return ((const JossNominalObj*)u)->magic == JOSS_NOMINAL_MAGIC;
}

int64_t joss_nominal_get_slot(void* obj, int64_t slot_idx) {
    if (g_joss_nominal_get_policy) {
        return g_joss_nominal_get_policy((int64_t)(uintptr_t)obj, slot_idx);
    }
    if (!obj || slot_idx < 0) return 0;
    JossNominalObj* o = (JossNominalObj*)obj;
    if (__builtin_expect(o->magic == JOSS_NOMINAL_MAGIC && slot_idx < o->num_fields, 1)) {
        return o->fields[slot_idx];
    }
    return 0;
}

void joss_nominal_set_slot(void* obj, int64_t slot_idx, int64_t val) {
    if (g_joss_nominal_set_policy) {
        g_joss_nominal_set_policy((int64_t)(uintptr_t)obj, slot_idx, val);
        return;
    }
    if (!obj || slot_idx < 0) return;
    JossNominalObj* o = (JossNominalObj*)obj;
    if (__builtin_expect(o->magic == JOSS_NOMINAL_MAGIC && slot_idx < o->num_fields, 1)) {
        o->fields[slot_idx] = val;
    }
}

static inline int64_t joss_nominal_find_field(const JossNominalObj* o, const char* field) {
    if (!o || !field || !o->field_names) return -1;
    for (int64_t i = 0; i < o->num_fields; i++) {
        const char* fn = o->field_names[i];
        if (fn == field || (fn && strcmp(fn, field) == 0)) {
            return i;
        }
    }
    return -1;
}

static void joss_nominal_set_field_by_name(JossNominalObj* o, const char* field, int64_t val) {
    int64_t idx = joss_nominal_find_field(o, field);
    if (idx >= 0) {
        o->fields[idx] = val;
        return;
    }
    if (!o->overflow_map) {
        o->overflow_map = joss_map_new();
    }
    joss_map_set_internal((JossMap*)o->overflow_map, field, val, 0);
}

static int64_t joss_nominal_get_field_by_name(const JossNominalObj* o, const char* field) {
    int64_t idx = joss_nominal_find_field(o, field);
    if (idx >= 0) {
        return o->fields[idx];
    }
    if (o->overflow_map) {
        return joss_map_get_internal((JossMap*)o->overflow_map, field);
    }
    return 0;
}

void* joss_obj_new(const char* class_name) {
    JossMap* m = (JossMap*)joss_map_new();
    m->class_name = class_name;
    return m;
}

void joss_obj_set_field_i64(void* obj, const char* field, int64_t val) {
    if (!obj || !field) return;
    uint64_t magic = *(const uint64_t*)obj;
    if (__builtin_expect(magic == JOSS_NOMINAL_MAGIC, 1)) {
        joss_nominal_set_field_by_name((JossNominalObj*)obj, field, val);
        return;
    }
    if (__builtin_expect(magic == JOSS_MAP_MAGIC, 1)) {
        joss_map_set_internal((JossMap*)obj, field, val, 0);
        return;
    }
    obj = unbox_ptr(obj);
    if (!obj) return;
    if (joss_is_nominal_ptr((int64_t)(uintptr_t)obj)) {
        joss_nominal_set_field_by_name((JossNominalObj*)obj, field, val);
        return;
    }
    joss_map_set_i64(obj, field, val);
}

int64_t joss_obj_get_field_i64(void* obj, const char* field) {
    if (!obj || !field) return 0;
    uint64_t magic = *(const uint64_t*)obj;
    if (__builtin_expect(magic == JOSS_NOMINAL_MAGIC, 1)) {
        return joss_nominal_get_field_by_name((const JossNominalObj*)obj, field);
    }
    if (__builtin_expect(magic == JOSS_MAP_MAGIC, 1)) {
        return joss_map_get_internal((JossMap*)obj, field);
    }
    obj = unbox_ptr(obj);
    if (!obj) return 0;
    if (joss_is_nominal_ptr((int64_t)(uintptr_t)obj)) {
        return joss_nominal_get_field_by_name((const JossNominalObj*)obj, field);
    }
    return joss_map_get_i64(obj, field);
}

void joss_obj_set_field_str(void* obj, const char* field, const char* val) {
    joss_obj_set_field_i64(obj, field, (int64_t)(uintptr_t)(val ? val : ""));
}

const char* joss_obj_get_field_str(void* obj, const char* field) {
    int64_t v = joss_obj_get_field_i64(obj, field);
    if (v == 0) return "";
    int64_t u = joss_unbox_value(v);
    if (joss_is_arr_ptr(u) || joss_is_map_ptr(u) || joss_is_nominal_ptr(u)) return (const char*)(uintptr_t)u;
    return joss_strval(v);
}

int64_t joss_intval(int64_t v) {
    if (joss_is_boxed_ptr(v)) {
        const JossBoxedValue* b = (const JossBoxedValue*)(uintptr_t)(uint64_t)v;
        uint32_t tag = (uint32_t)(b->header & 0xFFFFFFFFULL);
        if (tag == JOSS_TAG_STRING) {
            const char* s = (const char*)(uintptr_t)b->payload;
            return s ? (int64_t)strtoll(s, NULL, 10) : 0;
        }
        return (int64_t)b->payload;
    }
    uint64_t u = (uint64_t)v;
    if (u >= JOSS_MIN_PTR_ADDR && (u >> JOSS_PTR_VA_BITS) == 0) {
        const char* s = (const char*)(uintptr_t)u;
        return (int64_t)strtoll(s, NULL, 10);
    }
    return v;
}

int64_t joss_abs(int64_t v) {
    return v < 0 ? -v : v;
}

int64_t joss_min(int64_t a, int64_t b) {
    return a < b ? a : b;
}

int64_t joss_max(int64_t a, int64_t b) {
    return a > b ? a : b;
}

int64_t joss___joss_binary_length(int64_t val) {
    size_t len = 0;
    return joss_bytes_unwrap((const void*)(uintptr_t)val, &len) ? (int64_t)len : -1;
}

int64_t joss___joss_string_byte_at(const char* s, int64_t idx) {
    idx = joss_unbox_value(idx);
    if (!s || idx < 0) return 0;
    size_t blen = 0;
    const uint8_t* bdata = joss_bytes_unwrap(s, &blen);
    if (bdata) {
        if ((size_t)idx >= blen) return 0;
        return (int64_t)bdata[idx];
    }
    s = unbox_cstr(s);
    if (!s) return 0;
    if (idx == 0) {
        return (int64_t)(unsigned char)s[0];
    }
    size_t n;
    if (s == tls_byte_at_str && tls_byte_at_str[tls_byte_at_len] == '\0') {
        n = tls_byte_at_len;
    } else {
        n = strlen(s);
        tls_byte_at_str = s;
        tls_byte_at_len = n;
    }
    if ((size_t)idx >= n) return 0;
    return (int64_t)(unsigned char)s[idx];
}

int64_t joss_bcrypt_verify_raw(const char* hash, const char* password) {
    const char* h = unbox_cstr(hash);
    const char* p = unbox_cstr(password);
    if (!h || !p) return 0;
    if (h[0] == '$' && h[1] == '2') {
        return joss_prim_bcrypt_verify(h, p);
    }
    return 0;
}

int64_t joss_csprng_bytes(int64_t output_ptr, int64_t length) {
    if (output_ptr == 0 || length <= 0) return 0;
    uint8_t* dst = (uint8_t*)(uintptr_t)output_ptr;
#if defined(_WIN32)
    typedef long (WINAPI *PFN_BCryptGenRandom)(void*, uint8_t*, unsigned long, unsigned long);
    static PFN_BCryptGenRandom p_bcrypt = NULL;
    static int init_done = 0;
    if (!init_done) {
        HMODULE mod = LoadLibraryA("bcrypt.dll");
        if (mod) p_bcrypt = (PFN_BCryptGenRandom)GetProcAddress(mod, "BCryptGenRandom");
        init_done = 1;
    }
    if (p_bcrypt && p_bcrypt(NULL, dst, (unsigned long)length, 0x00000002UL) == 0) {
        return 1;
    }
    return 0;
#else
    JOSS_AUTO_FILE FILE* f = fopen("/dev/urandom", "rb");
    if (!f) return 0;
    size_t got = fread(dst, 1, (size_t)length, f);
    return (got == (size_t)length) ? 1 : 0;
#endif
}

int64_t joss_fast_hash(const char* s) {
    if (!s) return 0;
    uint32_t h = 2166136261U;
    while (*s) {
        h ^= (uint8_t)(*s++);
        h *= 16777619U;
    }
    return (int64_t)h;
}

/* --- Auto-DP thread-local memoization cache (replaces Rust dp_get/dp_put) --- */
#define JOSS_DP_SLOTS 8192U
#define JOSS_DP_MASK (JOSS_DP_SLOTS - 1U)
typedef struct {
    uint64_t key_hash;
    int64_t  fn_id;
    int64_t  a0;
    int64_t  a1;
    int64_t  val;
    uint8_t  occupied;
} JossDpEntry;

static _Thread_local JossDpEntry* tls_dp_table = NULL;

static inline uint64_t joss_dp_hash(int64_t fn_id, int64_t a0, int64_t a1) {
    uint64_t h = (uint64_t)fn_id * 0x9E3779B97F4A7C15ULL;
    h ^= (uint64_t)a0 * 0xBF58476D1CE4E5B9ULL;
    h ^= h >> 30;
    h ^= (uint64_t)a1 * 0x94D049BB133111EBULL;
    h ^= h >> 27;
    return h == 0 ? 1ULL : h;
}

bool joss_dp_get(int64_t fn_id, int64_t a0, int64_t a1, int64_t* out_val) {
    if (!tls_dp_table) return false;
    uint64_t h = joss_dp_hash(fn_id, a0, a1);
    JossDpEntry* e = &tls_dp_table[(size_t)(h & JOSS_DP_MASK)];
    if (e->occupied && e->key_hash == h && e->fn_id == fn_id && e->a0 == a0 && e->a1 == a1) {
        if (out_val) *out_val = e->val;
        return true;
    }
    return false;
}

void joss_dp_put(int64_t fn_id, int64_t a0, int64_t a1, int64_t val) {
    if (!tls_dp_table) {
        tls_dp_table = (JossDpEntry*)joss_policy_calloc(JOSS_DP_SLOTS, sizeof(JossDpEntry));
        if (!tls_dp_table) return;
    }
    uint64_t h = joss_dp_hash(fn_id, a0, a1);
    JossDpEntry* e = &tls_dp_table[(size_t)(h & JOSS_DP_MASK)];
    e->key_hash = h;
    e->fn_id = fn_id;
    e->a0 = a0;
    e->a1 = a1;
    e->val = val;
    e->occupied = 1;
}

/* --- Cross-platform Mutex / RWMutex / WaitGroup / Channel / Async --- */
#if defined(_WIN32)
typedef struct { CRITICAL_SECTION cs; } JossMutexObj;
typedef struct { SRWLOCK lock; } JossRWMutexObj;
typedef struct { CRITICAL_SECTION cs; CONDITION_VARIABLE cv; int64_t count; } JossWaitGroupObj;
typedef struct {
    CRITICAL_SECTION cs;
    CONDITION_VARIABLE not_empty;
    CONDITION_VARIABLE not_full;
    int64_t* buf;
    size_t cap;
    size_t head;
    size_t len;
    int closed;
} JossChanObj;
typedef struct {
    HANDLE thread;
    CRITICAL_SECTION cs;
    CONDITION_VARIABLE cv;
    int done;
    int64_t fn_ptr;
    int64_t result;
} JossAsyncTask;

static DWORD WINAPI joss_async_win_entry(LPVOID arg) {
    JossAsyncTask* t = (JossAsyncTask*)arg;
    typedef int64_t (*JossThunk)(void);
    void* raw_fn = joss_closure_prepare_call((void*)(uintptr_t)t->fn_ptr);
    JossThunk fn = (JossThunk)(raw_fn ? raw_fn : (void*)(uintptr_t)t->fn_ptr);
    int64_t res = fn ? fn() : 0;
    joss_closure_env_tls_reset();
    EnterCriticalSection(&t->cs);
    t->result = res;
    t->done = 1;
    WakeAllConditionVariable(&t->cv);
    LeaveCriticalSection(&t->cs);
    return 0;
}

void* fn_Mutex_new(void) {
    JossMutexObj* m = (JossMutexObj*)joss_policy_calloc(1, sizeof(JossMutexObj));
    if (m) InitializeCriticalSection(&m->cs);
    return m;
}
void fn_Mutex_lock(void* p) { if (p) EnterCriticalSection(&((JossMutexObj*)p)->cs); }
void fn_Mutex_unlock(void* p) { if (p) LeaveCriticalSection(&((JossMutexObj*)p)->cs); }

void* fn_RWMutex_new(void) {
    JossRWMutexObj* rw = (JossRWMutexObj*)joss_policy_calloc(1, sizeof(JossRWMutexObj));
    if (rw) InitializeSRWLock(&rw->lock);
    return rw;
}
void fn_RWMutex_rLock(void* p) { if (p) AcquireSRWLockShared(&((JossRWMutexObj*)p)->lock); }
void fn_RWMutex_rUnlock(void* p) { if (p) ReleaseSRWLockShared(&((JossRWMutexObj*)p)->lock); }

void* fn_WaitGroup_new(void) {
    JossWaitGroupObj* wg = (JossWaitGroupObj*)joss_policy_calloc(1, sizeof(JossWaitGroupObj));
    if (wg) { InitializeCriticalSection(&wg->cs); InitializeConditionVariable(&wg->cv); }
    return wg;
}
void fn_WaitGroup_add(void* p, int64_t delta) {
    if (!p) return;
    JossWaitGroupObj* wg = (JossWaitGroupObj*)p;
    EnterCriticalSection(&wg->cs);
    wg->count += delta;
    if (wg->count <= 0) { wg->count = 0; WakeAllConditionVariable(&wg->cv); }
    LeaveCriticalSection(&wg->cs);
}
void fn_WaitGroup_done(void* p) { fn_WaitGroup_add(p, -1); }
void fn_WaitGroup_wait(void* p) {
    if (!p) return;
    JossWaitGroupObj* wg = (JossWaitGroupObj*)p;
    EnterCriticalSection(&wg->cs);
    while (wg->count > 0) SleepConditionVariableCS(&wg->cv, &wg->cs, INFINITE);
    LeaveCriticalSection(&wg->cs);
}

int64_t joss_make_chan(int64_t cap) {
    size_t c = cap > 0 ? (size_t)cap : 16;
    JossChanObj* ch = (JossChanObj*)joss_policy_calloc(1, sizeof(JossChanObj));
    if (!ch) return 0;
    ch->buf = (int64_t*)joss_policy_calloc(c, sizeof(int64_t));
    if (!ch->buf) { joss_policy_free(ch); return 0; }
    ch->cap = c;
    InitializeCriticalSection(&ch->cs);
    InitializeConditionVariable(&ch->not_empty);
    InitializeConditionVariable(&ch->not_full);
    return (int64_t)(uintptr_t)ch;
}
void joss_send(int64_t ch_h, int64_t val) {
    JossChanObj* ch = (JossChanObj*)(uintptr_t)ch_h;
    if (!ch) return;
    EnterCriticalSection(&ch->cs);
    while (ch->len >= ch->cap && !ch->closed) SleepConditionVariableCS(&ch->not_full, &ch->cs, INFINITE);
    if (!ch->closed) {
        size_t tail = (ch->head + ch->len) % ch->cap;
        ch->buf[tail] = val;
        ch->len++;
        WakeConditionVariable(&ch->not_empty);
    }
    LeaveCriticalSection(&ch->cs);
}
int64_t joss_recv(int64_t ch_h) {
    JossChanObj* ch = (JossChanObj*)(uintptr_t)ch_h;
    if (!ch) return 0;
    EnterCriticalSection(&ch->cs);
    while (ch->len == 0 && !ch->closed) SleepConditionVariableCS(&ch->not_empty, &ch->cs, INFINITE);
    int64_t val = 0;
    if (ch->len > 0) {
        val = ch->buf[ch->head];
        ch->head = (ch->head + 1) % ch->cap;
        ch->len--;
        WakeConditionVariable(&ch->not_full);
    }
    LeaveCriticalSection(&ch->cs);
    return val;
}
void joss_close(int64_t ch_h) {
    JossChanObj* ch = (JossChanObj*)(uintptr_t)ch_h;
    if (!ch) return;
    EnterCriticalSection(&ch->cs);
    ch->closed = 1;
    WakeAllConditionVariable(&ch->not_empty);
    WakeAllConditionVariable(&ch->not_full);
    LeaveCriticalSection(&ch->cs);
}
int64_t joss_async_spawn(int64_t fn_ptr, bool detached) {
    joss_gc_set_multithreaded(true);
    JossAsyncTask* t = (JossAsyncTask*)joss_policy_calloc(1, sizeof(JossAsyncTask));
    if (!t) return 0;
    InitializeCriticalSection(&t->cs);
    InitializeConditionVariable(&t->cv);
    t->fn_ptr = fn_ptr;
    t->thread = CreateThread(NULL, 0, joss_async_win_entry, t, 0, NULL);
    if (!t->thread) {
        DeleteCriticalSection(&t->cs);
        joss_policy_free(t);
        return 0;
    }
    if (detached) { CloseHandle(t->thread); t->thread = NULL; }
    return (int64_t)(uintptr_t)t;
}
int64_t joss_async_await(int64_t handle) {
    handle = joss_unbox_value(handle);
    JossAsyncTask* t = (JossAsyncTask*)(uintptr_t)handle;
    if (!t) return 0;
    EnterCriticalSection(&t->cs);
    while (!t->done) SleepConditionVariableCS(&t->cv, &t->cs, INFINITE);
    int64_t res = t->result;
    LeaveCriticalSection(&t->cs);
    if (t->thread) { WaitForSingleObject(t->thread, INFINITE); CloseHandle(t->thread); }
    DeleteCriticalSection(&t->cs);
    joss_policy_free(t);
    return res;
}
#else
typedef struct { pthread_mutex_t mu; } JossMutexObj;
typedef struct { pthread_rwlock_t rw; } JossRWMutexObj;
typedef struct { pthread_mutex_t mu; pthread_cond_t cv; int64_t count; } JossWaitGroupObj;
typedef struct {
    pthread_mutex_t mu;
    pthread_cond_t not_empty;
    pthread_cond_t not_full;
    int64_t* buf;
    size_t cap;
    size_t head;
    size_t len;
    int closed;
} JossChanObj;
typedef struct {
    pthread_t thread;
    pthread_mutex_t mu;
    pthread_cond_t cv;
    int done;
    int detached;
    int64_t fn_ptr;
    int64_t result;
} JossAsyncTask;

static void* joss_async_posix_entry(void* arg) {
    JossAsyncTask* t = (JossAsyncTask*)arg;
    typedef int64_t (*JossThunk)(void);
    void* raw_fn = joss_closure_prepare_call((void*)(uintptr_t)t->fn_ptr);
    JossThunk fn = (JossThunk)(raw_fn ? raw_fn : (void*)(uintptr_t)t->fn_ptr);
    int64_t res = fn ? fn() : 0;
    joss_closure_env_tls_reset();
    pthread_mutex_lock(&t->mu);
    t->result = res;
    t->done = 1;
    pthread_cond_broadcast(&t->cv);
    pthread_mutex_unlock(&t->mu);
    return NULL;
}

void* fn_Mutex_new(void) {
    JossMutexObj* m = (JossMutexObj*)joss_policy_calloc(1, sizeof(JossMutexObj));
    if (m) pthread_mutex_init(&m->mu, NULL);
    return m;
}
void fn_Mutex_lock(void* p) { if (p) pthread_mutex_lock(&((JossMutexObj*)p)->mu); }
void fn_Mutex_unlock(void* p) { if (p) pthread_mutex_unlock(&((JossMutexObj*)p)->mu); }

void* fn_RWMutex_new(void) {
    JossRWMutexObj* rw = (JossRWMutexObj*)joss_policy_calloc(1, sizeof(JossRWMutexObj));
    if (rw) pthread_rwlock_init(&rw->rw, NULL);
    return rw;
}
void fn_RWMutex_rLock(void* p) { if (p) pthread_rwlock_rdlock(&((JossRWMutexObj*)p)->rw); }
void fn_RWMutex_rUnlock(void* p) { if (p) pthread_rwlock_unlock(&((JossRWMutexObj*)p)->rw); }

void* fn_WaitGroup_new(void) {
    JossWaitGroupObj* wg = (JossWaitGroupObj*)joss_policy_calloc(1, sizeof(JossWaitGroupObj));
    if (wg) { pthread_mutex_init(&wg->mu, NULL); pthread_cond_init(&wg->cv, NULL); }
    return wg;
}
void fn_WaitGroup_add(void* p, int64_t delta) {
    if (!p) return;
    JossWaitGroupObj* wg = (JossWaitGroupObj*)p;
    pthread_mutex_lock(&wg->mu);
    wg->count += delta;
    if (wg->count <= 0) { wg->count = 0; pthread_cond_broadcast(&wg->cv); }
    pthread_mutex_unlock(&wg->mu);
}
void fn_WaitGroup_done(void* p) { fn_WaitGroup_add(p, -1); }
void fn_WaitGroup_wait(void* p) {
    if (!p) return;
    JossWaitGroupObj* wg = (JossWaitGroupObj*)p;
    pthread_mutex_lock(&wg->mu);
    while (wg->count > 0) pthread_cond_wait(&wg->cv, &wg->mu);
    pthread_mutex_unlock(&wg->mu);
}

int64_t joss_make_chan(int64_t cap) {
    size_t c = cap > 0 ? (size_t)cap : 16;
    JossChanObj* ch = (JossChanObj*)joss_policy_calloc(1, sizeof(JossChanObj));
    if (!ch) return 0;
    ch->buf = (int64_t*)joss_policy_calloc(c, sizeof(int64_t));
    if (!ch->buf) { joss_policy_free(ch); return 0; }
    ch->cap = c;
    pthread_mutex_init(&ch->mu, NULL);
    pthread_cond_init(&ch->not_empty, NULL);
    pthread_cond_init(&ch->not_full, NULL);
    return (int64_t)(uintptr_t)ch;
}
void joss_send(int64_t ch_h, int64_t val) {
    JossChanObj* ch = (JossChanObj*)(uintptr_t)ch_h;
    if (!ch) return;
    pthread_mutex_lock(&ch->mu);
    while (ch->len >= ch->cap && !ch->closed) pthread_cond_wait(&ch->not_full, &ch->mu);
    if (!ch->closed) {
        size_t tail = (ch->head + ch->len) % ch->cap;
        ch->buf[tail] = val;
        ch->len++;
        pthread_cond_signal(&ch->not_empty);
    }
    pthread_mutex_unlock(&ch->mu);
}
int64_t joss_recv(int64_t ch_h) {
    JossChanObj* ch = (JossChanObj*)(uintptr_t)ch_h;
    if (!ch) return 0;
    pthread_mutex_lock(&ch->mu);
    while (ch->len == 0 && !ch->closed) pthread_cond_wait(&ch->not_empty, &ch->mu);
    int64_t val = 0;
    if (ch->len > 0) {
        val = ch->buf[ch->head];
        ch->head = (ch->head + 1) % ch->cap;
        ch->len--;
        pthread_cond_signal(&ch->not_full);
    }
    pthread_mutex_unlock(&ch->mu);
    return val;
}
void joss_close(int64_t ch_h) {
    JossChanObj* ch = (JossChanObj*)(uintptr_t)ch_h;
    if (!ch) return;
    pthread_mutex_lock(&ch->mu);
    ch->closed = 1;
    pthread_cond_broadcast(&ch->not_empty);
    pthread_cond_broadcast(&ch->not_full);
    pthread_mutex_unlock(&ch->mu);
}
int64_t joss_async_spawn(int64_t fn_ptr, bool detached) {
    joss_gc_set_multithreaded(true);
    JossAsyncTask* t = (JossAsyncTask*)joss_policy_calloc(1, sizeof(JossAsyncTask));
    if (!t) return 0;
    pthread_mutex_init(&t->mu, NULL);
    pthread_cond_init(&t->cv, NULL);
    t->fn_ptr = fn_ptr;
    t->detached = detached ? 1 : 0;
    if (pthread_create(&t->thread, NULL, joss_async_posix_entry, t) != 0) {
        pthread_mutex_destroy(&t->mu);
        pthread_cond_destroy(&t->cv);
        joss_policy_free(t);
        return 0;
    }
    if (detached) pthread_detach(t->thread);
    return (int64_t)(uintptr_t)t;
}
int64_t joss_async_await(int64_t handle) {
    handle = joss_unbox_value(handle);
    JossAsyncTask* t = (JossAsyncTask*)(uintptr_t)handle;
    if (!t) return 0;
    pthread_mutex_lock(&t->mu);
    while (!t->done) pthread_cond_wait(&t->cv, &t->mu);
    int64_t res = t->result;
    pthread_mutex_unlock(&t->mu);
    if (!t->detached) pthread_join(t->thread, NULL);
    pthread_mutex_destroy(&t->mu);
    pthread_cond_destroy(&t->cv);
    joss_policy_free(t);
    return res;
}
#endif

int64_t joss_strlen(const char* s) {
    size_t blen = 0;
    if (joss_bytes_unwrap(s, &blen)) {
        return (int64_t)blen;
    }
    s = unbox_cstr(s);
    if (!s) return 0;
    int64_t runes = 0;
    for (const char* p = s; *p; p++) {
        if (((unsigned char)*p & 0xC0) != 0x80) {
            runes++;
        }
    }
    return runes;
}

int64_t joss_map_len(void* m) {
    if (g_joss_map_len_policy) {
        return g_joss_map_len_policy((int64_t)(uintptr_t)m);
    }
    m = unbox_ptr(m);
    if (!m) return 0;
    if (joss_is_arr_ptr((int64_t)(uintptr_t)m)) {
        return ((JossArray*)m)->len;
    }
    if (joss_is_nominal_ptr((int64_t)(uintptr_t)m)) {
        const JossNominalObj* o = (const JossNominalObj*)m;
        int64_t extra = o->overflow_map ? joss_map_len(o->overflow_map) : 0;
        return o->num_fields + extra;
    }
    if (!joss_is_map_ptr((int64_t)(uintptr_t)m)) return 0;
    JossMap* jm = (JossMap*)m;
    return jm->count;
}

const char* joss_map_key_at(void* m, int64_t idx) {
    m = unbox_ptr(m);
    if (!m || idx < 0) return "";
    if (joss_is_nominal_ptr((int64_t)(uintptr_t)m)) {
        const JossNominalObj* o = (const JossNominalObj*)m;
        if (idx < o->num_fields) {
            return (o->field_names && o->field_names[idx]) ? o->field_names[idx] : "";
        }
        if (o->overflow_map) {
            return joss_map_key_at(o->overflow_map, idx - o->num_fields);
        }
        return "";
    }
    if (!joss_is_map_ptr((int64_t)(uintptr_t)m)) return "";
    JossMap* jm = (JossMap*)m;
    if (idx >= jm->count) return "";
    if (jm->count == (int64_t)jm->entry_len) {
        return jm->entries[idx].key ? jm->entries[idx].key : "";
    }
    int64_t seen = 0;
    for (int32_t i = 0; i < jm->entry_len; i++) {
        if (jm->entries[i].deleted) continue;
        if (seen == idx) return jm->entries[i].key ? jm->entries[i].key : "";
        seen++;
    }
    return "";
}

int64_t joss_map_val_at(void* m, int64_t idx) {
    m = unbox_ptr(m);
    if (!m || idx < 0) return 0;
    if (joss_is_arr_ptr((int64_t)(uintptr_t)m)) {
        return joss_arr_get_i64(m, idx);
    }
    if (joss_is_nominal_ptr((int64_t)(uintptr_t)m)) {
        const JossNominalObj* o = (const JossNominalObj*)m;
        if (idx < o->num_fields) {
            return o->fields[idx];
        }
        if (o->overflow_map) {
            return joss_map_val_at(o->overflow_map, idx - o->num_fields);
        }
        return 0;
    }
    if (!joss_is_map_ptr((int64_t)(uintptr_t)m)) return 0;
    JossMap* jm = (JossMap*)m;
    if (idx >= jm->count) return 0;
    if (jm->count == (int64_t)jm->entry_len) {
        return jm->entries[idx].val;
    }
    int64_t seen = 0;
    for (int32_t i = 0; i < jm->entry_len; i++) {
        if (jm->entries[i].deleted) continue;
        if (seen == idx) return jm->entries[i].val;
        seen++;
    }
    return 0;
}

int64_t joss_array_key_exists(const char* key, void* m) {
    m = unbox_ptr(m);
    key = unbox_cstr(key);
    if (!key || !m) return 0;
    if (joss_is_nominal_ptr((int64_t)(uintptr_t)m)) {
        const JossNominalObj* o = (const JossNominalObj*)m;
        if (joss_nominal_find_field(o, key) >= 0) return 1;
        return o->overflow_map ? joss_array_key_exists(key, o->overflow_map) : 0;
    }
    if (!joss_is_map_ptr((int64_t)(uintptr_t)m)) return 0;
    JossMap* jm = (JossMap*)m;
    if (jm->count == 0) return 0;
    if (jm->slot_cap == 0) {
        for (int32_t i = 0; i < jm->entry_len; i++) {
            JossMapEntry* e = &jm->entries[i];
            if (!e->deleted && e->key && (e->key == key || strcmp(e->key, key) == 0)) return 1;
        }
        return 0;
    }
    uint32_t h = fnv1a_hash(key);
    uint32_t mask = (uint32_t)(jm->slot_cap - 1);
    uint32_t pos = h & mask;
    for (;;) {
        int32_t idx = jm->slots[pos];
        if (idx == -1) return 0;
        if (idx >= 0) {
            JossMapEntry* e = &jm->entries[idx];
            if (e->key && (e->key == key || (e->hash == h && strcmp(e->key, key) == 0))) return 1;
        }
        pos = (pos + 1U) & mask;
    }
}

bool joss_str_eq(const char* a, const char* b) {
    size_t bla = 0, blb = 0;
    const uint8_t* bda = joss_bytes_unwrap(a, &bla);
    const uint8_t* bdb = joss_bytes_unwrap(b, &blb);
    if (bda || bdb) {
        if (!bda) {
            a = unbox_cstr(a);
            bda = (const uint8_t*)a;
            bla = a ? strlen(a) : 0;
        }
        if (!bdb) {
            b = unbox_cstr(b);
            bdb = (const uint8_t*)b;
            blb = b ? strlen(b) : 0;
        }
        if (bla != blb) return false;
        if (bla == 0) return true;
        return memcmp(bda, bdb, bla) == 0;
    }
    a = unbox_cstr(a);
    b = unbox_cstr(b);
    if (a == b) return true;
    if (!a || !b) return false;
    return strcmp(a, b) == 0;
}

bool joss_is_arr_ptr(int64_t v) {
    uintptr_t u = (uintptr_t)(uint64_t)v;
    uintptr_t mn = atomic_load_explicit(&g_joss_arr_min, memory_order_acquire);
    uintptr_t mx = atomic_load_explicit(&g_joss_arr_max, memory_order_acquire);
    if (u == 0 || (u & 7U) != 0 || u < mn || u > mx) return false;
    return ((const JossArray*)u)->magic == JOSS_ARR_MAGIC;
}

bool joss_is_map_ptr(int64_t v) {
    uintptr_t u = (uintptr_t)(uint64_t)v;
    uintptr_t mn = atomic_load_explicit(&g_joss_map_min, memory_order_acquire);
    uintptr_t mx = atomic_load_explicit(&g_joss_map_max, memory_order_acquire);
    if (u == 0 || (u & 7U) != 0 || u < mn || u > mx) return false;
    return ((const JossMap*)u)->magic == JOSS_MAP_MAGIC;
}

#define JOSS_MAX_TRY_DEPTH 32
static _Thread_local jmp_buf     g_joss_try_stack[JOSS_MAX_TRY_DEPTH];
static _Thread_local int         g_joss_try_trace_depth[JOSS_MAX_TRY_DEPTH];
static _Thread_local int         g_joss_try_depth = 0;
static _Thread_local const char* g_joss_last_exc  = NULL;

void joss_try_reset(void) {
    g_joss_try_depth = 0;
    g_joss_last_exc = NULL;
    g_joss_trace_depth = 0;
}

void* joss_try_push(void) {
    if (g_joss_try_depth >= JOSS_MAX_TRY_DEPTH) {
        joss_panic("JOSS-EXC-001: try/catch nesting depth exceeded");
    }
    g_joss_try_trace_depth[g_joss_try_depth] = g_joss_trace_depth;
    return (void*)&g_joss_try_stack[g_joss_try_depth++];
}

void joss_try_pop(void) {
    if (g_joss_try_depth > 0) {
        g_joss_try_depth--;
    }
}

const char* joss_catch_msg(void) {
    return g_joss_last_exc ? g_joss_last_exc : "";
}

static void joss_unwind_if_trying(const char* msg) {
    if (g_joss_try_depth > 0) {
        g_joss_last_exc = msg ? msg : "Joss Runtime Panic";
        g_joss_try_depth--;
        g_joss_trace_depth = g_joss_try_trace_depth[g_joss_try_depth];
        longjmp(g_joss_try_stack[g_joss_try_depth], 1);
    }
}

void joss_throw(const char* msg) {
    joss_unwind_if_trying(msg ? msg : "Joss Exception");
    joss_panic(msg ? msg : "Joss Exception");
}

/* =========================================================================
 * Lexical Closure Environment Table (TLS + Global Cross-Thread Fallback)
 * ========================================================================= */
#define JOSS_TLS_CLOSURE_SLOTS    64
#define JOSS_GLOBAL_CLOSURE_SLOTS 256

typedef struct {
    void* fn_ptr;
    void* env_map;
} JossClosureEnvSlot;

static _Thread_local JossClosureEnvSlot g_tls_closure_envs[JOSS_TLS_CLOSURE_SLOTS];
static _Thread_local int                g_tls_closure_env_count = 0;

static JossClosureEnvSlot g_global_closure_envs[JOSS_GLOBAL_CLOSURE_SLOTS];
static int                g_global_closure_env_count = 0;

void joss_closure_env_set(void* fn_ptr, void* env_map) {
    fn_ptr = (void*)(uintptr_t)joss_unbox_value((int64_t)(uintptr_t)fn_ptr);
    env_map = (void*)(uintptr_t)joss_unbox_value((int64_t)(uintptr_t)env_map);
    if (!fn_ptr || !env_map) return;

    int found_tls = -1;
    for (int i = g_tls_closure_env_count - 1; i >= 0; i--) {
        if (g_tls_closure_envs[i].fn_ptr == fn_ptr) {
            found_tls = i;
            break;
        }
    }
    if (found_tls >= 0) {
        g_tls_closure_envs[found_tls].env_map = env_map;
    } else if (g_tls_closure_env_count < JOSS_TLS_CLOSURE_SLOTS) {
        g_tls_closure_envs[g_tls_closure_env_count].fn_ptr = fn_ptr;
        g_tls_closure_envs[g_tls_closure_env_count].env_map = env_map;
        g_tls_closure_env_count++;
    } else {
        g_tls_closure_envs[JOSS_TLS_CLOSURE_SLOTS - 1].fn_ptr = fn_ptr;
        g_tls_closure_envs[JOSS_TLS_CLOSURE_SLOTS - 1].env_map = env_map;
    }

    joss_global_lock(JOSS_LOCK_GENERAL);
    int found_glob = -1;
    for (int i = g_global_closure_env_count - 1; i >= 0; i--) {
        if (g_global_closure_envs[i].fn_ptr == fn_ptr) {
            found_glob = i;
            break;
        }
    }
    if (found_glob >= 0) {
        g_global_closure_envs[found_glob].env_map = env_map;
    } else if (g_global_closure_env_count < JOSS_GLOBAL_CLOSURE_SLOTS) {
        g_global_closure_envs[g_global_closure_env_count].fn_ptr = fn_ptr;
        g_global_closure_envs[g_global_closure_env_count].env_map = env_map;
        g_global_closure_env_count++;
    } else {
        g_global_closure_envs[JOSS_GLOBAL_CLOSURE_SLOTS - 1].fn_ptr = fn_ptr;
        g_global_closure_envs[JOSS_GLOBAL_CLOSURE_SLOTS - 1].env_map = env_map;
    }
    joss_global_unlock(JOSS_LOCK_GENERAL);
}

void* joss_closure_env_get(void* fn_ptr) {
    fn_ptr = (void*)(uintptr_t)joss_unbox_value((int64_t)(uintptr_t)fn_ptr);
    if (fn_ptr) {
        for (int i = g_tls_closure_env_count - 1; i >= 0; i--) {
            if (g_tls_closure_envs[i].fn_ptr == fn_ptr && g_tls_closure_envs[i].env_map) {
                return g_tls_closure_envs[i].env_map;
            }
        }
        joss_global_lock(JOSS_LOCK_GENERAL);
        void* found = NULL;
        for (int i = g_global_closure_env_count - 1; i >= 0; i--) {
            if (g_global_closure_envs[i].fn_ptr == fn_ptr && g_global_closure_envs[i].env_map) {
                found = g_global_closure_envs[i].env_map;
                break;
            }
        }
        joss_global_unlock(JOSS_LOCK_GENERAL);
        if (found) return found;
    }
    return joss_map_new();
}

void joss_closure_env_tls_reset(void) {
    g_tls_closure_env_count = 0;
}

/* =========================================================================
 * Schema DB Bridge Hooks (shared between joss_db_rt.c and joss_web_rt.c)
 * ========================================================================= */
JossSchemaDbQueryFn g_joss_schema_db_query = NULL;
JossSchemaDbExecFn  g_joss_schema_db_exec  = NULL;

void joss_register_schema_db(JossSchemaDbQueryFn q, JossSchemaDbExecFn e) {
    g_joss_schema_db_query = q;
    g_joss_schema_db_exec  = e;
}

/* =========================================================================
 * Mini Garbage Collector (Conservative Mark-and-Sweep + Root Registry)
 * ========================================================================= */
#define JOSS_GC_DEFAULT_THRESHOLD (32U * 1024U * 1024U) /* 32 MB */
#define JOSS_GC_MAX_ROOTS         4096

typedef struct JossGCHeader {
    struct JossGCHeader* next;
    size_t               size;
    uint32_t             kind;
    uint32_t             marked;
} JossGCHeader;

static JossGCHeader* g_gc_head          = NULL;
static void*         g_gc_stack_bottom  = NULL;
static bool          g_gc_multithreaded = false;
static bool          g_gc_in_collect    = false;
static size_t        g_gc_objects_live  = 0;
static size_t        g_gc_bytes_live    = 0;
static size_t        g_gc_total_allocs  = 0;
static size_t        g_gc_total_freed   = 0;
static size_t        g_gc_collections   = 0;
static size_t        g_gc_threshold     = JOSS_GC_DEFAULT_THRESHOLD;

static void**      g_gc_root_storage[JOSS_GC_MAX_ROOTS];
static void***     g_gc_roots      = g_gc_root_storage;
static size_t      g_gc_root_count = 0;
static atomic_flag g_gc_roots_lock = ATOMIC_FLAG_INIT;

typedef int64_t (*JossGCThresholdPolicy)(int64_t);
typedef int64_t (*JossGCManagePolicy)(int64_t, int64_t, int64_t);
typedef int64_t (*JossGCSweepPolicy)(int64_t, int64_t, int64_t, int64_t);
typedef int64_t (*JossGCTracePolicy)(int64_t);
typedef int64_t (*JossGCAllocPolicy)(int64_t, int64_t, int64_t, int64_t, int64_t, int64_t);
typedef int64_t (*JossGCCollectPolicy)(int64_t, int64_t, int64_t, int64_t, int64_t);
typedef int64_t (*JossGCMarkPolicy)(int64_t, int64_t);
typedef int64_t (*JossGCScanPolicy)(int64_t, int64_t, int64_t);
typedef int64_t (*JossGCRootsPolicy)(int64_t, int64_t, int64_t, int64_t, int64_t, int64_t, int64_t);
static JossGCThresholdPolicy g_gc_threshold_policy = NULL;
static JossGCManagePolicy g_gc_manage_policy = NULL;
static JossGCSweepPolicy g_gc_sweep_policy = NULL;
static JossGCTracePolicy g_gc_trace_policy = NULL;
static JossGCAllocPolicy g_gc_alloc_policy = NULL;
static JossGCCollectPolicy g_gc_collect_policy = NULL;
static JossGCMarkPolicy g_gc_mark_policy = NULL;
static JossGCScanPolicy g_gc_scan_policy = NULL;
static JossGCRootsPolicy g_gc_roots_policy = NULL;

void joss_gc_set_policy(JossGCThresholdPolicy policy) {
    g_gc_threshold_policy = policy;
}

void joss_gc_set_manage_policy(JossGCManagePolicy policy) {
    g_gc_manage_policy = policy;
}

void joss_gc_set_sweep_policy(JossGCSweepPolicy policy) {
    g_gc_sweep_policy = policy;
}

void joss_gc_set_trace_policy(JossGCTracePolicy policy) {
    g_gc_trace_policy = policy;
}

void joss_gc_set_alloc_policy(JossGCAllocPolicy policy) {
    g_gc_alloc_policy = policy;
}

void joss_gc_set_collect_policy(JossGCCollectPolicy policy) {
    g_gc_collect_policy = policy;
}

void joss_gc_set_mark_policy(JossGCMarkPolicy policy) {
    g_gc_mark_policy = policy;
}

void joss_gc_set_scan_policy(JossGCScanPolicy policy) {
    g_gc_scan_policy = policy;
}

void joss_gc_set_roots_policy(JossGCRootsPolicy policy) {
    g_gc_roots_policy = policy;
}

static bool joss_gc_should_collect_now(void) {
    if (g_gc_collect_policy) {
        return g_gc_collect_policy((int64_t)g_gc_bytes_live, (int64_t)g_gc_threshold,
                                   g_gc_in_collect ? 1 : 0, g_gc_multithreaded ? 1 : 0,
                                   (int64_t)(uintptr_t)g_gc_stack_bottom) != 0;
    }
    return false;
}

static bool joss_gc_should_manage(void) {
    if (g_gc_manage_policy) {
        return g_gc_manage_policy((int64_t)(uintptr_t)g_gc_stack_bottom,
                                  g_gc_multithreaded ? 1 : 0,
                                  g_gc_in_collect ? 1 : 0) != 0;
    }
    return false;
}

void joss_gc_init(void* stack_bottom) {
    if (stack_bottom && !g_gc_stack_bottom) {
        g_gc_stack_bottom = stack_bottom;
    }
}

void joss_gc_add_root(void** root_slot) {
    if (!root_slot) return;
    while (atomic_flag_test_and_set_explicit(&g_gc_roots_lock, memory_order_acquire)) {
        /* spin */
    }
    if (g_gc_root_count >= JOSS_GC_MAX_ROOTS) {
        atomic_flag_clear_explicit(&g_gc_roots_lock, memory_order_release);
        return;
    }
    for (size_t i = 0; i < g_gc_root_count; i++) {
        if (g_gc_roots[i] == root_slot) {
            atomic_flag_clear_explicit(&g_gc_roots_lock, memory_order_release);
            return;
        }
    }
    g_gc_roots[g_gc_root_count++] = root_slot;
    atomic_flag_clear_explicit(&g_gc_roots_lock, memory_order_release);
}

void joss_gc_set_threshold(size_t bytes) {
    if (bytes < 65536) bytes = 65536;
    g_gc_threshold = bytes;
}

void joss_gc_set_multithreaded(bool enabled) {
    g_gc_multithreaded = enabled;
}

void joss_gc_stats(JossGCStats* out) {
    if (!out) return;
    out->objects_live    = g_gc_objects_live;
    out->bytes_live      = g_gc_bytes_live;
    out->total_allocs    = g_gc_total_allocs;
    out->total_freed     = g_gc_total_freed;
    out->collections     = g_gc_collections;
    out->threshold_bytes = g_gc_threshold;
}

#if defined(__GNUC__) || defined(__clang__)
__attribute__((no_sanitize("address")))
#endif
static void gc_scan_range(const void* start, const void* end) {
    (void)g_gc_scan_policy((int64_t)(uintptr_t)g_gc_head,
                           (int64_t)(uintptr_t)start,
                           (int64_t)(uintptr_t)end);
}

#if defined(__GNUC__) || defined(__clang__)
__attribute__((noinline))
#endif
size_t joss_gc_collect(void) {
    if (!g_gc_stack_bottom || g_gc_multithreaded || g_gc_in_collect || !g_gc_head ||
        !g_gc_scan_policy || !g_gc_roots_policy || !g_gc_trace_policy ||
        !g_gc_sweep_policy || !g_gc_threshold_policy) {
        return 0;
    }
    g_gc_in_collect = true;

    /* 1. Spill callee-saved CPU registers to stack via portable setjmp */
    jmp_buf regs;
    (void)setjmp(regs);
    gc_scan_range(&regs, (const uint8_t*)&regs + sizeof(regs));

    /* 2. Conservatively scan C stack from current frame to stack bottom */
#if defined(__GNUC__) || defined(__clang__)
    const void* stack_top = __builtin_frame_address(0);
#else
    volatile uintptr_t stack_top_marker = 0;
    const void* stack_top = (const void*)&stack_top_marker;
#endif
    gc_scan_range(stack_top, g_gc_stack_bottom);

    /* 3-4. Root registry and closure layout traversal live in Joss. */
    (void)g_gc_roots_policy((int64_t)(uintptr_t)g_gc_head,
                            (int64_t)(uintptr_t)g_gc_roots,
                            (int64_t)g_gc_root_count,
                            (int64_t)(uintptr_t)g_tls_closure_envs,
                            (int64_t)g_tls_closure_env_count,
                            (int64_t)(uintptr_t)g_global_closure_envs,
                            (int64_t)g_global_closure_env_count);

    /* 5. Transitive mark phase: object graph semantics live in Joss. */
    (void)g_gc_trace_policy((int64_t)(uintptr_t)g_gc_head);

    /* 6. Sweep phase: compiled programs delegate ownership/accounting to Joss. */
    int64_t swept = g_gc_sweep_policy((int64_t)(uintptr_t)&g_gc_head,
                                      (int64_t)(uintptr_t)&g_gc_objects_live,
                                      (int64_t)(uintptr_t)&g_gc_bytes_live,
                                      (int64_t)(uintptr_t)&g_gc_total_freed);
    size_t freed_count = swept > 0 ? (size_t)swept : 0;

    g_gc_collections++;
    int64_t live = g_gc_bytes_live > INT64_MAX ? INT64_MAX : (int64_t)g_gc_bytes_live;
    g_gc_threshold = (size_t)g_gc_threshold_policy(live);
    g_gc_in_collect = false;
    return freed_count;
}

static void* joss_gc_alloc(uint32_t kind, size_t size) {
    if (joss_gc_should_collect_now()) {
        (void)joss_gc_collect();
    }
    if (!g_gc_alloc_policy) joss_panic("Joss Mini GC policy is not registered");
    int64_t payload = g_gc_alloc_policy((int64_t)kind, (int64_t)(size ? size : 1),
                                        (int64_t)(uintptr_t)&g_gc_head,
                                        (int64_t)(uintptr_t)&g_gc_objects_live,
                                        (int64_t)(uintptr_t)&g_gc_bytes_live,
                                        (int64_t)(uintptr_t)&g_gc_total_allocs);
    if (payload == 0 && !g_gc_in_collect && !g_gc_multithreaded && g_gc_stack_bottom) {
        (void)joss_gc_collect();
        payload = g_gc_alloc_policy((int64_t)kind, (int64_t)(size ? size : 1),
                                    (int64_t)(uintptr_t)&g_gc_head,
                                    (int64_t)(uintptr_t)&g_gc_objects_live,
                                    (int64_t)(uintptr_t)&g_gc_bytes_live,
                                    (int64_t)(uintptr_t)&g_gc_total_allocs);
    }
    if (payload == 0) joss_panic("out of memory in Joss Mini GC");
    return (void*)(uintptr_t)payload;
}

#if defined(_WIN32)
#include <psapi.h>
#elif defined(__APPLE__)
#include <mach/mach.h>
#elif defined(__unix__)
#include <unistd.h>
#endif

int64_t joss_memory_rss_raw(void) {
#if defined(_WIN32)
    PROCESS_MEMORY_COUNTERS pmc;
    if (GetProcessMemoryInfo(GetCurrentProcess(), &pmc, sizeof(pmc))) {
        return (int64_t)pmc.WorkingSetSize;
    }
    return 4 * 1024 * 1024;
#elif defined(__APPLE__)
    mach_task_basic_info_data_t info;
    mach_msg_type_number_t count = MACH_TASK_BASIC_INFO_COUNT;
    if (task_info(mach_task_self(), MACH_TASK_BASIC_INFO, (task_info_t)&info, &count) == KERN_SUCCESS) {
        return (int64_t)info.resident_size;
    }
    return 4 * 1024 * 1024;
#elif defined(__unix__)
    JOSS_AUTO_FILE FILE* f = fopen("/proc/self/statm", "r");
    if (f) {
        long pages = 0;
        long resident = 0;
        if (fscanf(f, "%ld %ld", &pages, &resident) == 2) {
            return (int64_t)resident * (int64_t)sysconf(_SC_PAGESIZE);
        }
    }
    return 4 * 1024 * 1024;
#else
    return 4 * 1024 * 1024;
#endif
}

int64_t joss_memory_arena_used_raw(void) {
    return (int64_t)joss_req_arena_bytes_used();
}

int64_t joss_memory_gc_stat_raw(int64_t index) {
    JossGCStats st;
    joss_gc_stats(&st);
    switch (index) {
        case 0: return (int64_t)st.objects_live;
        case 1: return (int64_t)st.bytes_live;
        case 2: return (int64_t)st.total_allocs;
        case 3: return (int64_t)st.total_freed;
        case 4: return (int64_t)st.collections;
        case 5: return (int64_t)st.threshold_bytes;
        default: return 0;
    }
}

int64_t joss_memory_gc_collect_raw(void) {
    return (int64_t)joss_gc_collect();
}

int64_t joss_memory_trim_raw(void) {
    return 0;
}

/* Temporary layout reader. The size policy is exposed through the Joss owner;
 * this raw helper disappears with the value-layout migration in Phase 2. */
int64_t joss_memory_size_of_raw(int64_t val) {
    if (val == 0) return 0;
    size_t blen = 0;
    if (joss_bytes_unwrap((const void*)(uintptr_t)val, &blen)) {
        return (int64_t)(sizeof(JossBoxedValue) + sizeof(JossBytesBuf) + blen + 1);
    }
    if (joss_is_arr_ptr(val)) {
        const JossArray* a = (const JossArray*)(uintptr_t)(uint64_t)val;
        return (int64_t)(sizeof(JossArray) + (size_t)a->cap * sizeof(int64_t));
    }
    if (joss_is_nominal_ptr(val)) {
        const JossNominalObj* o = (const JossNominalObj*)(uintptr_t)(uint64_t)val;
        int64_t base = (int64_t)(sizeof(JossNominalObj) + (size_t)o->num_fields * sizeof(int64_t));
        if (o->overflow_map) base += joss_memory_size_of_raw((int64_t)(uintptr_t)o->overflow_map);
        return base;
    }
    if (joss_is_map_ptr(val)) {
        const JossMap* m = (const JossMap*)(uintptr_t)(uint64_t)val;
        size_t sz = sizeof(JossMap);
        if (m->entries && m->entries != m->inline_entries) sz += (size_t)m->entry_cap * sizeof(JossMapEntry);
        if (m->slots) sz += (size_t)m->slot_cap * sizeof(int32_t);
        return (int64_t)sz;
    }
    if (joss_is_boxed_ptr(val)) {
        const JossBoxedValue* b = (const JossBoxedValue*)(uintptr_t)(uint64_t)val;
        uint32_t tag = (uint32_t)(b->header & 0xFFFFFFFFULL);
        if (tag == JOSS_TAG_STRING && b->payload >= JOSS_MIN_PTR_ADDR) {
            return (int64_t)(sizeof(JossBoxedValue) + strlen((const char*)(uintptr_t)b->payload) + 1);
        }
        return (int64_t)sizeof(JossBoxedValue);
    }
    uint64_t u = (uint64_t)val;
    if (u >= JOSS_MIN_PTR_ADDR && (u >> JOSS_PTR_VA_BITS) == 0) {
        return (int64_t)(strlen((const char*)(uintptr_t)u) + 1);
    }
    return 8;
}

