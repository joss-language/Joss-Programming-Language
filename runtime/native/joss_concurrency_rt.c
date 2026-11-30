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

#define JOSS_USE_RAW_POLICY_MACROS 1
#include "joss_rt.h"

#include <stdlib.h>
#include <string.h>

#if defined(JOSS_HAS_RUST_RT)
typedef int64_t (*JossTaskFn)(void);
typedef int64_t (*JossRustTaskRunner)(int64_t);

#define JOSS_FUTURE_MAGIC UINT64_C(0x4A4F535346555452)
typedef struct {
    uint64_t magic;
    int64_t rust_handle;
    int64_t closure_ref;
} JossFutureBox;

extern bool    joss_rs_dp_get(int64_t fn_id, int64_t a0, int64_t a1, int64_t* out_val);
extern void    joss_rs_dp_put(int64_t fn_id, int64_t a0, int64_t a1, int64_t val);
extern int64_t joss_rs_async_spawn(JossRustTaskRunner runner, int64_t fn_handle, bool detached);
extern int64_t joss_rs_async_await(int64_t fut_handle);
extern int64_t joss_rs_make_chan(int64_t capacity);
extern int64_t joss_rs_send(int64_t ch_handle, int64_t val);
extern int64_t joss_rs_recv(int64_t ch_handle);
extern void    joss_rs_close(int64_t ch_handle);
extern int64_t joss_rs_mutex_new(void);
extern void    joss_rs_mutex_lock(int64_t handle);
extern void    joss_rs_mutex_unlock(int64_t handle);
extern int64_t joss_rs_rwmutex_new(void);
extern void    joss_rs_rwmutex_lock(int64_t handle);
extern void    joss_rs_rwmutex_unlock(int64_t handle);
extern void    joss_rs_rwmutex_rlock(int64_t handle);
extern void    joss_rs_rwmutex_runlock(int64_t handle);
extern void*   joss_rs_wg_new(void);
extern void    joss_rs_wg_add(void* wg, int64_t delta);
extern void    joss_rs_wg_wait(void* wg);

static int64_t joss_rs_task_trampoline(int64_t fn_handle) {
    int64_t res = 0;
    if (fn_handle != 0) {
        JossTaskFn real_fn = (JossTaskFn)joss_closure_prepare_call((void*)(uintptr_t)fn_handle);
        if (real_fn) {
            res = real_fn();
        }
        joss_closure_env_tls_reset();
    }
    return res;
}

bool joss_dp_get(int64_t fn_id, int64_t a0, int64_t a1, int64_t* out_val) {
    return joss_rs_dp_get(fn_id, a0, a1, out_val);
}
void joss_dp_put(int64_t fn_id, int64_t a0, int64_t a1, int64_t val) {
    joss_rs_dp_put(fn_id, a0, a1, val);
}
int64_t joss_async(int64_t fn_ptr) {
    joss_gc_set_multithreaded(true);
    int64_t rust_handle = joss_rs_async_spawn(joss_rs_task_trampoline, fn_ptr, false);
    if (!rust_handle) return 0;
    JossFutureBox* future = (JossFutureBox*)joss_policy_malloc(sizeof(JossFutureBox));
    if (!future) joss_panic("out of memory allocating Future owner");
    future->magic = JOSS_FUTURE_MAGIC;
    future->rust_handle = rust_handle;
    future->closure_ref = fn_ptr;
    return (int64_t)(uintptr_t)future;
}
void joss_async_detached(int64_t fn_ptr) {
    joss_gc_set_multithreaded(true);
    (void)joss_rs_async_spawn(joss_rs_task_trampoline, fn_ptr, true);
}
int64_t joss_await(int64_t fut_handle) {
    fut_handle = joss_unbox_value(fut_handle);
    uint64_t u = (uint64_t)fut_handle;
    if (u < JOSS_MIN_PTR_ADDR || (u >> JOSS_PTR_VA_BITS) != 0) return fut_handle;
    JossFutureBox* future = (JossFutureBox*)(uintptr_t)u;
    if (future->magic != JOSS_FUTURE_MAGIC || !future->rust_handle) {
        return joss_rs_async_await(fut_handle);
    }
    int64_t rust_handle = future->rust_handle;
    future->rust_handle = 0;
    int64_t result = joss_rs_async_await(rust_handle);
    future->magic = 0;
    future->closure_ref = 0;
    joss_policy_free(future);
    return result;
}
int64_t joss_make_chan(int64_t capacity) { return joss_rs_make_chan(capacity); }
void joss_send(int64_t ch_handle, int64_t val) {
    if (!ch_handle) joss_panic("JOSS-CHANNEL-001: send on null channel");
    if (!joss_rs_send(ch_handle, val)) joss_panic("JOSS-CHANNEL-001: send on closed channel");
}
int64_t joss_recv(int64_t ch_handle) { return joss_rs_recv(ch_handle); }
void joss_close(int64_t ch_handle) { joss_rs_close(ch_handle); }
int64_t fn_Mutex_new(void) { return joss_rs_mutex_new(); }
void fn_Mutex_lock(int64_t handle) { joss_rs_mutex_lock(handle); }
void fn_Mutex_unlock(int64_t handle) { joss_rs_mutex_unlock(handle); }
int64_t fn_RWMutex_new(void) { return joss_rs_rwmutex_new(); }
void fn_RWMutex_lock(int64_t handle) { joss_rs_rwmutex_lock(handle); }
void fn_RWMutex_unlock(int64_t handle) { joss_rs_rwmutex_unlock(handle); }
void fn_RWMutex_rLock(int64_t handle) { joss_rs_rwmutex_rlock(handle); }
void fn_RWMutex_rUnlock(int64_t handle) { joss_rs_rwmutex_runlock(handle); }
int64_t fn_WaitGroup_new(void) { return (int64_t)(uintptr_t)joss_rs_wg_new(); }
void fn_WaitGroup_add(int64_t handle, int64_t delta) { joss_rs_wg_add((void*)(uintptr_t)handle, delta); }
void fn_WaitGroup_done(int64_t handle) { joss_rs_wg_add((void*)(uintptr_t)handle, -1); }
void fn_WaitGroup_wait(int64_t handle) { joss_rs_wg_wait((void*)(uintptr_t)handle); }
#else

