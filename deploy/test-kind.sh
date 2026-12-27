#!/usr/bin/env bash
# Shows, on a throwaway kind cluster, that the action passes on a known leak and fails on a
# new one, and that an unlabelled namespace is refused. Deletes the cluster at the end.
# Usage: deploy/test-kind.sh [cluster-name]. Needs docker, kind, kubectl, helm, jq, openssl
# and python3 with PyYAML.
set -euo pipefail
cluster="${1:-borderline-platform}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
node=kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5
work="$(mktemp -d)"
export KUBECONFIG="$work/kubeconfig"

if kind get clusters 2>/dev/null | grep -qx "$cluster"; then
  echo "cluster $cluster exists already; this script only deletes what it made" >&2
  exit 1
fi
finish() {
  status=$?
  if [ $status != 0 ]; then
    kubectl get pods -A -o wide || true
    kubectl -n borderline-system describe pods | tail -60 || true
    for d in -n\ borderline-system\ deploy/borderline-operator -n\ borderline-system\ ds/borderline-ebpf -n\ bank-test\ deploy/borderline-proxy; do
      # shellcheck disable=SC2086 # the words are separate arguments
      kubectl logs $d --tail=20 || true
    done
  fi
  kind delete cluster --name "$cluster"
  rm -rf "$work"
  exit $status
}
trap finish EXIT
kind create cluster --name "$cluster" --image "$node" --wait 120s

kubectl apply -f "$here/sample/app.yaml"
kubectl -n bank-test rollout status deployment/signup --timeout=180s
kubectl -n bank-test-vendors rollout status deployment/analytics --timeout=180s

# expect <exit code> <result> <action inputs...>
expect() {
  local want=$1 result=$2 code=0
  shift 2
  : >"$work/output"
  echo "--- expecting exit code $want, $result"
  GITHUB_OUTPUT="$work/output" python3 "$here/action/local.py" report="$work/report.json" "$@" || code=$?
  if [ "$code" != "$want" ] || ! grep -qx "result=$result" "$work/output"; then
    echo "FAILED: exit code $code" >&2
    cat "$work/output" >&2
    exit 1
  fi
}

test=test="$here/sample/residency-test.yaml"
baseline=baseline="$here/sample/baseline.json"

expect 0 NoNewLeaks "$test" "$baseline" kind-cluster="$cluster" test-namespace=bank-test
jq -e '.coverage.proxy_sensors == 1 and .coverage.ebpf_sensors == 1 and .coverage.connections > 0 and (.leaks | length) == 1' "$work/report.json" >/dev/null

expect 4 NewLeaks "$test" # the same leak without a baseline

echo "--- a pull request that also sends the email address"
kubectl -n bank-test set env deployment/signup LEAK_EMAIL=true
kubectl -n bank-test rollout status deployment/signup --timeout=180s
expect 4 NewLeaks "$test" "$baseline"
jq -e '[.leaks[] | select(.new).field] == ["email"]' "$work/report.json" >/dev/null

echo "--- a namespace without the label"
sed 's/targetNamespace: bank-test$/targetNamespace: bank-test-vendors/' "$here/sample/residency-test.yaml" >"$work/unlabelled.yaml"
expect 3 Refused test="$work/unlabelled.yaml" "$baseline"
kubectl label namespace bank-test borderline.vtalla-hq.github.io/test-namespace-
expect 3 Refused "$test" "$baseline"
kubectl -n borderline-system get residencytests -o jsonpath='{.items[*].status.message}' | grep -q 'namespace "bank-test" is not labelled'

echo "--- the API server enforces the resource's rules"
rule() { # wanted-error jq-filter
  if out="$(kubectl create --dry-run=client -o json -f "$here/sample/residency-test.yaml" | jq "del(.metadata.namespace) | $2" | kubectl -n borderline-system create --dry-run=server -f - 2>&1)" ||
    ! grep -q "$1" <<<"$out"; then
    echo "FAILED: wanted '$1', got: $out" >&2
    exit 1
  fi
}
rule 'exactly one of driver and duration' '.spec.duration = "1m"'
rule 'less than or equal to 20' '.spec.people = 21'
if out="$(kubectl -n borderline-system patch residencytests --type merge -p '{"spec":{"people":3}}' "$(kubectl -n borderline-system get residencytests -o jsonpath='{.items[0].metadata.name}')" 2>&1)" || ! grep -q immutable <<<"$out"; then
  echo "FAILED: the spec could be changed: $out" >&2
  exit 1
fi
kubectl -n borderline-system get residencytests
echo "all checks passed"
