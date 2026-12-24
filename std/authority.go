package std

// Only the embedded loader can grant access to these reviewed modules.
// Module paths from user projects and plugins never enter this switch.
func needsRawMemory(module string) bool {
	switch module {
	case "sys/gc_probe.linux.joss", "sys/gc_probe.windows.joss", "sys/gc_probe.darwin.joss":
		return true
	case "sys/readiness.linux-amd64.joss", "sys/readiness.linux-arm64.joss", "sys/readiness.darwin-amd64.joss", "sys/readiness.darwin-arm64.joss", "sys/readiness.windows.joss",
		"sys/cpu.linux-amd64.joss", "sys/cpu.linux-arm64.joss", "sys/cpu.darwin-amd64.joss", "sys/cpu.darwin-arm64.joss", "sys/cpu.posix.joss", "sys/cpu.windows.joss",
		"net/tls_library.joss", "sys/tls_library.posix.joss", "sys/tls_library.linux.joss", "sys/tls_library.darwin.joss", "sys/tls_library.windows.joss", "sys/tls_library.windows-amd64.joss", "sys/tls_library.windows-arm64.joss",
		"net/socket_events.posix.joss", "net/socket_events.windows.joss", "net/socket_tls.joss", "net/socket_tls.posix.joss", "net/socket_tls.windows.joss", "net/socket_connect.joss", "net/socket_accept.joss", "net/socket_transfer.joss", "sys/socket_io.darwin.joss", "sys/socket_io.linux-amd64.joss", "sys/socket_io.linux-arm64.joss", "net/socket_poll.joss", "net/socket_object.joss", "mem/future_io.joss", "net/dial.joss", "net/listener.joss", "math/integer_value.joss", "date/posix_clock.joss", "date/timer.joss", "date/worker_delay.joss", "date/task_timer.joss", "date/timer_queue.joss", "date/windows_clock.joss", "auth/tls12_connection.joss", "auth/tls13_connection.joss", "compiler/autodp.joss",
		"database/mysql_native.joss", "database/postgres_native.joss", "database/sqlserver_native.joss",
		"system/cron_scheduler.joss", "system/environment.joss", "auth/crypto_host.joss", "auth/rsa_native.joss", "auth/rsa_native.windows.joss", "auth/rsa_native.posix.joss", "database/sqlite_ffi.joss", "sys/sqlite.linux.joss", "sys/sqlite.darwin+windows.joss",
		"http/runtime_helpers.joss", "http/server.joss", "websocket/runtime.joss", "net/socket_native.joss", "net/socket_buffer.joss",
		"mem/pages.joss", "mem/managed_heap.joss", "mem/managed_leaf.joss", "mem/managed_object.joss", "mem/managed_string.joss", "mem/word_format.joss", "mem/value_words.joss", "mem/byte_view.joss", "mem/views.joss", "mem/arena.joss", "mem/array.joss", "mem/managed_closure.joss", "mem/managed_array.joss", "mem/managed_map.joss", "mem/box.joss", "mem/buffer.joss", "mem/collections.joss",
		"mem/diagnostics.joss", "mem/gc.joss", "mem/map.joss", "mem/nominal.joss", "mem/raw.joss", "mem/request_arena.joss", "mem/scheduler_queue.joss", "mem/scheduler_submit.joss", "mem/future_start.joss", "mem/future_cancel.joss", "mem/future_control.joss", "mem/future_wait.joss",
		"system/worker_context.joss", "sys/worker_context.windows.joss", "sys/worker_context.posix.joss",
		"system/worker_pool.joss",
		"system/worker_tasks.joss",
		"system/worker_timer.joss",
		"system/worker_capacity.joss", "sys/worker_capacity.linux.joss", "sys/worker_capacity.windows.joss", "sys/worker_capacity.darwin.joss",
		"sys/worker_capacity.linux-amd64.joss", "sys/worker_capacity.linux-arm64.joss",
		"mem/scheduler_events.joss", "mem/channel_owner.joss",
		"sys/timer.posix.joss", "sys/timer.linux.joss", "sys/timer.darwin.joss", "sys/channel_events.windows.joss", "sys/channel_events.posix.joss", "sys/channel_pipe.linux.joss", "sys/channel_pipe.darwin.joss", "sys/process_events.windows.joss", "sys/process_events.linux.joss", "sys/process_events.darwin.joss", "sys/process_wait.posix.joss",
		"sys/process_task.posix.joss", "sys/process_task.linux.joss", "sys/process_task.darwin.joss",
		"sys/process_launch.posix.joss", "sys/process_launch.linux.joss", "sys/io_unavailable.joss", "sys/io_async.linux.joss", "sys/io_async.darwin.joss",
		"sys/abi.posix.joss", "sys/entropy.linux.joss", "sys/entropy.darwin.joss", "sys/entropy.windows.joss", "sys/process_launch.darwin.joss", "sys/file_overlapped.windows.joss", "sys/file_aio.darwin.joss", "sys/file_open.windows.joss", "sys/file_open.posix.joss", "sys/directory.posix.joss", "sys/file_control.darwin.joss", "sys/file_control.linux.joss", "sys/file_control.windows.joss",
		"sys/file_syscalls.darwin-amd64.joss", "sys/file_syscalls.darwin-arm64.joss",
		"sys/file_syscalls.linux-amd64.joss", "sys/file_syscalls.linux-arm64.joss",
		"sys/desktop.windows.joss", "sys/os.joss", "sys/file_reader.joss", "sys/environment.posix.joss", "sys/environment.windows.joss", "sys/tcp_address.linux.joss", "sys/linux.joss",
		"sys/tcp_syscalls.linux-amd64.joss", "sys/tcp_syscalls.linux-arm64.joss",
		"system/cache.joss", "system/channel.joss", "system/generator.joss", "system/events.joss", "system/io_streams.joss", "strings/utf8.joss",
		"compiler/native/host/bridge.joss":
		return true
	}
	return false
}