#if defined(__unix__) || defined(__APPLE__)
#include <pthread.h>
#include <unistd.h>
#define JOSS_HAS_PTHREADS 1
#endif

/* Auto-DP & async task scheduler are provided by Rust (`runtime/rust/src/concurrency.rs`). */
bool joss_dp_get(int64_t fn_id, int64_t a0, int64_t a1, int64_t* out_val) {
    (void)fn_id; (void)a0; (void)a1; (void)out_val;
    return false;
}
void joss_dp_put(int64_t fn_id, int64_t a0, int64_t a1, int64_t val) {
    (void)fn_id; (void)a0; (void)a1; (void)val;
}

typedef int64_t (*JossTaskFn)(void);

#if defined(JOSS_HAS_PTHREADS)

int64_t joss_async(int64_t fn_ptr) { (void)fn_ptr; return 0; }
void joss_async_detached(int64_t fn_ptr) { (void)fn_ptr; }
int64_t joss_await(int64_t fut_handle) { return fut_handle; }

/* =========================================================================
 * 3. Native Bounded Channels (make_chan / send / recv / close)
 * ========================================================================= */
typedef struct {
    pthread_mutex_t mu;
    pthread_cond_t  not_empty;
    pthread_cond_t  not_full;
    int64_t*        buf;
    int64_t         cap;
    int64_t         head;
    int64_t         tail;
    int64_t         count;
    bool            closed;
} JossChannel;

int64_t joss_make_chan(int64_t capacity) {
    if (capacity <= 0) capacity = 16;
    JossChannel* ch = (JossChannel*)calloc(1, sizeof(JossChannel));
    if (!ch) joss_panic("out of memory allocating channel");
    ch->buf = (int64_t*)calloc((size_t)capacity, sizeof(int64_t));
    if (!ch->buf) joss_panic("out of memory allocating channel buffer");
    ch->cap = capacity;
    pthread_mutex_init(&ch->mu, NULL);
    pthread_cond_init(&ch->not_empty, NULL);
    pthread_cond_init(&ch->not_full, NULL);
    return (int64_t)(uintptr_t)ch;
}

void joss_send(int64_t ch_handle, int64_t val) {
    JossChannel* ch = (JossChannel*)(uintptr_t)ch_handle;
    if (!ch) joss_panic("JOSS-CHANNEL-001: send on null channel");
    pthread_mutex_lock(&ch->mu);
    while (ch->count == ch->cap && !ch->closed) {
        pthread_cond_wait(&ch->not_full, &ch->mu);
    }
    if (ch->closed) {
        pthread_mutex_unlock(&ch->mu);
        joss_panic("JOSS-CHANNEL-001: send on closed channel");
    }
    ch->buf[ch->tail] = val;
    ch->tail = (ch->tail + 1) % ch->cap;
    ch->count++;
    pthread_cond_signal(&ch->not_empty);
    pthread_mutex_unlock(&ch->mu);
}

