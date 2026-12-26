# Northbank demo

A small fake bank used as a test target for Borderline. It mishandles customer data on
purpose. Use made-up people only, on a machine or cluster you own. The vendors are fake
too and use reserved `.example` names.

`answerkey/` is off limits if you work on detection. Read its README before opening
anything else there.

| Service | Language | Job |
|---|---|---|
| web | Node | Public API |
| accounts | Go | Customer records, in memory |
| support | Python | Support bot |
| payments | Go | Payments |
| statements | Python | Delayed statement batch |
| logs, errors, analytics, ai, hooks | Go | Fake vendors that keep what they receive |

## Laptop

    cd demo
    BATCH_DELAY_SECONDS=10 docker compose up -d --build
    python3 driver/driver.py --web http://127.0.0.1:18080 --count 3
    docker compose down

Memory limits add up to 656 MB for the ten running containers, plus 48 MB for the
optional driver container.

## Kubernetes (kind)

    kind create cluster --name borderline
    demo/k8s/up.sh borderline
    kubectl apply -f demo/k8s/driver-job.yaml

`up.sh` adds a `vendor.example` block to the cluster's CoreDNS so the vendor names
resolve, and refuses clusters that kind didn't make. k3s would need the same DNS block in
its own `coredns-custom` ConfigMap; that isn't tested. The bank runs in `northbank`,
labelled `borderline.vtalla-hq.github.io/test-namespace: "true"` (what Borderline checks)
and `borderline.dev/test-target: "true"`. The vendors run in `northbank-vendors`
without those labels, because they stand for the outside world. Each has an address in
203.0.113.0/24, a range reserved for documentation, set through the Service `externalIPs`
field. A connection sensor therefore sees an address outside the pod and service ranges.

## Planting your own people

`POST /api/customers` takes `name`, `email`, `phone`, `postal_code`, `sin`, `address`,
`date_of_birth`, `account_number` (all required) and `note`. It returns the record with an
`id`. The driver takes a JSON list of the same records, or the `borderline.people/v1` file
that `borderline run` writes. It reads `BORDERLINE_PEOPLE_FILE` by itself:

    python3 driver/driver.py --customers people.json --run-batch

| Call | Body |
|---|---|
| `GET /api/customers/{id}` | |
| `GET /api/search?q=` | part of a name or phone |
| `POST /api/session/replay` | `text` |
| `POST /api/support` | `customer_id`, `message` |
| `POST /api/payments` | `customer_id`, `amount_cents`, `payee` |
| `POST /api/statements` | `customer_id`; due after `BATCH_DELAY_SECONDS` (default 3600) |
| `POST /api/statements/run` | `{}`; produces everything queued now |
| `GET /readyz` | 200 once every bank service answers |

## Putting a proxy in front

Services read `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, `SSL_CERT_FILE` and
`NODE_EXTRA_CA_CERTS`.

- Compose: set `DEMO_PROXY` and `DEMO_CA_PATH`, see `.env.example`.
- Kubernetes: create a ConfigMap `egress-proxy` in `northbank` with `HTTP_PROXY` and
  `HTTPS_PROXY`, put your CA after the vendor CA in the `trust-bundle` ConfigMap (key
  `ca.crt`), then restart the deployments.

The proxy must trust `certs/vendor-ca.crt` itself. Certificates it issues need an
authority key ID, because Python 3.13+ rejects ones without it.

Vendor hostnames come from `.env` in compose, and from `k8s/10-config.yaml` in
Kubernetes. After changing them in compose, delete `certs/vendor*` so new certificates
are made. The answer key uses the default names.
