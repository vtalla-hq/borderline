# Contract

Everything the lanes share. If code and this file disagree, that is a bug: report it, don't work around it.
The lead owns this file, `proto/`, `gen/` and the database schema. Ask for changes; don't edit them.

## 1. Who owns what

| Path | Owner | Contents |
|---|---|---|
| `proto/`, `gen/`, `docs/CONTRACT.md`, `docs/examples/`, `cmd/borderline/`, `internal/{collector,guard,model,mtls,people,store}/` | lead | shared base |
| `internal/match/` | match | the nested decoder and the plain-text baseline. See `docs/OWNER_TASK.md` for a walkthrough. |
| `demo/` | leaky-app | fake bank and vendors, own Go module |
| `internal/proxy/`, `internal/ebpf/`, `cmd/borderline-proxy/`, `cmd/borderline-ebpf/` | capture | the two sensors |
| `internal/geo/`, `internal/report/`, `cmd/borderline/wire.go` | locate | location grading, HTML and PDF report |
| `web/` | web | React viewer for the report JSON |
| `operator/`, `deploy/`, `infra/`, `.github/`, `action.yml` | platform | operator (own Go module), Helm, Terraform, Action |

No lane except leaky-app may read `demo/answerkey`.

`go.mod` is shared. A lane may add a dependency it needs with `go get module@version && go mod tidy`, committing `go.mod` and `go.sum` with the code that uses it.

## 2. Safety guard

Borderline reads decrypted traffic, so it only works in a Kubernetes namespace labelled:

```yaml
metadata:
  labels:
    borderline.vtalla-hq.github.io/test-namespace: "true"
```

The value must be exactly `true`. A missing label, another value, an unknown namespace or an API error all mean refusal (exit code 3).

Every process that reads traffic must:

1. call `guard.Check(ctx, reader, namespace)` before opening a socket, certificate or eBPF program. It returns a `guard.Pass`;
2. take that `guard.Pass` as a constructor parameter (`proxy.New(pass, ...)`, `ebpf.New(pass, ...)`) and return an error if `!pass.Valid()`. A valid Pass can only come from `guard.Check`;
3. ignore traffic for which `pass.Allows(namespace)` is false;
4. run `guard.Watch(ctx, reader, pass, 30*time.Second)` and stop reading when it returns an error, because the label may be removed during a run.

`guard.FromKubeconfig(path)` gives the real reader; an empty path means in-cluster config, then `$KUBECONFIG`, then `~/.kube/config`. The service account needs only `get` on `namespaces`, limited by `resourceNames` to the test namespace.

The operator must never add the label itself. A person sets it.

## 3. How a test run starts

```
borderline run --namespace bank-test --people 5 --people-out people.json \
  --report-out report.json -- ./drive-the-app.sh
```

1. The guard is checked. Nothing else happens before this.
2. The database is migrated. The run gets an ID, its fake people are generated and their markers stored.
3. The people file is written, and the collector starts listening on `--listen`.
4. The command waits up to `--sensor-timeout` for one proxy and one eBPF sensor. If either is missing the run continues, and the report says `incomplete`.
5. The command after `--` runs with `BORDERLINE_RUN_ID`, `BORDERLINE_PEOPLE_FILE` (absolute path) and `BORDERLINE_COLLECTOR` (address) set. It seeds the fake people and uses the app. With no command, the run lasts for `--duration` or until interrupted.
6. After `--settle`, the collector stops, the run is marked finished, and the report is written.

| Flag of `run` | Default | Meaning |
|---|---|---|
| `--namespace` | required | labelled namespace |
| `--kubeconfig` | empty | see section 2 |
| `--database-url` | `$BORDERLINE_DATABASE_URL` | PostgreSQL URL |
| `--listen` | `127.0.0.1:7443` | collector address |
| `--tls-cert`, `--tls-key`, `--tls-client-ca` | empty | mutual TLS. **Required when `--listen` is not a loopback address.** |
| `--people` | `5` | 1 to 20 |
| `--people-out` | `people.json` | people file |
| `--matcher` | `decoder` | `decoder`, or `plaintext` to compare with a plain-text search |
| `--duration` | `0` | `0` means until interrupted. Not allowed with a command. |
| `--sensor-timeout` | `30s` | |
| `--settle` | `5s` | wait for late traffic |
| `--report-out` | `report.json` | |
| `--summary-out` | empty | short JSON, under 4096 bytes. The operator passes `/dev/termination-log`. |
| `--baseline`, `--check` | | same as `report` |

