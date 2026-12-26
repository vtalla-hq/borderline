# Prior art

Checked 2026-12-26. Star counts are from that day. "Opened" means the project page, abstract or document itself was read, not just a search result. No tool was installed or run, so "not mentioned" means the page we read didn't mention it, not that the feature is proven absent.

## Verdict: PASS, with a narrower claim

I couldn't find another tool that does all of this together:

1. plants fake customers with a separate marker per field,
2. runs them through a multi-service Kubernetes app without changing its code,
3. searches the outgoing traffic, including nested encodings and split values,
4. grades where each finding went and shows the evidence,
5. fails a CI build on a new leak.

**Every one of those parts already exists somewhere.** CanaryLineage plants and traces synthetic values. outflow checks Kubernetes destinations against a residency rule. Mobile privacy research has combined planted or known personal data with destination countries for years. Borderline's case rests on the combination and on measured results.

Safe wording for the README: "I couldn't find another open tool that plants synthetic customers in a Kubernetes app and reports, field by field, which vendor and probable country they reached. Close relatives are listed in `docs/PRIOR_ART.md`."

Do not claim that canary tracing, residency checks in CI, or eBPF egress visibility are new ideas.

## Closest matches

| Project | What it does | What Borderline does that it doesn't |
|---|---|---|
| [CanaryLineage](https://github.com/can821/CanaryLineage) (opened; 0 stars, alpha) | Follows a planted synthetic value through instrumented Express, PostgreSQL and outbound HTTP code. Compares destinations between runs, and exits 1 on a new path and destination. | Needs no code instrumentation, works across languages, decodes transformed values (CanaryLineage matches exact values) and reports location. |
| [outflow](https://github.com/jbrathwa/outflow) (opened; 0 stars, Go) | Kubernetes CLI that changes nothing. Lists which workloads reach the internet and in which country or cloud region, checks a residency rule, marks anycast and CDN addresses `unknown`, and can fail CI. | Shows *which personal data* left. The outflow page describes destination metadata, with no payload inspection or planted records. |
| [Hawk](https://arxiv.org/abs/2306.02496) (opened, paper read in part) | Research prototype on Kubernetes and Istio. Labels personal data fields in service traffic, counts transfers to non-EU countries by IP geolocation, and can use privacy metrics to gate a canary *release*. | Uses planted records instead of hand-labelled fields, decodes nested values, grades location confidence instead of relying on IP lookup, and reports traffic that skips the proxy. |
| [AgentCanary](https://github.com/Logan-Elliott/AgentCanary) (opened) | Plants fake secrets in AI-agent workspaces and spots them in reads, copies, model inputs and HTTP attempts. Handles URL, JSON-escaped, base64 and gzip forms within limits. | Tests a multi-service app with customer records, joins split values (listed there as not covered), reads HTTPS in the test cluster and reports location. |
| [agent-egress-lab](https://github.com/gbesse/agent-egress-lab) (opened; 0 stars) | Runs a Python agent with a synthetic canary, lists destinations, and fails CI if the canary appears in an HTTP send. | Covers non-Python processes, per-field markers, Kubernetes and location. |
| [data-residency-check](https://github.com/SealdropCanada/data-residency-check) (opened; 0 stars, Canadian) | Checks where a website is served from, or lists cloud resources by country. Sorts results into inside, outside or unknown, and can fail CI. | Watches real app traffic for planted records. This tool doesn't examine data contents. |
| [Solitude](https://github.com/nccgroup/Solitude) (opened; 376 stars, NCC Group) | Sends an app's traffic through mitmproxy and searches it for personal data you configure. Recursively decodes base64 and URL encoding and matches common hashes. | Generates the records, targets server-side Kubernetes apps, handles gzip and split values, reports location and gates CI. |

**The method is also published.** A OneUptime article, [How to Prove Data Residency with Cloud Evidence and Data-Flow Tests](https://oneuptime.com/blog/post/2026-09-21-continuous-data-residency-evidence-flow-tests/view) (opened, September 2026), recommends following synthetic customer records with unique markers through an app. It offers no packaged tool for that test. Credit it as describing the approach.

## Other canary and honeytoken work

| Project | What it does | What Borderline does that it doesn't |
|---|---|---|
| [canarywire](https://github.com/pitkonst/canarywire) (opened) | CI test that sends synthetic personal data through an AI privacy gateway and checks what reaches a fake upstream. Exact matching. | Tests a whole app and all its exits, not one gateway. |
| [finleak](https://github.com/vasukoduri/finleak) (opened; 0 stars) | Tests whether financial AI assistants reveal synthetic customers in their *replies*. Decodes base64 and hex, and has a CI gate. | Watches outgoing vendor traffic instead of chatbot answers. |
| [egress-dlp-canary-detector](https://github.com/ejajmahmud/egress-dlp-canary-detector) (opened; 0 stars) | Python function that scans outgoing AI-agent payloads for canaries, secrets and card numbers. | Captures the traffic itself, traces the source service and grades location. |
| [canary-records](https://github.com/ash161008/canary-records) (opened) | Prototype gateway that plants decoy records and blocks an AI agent from sending them. | Tests existing apps instead of acting as a blocking gateway. |
| [llm-egress-canary](https://github.com/eforus-overseer/llm-egress-canary) (opened) | Documentation-stage project for tracing canaries through AI apps. No source code visible. | Would be a working tool with network capture. |
| [TraceSentinel](https://github.com/kulpritsec/grc-engineering-os/issues/3) (opened) | Open proposal (October 2026) to trace a planted record through reads, copies, backups and deletes. | Focuses on network exits and location. **Recheck before launch.** |
| [P5e dataset](https://ieee-dataport.org/documents/p5e-residency-violations-llm-operations-agents-episodes-transcripts-and-detector) (keyword listing opened, dataset page not opened) | Synthetic three-region testbed with canary-tagged customer records, measuring whether AI operations agents move restricted data. | Is a reusable tool for other apps, not a study of agents. |
| [CanaryTrap](https://arxiv.org/abs/2006.15794) (abstract opened) | Shares honeytoken emails with Facebook apps and watches for later misuse. | Sees data at the moment it leaves. It can't see what a vendor does later, which CanaryTrap can. |
| [Koney](https://github.com/dynatrace-oss/koney) (opened; 99 stars) | Kubernetes operator that plants honeytoken files and uses eBPF to alert on access. | Traces planted *customer data* outward instead of catching intruders. |
| [Egress-Assess](https://github.com/RedSiege/Egress-Assess) (opened) | Sends test data such as SSNs and card numbers over many protocols to check whether egress detection notices. | Tests what the app leaks on its own. Egress-Assess is the sender in its tests. |

## Kubernetes, eBPF and commercial data-flow tools

| Project | What it does | What Borderline does that it doesn't |
|---|---|---|
| [Qtap](https://github.com/qpoint-io/qtap) / [Qpoint](https://docs.qpoint.io/) (opened) | Go and eBPF agent that reads traffic before TLS encryption and ties it to a process and container. Qpoint's docs say the product detects sensitive data. | Planted records with known answers, location grades and a leak test for CI. **The strongest alternative to building our own proxy.** |
| [Aurva egress monitoring](https://docs.aurva.io/v1.0/product/data-flow/egress-monitoring) (opened, commercial) | Classifies outbound destinations, checks payload samples for personal data, and alerts when AI vendors receive it. Captures with eBPF or a network tap. | Known planted records instead of classifier guesses on samples, plus location grades and a CI test. |
| [Soveren](https://docs.soveren.io/en/stable/) (opened, commercial) | Finds sensitive data in live Kubernetes traffic using eBPF, libpcap and machine learning. | Repeatable pre-release test with planted records and measured misses. |
| [AIOStack](https://github.com/aurva-io/AIOstack) (opened) | eBPF view of AI calls from Kubernetes workloads. Says it never captures request bodies. | Finds which customer fields were in the request. |
| [Pixie Privy](https://github.com/pixie-io/pixie/tree/main/src/datagen/pii/privy) (opened) | Generates synthetic traces containing fake personal data to train detectors. | Runs fake people through a real app and watches the exits. |
| [Tetragon](https://tetragon.io/docs/overview/) (opened) | eBPF security events tied to Kubernetes workloads, including network activity. | Matches personal data fields. Tetragon could supply the connection records. |
| [Cilium TLS inspection](https://docs.cilium.io/en/stable/security/tls-visibility/) (opened) | Decrypts selected HTTPS traffic using an internal certificate authority. Same basic idea as Phase 3's proxy. | Planted records, nested matching and residency reporting. |
| Riscosity (**unverified**: vendor help page returned 403, marketplace page had no content) | Search results describe a commercial platform that maps and controls data sent to third parties. | Not compared. |

## Code scanners and policy checks

These read source code or infrastructure files. Borderline watches a running app, so it can catch leaks from closed dependencies or runtime settings. The scanners can cover code paths a test never runs, so the two approaches complement each other.

| Project | What it does | What Borderline does that it doesn't |
|---|---|---|
| [HoundDog.ai](https://github.com/hounddogai/hounddog) (opened) | Traces personal data in code to logs, third parties and AI prompts. Can fail a pull request on new flows. | Shows that data actually left at runtime, and where to. |
| [Bearer](https://github.com/Bearer/bearer) (opened) | Code scanner with a privacy report covering data types and third-party components. | Same. |
| [Privado](https://github.com/Privado-Inc/privado) (opened) | Maps data flows in code to databases, logs and third parties. | Same. |
| [LeakChain](https://arxiv.org/abs/2612.26063) (abstract opened) | Static taint tracking across AWS Lambda functions and services. | Runs the app, and tracks customer data where LeakChain's abstract focuses on secrets and credentials. |
| [data-sovereignty-engine](https://github.com/Adamson-lab/data-sovereignty-engine) (opened) | Checks Terraform plans against residency rules in CI. | Tests what the app does, not what the plan says. |
| [data-residency](https://github.com/davidnfizionly/data-residency) (opened) | AWS demo that shows where synthetic tenants' records are stored, using runtime traces. | Tests other apps and outgoing vendor traffic. |

## Mobile-app research (the academic roots)

All of these study traffic leaving phones. Borderline applies similar ideas to server-side apps, where a phone can't see what happens after the API call.

| Work | What it does | What Borderline does that it doesn't |
|---|---|---|
| [ReCon](https://arxiv.org/abs/1507.00255) (abstract opened) | Uses machine learning to find personal data leaks in mobile traffic. | Uses known markers and names the leaking service. |
| [Haystack](https://arxiv.org/abs/1510.01419) (abstract opened) | On-device Android traffic monitor. Related to the Lumen app; that link comes from search results and is unverified. | Server-side capture and CI use. |
| [AntMonitor](https://arxiv.org/abs/1611.04268) (abstract opened) | On-device Android traffic monitor whose uses include real-time leak detection. | Server-side capture and CI use. |
| [Agrigento](https://www.ndss-symposium.org/ndss2017/ndss-2017-programme/obfuscation-resilient-privacy-leak-detection-mobile-apps-through-differential-analysis/) (abstract opened) | Changes private inputs and compares traffic, which finds leaks even when encoded or encrypted. | Names the exact field and person. **Agrigento can catch encrypted leaks that marker matching will miss.** List that as a limit. |
| [Cross-border GDPR checks for Android apps](https://arxiv.org/abs/2103.07297) (abstract opened) | Automated check of international data transfers across 10,080 apps. | Works on an app you run, with per-field evidence. |
| Hunter, [DOI 10.1016/j.cose.2024.103823](https://doi.org/10.1016/j.cose.2024.103823) (**unverified**: repository copy returned 403) | Search results describe tracing anycast traffic to find where personal data really goes. | Not compared. Read it before Phase 4. |

## Facts checked

| Claim in the brief | Result |
|---|---|
| "Quebec's Law 25 requires a documented assessment before personal data leaves the province" | **Mostly right, needs two fixes.** Section 17 of the private-sector act (in force September 22, 2023) requires a privacy impact assessment before personal information is communicated outside Quebec. The regulator's guide says this includes giving the work to someone outside Quebec. |
| "documented" | The regulator strongly recommends a written report, but its guide says the report is **not mandatory** (section 5.1) and other records can work. What must be written is the **agreement** covering the transfer. The assessment must also show adequate protection before the transfer goes ahead. |
| "Your data stays in Canada" and Law 25 treated as one test | **They have different borders.** Data sent to Ontario is still in Canada but has left Quebec. The report needs separate "outside Quebec" and "outside Canada" results. |
| "We didn't find an open tool that plants fake records and traces where they surface" | **Out of date.** CanaryLineage does this for instrumented Node.js apps, and AgentCanary and agent-egress-lab do it for AI agents. |
| "An IP address doesn't prove a country" | Supported. outflow marks anycast and CDN addresses unknown, and data-residency-check doesn't count CDN edges as outside. outflow also notes that server location isn't where a vendor stores data. |
| AWS: up to $200 credits, free plan closes after 6 months or when credits run out | Correct per [AWS](https://aws.amazon.com/free/): $100 at signup, up to $100 more earned by using services. |
| "Onshore" is a vault that replaces personal data with tokens | **Unverified.** Four searches found no product by that name. Add a link or remove it. |
| Job-posting percentages, Capital One postings, gstack details | Not checked. |

Suggested wording: "Quebec's Law 25 requires a privacy impact assessment before a business sends personal information outside Quebec, plus a written agreement."

Legal sources, all from Quebec's privacy regulator (Commission d'accès à l'information):

- [Communication outside Quebec](https://cai.gouv.qc.ca/espace-evolutif-modernisation-lois/thematiques/communication-renseignements-personnels-hors-Quebec) (opened)
- [Privacy impact assessment guide](https://www.cai.gouv.qc.ca/uploads/pdfs/CAI_GU_EFVP.pdf) (sections 1, 5.1 and 7.1 read)
- [Private-sector act, administrative version](https://www.cai.gouv.qc.ca/uploads/pdfs/CAI_LSP_Version_ADMIN.pdf) (section 17 read; the document says it has no official legal value)
- [Official text on Légis Québec](https://www.legisquebec.gouv.qc.ca/fr/document/lc/p-39.1) (**not opened**, returned 403; check section 17 in a browser before quoting it)

This is a technical summary, not legal advice.

## Design notes from this search

- Compare results against CanaryLineage and outflow where possible, as well as the plain text search. Someone in an interview may ask "why not use those?"
- Evaluate Qtap before writing capture code. Building a proxy is still reasonable for learning, but the decision note should say why.
- State clearly that encrypted-by-the-app, hashed or summarized data can escape marker matching. An AI vendor may also receive a paraphrase with no marker in it.
- The working name `borderline` is used by at least one unrelated GitHub project, [blocknomad/borderline](https://github.com/blocknomad/borderline) (seen in GitHub search results), which tracks days spent per country. Its description also mentions a "residency threshold", so expect some search confusion.

## How we searched

**Web search topics** (about 30 searches, standard and extended; long queries shortened here):

- synthetic PII canary data, third-party leaks, egress test, CI
- Kubernetes data residency testing, synthetic personal data, operator
- synthetic customer record, unique marker, logs, analytics, backups
- data residency, runtime verification, egress capture, country evidence
- mitmproxy leak detection, nested base64 and gzip
- eBPF egress, TLS visibility, PII (Qpoint, Qtap, Tetragon, Cilium, Hubble)
- Soveren; Riscosity; HoundDog.ai, Privado, Bearer
- ReCon, Lumen, Haystack, AntMonitor, Agrigento; Hunter anycast transfers
- microservices, taint tracking, GDPR, cross-border transfers (arXiv)
- Canarytokens, honeytokens, fake database records
- Show HN, PII leak, eBPF, outbound traffic
- Onshore, tokenization vault, Canada
- Law 25, section 17, communication outside Quebec (French)

**GitHub repository search:** 26 queries sent, 19 completed. Terms included `data residency egress`, `pii egress ebpf`, `synthetic pii canary`, `honeytoken kubernetes`, `pii canary ci` and `data residency canary`. The rest hit the rate limit, and some were retried later in the same or similar words.

**Hacker News search:** `PII egress`, `canary PII`, `data residency test`, `synthetic PII leak`, `honeytoken data flow`, `Soveren`. The closest hit was [Qtap's Show HN](https://news.ycombinator.com/item?id=43928118) (found in search, thread not opened).

## Limits

- Google Scholar was not searched directly. Papers came from web search, arXiv and conference pages.
- Most pages were read through a summarizing tool, so small details may be missing. Check the original page before quoting it.
- GitHub search covers names, descriptions and topics, not code. Poorly described projects would be missed.
- Commercial products often don't publish full feature lists. Private company tools can't be seen at all.
- Many close matches are small projects from 2026. This area is moving quickly, so repeat the search before launch.