int64_t joss_recv(int64_t ch_handle) {
    JossChannel* ch = (JossChannel*)(uintptr_t)ch_handle;
    if (!ch) return 0;
    pthread_mutex_lock(&ch->mu);
    while (ch->count == 0 && !ch->closed) {
        pthread_cond_wait(&ch->not_empty, &ch->mu);
    }
    if (ch->count == 0 && ch->closed) {
        pthread_mutex_unlock(&ch->mu);
        return 0;
    }
    int64_t val = ch->buf[ch->head];
    ch->head = (ch->head + 1) % ch->cap;
    ch->count--;
    if (ch->closed && ch->count == 0 && ch->buf) {
        free(ch->buf);
        ch->buf = NULL;
    }
    pthread_cond_signal(&ch->not_full);
    pthread_mutex_unlock(&ch->mu);
    return val;
}

void joss_close(int64_t ch_handle) {
    JossChannel* ch = (JossChannel*)(uintptr_t)ch_handle;
    if (!ch) return;
    pthread_mutex_lock(&ch->mu);
    ch->closed = true;
    if (ch->count == 0 && ch->buf) {
        free(ch->buf);
        ch->buf = NULL;
    }
    pthread_cond_broadcast(&ch->not_empty);
    pthread_cond_broadcast(&ch->not_full);
    pthread_mutex_unlock(&ch->mu);
}

/* =========================================================================
 * 4. Native Mutex, RWMutex, and WaitGroup (POSIX)
 * ========================================================================= */
int64_t fn_Mutex_new(void) {
    pthread_mutex_t* m = (pthread_mutex_t*)calloc(1, sizeof(pthread_mutex_t));
    if (!m) joss_panic("JOSS-OOM: Mutex allocation failed");
    pthread_mutex_init(m, NULL);
    return (int64_t)(uintptr_t)m;
}

void fn_Mutex_lock(int64_t handle) {
    pthread_mutex_t* m = (pthread_mutex_t*)(uintptr_t)handle;
    if (m) pthread_mutex_lock(m);
}

void fn_Mutex_unlock(int64_t handle) {
    pthread_mutex_t* m = (pthread_mutex_t*)(uintptr_t)handle;
    if (m) pthread_mutex_unlock(m);
}

int64_t fn_RWMutex_new(void) {
    pthread_rwlock_t* rw = (pthread_rwlock_t*)calloc(1, sizeof(pthread_rwlock_t));
    if (!rw) joss_panic("JOSS-OOM: RWMutex allocation failed");
    pthread_rwlock_init(rw, NULL);
    return (int64_t)(uintptr_t)rw;
}

void fn_RWMutex_lock(int64_t handle) {
    pthread_rwlock_t* rw = (pthread_rwlock_t*)(uintptr_t)handle;
    if (rw) pthread_rwlock_wrlock(rw);
}

void fn_RWMutex_unlock(int64_t handle) {
    pthread_rwlock_t* rw = (pthread_rwlock_t*)(uintptr_t)handle;
    if (rw) pthread_rwlock_unlock(rw);
}

void fn_RWMutex_rLock(int64_t handle) {
    pthread_rwlock_t* rw = (pthread_rwlock_t*)(uintptr_t)handle;
    if (rw) pthread_rwlock_rdlock(rw);
}

void fn_RWMutex_rUnlock(int64_t handle) {
    pthread_rwlock_t* rw = (pthread_rwlock_t*)(uintptr_t)handle;
    if (rw) pthread_rwlock_unlock(rw);
}

typedef struct {
    pthread_mutex_t mu;
    pthread_cond_t  cv;
    int64_t         count;
} JossWaitGroup;

int64_t fn_WaitGroup_new(void) {
    JossWaitGroup* wg = (JossWaitGroup*)calloc(1, sizeof(JossWaitGroup));
    if (!wg) joss_panic("JOSS-OOM: WaitGroup allocation failed");
    pthread_mutex_init(&wg->mu, NULL);
    pthread_cond_init(&wg->cv, NULL);
    return (int64_t)(uintptr_t)wg;
}

void fn_WaitGroup_add(int64_t handle, int64_t delta) {
    JossWaitGroup* wg = (JossWaitGroup*)(uintptr_t)handle;
    if (!wg) return;
    pthread_mutex_lock(&wg->mu);
    wg->count += delta;
    if (wg->count <= 0) {
        wg->count = 0;
        pthread_cond_broadcast(&wg->cv);
    }
    pthread_mutex_unlock(&wg->mu);
}

