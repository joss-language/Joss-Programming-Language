/* Native plugin ABI bridge. Plugin call/stream cross a dynamically registered
 * C ABI dispatcher; path/platform policy remains isolated here until its Joss
 * owner migration is complete. */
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

