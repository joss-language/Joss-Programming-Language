# Native interoperability

The Go bootstrap compiler prepares the program and lowers it to the shared Joss IR. The machine-code emitters write the call sequence for the target ABI and record the shared-library import in the native image. Standard-library policy lives in `std/`.

Declare shared libraries in source with `extern`, using the function's exact parameter widths, result type and calling convention. The Joss `int` maps to `int64_t` for the integer example. Calls run inside `unsafe`. Libraries written in C or Rust use the same interface when their symbols export a C ABI.

On Windows x86-64, the in-memory JIT can resolve DLL symbols. On Linux and macOS, imports that need the native loader use linked execution. AOT builds carry the platform's dynamic-link metadata. Install or distribute every shared library required by the application for its target.

Follow the [working example](../CLI.md#extern) to build a shared library, run it with `joss run`, and build and execute an AOT program.