`borderline report --run <id>` flags: `--database-url`, `--format json|html|pdf|baseline` (default `json`), `--out` (default stdout), `--summary-out`, `--baseline <file>`, `--check`. PDF needs an installed Chromium-based browser, or its path in `BORDERLINE_BROWSER`. HTML and PDF mask personal values; JSON keeps the raw excerpts. `baseline` writes the file that `--baseline` reads. An accepted leak stays accepted even if its destination later moves.

`borderline people` flags: `--count 5`, `--run-id` (random if empty), `--out` (default stdout). It reads no traffic, so it needs neither the guard nor a database.

Exit codes, for `run` and `report`:

| Code | Meaning |
|---|---|
| 0 | done. With `--check`: complete, and no leak outside the baseline |
| 1 | error, including a failed drive command |
| 2 | bad flags |
| 3 | refused by the safety guard |
| 4 | with `--check`: at least one new leak |
| 5 | with `--check`: no new leak, but the result is `incomplete` |

Baseline file, which holds accepted leaks:

```json
{"schema": "borderline.baseline/v1", "fingerprints": ["0123456789abcdef"]}
```

Without `--baseline`, every leak counts as new.

Summary file:

```json
{"schema": "borderline.summary/v1", "run_id": "r042-9f3ac1d2", "verdict": "leaks_found", "leaks": 3, "new_leaks": 1, "unreadable": 2}
```

## 4. Markers and people

A marker is the field's own value. There is no tag to spot: each value is generated so that no other person, field or recent run has it.

**Run ID**: `r` + 3-digit slot (000 to 199) + `-` + 8 hex characters, such as `r042-9f3ac1d2`. Pattern `^r[01][0-9]{2}-[0-9a-f]{8}$`. The store hands out the slot used longest ago. **Person ID**: `p01` to `p20`.

`serial = slot * 20 + (person - 1)` gives 4,000 combinations. Each field maps the serial (plus the hex part, where the field has room) one-to-one onto its value space. So two runs with different slots never share a value in any field. `borderline people` without a database picks a random slot, so it does not have that guarantee.

| `field` | Shape | Example source of uniqueness |
|---|---|---|
| `given_name` | `Test` + 3 syllables | syllables |
| `family_name` | `Faux` + 4 syllables | syllables |
| `email` | `fake.` + 6 characters + `@example.com`, `.net` or `.org` | reserved domains |
| `phone` | `+1-AAA-555-01NN`, AAA a Canadian area code | area code and NN |
| `sin` | `NNN NNN NNN` | **always fails the Luhn check** |
| `date_of_birth` | `YYYY-MM-DD`, 1930 to 2003 | day number |
| `street_address` | `NNNN rue Imaginaire-` + 3 syllables | syllables |
| `postal_code` | `ANA NAN` starting G, H or J | whole code |
| `account_number` | `9990` + 8 digits | digits |

People file, `borderline.people/v1`. A generated example is in `docs/examples/people.json`:

```json
{
  "schema": "borderline.people/v1",
  "notice": "Synthetic test data. These people do not exist.",
  "run_id": "r042-9f3ac1d2",
  "people": [{"person_id": "p01", "given_name": "...", "family_name": "...", "email": "...", "phone": "...",
    "sin": "...", "date_of_birth": "...", "street_address": "...", "postal_code": "...", "account_number": "..."}]
}
```

An app rarely uses these exact names. Whatever seeds it does the mapping. For the demo bank: `name` is `given_name` + space + `family_name`, `address` is `street_address`, and the other names match.