void fn_WaitGroup_done(int64_t handle) {
    fn_WaitGroup_add(handle, -1);
}

void fn_WaitGroup_wait(int64_t handle) {
    JossWaitGroup* wg = (JossWaitGroup*)(uintptr_t)handle;
    if (!wg) return;
    pthread_mutex_lock(&wg->mu);
    while (wg->count > 0) {
        pthread_cond_wait(&wg->cv, &wg->mu);
    }
    pthread_mutex_unlock(&wg->mu);
}

#elif defined(_WIN32)

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>

int64_t joss_async(int64_t fn_ptr) { (void)fn_ptr; return 0; }
void joss_async_detached(int64_t fn_ptr) { (void)fn_ptr; }
int64_t joss_await(int64_t fut_handle) { return fut_handle; }

typedef struct JossWinChannel {
    CRITICAL_SECTION   cs;
    CONDITION_VARIABLE not_empty;
    CONDITION_VARIABLE not_full;
    int64_t*           buf;
    int64_t            cap;
    int64_t            head;
    int64_t            tail;
    int64_t            count;
    bool               closed;
} JossWinChannel;

int64_t joss_make_chan(int64_t capacity) {
    if (capacity < 0) joss_panic("JOSS-CHANNEL-002: invalid negative channel capacity");
    if (capacity == 0) capacity = 1;
    JossWinChannel* ch = (JossWinChannel*)calloc(1, sizeof(JossWinChannel));
    if (!ch) joss_panic("JOSS-OOM: channel allocation failed");
    ch->buf = (int64_t*)calloc((size_t)capacity, sizeof(int64_t));
    ch->cap = capacity;
    InitializeCriticalSection(&ch->cs);
    InitializeConditionVariable(&ch->not_empty);
    InitializeConditionVariable(&ch->not_full);
    return (int64_t)(uintptr_t)ch;
}

void joss_send(int64_t ch_handle, int64_t val) {
    JossWinChannel* ch = (JossWinChannel*)(uintptr_t)ch_handle;
    if (!ch) return;
    EnterCriticalSection(&ch->cs);
    while (ch->count == ch->cap && !ch->closed) {
        SleepConditionVariableCS(&ch->not_full, &ch->cs, INFINITE);
    }
    if (ch->closed) {
        LeaveCriticalSection(&ch->cs);
        joss_panic("JOSS-CHANNEL-001: send on closed channel");
    }
    ch->buf[ch->tail] = val;
    ch->tail = (ch->tail + 1) % ch->cap;
    ch->count++;
    WakeConditionVariable(&ch->not_empty);
    LeaveCriticalSection(&ch->cs);
}

int64_t joss_recv(int64_t ch_handle) {
    JossWinChannel* ch = (JossWinChannel*)(uintptr_t)ch_handle;
    if (!ch) return 0;
    EnterCriticalSection(&ch->cs);
    while (ch->count == 0 && !ch->closed) {
        SleepConditionVariableCS(&ch->not_empty, &ch->cs, INFINITE);
    }
    if (ch->count == 0 && ch->closed) {
        LeaveCriticalSection(&ch->cs);
        return 0;
    }
    int64_t val = ch->buf[ch->head];
    ch->head = (ch->head + 1) % ch->cap;
    ch->count--;
    if (ch->closed && ch->count == 0 && ch->buf) {
        free(ch->buf);
        ch->buf = NULL;
    }
    WakeConditionVariable(&ch->not_full);
    LeaveCriticalSection(&ch->cs);
    return val;
}

void joss_close(int64_t ch_handle) {
    JossWinChannel* ch = (JossWinChannel*)(uintptr_t)ch_handle;
    if (!ch) return;
    EnterCriticalSection(&ch->cs);
    ch->closed = true;
    if (ch->count == 0 && ch->buf) {
        free(ch->buf);
        ch->buf = NULL;
    }
    WakeAllConditionVariable(&ch->not_empty);
    WakeAllConditionVariable(&ch->not_full);
    LeaveCriticalSection(&ch->cs);
}

int64_t fn_Mutex_new(void) {
    CRITICAL_SECTION* cs = (CRITICAL_SECTION*)calloc(1, sizeof(CRITICAL_SECTION));
    if (!cs) joss_panic("JOSS-OOM: Mutex allocation failed");
    InitializeCriticalSection(cs);
    return (int64_t)(uintptr_t)cs;
}
void fn_Mutex_lock(int64_t handle) {
    CRITICAL_SECTION* cs = (CRITICAL_SECTION*)(uintptr_t)handle;
    if (cs) EnterCriticalSection(cs);
}
void fn_Mutex_unlock(int64_t handle) {
    CRITICAL_SECTION* cs = (CRITICAL_SECTION*)(uintptr_t)handle;
    if (cs) LeaveCriticalSection(cs);
}

