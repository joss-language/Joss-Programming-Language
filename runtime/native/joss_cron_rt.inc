/* =========================================================================
 * Cron Scheduler & Background Ticker (5-field RFC/Vixie Cron)
 * ========================================================================= */
#define JOSS_MAX_CRON_JOBS 64

typedef void (*JossCronCallbackFn)(void);
typedef void (*JossCronRunner)(int64_t);

typedef struct {
    bool    active;
    char*   expr;
    void*   callback_raw;
    JossCronRunner runner;
    int64_t last_run_minute;
} JossCronJob;

static JossCronJob g_joss_cron_jobs[JOSS_MAX_CRON_JOBS];
static int         g_joss_cron_count = 0;
static atomic_flag g_joss_cron_ticker_started = ATOMIC_FLAG_INIT;

#if defined(JOSS_HAS_RUST_RT)
extern int64_t joss_rs_cron_matches(const char* expr, int64_t minute, int64_t hour, int64_t day, int64_t month, int64_t weekday);

static bool joss_cron_eval(const char* expr, const struct tm* tm_val, bool* out_valid) {
    if (out_valid) *out_valid = false;
    if (!expr) return false;
    while (*expr && isspace((unsigned char)*expr)) expr++;
    if (!*expr) return false;
    const char* canonical = expr;
    if (strcasecmp(expr, "hourly") == 0 || strcasecmp(expr, "@hourly") == 0) canonical = "0 * * * *";
    else if (strcasecmp(expr, "daily") == 0 || strcasecmp(expr, "@daily") == 0) canonical = "0 0 * * *";
    else if (strcasecmp(expr, "weekly") == 0 || strcasecmp(expr, "@weekly") == 0) canonical = "0 0 * * 0";
    else if (strcasecmp(expr, "monthly") == 0 || strcasecmp(expr, "@monthly") == 0) canonical = "0 0 1 * *";
    else if (strcasecmp(expr, "yearly") == 0 || strcasecmp(expr, "@yearly") == 0 || strcasecmp(expr, "@annually") == 0) canonical = "0 0 1 1 *";
    /* Count whitespace-separated fields (must be exactly 5) */
    int nf = 0;
    const char* p = canonical;
    while (*p) {
        while (*p && isspace((unsigned char)*p)) p++;
        if (!*p) break;
        nf++;
        while (*p && !isspace((unsigned char)*p)) p++;
    }
    if (nf != 5) return false;
    int64_t min_v = tm_val ? (int64_t)tm_val->tm_min : 0;
    int64_t hour_v = tm_val ? (int64_t)tm_val->tm_hour : 0;
    int64_t dom_v = tm_val ? (int64_t)tm_val->tm_mday : 1;
    int64_t mon_v = tm_val ? (int64_t)(tm_val->tm_mon + 1) : 1;
    int64_t dow_v = tm_val ? (int64_t)tm_val->tm_wday : 0;
    int64_t res = joss_rs_cron_matches(canonical, min_v, hour_v, dom_v, mon_v, dow_v);
    if (out_valid) *out_valid = true;
    return tm_val ? (res == 1) : true;
}
#else
static bool joss_cron_eval(const char* expr, const struct tm* tm_val, bool* out_valid) {
    (void)expr;
    (void)tm_val;
    if (out_valid) *out_valid = false;
    return false;
}
#endif /* JOSS_HAS_RUST_RT */

static int64_t joss_cron_tick_once(bool force_due) {
    time_t now = time(NULL);
    struct tm tm_now;
#if defined(_WIN32)
    localtime_s(&tm_now, &now);
#else
    localtime_r(&now, &tm_now);
#endif
    int64_t cur_min = (int64_t)(now / 60);

    JossCronJob due[JOSS_MAX_CRON_JOBS];
    int due_count = 0;

    joss_global_lock(JOSS_LOCK_CRON);
    for (int i = 0; i < g_joss_cron_count; i++) {
        JossCronJob* job = &g_joss_cron_jobs[i];
        if (!job->active || !job->callback_raw || !job->expr) continue;
        bool valid = false;
        if (joss_cron_eval(job->expr, &tm_now, &valid) && valid) {
            if (force_due || job->last_run_minute != cur_min) {
                job->last_run_minute = cur_min;
                if (due_count < JOSS_MAX_CRON_JOBS) {
                    due[due_count++] = *job;
                }
            }
        }
    }
    joss_global_unlock(JOSS_LOCK_CRON);

    for (int i = 0; i < due_count; i++) {
        if (due[i].runner) due[i].runner((int64_t)(uintptr_t)due[i].callback_raw);
    }
    return (int64_t)due_count;
}

