#!/usr/bin/env bash
# hack/e2e-shard.py gives every browser spec to exactly one of CI's shards,
# the same each run, a spec it has no minutes for too, and refuses a shard
# that is not there.
set -euo pipefail
# shellcheck source=hack/test/lib.sh
source "$(dirname "$0")/lib.sh"

shards=$(sed -n 's/^ *shard: \[\(.*\)\]$/\1/p' "$ROOT/.github/workflows/ci.yml" | tr -d ' ' | tr ',' '\n' | wc -l)
[ "$shards" -ge 2 ] && pass "ci.yml runs $shards shards" || fail "no shard matrix in ci.yml ($shards)"
grep -q "hack/e2e-shard.py \${{ matrix.shard }} $shards" "$ROOT/.github/workflows/ci.yml" && pass "ci.yml asks for shard i of $shards" || fail "ci.yml does not ask hack/e2e-shard.py for shard i of $shards"

all=$(cd "$ROOT/web/e2e" && ls ./*.spec.ts | sed 's|^\./||' | sort)
got=$(for i in $(seq "$shards"); do python3 -I "$ROOT/hack/e2e-shard.py" "$i" "$shards"; echo; done | tr ' ' '\n' | sed 's|^e2e/||' | grep . | sort)
[ "$got" = "$all" ] && pass "every spec is in one shard, once ($(echo "$all" | wc -l))" || fail "the shards' specs are not the specs: $(diff <(echo "$all") <(echo "$got") | head -5 | tr '\n' ' ')"
again=$(for i in $(seq "$shards"); do python3 -I "$ROOT/hack/e2e-shard.py" "$i" "$shards"; done | md5sum)
twice=$(for i in $(seq "$shards"); do python3 -I "$ROOT/hack/e2e-shard.py" "$i" "$shards"; done | md5sum)
[ "$again" = "$twice" ] && pass "the same shards each run" || fail "the shards change between runs"

# A spec it has no minutes for still goes to one shard.
copy_tree "$SCRATCH" hack/e2e-shard.py web/e2e/minutes.json
cp "$ROOT"/web/e2e/*.spec.ts "$SCRATCH/web/e2e/"
touch "$SCRATCH/web/e2e/zz-new.spec.ts"
n=$(for i in $(seq "$shards"); do python3 -I "$SCRATCH/hack/e2e-shard.py" "$i" "$shards"; echo; done | tr ' ' '\n' | grep -c 'zz-new')
[ "$n" = 1 ] && pass "a new spec goes to one shard" || fail "a new spec is in $n shards"

if python3 -I "$ROOT/hack/e2e-shard.py" 0 "$shards" 2> /dev/null || python3 -I "$ROOT/hack/e2e-shard.py" $((shards + 1)) "$shards" 2> /dev/null; then
  fail "a shard that is not there was given specs"
else
  pass "a shard that is not there is refused"
fi
finish
