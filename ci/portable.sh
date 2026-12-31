#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
export GOTOOLCHAIN=local GOPROXY=off GOWORK=off GOENV=off CGO_ENABLED=0

test "$(git rev-parse HEAD)" = "${EXPECTED_SHA:?set EXPECTED_SHA}"
for script in ci/*.sh guest/run.sh; do bash -n "$script"; done
test -z "$(gofmt -l sim guest audit observe)"
go vet -tags extended ./...
go test -short -count=1 -v ./...
for f in README.md README.ru.md PROOFS.md DESIGN.md ROADMAP.md LICENSE NOTICE; do
    test -s "$f"
done
# These are source checks. The external stand verifies the actual proofs.
if git grep -nE '(^|[^[:alnum:]_])(unproved(_tests)?|axioms?|proved|sliced)[[:space:]]*=' -- '*BUILD.bazel'; then
    echo 'Unexpected proof policy override' >&2
    exit 1
fi
if git grep -nE '^[[:space:]]*(pub[[:space:]]+)?axiom[[:space:]]' -- '*.antt'; then
    exit 1
fi