**Forms**: other normal ways to write a value, such as `5145550142` for a phone number. `people.Forms(field, value)` lists them, the value itself always being the leading entry. Matchers search for every form, byte for byte. Case changes, hashing, encryption and paraphrasing are not covered, and leaks hidden that way will be missed.

Date of birth, phone and postal code have small value spaces, so an app's own data can contain the same value by chance. Check the excerpt.

The matcher looks for this run's markers and those of runs started in the same namespace within the last 7 days. That is how a value sent hours later by a batch job is still traced to the run that planted it.

## 5. gRPC

The definition is `proto/borderline/v1/borderline.proto`; generated Go is in `gen/borderline/v1`. `make proto` regenerates it. A collector serves one run and exits with it. `internal/mtls` builds the credentials for both sides. Sensors take `--collector`, `--tls-ca`, `--tls-cert`, `--tls-key`, and may only use plaintext gRPC to a loopback address.

**ReportSensor**: call it before reading traffic, every 10 seconds, and at shutdown. Use the returned `run_id` in every message. `dropped_events` is the running total for that instance; anything above 0 makes the report `incomplete`.

**SendCapture**: one stream per outgoing request.

- Frames: one `start`, any number of `body`, one `end`. A body frame holds at most 65,536 bytes.
- Remove transfer encoding (chunking, HTTP/2 framing). Keep content encoding: the matcher decompresses, so gzip bodies are sent as gzip.
- Send all headers, including `Authorization` and `Cookie`, since leaks hide there. The collector never stores text around a header match.
- Forward while reading. Never hold a whole body in memory. If your buffer fills, stop forwarding the body and send `end` with `TRUNCATED`; don't silently skip bytes.
- A stream that breaks after `start` is recorded as truncated.
- Requests only. Responses are not captured.
- WebSocket and other upgraded connections: send the upgrade request as a capture, then `ReportUnreadable` with `UNSUPPORTED_PROTOCOL`.

**ReportConnection**: every outbound connection from the namespace's pods. The sensor sets `route`: `PROXY` when the destination is the egress proxy, `CLUSTER` when it is a pod, service or node address, otherwise `DIRECT`. Exclude the proxy's own connections. The collector turns each `DIRECT` into an unreadable entry with reason `bypassed_proxy`; the sensor must not also call `ReportUnreadable` for it.

**ReportUnreadable**: traffic the proxy saw but could not read, for reasons `TLS_NOT_INTERCEPTED` and `UNSUPPORTED_PROTOCOL`. The collector sets all other reasons.

**GetReport**: the report JSON for the collector's run so far.

| Status | When |
|---|---|
| `INVALID_ARGUMENT` | bad ID, missing field, frame out of order, oversized frame, reason or enum not allowed |
| `FAILED_PRECONDITION` | `run_id` is not this collector's run. Call `ReportSensor` again and use the new one. |
| `PERMISSION_DENIED` | the namespace is not the guarded one |
| `ALREADY_EXISTS` | this ID was already stored. Safe to ignore after a retry. |
| `INTERNAL` | storage or matcher failure. The capture was not stored; retry it only if you still have the bytes, otherwise add 1 to `dropped_events`. |

A destination needs a port, and a host or an IP. Source `workload` is the owning Deployment, StatefulSet, DaemonSet, CronJob or Job name, not the pod name. Leave it empty if you can't resolve it.

## 6. Matcher (Go)

`internal/match/match.go` is the definition:

```go
type Matcher interface {
	Scan(ctx context.Context, in Input) (Result, error)
}
```

The collector calls `Scan` once for the URL, once per header and once for the body, always reading from a stream. `Result.Hits` are markers found. `Result.Gaps` are parts it could not decode; each becomes an unreadable entry. An error means the scan itself failed.

`Scan` returns at most one hit per marker, the one with the fewest steps. One Matcher is shared by all captures of a run, so `Scan` must be safe to call from many goroutines.

`Hit.Steps` lists the layers that were undone, outermost at the left. Allowed values: `gzip`, `zlib`, `base64`, `base64url`, `hex`, `percent`, `json`, `form`, `multipart`. Empty means no decoding was needed. The plain-text baseline always gives an empty list.

