#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# No privileges or host interfaces. Run only on the isolated x86-64 stand.
set -euo pipefail
umask 077
export LC_ALL=C CGO_ENABLED=0 GOPROXY=off GOWORK=off GOENV=off GOTOOLCHAIN=local GOFLAGS=
here=$(cd "$(dirname "$0")" && pwd -P)
kver=${KVER:-$(uname -r)}
qemu=${QEMU:-qemu-system-x86_64}
kernel=${KERNEL:-/boot/vmlinuz-$kver}
input=${1:?two classic BPDU payloads in hex, inferior then superior}
test -r "$kernel"
test -d "/lib/modules/$kver"
test "$(wc -c <"$input")" -le 160
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
root=$work/root
mkdir -p "$root"/{dev,proc,sys,modules,run}
install -m 600 "$input" "$root/offers"
go build -trimpath -o "$root/init" "$here/init_linux.go" "$here/pair_linux.go"

# Resolve only the three installed system executables and their shared objects.
for exe in ip bridge insmod; do
    bin=/usr/sbin/$exe
    install -Dm755 "$bin" "$root/sbin/$exe"
    env -i PATH=/usr/bin:/bin ldd "$bin" >"$work/libs"
    if grep -q 'not found' "$work/libs"; then cat "$work/libs" >&2; exit 1; fi
    awk '{for(i=1;i<=NF;i++) if ($i ~ /^\//) print $i}' "$work/libs" |
        while read -r lib; do install -Dm755 "$lib" "$root$lib"; done
done

# Resolve in dependency order. Built-ins require no files or insmod action.
for name in bridge veth; do
    /usr/sbin/modprobe --set-version "$kver" --show-depends --ignore-install "$name"
done | awk '$1 == "insmod" && !seen[$2]++ {print $2}' >"$work/modules"
i=0
while read -r mod; do
    target=$(printf '%s/modules/%04d.ko' "$root" "$i")
    case "$mod" in
        *.ko) cp "$mod" "$target" ;;
        *.ko.xz) xz -dc "$mod" >"$target" ;;
        *.ko.zst) zstd -dc "$mod" >"$target" ;;
        *.ko.gz) gzip -dc "$mod" >"$target" ;;
        *) echo "unexpected module path $mod" >&2; exit 1 ;;
    esac
    i=$((i + 1))
done <"$work/modules"

(cd "$root" && find . -print0 | cpio -o --quiet -0 -H newc -R 0:0 | gzip -1n) >"$work/initramfs.gz"
opts=()
if [[ -n ${QEMU_BIOS:-} ]]; then opts+=(-L "$QEMU_BIOS"); fi
timeout --kill-after=5s 180s "$qemu" "${opts[@]}" \
    -nodefaults -no-user-config -display none -monitor none -serial stdio \
    -nic none -no-reboot -machine pc,accel=tcg -cpu max -m 384 -smp 1 \
    -kernel "$kernel" -initrd "$work/initramfs.gz" \
    -append 'console=ttyS0,115200 quiet loglevel=3 panic=1 rdinit=/init' \
    </dev/null | tr -d '\r' | tee "$work/serial"
test "$(grep -Ec '^LINUX_BPDU=[0-9a-f]{70}$' "$work/serial")" = 1
grep -qx 'LINUX_STP_OK' "$work/serial"