#if defined(_WIN32)
static unsigned __stdcall joss_cron_ticker_main(void* arg) {
    (void)arg;
    for (;;) {
        Sleep(1000);
        (void)joss_cron_tick_once(false);
    }
    return 0;
}
#elif defined(__unix__) || defined(__APPLE__)
static void* joss_cron_ticker_main(void* arg) {
    (void)arg;
    for (;;) {
        sleep(1);
        (void)joss_cron_tick_once(false);
    }
    return NULL;
}
#endif

static void joss_cron_ensure_ticker_started(void) {
    if (!atomic_flag_test_and_set(&g_joss_cron_ticker_started)) {
#if defined(_WIN32)
        uintptr_t th = _beginthreadex(NULL, 0, joss_cron_ticker_main, NULL, 0, NULL);
        if (th != 0) CloseHandle((HANDLE)th);
#elif defined(__unix__) || defined(__APPLE__)
        pthread_t tid;
        if (pthread_create(&tid, NULL, joss_cron_ticker_main, NULL) == 0) {
            pthread_detach(tid);
        }
#endif
    }
}

void joss___joss_cron_invoke(int64_t callback) {
    void* fn = joss_closure_prepare_call((void*)(uintptr_t)callback);
    if (fn) ((JossCronCallbackFn)fn)();
}

void* fn_Cron_schedule(const char* expr, void* callback, JossCronRunner runner) {
    expr = unbox_web_cstr(expr);
    if (!runner || !expr || !expr[0] || !joss_is_not_null((int64_t)(uintptr_t)callback)) return NULL;
    bool valid = false;
    (void)joss_cron_eval(expr, NULL, &valid);
    if (!valid) return NULL;

    joss_global_lock(JOSS_LOCK_CRON);
    void* result = NULL;
    if (g_joss_cron_count < JOSS_MAX_CRON_JOBS) {
        JossCronJob* job = &g_joss_cron_jobs[g_joss_cron_count++];
        job->active = true;
        job->expr = joss_ws_strdup_heap(expr);
        job->callback_raw = callback;
        job->runner = runner;
        job->last_run_minute = -1;
        result = (void*)(intptr_t)1;
    }
    joss_global_unlock(JOSS_LOCK_CRON);
    if (result) {
        joss_cron_ensure_ticker_started();
    }
    return result;
}

int64_t fn_Cron_runDue(void) {
    return joss_cron_tick_once(true);
}

/* fn_AI_* and fn_Notify_* migrated to pure Joss (std/system/notify_ai_host.joss) */

typedef int64_t (*JossPluginDispatchFn)(const char*, const char*, void*);
static JossPluginDispatchFn g_joss_plugin_dispatcher = NULL;

void joss_register_plugin_dispatcher(void* fn) {
    g_joss_plugin_dispatcher = (JossPluginDispatchFn)(uintptr_t)joss_unbox_value((int64_t)(uintptr_t)fn);
}

int64_t fn_Plugin_call(const char* plugin_name, const char* func_name, void* args) {
    plugin_name = unbox_web_cstr(plugin_name);
    func_name = unbox_web_cstr(func_name);
    if (g_joss_plugin_dispatcher && plugin_name && func_name) {
        return g_joss_plugin_dispatcher(plugin_name, func_name, args);
    }
    return 0;
}

int64_t fn_Plugin_stream(const char* name, const char* func_name, void* args) {
    return fn_Plugin_call(name, func_name, args);
}