The baseline reports compressed bodies as gaps. It cannot tell that a base64 string hides something, so its reports carry that limit in `notice`.

The default `decoder` matcher (`internal/match/decoder.go`) enforces these rules and limits:

- **Digit and boundary rule** (`internal/match/index.go`): in text, a value that starts or ends with a digit is ignored if another digit touches it, except a phone number's leading `1` or `001`. In binary data such as protobuf, one or two touching digits are allowed (because field tags and lengths can be ASCII digits), and three or more are rejected. All-digit values are also ignored after `0.` or inside a hex run of 16 or more characters. A six-character postal code without a space is ignored between letters or digits.
- **Limits** (`internal/match/match.go`, `internal/match/decoder.go`, `internal/match/layer.go`, `internal/match/inflate.go`): `MaxDepth` is 8 nested layers; `MaxDecodedBytes` is 64 MiB of decompressed output per `Scan` (each gzip member or zlib stream also charges 256 bytes); at most 256 layers may be open at once; and total bytes pushed into child layers are capped at `MaxDecodedBytes + 16 * bodyBytes + 4 * inflatedBytes`. Hitting a limit records `GapLimit` (`limit_reached`), stops further decoding for that scan, and keeps searching the raw body. At most 64 distinct gaps are kept per scan.
- **Split values** (`internal/match/join.go`): halves are remembered per `(workload, destination, part, header)` in a 4,096-entry ring (at most 64 pieces per scan) and joined across two requests arriving in either order, including inside complete encodings. Requests without a known workload or destination are not remembered. Outside the start and end of a raw body (in JSON strings, form values, URLs and headers), only values of at least 12 characters with both halves at least 3 characters are joined.
- **Known misses without a gap** (`internal/match/decoder.go`): beyond Section 4's exclusions, the decoder misses without a gap: unannounced raw deflate, brotli or snappy; zlib, zstd or zip not starting a layer, line, form value or quoted string; zlib damaged before 32 bytes of varied text (or under 32 bytes written as characters); quoted-printable outside multipart, UTF-16 without a charset, JSON byte arrays, base32, base85, HTML entities, hex with separators, base64 with spaces or non-multiple-of-4 line wraps, mixed JSON and percent escapes in one value, escapes within 8 bytes of binary data, and values starting right after a backslash in base64; and values cut across three or more requests, across line breaks or `aws-chunked` chunk boundaries, mid-encoding, or below the split-value length thresholds.

## 7. Location (Go)

```go
// internal/model
type Locator interface {
	Locate(ctx context.Context, host string, ip netip.Addr) (Location, error)
}
```

`ip` may be the zero `Addr`, and `host` may be empty. `internal/geo` provides `geo.New(...)`, returned from `newLocator` in `cmd/borderline/wire.go`. `BORDERLINE_GEO_DB` and `BORDERLINE_ASN_DB` name optional `.mmdb` files, such as the free DB-IP Lite ones (CC BY 4.0, credited in the report). Without them only a hostname that names a region gets an answer. The collector calls it once per destination and run, may do so from several goroutines, and gives it 5 seconds. An error is stored as unknown.

Leaving Quebec and leaving Canada are **separate facts with separate grades**. Ontario is outside Quebec and inside Canada.

| `answer` | `grade` |
|---|---|
| `yes`, `no` | `confirmed`: the vendor's own address names the region. `likely`: a location database says so. |
| `unknown` | always `unknown` |

`Location.Validate()` enforces: grade is `unknown` exactly when the answer is; `left_canada: yes` needs `left_quebec: yes`; `left_quebec: no` needs `left_canada: no`. A Canadian address with no known province is `left_canada: no`, `left_quebec: unknown`. Anycast and CDN addresses are unknown.

`country` is ISO 3166-1 alpha-2, or empty. `region` is free text, such as `ca-central-1` or `Ontario`. `evidence` needs at least one entry: `{"method": "vendor_hostname" | "ip_database" | "none", "detail": "readable sentence"}`.

