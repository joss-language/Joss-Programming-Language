#!/system/bin/sh
# Run from an executable directory on the Android device after unpacking the artifact.
set -eu
cd "$(dirname "$0")"
abi=$(/system/bin/getprop ro.product.cpu.abi)
test "$abi" = arm64-v8a
test "$(/system/bin/getprop ro.kernel.qemu)" != 1
test "$(/system/bin/getprop ro.boot.qemu)" != 1
sha256sum -c SHA256SUMS
for name in limits systems timer bytes truncation; do
    chmod 700 "$name"
    "./$name" >actual.stdout 2>actual.stderr
    test ! -s actual.stderr
    cmp "$name.stdout" actual.stdout
    printf '%s passed\n' "$name"
done
for name in transfer growth buffer; do
    chmod 700 "$name"
    "./$name" >actual.stdout 2>actual.stderr
    test ! -s actual.stderr
    test ! -s actual.stdout
    printf '%s passed\n' "$name"
done
printf 'Android API %s %s AOT passed at %s\n' "$(/system/bin/getprop ro.build.version.sdk)" "$abi" "$(cat revision)"
