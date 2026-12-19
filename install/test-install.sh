#!/usr/bin/env bash
# Exercise the real install/update functions without touching the host prefix.
set -eu
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
export PREFIX="$root/termux" TMPDIR="$root/tmp" TERMUX_VERSION=test
mkdir -p "$PREFIX/bin" "$TMPDIR"
export JOSS_INSTALLER_SKIP_MENU=1
source "$(dirname "$0")/remote-install.sh"
[ "$IS_TERMUX" = true ] && [ "$INSTALL_DIR" = "$PREFIX/bin" ] || exit 1
uname() {
    case "$1" in
        -s) echo Linux ;;
        -m) echo "$cpu" ;;
        *) return 1 ;;
    esac
}
for cpu in aarch64 armv7l; do
    TEMP_DIR="$root/package-$cpu"
    mkdir -p "$TEMP_DIR/runtime"
    if [ "$cpu" = aarch64 ]; then name=joss-android-arm64; else name=joss-android-armv7; fi
    printf '%s' "$name" > "$TEMP_DIR/runtime/$name"
    run_update
    test -x "$INSTALL_DIR/joss"
    cmp "$TEMP_DIR/runtime/$name" "$INSTALL_DIR/joss"
    test ! -e "$INSTALL_DIR/runners"
done
mkdir -p "$TEMP_DIR/runtime/runners"
echo legacy > "$TEMP_DIR/runtime/runners/old"
run_update
test -x "$INSTALL_DIR/runners/old"
TEMP_DIR="$root/missing"
mkdir -p "$TEMP_DIR"
if run_update; then exit 1; fi
test "$(cat "$INSTALL_DIR/joss")" = joss-android-armv7