This is where the network endpoint appears to be, not where the vendor stores data.

## 8. Report JSON

`borderline.report/v1`. Go types are in `internal/model/report.go`; a full generated example is in `docs/examples/report.json`, which tests keep up to date. Lists are never `null`. Times are RFC 3339 in UTC.

| Key | Meaning |
|---|---|
| `schema`, `generated_at` | |
| `notice` | "technical test, not legal advice" text. Every rendering must show it. |
| `run` | `id`, `namespace`, `matcher`, `status`, `started_at`, `finished_at` (null while running) |
| `verdict` | see below |
| `incomplete_reasons` | sentences; empty when coverage was complete |
| `coverage` | `captures`, `body_bytes`, `connections`, `direct_connections`, `dropped_events`, `proxy_sensors`, `ebpf_sensors` |
| `leaks` | findings grouped by `fingerprint`. Use this for the field, service, vendor, place map. |
| `findings` | each occurrence with its evidence |
| `unreadable` | traffic nobody could read |

`leaks[]`: `fingerprint`, `new` (true when not in the baseline), `field`, `workload`, `destination`, `people` (sorted person IDs), `count`, `first_seen`, `finding_ids`. One host can resolve to addresses in several places; `destination` is then the one furthest from home (left Canada, then unknown, then stayed), and `findings` has them all.

`findings[]`: `id`, `fingerprint`, `field`, `marker` (`run_id`, `person_id`, `value`), `source` (`namespace`, `workload`, `pod`, `ip`), `destination`, `evidence`, `found_at`.

`evidence`: `capture_id`, `method`, `path` (no query string), `part` (`url`, `header`, `body`), `header` (name, or empty), `steps`, `offset` (in bytes, within the innermost decoded layer), `excerpt` (up to 32 bytes each side; for headers only the match), `joined_with` (other capture IDs when a value was split across requests).

`destination`: `host`, `ip`, `port`, `vendor` (empty if not known), `location` (`country`, `region`, `left_quebec` and `left_canada` as `{"answer", "grade"}`, `evidence`).

`unreadable[]`: `id`, `source`, `destination`, `reason`, `detail`, `capture_id` (or empty), `seen_at`. Reasons: `bypassed_proxy`, `tls_not_intercepted`, `unsupported_protocol`, `truncated`, `not_decoded`, `limit_reached`.

**Verdict**

| Value | When |
|---|---|
| `leaks_found` | at least one leak. `incomplete_reasons` may still be non-empty. |
| `incomplete` | no leak found, but something was unreadable, events were dropped, a sensor never connected, nothing was captured, or the run isn't finished |
| `no_leaks_observed` | no leak, with full coverage. This is not proof of safety. |

Never render any verdict as "safe", "compliant" or a green tick. Show unreadable traffic with the same weight as leaks.

**Fingerprint**, stable between runs so CI can tell old leaks from new:

```
first 16 hex characters of sha256("v1" 0x00 field 0x00 workload 0x00 destination)
```

`destination` is the host, or the IP when there is no host. Person, run, encoding and position are left out on purpose.

## 9. PostgreSQL

Version 18. The schema is `internal/store/migrations/0001_init.sql`, applied by `store.Open`. Only the lead's `internal/store` reads or writes the tables; other lanes use the report JSON.

| Table | One row per |
|---|---|
| `runs` | test run |
| `markers` | person and field in a run |
| `sensors` | sensor instance in a run |
| `destinations` | host, IP and port contacted in a run, with location |
| `captures` | request read. Bodies and query strings are never stored. |
| `findings` | marker found in a capture |
| `connections` | connection seen by eBPF |
| `unreadable` | thing that could not be read |

New migrations are new numbered files. Never edit one that has been committed.

## 10. Kubernetes names

API group `borderline.vtalla-hq.github.io`, version `v1alpha1`, kind `ResidencyTest`. The operator creates a Job that runs `borderline run ... --summary-out /dev/termination-log --check` and copies the summary and exit code into the resource's status. The guard runs inside the Job, not only in the operator.
