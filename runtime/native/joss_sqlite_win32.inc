/* Windows system SQLite adapter.
 *
 * Windows 10+ ships winsqlite3.dll, but the portable Zig/MinGW toolchain used
 * by Joss does not ship its SDK header or import library. Resolve the stable
 * SQLite C ABI dynamically so native binaries keep their single-file contract
 * and work on both Windows AMD64 and ARM64 without a bundled DLL.
 */
#if defined(_WIN32) && !defined(JOSS_DB_DISABLE_SQLITE)

typedef struct sqlite3 sqlite3;
typedef struct sqlite3_stmt sqlite3_stmt;
typedef long long sqlite3_int64;
typedef void (*sqlite3_destructor_type)(void*);

#define SQLITE_OK 0
#define SQLITE_INTEGER 1
#define SQLITE_FLOAT 2
#define SQLITE_TEXT 3
#define SQLITE_BLOB 4
#define SQLITE_NULL 5
#define SQLITE_ROW 100
#define SQLITE_DONE 101
#define SQLITE_TRANSIENT ((sqlite3_destructor_type)-1)

static HMODULE joss_winsqlite_module = NULL;
static int joss_winsqlite_init_attempted = 0;

static int (*joss_sqlite3_open)(const char*, sqlite3**) = NULL;
static int (*joss_sqlite3_close)(sqlite3*) = NULL;
static int (*joss_sqlite3_busy_timeout)(sqlite3*, int) = NULL;
static int (*joss_sqlite3_exec)(sqlite3*, const char*, int (*)(void*, int, char**, char**), void*, char**) = NULL;
static int (*joss_sqlite3_prepare_v2)(sqlite3*, const char*, int, sqlite3_stmt**, const char**) = NULL;
static int (*joss_sqlite3_finalize)(sqlite3_stmt*) = NULL;
static int (*joss_sqlite3_bind_text)(sqlite3_stmt*, int, const char*, int, sqlite3_destructor_type) = NULL;
static int (*joss_sqlite3_bind_null)(sqlite3_stmt*, int) = NULL;
static int (*joss_sqlite3_column_count)(sqlite3_stmt*) = NULL;
static const char* (*joss_sqlite3_column_name)(sqlite3_stmt*, int) = NULL;
static int (*joss_sqlite3_column_type)(sqlite3_stmt*, int) = NULL;
static const unsigned char* (*joss_sqlite3_column_text)(sqlite3_stmt*, int) = NULL;
static sqlite3_int64 (*joss_sqlite3_column_int64)(sqlite3_stmt*, int) = NULL;
static double (*joss_sqlite3_column_double)(sqlite3_stmt*, int) = NULL;
static int (*joss_sqlite3_step)(sqlite3_stmt*) = NULL;
static int (*joss_sqlite3_changes)(sqlite3*) = NULL;
static sqlite3_int64 (*joss_sqlite3_last_insert_rowid)(sqlite3*) = NULL;

#define JOSS_LOAD_WINSQLITE(symbol) do { \
    *(FARPROC*)(&joss_##symbol) = GetProcAddress(joss_winsqlite_module, #symbol); \
    if (!joss_##symbol) return 0; \
} while (0)

static int joss_winsqlite_init(void) {
    if (joss_winsqlite_module) return 1;
    if (joss_winsqlite_init_attempted) return 0;
    joss_winsqlite_init_attempted = 1;
    joss_winsqlite_module = LoadLibraryW(L"winsqlite3.dll");
    if (!joss_winsqlite_module) return 0;

    JOSS_LOAD_WINSQLITE(sqlite3_open);
    JOSS_LOAD_WINSQLITE(sqlite3_close);
    JOSS_LOAD_WINSQLITE(sqlite3_busy_timeout);
    JOSS_LOAD_WINSQLITE(sqlite3_exec);
    JOSS_LOAD_WINSQLITE(sqlite3_prepare_v2);
    JOSS_LOAD_WINSQLITE(sqlite3_finalize);
    JOSS_LOAD_WINSQLITE(sqlite3_bind_text);
    JOSS_LOAD_WINSQLITE(sqlite3_bind_null);
    JOSS_LOAD_WINSQLITE(sqlite3_column_count);
    JOSS_LOAD_WINSQLITE(sqlite3_column_name);
    JOSS_LOAD_WINSQLITE(sqlite3_column_type);
    JOSS_LOAD_WINSQLITE(sqlite3_column_text);
    JOSS_LOAD_WINSQLITE(sqlite3_column_int64);
    JOSS_LOAD_WINSQLITE(sqlite3_column_double);
    JOSS_LOAD_WINSQLITE(sqlite3_step);
    JOSS_LOAD_WINSQLITE(sqlite3_changes);
    JOSS_LOAD_WINSQLITE(sqlite3_last_insert_rowid);
    return 1;
}

#undef JOSS_LOAD_WINSQLITE

#define sqlite3_open joss_sqlite3_open
#define sqlite3_close joss_sqlite3_close
#define sqlite3_busy_timeout joss_sqlite3_busy_timeout
#define sqlite3_exec joss_sqlite3_exec
#define sqlite3_prepare_v2 joss_sqlite3_prepare_v2
#define sqlite3_finalize joss_sqlite3_finalize
#define sqlite3_bind_text joss_sqlite3_bind_text
#define sqlite3_bind_null joss_sqlite3_bind_null
#define sqlite3_column_count joss_sqlite3_column_count
#define sqlite3_column_name joss_sqlite3_column_name
#define sqlite3_column_type joss_sqlite3_column_type
#define sqlite3_column_text joss_sqlite3_column_text
#define sqlite3_column_int64 joss_sqlite3_column_int64
#define sqlite3_column_double joss_sqlite3_column_double
#define sqlite3_step joss_sqlite3_step
#define sqlite3_changes joss_sqlite3_changes
#define sqlite3_last_insert_rowid joss_sqlite3_last_insert_rowid
#define JOSS_HAS_SQLITE3 1

#endif