const char* fn_Plugin_platform(void) {
#if defined(_WIN32)
    #if defined(__aarch64__) || defined(_M_ARM64)
        return "windows-arm64";
    #elif defined(__x86_64__) || defined(_M_X64)
        return "windows-amd64";
    #elif defined(__i386__) || defined(_M_IX86)
        return "windows-386";
    #else
        return "windows-unknown";
    #endif
#elif defined(__APPLE__)
    #if defined(__aarch64__) || defined(__arm64__)
        return "darwin-arm64";
    #elif defined(__x86_64__)
        return "darwin-amd64";
    #else
        return "darwin-unknown";
    #endif
#elif defined(__ANDROID__)
    #if defined(__aarch64__)
        return "android-arm64";
    #elif defined(__x86_64__)
        return "android-amd64";
    #elif defined(__arm__)
        return "android-arm";
    #else
        return "android-unknown";
    #endif
#elif defined(__linux__)
    #if defined(__aarch64__)
        return "linux-arm64";
    #elif defined(__x86_64__)
        return "linux-amd64";
    #elif defined(__i386__)
        return "linux-386";
    #elif defined(__arm__)
        return "linux-arm";
    #else
        return "linux-unknown";
    #endif
#else
    return "unknown-unknown";
#endif
}

static bool joss_plugin_clean_rel(const char* val, char* out, size_t out_cap, bool allow_subdirs) {
    if (!val || !val[0] || !out || out_cap < 2) return false;
    if (val[0] == '/' || val[0] == '\\') return false;
    if (isalpha((unsigned char)val[0]) && val[1] == ':') return false;

    const char* seg_start[64];
    size_t seg_len[64];
    int seg_count = 0;

    const char* p = val;
    while (*p) {
        if (*p == '/' || *p == '\\') {
            if (!allow_subdirs) return false;
            p++;
            continue;
        }
        const char* start = p;
        while (*p && *p != '/' && *p != '\\') p++;
        size_t len = (size_t)(p - start);
        if (len == 1 && start[0] == '.') {
            continue;
        }
        if (len == 2 && start[0] == '.' && start[1] == '.') {
            return false;
        }
        if (seg_count >= 64) return false;
        seg_start[seg_count] = start;
        seg_len[seg_count] = len;
        seg_count++;
    }
    if (seg_count == 0) return false;

#if defined(_WIN32)
    const char sep = '\\';
#else
    const char sep = '/';
#endif
    size_t pos = 0;
    for (int i = 0; i < seg_count; i++) {
        if (i > 0) {
            if (pos + 1 >= out_cap) return false;
            out[pos++] = sep;
        }
        if (pos + seg_len[i] >= out_cap) return false;
        memcpy(out + pos, seg_start[i], seg_len[i]);
        pos += seg_len[i];
    }
    out[pos] = '\0';
    return true;
}

const char* fn_Plugin_path(const char* name, const char* rel) {
    name = unbox_web_cstr(name);
    rel = unbox_web_cstr(rel);

    char cwd[1024];
    cwd[0] = '\0';
#if defined(_WIN32)
    if (!_getcwd(cwd, (int)sizeof(cwd))) snprintf(cwd, sizeof(cwd), ".");
    const char sep = '\\';
#else
    if (!getcwd(cwd, sizeof(cwd))) snprintf(cwd, sizeof(cwd), ".");
    const char sep = '/';
#endif
    size_t cwd_len = strlen(cwd);
    while (cwd_len > 1 && (cwd[cwd_len - 1] == '/' || cwd[cwd_len - 1] == '\\')) {
        cwd[--cwd_len] = '\0';
    }

    char clean_name[256];
    char clean_rel[1024];
    bool ok_name = joss_plugin_clean_rel(name, clean_name, sizeof(clean_name), false);
    bool ok_rel = joss_plugin_clean_rel(rel, clean_rel, sizeof(clean_rel), true);

    char out[2400];
    if (!ok_name || !ok_rel) {
        snprintf(out, sizeof(out), "%s%cplugins", cwd, sep);
    } else {
        snprintf(out, sizeof(out), "%s%cplugins%c%s%c%s", cwd, sep, sep, clean_name, sep, clean_rel);
    }
    size_t n = strlen(out);
    char* copy = (char*)joss_req_alloc(n + 1);
    if (!copy) return "plugins";
    memcpy(copy, out, n + 1);
    return copy;
}

