# 4. A proxy reads, eBPF only notices

**Decision.** An egress proxy opens and reads HTTPS requests. Small eBPF programs in the kernel list every connection a pod opens, so traffic that skips the proxy still shows up.

**Why both.** The proxy sees only apps that use it. eBPF sees every new connection, but not what was in it. Together they let the report say "this went somewhere and we couldn't read it" instead of saying nothing.

**Cost.**

- The app must be set to use the proxy and trust its test certificate authority. Apps that accept only one certificate refuse it.
- The eBPF sensor runs as root with three capabilities, because Kubernetes gives added capabilities to root only.
- Connections opened before the sensor started are not seen.

**Rejected.** Reading text inside the app's TLS library with eBPF probes: that needs separate work for each library and language, and Go programs don't use the system's library. A proxy alone: 4 of the demo's 20 planted leaks skip or refuse it, and they would have gone unmentioned.
