#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Verify an existing source archive as an external Bazel dependency.
set -euo pipefail
umask 077
original=$(realpath -e "${1:?source archive}")
digest=${2:?expected SHA-256}
[[ $digest =~ ^[0-9a-f]{64}$ ]]
[[ ${EXPECTED_SHA:?} =~ ^[0-9a-f]{40}$ ]]
tools=$(realpath -e "${RATTLE_ROOT:?}/..")
work=$(realpath -e "${BAZEL_ROOT:?}")
root=$(pwd -P)
source "$root/ci/inputs.sh"
exec 9>"$work/verify.lock"
flock -n 9
check_inputs
snapshot=$(mktemp -d "$work/consumer-$digest.XXXXXXXX")
archive="$snapshot/rattler-stp-0.11.0.tar.gz"
cp -- "$original" "$archive"
chmod 400 "$archive"
test "$(sha256sum < "$archive" | cut -d' ' -f1)" = "$digest"
gzip -dc "$archive" > "$snapshot/source.tar"
test "$(git get-tar-commit-id < "$snapshot/source.tar")" = "$EXPECTED_SHA"
# Exercise the distributed simulator against the verified stand executable.
(
    export GOTOOLCHAIN=local GOPROXY=off GOWORK=off GOENV=off CGO_ENABLED=0 GOFLAGS=
    export STP_DRIVER="$root/bazel-bin/driver/driver"
    pin=$(awk '$2 == "driver/driver.verdict" {print $1}' "$root/ci/proofs.sha256")
    test "$(sha256sum < "$STP_DRIVER" | cut -d' ' -f1)" = "$pin"
    cd "$snapshot"
    tar -xf source.tar rattler-stp-0.11.0/go.mod rattler-stp-0.11.0/sim rattler-stp-0.11.0/observe
    cd rattler-stp-0.11.0
    go test -count=1 -run "^(TestShadow|TestSegment|TestMixedDownstream|TestAudit|TestAccounts|TestRapidDriver|TestLiveDriver|TestMixedDriver|TestRecoveryDriver)$" -v ./sim
    go run ./sim -case triangle
    go run ./sim -mode rstp -case pair -replay 1,0,1
    go run ./sim -mode rstp -case triangle
    go run ./sim -mode rstp -case triangle -replay 3,2,3,0,5,1,1,4,4,4,stall | tee "$snapshot/stalled"
    grep -Fxq "trace=3,2,3,0,5,1,1,4,4,4,stall" "$snapshot/stalled"
    go run ./sim -mode rstp-timed -case root-loss
    go run ./sim -mode migration -random 2 -seed 1
    go run ./sim -mode recovery -random 2 -seed 1
    go run ./sim -mode faults -case mixed -save "$snapshot/mixed.json" >"$snapshot/first"
    go run ./sim -mode faults -replay "$snapshot/mixed.json" >"$snapshot/second"
    grep -q '^faults mixed .* replay=ok sha256=' "$snapshot/first"
    sed 's/^faults mixed /faults replay /' "$snapshot/first" | cmp - "$snapshot/second"
    cat "$snapshot/second"
)
# Bazel must use the caller's pin even if the file is replaced later.
integrity=$(
    for ((i=0; i<64; i+=2)); do
        printf '%b' "\\x${digest:i:2}"
    done | base64 -w0
)
client="$snapshot/client"
mkdir -p "$client"/{src,proofs}
cd "$client"
cat >MODULE.bazel <<END
module(name = "bridge_client")
bazel_dep(name = "rattle")
bazel_dep(name = "rattler_stp", version = "0.11.0")
archive_override(
    module_name = "rattler_stp",
    urls = ["file://$archive"],
    integrity = "sha256-$integrity",
    strip_prefix = "rattler-stp-0.11.0",
)
END
cat >BUILD.bazel <<'END'
load("@rattle//bazel:rules.bzl", "rattle_binary")
rattle_binary(name = "client", deps = ["@rattler_stp//:stp", "@rattler_stp//rapid:rapid", "@rattler_stp//rstime:rstime", "@rattler_stp//migration:migration", "@rattler_stp//recovery:recovery", "@rattler_stp//rstbpdu:rstbpdu", "@rattler_stp//convergence:convergence", "@rattler_stp//timed:timed", "@rattler_stp//timers:timers", "@rattler_stp//gate:gate", "@rattler_stp//change:change", "@rattler_stp//fdb:fdb", "@rattle//library/std"])
END
cat >src/main.rt <<'END'
#![total]
fn main() -> u8
    ensures { result ≡ 0 }
{
    if rapid::fast(2, 2, false, false) { return 16; }
    if !rapid::fast(2, 2, false, true) { return 17; }
    if rstime::fresh(42, 42, 1, 1) { return 19; }
    if !migration::latched(true, false, false, false) { return 20; }
    if recovery::active(true, false, true) { return 21; }
    let Some(limit) = recovery::fallback(1) else { return 22; };
    if limit != 7681 { return 23; }
    if rstbpdu::decode(&[0; 35]).is_some() { return 18; }
    if !convergence::accounts(1, 0, 0, 4294967295, 1, 255, 255) { return 14; }
    if convergence::accounts(1, 1, 1, 1, 1, 1, 1) { return 15; }
    let Some(tick) = timers::expiry(42, 10, 5120) else { return 3; };
    if tick != 5152 { return 4; }
    let old = gate::Gate { phase: 3, since: 0, due: 3840 };
    let Some(wait) = gate::advance(old, true, true, 3839, 3840) else { return 5; };
    if !gate::learn(wait) || gate::forward(wait) { return 6; }
    let Some(ready) = gate::advance(wait, true, true, 3840, 3840) else { return 7; };
    if !gate::forward(ready) { return 8; }
    if !change::tcn(&change::notification()) { return 9; }
    let Some(at) = change::retry(10, 0, false, true, false) else { return 10; };
    if at != 522 { return 11; }
    let Some(stop) = change::retry(11, at, false, false, true) else { return 12; };
    if stop != 0 || fdb::live(3840, fdb::ageing(true, 3840), 0) { return 13; }
    match timed::winner(tick, 17, &[]) {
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
check_inputs
test "$(sha256sum < "$archive" | cut -d' ' -f1)" = "$digest"
cmp "$archive" "$original"
printf 'Verified consumer %s %s\n' "$EXPECTED_SHA" "$digest"
