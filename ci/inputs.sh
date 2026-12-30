# SPDX-License-Identifier: Apache-2.0
# Sourced by the stand and release consumer under set -euo pipefail.
check_tree() {
    local tree=$1 status path target
    test "$(git -C "$tree" rev-parse HEAD)" = "$2"
    status=$(git -C "$tree" status --porcelain --untracked-files=all)
    test -z "$status"
    # No exclude rules here. Even ignored sources can be picked up by go test.
    git -C "$tree" ls-files --others -z | while IFS= read -r -d '' path; do
        if [[ $tree == "$tools" ]]; then
            # The two control binaries are checked separately by SHA-256.
            case "$path" in
                rattle/build/rattle|rattle/build/cargo/release/antt) continue ;;
            esac
        elif [[ -L $tree/$path ]]; then
            target="$work/output-base/execroot/_main"
            case "$path" in
                bazel-bin) target+=/bazel-out/k8-fastbuild/bin ;;
                bazel-testlogs) target+=/bazel-out/k8-fastbuild/testlogs ;;
                bazel-out) target+=/bazel-out ;;
                "bazel-${root##*/}") ;;
                *) target= ;;
            esac
            if [[ -n $target && $(readlink "$tree/$path") == "$target" ]]; then
                continue
            fi
        fi
        printf 'Unexpected input %q\n' "$path" >&2
        exit 1
    done
}

check_inputs() {
    check_tree "$root" "$EXPECTED_SHA"
    check_tree "$tools" 3237c1496bb7566637d2bacf51c67d8c984d4e56
    (cd "$tools" && sha256sum --strict -c "$root/ci/toolchain.sha256")
    echo "7f775b54bbec487efaf0f49ccda1d2ed02cd34f582edfdd6aeeec76e39ef585c  $(command -v bazel)" | sha256sum --strict -c -
}