int64_t fn_RWMutex_new(void) {
    SRWLOCK* rw = (SRWLOCK*)calloc(1, sizeof(SRWLOCK));
    if (!rw) joss_panic("JOSS-OOM: RWMutex allocation failed");
    InitializeSRWLock(rw);
    return (int64_t)(uintptr_t)rw;
}
void fn_RWMutex_lock(int64_t handle) {
    SRWLOCK* rw = (SRWLOCK*)(uintptr_t)handle;
    if (rw) AcquireSRWLockExclusive(rw);
}
void fn_RWMutex_unlock(int64_t handle) {
    SRWLOCK* rw = (SRWLOCK*)(uintptr_t)handle;
    if (rw) ReleaseSRWLockExclusive(rw);
}
void fn_RWMutex_rLock(int64_t handle) {
    SRWLOCK* rw = (SRWLOCK*)(uintptr_t)handle;
    if (rw) AcquireSRWLockShared(rw);
}
void fn_RWMutex_rUnlock(int64_t handle) {
    SRWLOCK* rw = (SRWLOCK*)(uintptr_t)handle;
    if (rw) ReleaseSRWLockShared(rw);
}

typedef struct {
    CRITICAL_SECTION   cs;
    CONDITION_VARIABLE cv;
    int64_t            count;
} JossWinWaitGroup;

int64_t fn_WaitGroup_new(void) {
    JossWinWaitGroup* wg = (JossWinWaitGroup*)calloc(1, sizeof(JossWinWaitGroup));
    if (!wg) joss_panic("JOSS-OOM: WaitGroup allocation failed");
    InitializeCriticalSection(&wg->cs);
    InitializeConditionVariable(&wg->cv);
    return (int64_t)(uintptr_t)wg;
}
void fn_WaitGroup_add(int64_t handle, int64_t delta) {
    JossWinWaitGroup* wg = (JossWinWaitGroup*)(uintptr_t)handle;
    if (!wg) return;
    EnterCriticalSection(&wg->cs);
    wg->count += delta;
    if (wg->count <= 0) {
        wg->count = 0;
        WakeAllConditionVariable(&wg->cv);
    }
    LeaveCriticalSection(&wg->cs);
}
void fn_WaitGroup_done(int64_t handle) { fn_WaitGroup_add(handle, -1); }
void fn_WaitGroup_wait(int64_t handle) {
    JossWinWaitGroup* wg = (JossWinWaitGroup*)(uintptr_t)handle;
    if (!wg) return;
    EnterCriticalSection(&wg->cs);
    while (wg->count > 0) {
        SleepConditionVariableCS(&wg->cv, &wg->cs, INFINITE);
    }
    LeaveCriticalSection(&wg->cs);
}

#else

int64_t joss_async(int64_t fn_ptr) {
    JossTaskFn fn = (JossTaskFn)(uintptr_t)joss_closure_prepare_call((void*)(uintptr_t)fn_ptr);
    int64_t res = fn ? fn() : 0;
    joss_closure_env_tls_reset();
    return res;
}
void    joss_async_detached(int64_t fn_ptr) { (void)joss_async(fn_ptr); }
int64_t joss_await(int64_t val) { return val; }
int64_t joss_make_chan(int64_t capacity) { (void)capacity; return 0; }
void    joss_send(int64_t ch, int64_t val) { (void)ch; (void)val; }
int64_t joss_recv(int64_t ch) { (void)ch; return 0; }
void    joss_close(int64_t ch) { (void)ch; }
int64_t fn_Mutex_new(void) { return 0; }
void    fn_Mutex_lock(int64_t h) { (void)h; }
void    fn_Mutex_unlock(int64_t h) { (void)h; }
int64_t fn_RWMutex_new(void) { return 0; }
void    fn_RWMutex_lock(int64_t h) { (void)h; }
void    fn_RWMutex_unlock(int64_t h) { (void)h; }
void    fn_RWMutex_rLock(int64_t h) { (void)h; }
void    fn_RWMutex_rUnlock(int64_t h) { (void)h; }
int64_t fn_WaitGroup_new(void) { return 0; }
void    fn_WaitGroup_add(int64_t h, int64_t d) { (void)h; (void)d; }
void    fn_WaitGroup_done(int64_t h) { (void)h; }
void    fn_WaitGroup_wait(int64_t h) { (void)h; }

#endif
#endif /* JOSS_HAS_RUST_RT */
