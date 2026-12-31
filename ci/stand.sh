#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Run from a reviewed checkout on an isolated Linux x86-64 machine.
set -euo pipefail
umask 077
export LC_ALL=C GOTOOLCHAIN=local GOPROXY=off GOWORK=off GOENV=off CGO_ENABLED=0
export GOFLAGS=
: "${RATTLE_ROOT:?path to the external rattle Bazel module}"
: "${BAZEL_ROOT:?private writable directory outside the checkout}"
: "${EXPECTED_SHA:?reviewed commit}"
[[ $EXPECTED_SHA =~ ^[a-f0-9]{40}$ ]]
root=$(pwd -P)
tools=$(realpath -e "$RATTLE_ROOT/..")
work=$(realpath -e "$BAZEL_ROOT")
[[ "$work/" != "$root/"* ]]
mkdir -p "$work"/{output-user-root,output-base,repository-cache,evidence}
exec 9>"$work/verify.lock"
flock -n 9 || { echo 'verification is busy' >&2; exit 1; }
out="$work/evidence/$EXPECTED_SHA"
mkdir -p "$out"
test ! -e "$out/receipt"
source "$root/ci/inputs.sh"
check_inputs
go version
bash ci/portable.sh
build() {
    bazel --output_user_root="$work/output-user-root" --output_base="$work/output-base" \
        build --override_module="rattle=$tools/rattle" --repository_cache="$work/repository-cache" \
        --repository_disable_download --jobs=1 --color=no --curses=no --show_progress_rate_limit=30 "$@" 9>&-
}
# When the reviewed outputs have already been pinned, fail on a cache
# miss rather than generating another copy of the candidate.
cache=()
if [[ ${STP_REQUIRE_CACHE:-0} == 1 ]]; then cache=(--check_up_to_date); fi
build "${cache[@]}" //codec:bpdu //election:election //:stp //timers:timers //gate:gate //timed:timed //fdb:fdb //change:change //convergence:convergence //rstbpdu:rstbpdu //rapid:rapid //rstime:rstime //migration:migration //recovery:recovery //driver:driver
cmp "$tools/rattle/build/rattle" bazel-bin/external/rattle+/rattle
(
    cd bazel-bin
    for crate in codec/bpdu election/election stp timers/timers gate/gate timed/timed fdb/fdb change/change convergence/convergence rstbpdu/rstbpdu rapid/rapid rstime/rstime migration/migration recovery/recovery; do
        for ext in contracts theorem typing; do
            test -s "$crate.$ext"
            sha256sum "$crate.$ext"
        done
    done
    # A program checks contracts in its theorem and typing in its verdict.
    test -s driver/driver.theorem
    test -s driver/driver.verdict
    cmp driver/driver driver/driver.verdict
    test ! -s driver/driver.verdict.axioms
    sha256sum driver/driver.theorem driver/driver.verdict
) > "$out/proofs.sha256"
cmp ci/proofs.sha256 "$out/proofs.sha256"
for name in bad_cost bad_order bad_wire bad_deadline bad_age bad_stale bad_gate bad_tcn bad_fdb bad_progress bad_rapid bad_lease bad_guard bad_recovery; do
    log="$out/$name.log"
    if build "//tests/$name:$name" >"$log" 2>&1; then
        echo "False postcondition accepted in $name" >&2
        exit 1
    fi
    grep -q "Checking the theorem of .*:$name failed" "$log"
    grep -q 'goal returns, line .*result ≡ 1' "$log"
    grep -q 'found 1 error' "$log"
    echo "Rejected $name"
done
export STP_DRIVER="$root/bazel-bin/driver/driver"
export STP_LINUX_GUEST=1
go test -timeout=20m -count=1 -v ./sim | tee "$out/tests.log"
grep -q -- "--- PASS: TestReferenceTrace " "$out/tests.log"
grep -q -- "--- PASS: TestSegment " "$out/tests.log"
grep -q -- "--- PASS: TestMixedDownstream " "$out/tests.log"
grep -q -- "--- PASS: TestMixedNotification " "$out/tests.log"
for t in silent partial sharedPorts broadcast shared clockLimit learning roles refresh; do
    grep -q -- "--- PASS: TestAudit/$t " "$out/tests.log"
done
for t in codec configuration local_tie overflow budget networks; do
    grep -q -- "--- PASS: TestRattler/$t " "$out/tests.log"
done
grep -qx "random cases=1000 first_seed=1 deliveries=158592 replay=ok" "$out/tests.log"
for t in Accounts ProgressSnapshot ProgressPotential ProgressDelivery ChangeWire ChangeChecks ChangeSchedule ChangeDriver ChangeNetworks TimedWire TimedSchedule TimedDriver TimedNetworks FSMWire FSMOracle FSMDriver FSMNetworks; do
    grep -q -- "--- PASS: Test$t " "$out/tests.log"
done
for t in RapidWire RapidSafety RapidDriver RapidNetworks LiveWire LiveScheduling LiveSafety LiveNetworks LiveDriver; do
    grep -q -- "--- PASS: Test$t " "$out/tests.log"
