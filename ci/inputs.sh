# SPDX-License-Identifier: Apache-2.0
# Sourced by the stand and release consumer under set -euo pipefail.
check_tree() {
    local status
    test "$(git -C "$1" rev-parse HEAD)" = "$2"
    status=$(git -C "$1" status --porcelain --untracked-files=all)
    test -z "$status"
}

check_inputs() {
    check_tree "$root" "$EXPECTED_SHA"
    check_tree "$tools" 3237c1496bb7566637d2bacf51c67d8c984d4e56
    (cd "$tools" && sha256sum --strict -c "$root/ci/toolchain.sha256")
    echo "7f775b54bbec487efaf0f49ccda1d2ed02cd34f582edfdd6aeeec76e39ef585c  $(command -v bazel)" | sha256sum --strict -c -
}
