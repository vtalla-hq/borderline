# Running Borderline in Kubernetes

Only on clusters you control. Borderline reads decrypted traffic of the namespace it tests.

```
borderline-system              bank-test (labelled by you)
  operator --creates--> Job      your app --> borderline-proxy --> vendors
                        |                         |
  borderline-ebpf ------+----- mutual TLS --------+
  (every node)
```

The operator turns a `ResidencyTest` into a Job that runs `borderline run`, one at a time, and copies its result into the resource's status. The Job is the collector: the sensors wait for it and join each new run. A `ResidencyTest` runs once.

## Try it on kind

`deploy/test-kind.sh` creates a cluster, runs the action five times against the app in `deploy/sample` (known leak, no baseline, new leak, a namespace the chart was not set up for, label removed), checks the exit codes and deletes the cluster.

To install into a kind cluster of your own, create the namespace, label it yourself, then:

```
deploy/install-kind.sh <cluster> <test-namespace>
```

For another cluster: build the four targets of `deploy/docker/Dockerfile` and put the images where the cluster can pull them, create the Secret `borderline-database` with a PostgreSQL URL in key `url`, run `deploy/make-certs.sh borderline-system <test-namespace>`, then `helm install` the chart. Install it once per cluster; its names are fixed.

Your app must send its traffic through `http://borderline-proxy:3128` (`HTTP_PROXY`, `HTTPS_PROXY`). For HTTPS it must also trust the CA at `http://borderline-proxy:3128/ca.crt`. That CA is new each time the proxy starts. Outside a test run the proxy answers 503.

## The demo bank, with proxy and eBPF

From the repository root, on Linux with cgroup v2 and docker, kind, kubectl, helm, jq and openssl:

```bash
cluster=borderline
kind create cluster --name $cluster --image kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5

# 1. The bank and its fake vendors.
demo/k8s/up.sh $cluster

# 2. Borderline. The proxy trusts the vendors' CA; the vendors count as outside the cluster.
deploy/install-kind.sh $cluster northbank \
  --set proxy.upstreamCAConfigMap=vendor-ca --set proxy.upstreamCAKey=vendor-ca.crt \
  --set 'ebpf.externalNamespaces={northbank-vendors}'

# 3. The bank uses the proxy and trusts its CA. Repeat this step whenever the proxy restarts.
dir=$(mktemp -d)
kubectl get --raw /api/v1/namespaces/northbank/services/borderline-proxy:proxy/proxy/ca.crt >"$dir/proxy-ca.crt"
kubectl -n northbank get configmap vendor-ca -o jsonpath='{.data.vendor-ca\.crt}' >"$dir/vendor-ca.crt"
cat "$dir/vendor-ca.crt" "$dir/proxy-ca.crt" >"$dir/bundle.crt"
kubectl -n northbank create configmap trust-bundle --from-file=ca.crt="$dir/bundle.crt" --dry-run=client -o yaml | kubectl apply -f -
kubectl -n northbank create configmap egress-proxy --from-literal=HTTP_PROXY=http://borderline-proxy:3128 \
  --from-literal=HTTPS_PROXY=http://borderline-proxy:3128 --dry-run=client -o yaml | kubectl apply -f -
bank="web accounts payments support statements"
kubectl -n northbank rollout restart deployment $bank
for d in $bank; do kubectl -n northbank rollout status deployment $d --timeout=120s; done

# 4. The test. Exit code 4 is expected: the bank leaks, and there is no baseline.
TEST=deploy/sample/demo-bank.yaml REPORT=report.json deploy/action/run.sh

kind delete cluster --name $cluster
```

The full report is in `report.json`. Set `matcher: decoder` in the manifest once the decoder exists; until then the plain-text search is used, and compressed bodies show up as not read. To test again without rebuilding, repeat step 4.

## In GitHub Actions

```yaml
- uses: vtalla-hq/borderline@<commit>
  with:
    kind-cluster: kind            # builds and installs Borderline
    test-namespace: bank-test     # exists and carries the label
    test: residency/test.yaml
    baseline: residency/baseline.json
```

It fails on a leak that is not in the baseline, and also when the run was incomplete, unless you set `allow-incomplete: true`. To accept a leak, copy its fingerprint from the job summary into the baseline. `.github/workflows/sample.yml` is a full example. The report is also in the Job's log, and holds short excerpts of the test traffic.

## Who gets which rights

`operator/internal/chart` tests this list, so a change to the chart has to change it there too.

| Part | Kubernetes API | Container |
|---|---|---|
| operator | ResidencyTests and Jobs in its own namespace; `get` on the test namespace | non-root, no capabilities |
| test Job | `get` on the test namespace | same |
| proxy | the same, plus pods, services and jobs in the test namespace (read) | same |
| eBPF sensor | like the proxy, plus listing nodes and service ranges | root with three capabilities, reads the host's `/sys/fs/cgroup` |

The eBPF sensor needs more for these reasons:

- `BPF` and `PERFMON` load its programs and attach them to the kernel's UDP send functions. `NET_ADMIN` attaches the connect programs to the pods' cgroup.
- It runs as root because Kubernetes gives added capabilities to root only. All other capabilities are dropped, it isn't privileged and its file system is read-only.
- It mounts the cgroup tree, read-only, to find out which pod a connection belongs to.
- It does not use `hostNetwork` or `hostPID`. The programs hook into cgroups, so they see every pod's connections from any network namespace.

So `borderline-system` can't enforce the `baseline` or `restricted` pod security level. The test namespace can enforce `restricted`.

Anyone who may create ResidencyTests or Jobs in `borderline-system` can use the database and TLS secrets there. Keep other workloads out of it.

## AWS

`infra/` describes one small server with k3s, no open ports and a budget email. It has only been validated and tested with mocks (`terraform test`), never applied. Applying it costs money, and the budget is a warning, not a cap.