done
for t in codec versions handshake sync stale fallback roles invalid overflow; do
    grep -q -- "--- PASS: TestRapidDriver/$t " "$out/tests.log"
done
for t in budget trace stall campaign; do
    grep -q -- "--- PASS: TestRapidNetworks/$t " "$out/tests.log"
done
for name in pair parallel triangle; do
    grep -q "^rstp $name states=.* transitions=.* terminals=.* replay=ok$" "$out/tests.log"
done
grep -qx "rstp random cases=1000 first_seed=1 deliveries=225142 replay=ok" "$out/tests.log"
for t in handshake age epoch overflow; do
    grep -q -- "--- PASS: TestLiveDriver/$t " "$out/tests.log"
done
for t in depth repeatedTC budget incarnation campaign; do
    grep -q -- "--- PASS: TestLiveNetworks/$t " "$out/tests.log"
done
grep -qx "rstp-timed pair horizon=1152 states=17 transitions=19 terminals=1 max_depth=13 replay=ok" "$out/tests.log"
for name in pair parallel triangle ring diamond redundant isolated single-link root-loss delayed lost-hellos; do
    grep -q "^rstp-timed $name until=.* replay=ok$" "$out/tests.log"
done
grep -qx "rstp-timed random cases=1000 first_seed=1 events=829494 replay=ok" "$out/tests.log"
for t in MixedWire MixedChain MixedDriver MixedNetworks LinuxBridge; do
    grep -q -- "--- PASS: Test$t " "$out/tests.log"
done
for t in classicAlias pendingLearning hold downgradeTC badEcho suppressedProbe mcheck edge unsolicited guard invalid; do
    grep -q -- "--- PASS: TestMixedDriver/$t " "$out/tests.log"
done
grep -qx "migration random cases=1000 first_seed=1 events=99000 replay=ok" "$out/tests.log"
grep -qx LINUX_STP_OK "$out/tests.log"
grep -qx BIDIRECTIONAL_STP_OK "$out/tests.log"
grep -qx "SHADOW_STP_OK" "$out/tests.log"
grep -qx "CLASSIC_PORT_FDB_OK" "$out/tests.log"
grep -qx "TWO_PORT_AGEING_OK" "$out/tests.log"
grep -qx "RSTP_FLUSH_OK" "$out/tests.log"
grep -q -- "--- PASS: TestPairShadow " "$out/tests.log"
grep -q -- "--- PASS: TestClassicShadow " "$out/tests.log"
grep -q -- "--- PASS: TestShadow " "$out/tests.log"
grep -q -- "--- PASS: TestRepeatedCuts " "$out/tests.log"
for t in RecoveryDriver RecoveryPremises Recovery; do
    grep -q -- "--- PASS: Test$t " "$out/tests.log"
done
grep -qx "recovery random cases=1000 first_seed=1 events=511522 replay=ok" "$out/tests.log"
grep -qx "recovery observed max_cut_to_open_ticks=7683 max_role_to_open_ticks=7680 horizon=25728" "$out/tests.log"
for t in hold suppressed retry reclassify late_ack new_sender root_change fdb capacity invalid overflow; do
    grep -q -- "--- PASS: TestChangeDriver/$t " "$out/tests.log"
done
for t in deadlines admin backup retime expiry_at_deadline invalid overflow; do
    grep -q -- "--- PASS: TestFSMDriver/$t " "$out/tests.log"
done
grep -qx "timed random cases=1000 first_seed=1 events=796897 replay=ok" "$out/tests.log"
grep -qx "fsm random cases=1000 first_seed=1 events=1433919 replay=ok" "$out/tests.log"
grep -qx "topology random cases=1000 first_seed=1 events=1739164 replay=ok" "$out/tests.log"
for t in Bounds Packets Examples Forest CrossedLinks Trace TraceInvalid Interrupted ReductionInterrupted Driver; do
    grep -q -- "--- PASS: TestFault$t " "$out/tests.log"
done
for t in trace invalid exit trailer reduce campaign; do
    grep -q -- "--- PASS: TestFaultDriver/$t " "$out/tests.log"
done
for name in drop duplicate delay reorder restart partition mixed; do
    grep -q "^faults $name .* replay=ok sha256=" "$out/tests.log"
done
grep -qx "faults random cases=1000 first_seed=1 steps=1159015 replay=ok" "$out/tests.log"
for name in pair parallel triangle; do
    grep -q "^timed $name horizon=1152 states=.* replay=ok$" "$out/tests.log"
    grep -q "^fsm $name horizon=7808 states=.* endpoints=1 .* replay=ok$" "$out/tests.log"
    grep -q "^topology $name horizon=18048 states=.* endpoints=1 .* replay=ok$" "$out/tests.log"
done
for name in link-cut root-loss tcn-retry; do
    grep -q "^topology $name horizon=60032 events=.* replay=ok$" "$out/tests.log"
done
check_inputs
(cd bazel-bin && sha256sum --strict -c "$out/proofs.sha256")
printf '%s proofs=%s\n' "$EXPECTED_SHA" "$(sha256sum < "$out/proofs.sha256" | cut -d' ' -f1)" >"$out/receipt"
cat "$out/receipt"
