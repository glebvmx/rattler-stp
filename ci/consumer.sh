#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Verify an existing source archive as an external Bazel dependency.
set -euo pipefail
umask 077
archive=$(realpath -e "${1:?source archive}")
digest=${2:?expected SHA-256}
[[ $digest =~ ^[0-9a-f]{64}$ ]]
test "$(sha256sum < "$archive" | cut -d' ' -f1)" = "$digest"
test "$(gzip -dc "$archive" | git get-tar-commit-id)" = "${EXPECTED_SHA:?}"
test "$(git rev-parse HEAD)" = "$EXPECTED_SHA"
tools=$(realpath -e "${RATTLE_ROOT:?}/..")
work=$(realpath -e "${BAZEL_ROOT:?}")
root=$(pwd -P)
(cd "$tools" && sha256sum --strict -c "$root/ci/toolchain.sha256")
echo "7f775b54bbec487efaf0f49ccda1d2ed02cd34f582edfdd6aeeec76e39ef585c  $(command -v bazel)" | sha256sum --strict -c -
exec 9>"$work/verify.lock"
flock -n 9
client="$work/consumer-$digest"
mkdir -p "$client"/{src,proofs}
cd "$client"
cat >MODULE.bazel <<END
module(name = "bridge_client")
bazel_dep(name = "rattle")
bazel_dep(name = "rattler_stp", version = "0.1.0")
archive_override(
    module_name = "rattler_stp",
    urls = ["file://$archive"],
    integrity = "sha256-$(openssl dgst -sha256 -binary "$archive" | base64 -w0)",
    strip_prefix = "rattler-stp-0.1.0",
)
END
cat >BUILD.bazel <<'END'
load("@rattle//bazel:rules.bzl", "rattle_binary")
rattle_binary(name = "client", deps = ["@rattler_stp//:stp", "@rattle//library/std"])
END
cat >src/main.rt <<'END'
#![total]
fn main() -> u8
    ensures { result ≡ 0 }
{
    match stp::winner(17, &[]) {
        Ok(v) => if v.root == 17 && v.cost == 0 && v.local == 0 { 0 } else { 1 },
        Err(_) => 2,
    }
}
END
echo 'pub from Rattle.core.specs.Lemmas.Auto use auto as default_tactic' >proofs/Lib.antt
bazel --output_user_root="$work/output-user-root" --output_base="$work/client-output" \
    build --override_module="rattle=$tools/rattle" --repository_cache="$work/repository-cache" \
    --repository_disable_download --distdir="$(dirname "$archive")" --jobs=1 \
    --incompatible_strict_action_env --sandbox_default_allow_network=false \
    --color=no --curses=no --show_progress_rate_limit=45 //:client 9>&-
cmp "$tools/rattle/build/rattle" bazel-bin/external/rattle+/rattle
test -s bazel-bin/client.theorem
cmp bazel-bin/client bazel-bin/client.verdict
test ! -s bazel-bin/client.verdict.axioms
bazel-bin/client
printf 'Verified consumer %s %s\n' "$EXPECTED_SHA" "$digest"
