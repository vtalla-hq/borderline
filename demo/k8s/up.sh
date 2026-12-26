#!/usr/bin/env bash
# Loads the demo into a kind cluster you own. Usage: demo/k8s/up.sh [kind-cluster-name]
# Refuses any other kind of cluster because it edits the cluster's DNS.
set -euo pipefail
cluster="${1:-borderline}"
demo="$(cd "$(dirname "$0")/.." && pwd)"
kc() { kubectl --context "kind-$cluster" "$@"; }
kc version >/dev/null

docker compose -f "$demo/docker-compose.yml" --profile driver build
kind load docker-image --name "$cluster" \
  northbank/{web,accounts,payments,support,statements,vendors,driver}:dev

kc apply -f "$demo/k8s/00-namespaces.yaml"
docker compose -f "$demo/docker-compose.yml" run --rm certs >/dev/null
certs="$demo/certs"
kc -n northbank-vendors create secret generic vendor-tls --dry-run=client -o yaml \
  --from-file="$certs/vendor.crt" --from-file="$certs/vendor.key" | kc apply -f -
kc -n northbank create configmap vendor-ca --from-file="$certs/vendor-ca.crt" --dry-run=client -o yaml | kc apply -f -
# Only create the trust bundle once: a capture tool may have added its own CA.
kc -n northbank get configmap trust-bundle >/dev/null 2>&1 ||
  kc -n northbank create configmap trust-bundle --from-file=ca.crt="$certs/vendor-ca.crt"

# <vendor>.<region>.vendor.example -> the vendor's Service, for every pod.
if ! kc -n kube-system get configmap coredns -o jsonpath='{.data.Corefile}' | grep -q vendor.example; then
  corefile="$(mktemp)"
  kc -n kube-system get configmap coredns -o jsonpath='{.data.Corefile}' >"$corefile"
  cat >>"$corefile" <<'DNS'

vendor.example:53 {
    errors
    rewrite name regex ^([a-z]+)\.(.+\.)?vendor\.example\.$ {1}.northbank-vendors.svc.cluster.local answer auto
    kubernetes cluster.local
}
DNS
  kc -n kube-system create configmap coredns --from-file=Corefile="$corefile" --dry-run=client -o yaml | kc apply -f -
  rm -f "$corefile"
  kc -n kube-system rollout restart deployment/coredns
  kc -n kube-system rollout status deployment/coredns --timeout=90s
fi

kc apply -f "$demo/k8s/10-config.yaml" -f "$demo/k8s/20-bank.yaml" -f "$demo/k8s/30-vendors.yaml"
kc -n northbank-vendors wait --for=condition=Available deployment --all --timeout=120s
kc -n northbank wait --for=condition=Available deployment --all --timeout=120s
