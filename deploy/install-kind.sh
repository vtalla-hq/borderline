#!/usr/bin/env bash
# Builds the images from source and installs Borderline into a kind cluster, with a
# throwaway database. Usage: deploy/install-kind.sh <kind-cluster> <test-namespace> [helm arguments]
# The test namespace must exist and already carry the test label.
set -euo pipefail
cluster="${1:?kind cluster}" test="${2:?test namespace}"
shift 2
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ns=borderline-system

# Everything below goes to this cluster, whatever the current context is.
KUBECONFIG="$(mktemp)"
export KUBECONFIG
trap 'rm -f "$KUBECONFIG"' EXIT
kind get kubeconfig --name "$cluster" >"$KUBECONFIG"

label="$(kubectl get namespace "$test" -o jsonpath='{.metadata.labels.borderline\.vtalla-hq\.github\.io/test-namespace}')"
if [ "$label" != true ]; then
  echo "namespace $test is not labelled borderline.vtalla-hq.github.io/test-namespace=true; label it yourself if it is a test system you control" >&2
  exit 3
fi

images=(borderline borderline-proxy borderline-ebpf borderline-operator)
for image in "${images[@]}"; do
  docker build -q -f "$here/docker/Dockerfile" --target "$image" -t "$image:dev" "$here/.."
done
kind load docker-image --name "$cluster" "${images[@]/%/:dev}"

kubectl create namespace "$ns" --dry-run=client -o yaml | kubectl apply -f -
kubectl -n "$ns" apply -f "$here/dev/postgres.yaml"
"$here/make-certs.sh" "$ns" "$test"
kubectl -n "$ns" rollout status deployment/borderline-dev-db --timeout=180s
helm upgrade --install borderline "$here/helm/borderline" -n "$ns" --set testNamespace="$test" --wait --timeout 3m "$@"
