#!/usr/bin/env bash
# Shows Borderline catching leaks in the fake demo bank, on a throwaway kind cluster that is
# deleted at the end. No accounts needed. Everything in it is made up.
# Usage: deploy/demo.sh [report file]. Needs Linux with cgroup v2, docker, kind, kubectl, helm, jq and openssl.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
report="${1:-report.json}"
cluster=borderline-demo
node=kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5

for tool in docker kind kubectl helm jq openssl; do
  command -v "$tool" >/dev/null || { echo "This demo needs $tool." >&2; exit 2; }
done
if grep -qx "$cluster" <<<"$(kind get clusters 2>/dev/null)"; then
  echo "cluster $cluster exists already; this script only deletes what it made" >&2
  exit 1
fi
work="$(mktemp -d)"
export KUBECONFIG="$work/kubeconfig" # leaves your own kubectl settings alone
finish() {
  status=$?
  kind delete cluster --name "$cluster" >/dev/null 2>&1 || true
  if [ $status != 0 ]; then tail -40 "$work/log" >&2 || true; fi
  rm -rf "$work"
  exit $status
}
trap finish EXIT
quietly() { "$@" >>"$work/log" 2>&1; }

echo "1/4 Creating a cluster"
quietly kind create cluster --name "$cluster" --image "$node" --wait 120s

echo "2/4 Starting the fake bank and its fake vendors"
quietly demo/k8s/up.sh "$cluster"

echo "3/4 Installing Borderline (the first build is slow)"
# The proxy trusts the vendors' CA. The vendors count as outside the cluster.
quietly deploy/install-kind.sh "$cluster" northbank \
  --set proxy.upstreamCAConfigMap=vendor-ca --set proxy.upstreamCAKey=vendor-ca.crt \
  --set 'ebpf.externalNamespaces={northbank-vendors}'

# The bank uses the proxy and trusts its CA, which is new each time the proxy starts.
kubectl get --raw /api/v1/namespaces/northbank/services/borderline-proxy:proxy/proxy/ca.crt >"$work/proxy-ca.crt"
kubectl -n northbank get configmap vendor-ca -o jsonpath='{.data.vendor-ca\.crt}' >"$work/vendor-ca.crt"
cat "$work/vendor-ca.crt" "$work/proxy-ca.crt" >"$work/bundle.crt"
kubectl -n northbank create configmap trust-bundle --from-file=ca.crt="$work/bundle.crt" --dry-run=client -o yaml >"$work/trust.yaml"
kubectl -n northbank create configmap egress-proxy --from-literal=HTTP_PROXY=http://borderline-proxy:3128 \
  --from-literal=HTTPS_PROXY=http://borderline-proxy:3128 --dry-run=client -o yaml >"$work/proxy.yaml"
quietly kubectl apply -f "$work/trust.yaml" -f "$work/proxy.yaml"
bank=(web accounts payments support statements)
quietly kubectl -n northbank rollout restart deployment "${bank[@]}"
for d in "${bank[@]}"; do quietly kubectl -n northbank rollout status deployment "$d" --timeout=120s; done

echo "4/4 Planting fake customers and watching what leaves"
code=0
TEST=deploy/sample/demo-bank.yaml REPORT="$report" deploy/action/run.sh >"$work/result" 2>>"$work/log" || code=$?
sed -n '/^### /,$p' "$work/result" | grep -v '^::'
if [ "$code" != 4 ]; then # 4 means: leaks found, and no baseline accepts them
  echo "expected exit code 4, got $code" >&2
  exit 1
fi

echo
echo "All customers, services and vendors above are made up. Full report: $report"
