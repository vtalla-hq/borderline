# 1. PostgreSQL only, no Redis

**Decision.** Borderline stores everything in PostgreSQL. Redis was on the planned stack and is left out.

**Why.** Three jobs could have justified it, and none does:

- *Queue between sensors and matcher.* gRPC streams already slow the sender down when the matcher is busy. A queue in between would hide that and could lose captures.
- *Shared cache of markers.* One collector serves one run and keeps at most a few thousand short strings in memory.
- *Joining values split across requests.* That memory lives inside the one matcher process.

**Cost.** If a run ever needs several collectors at once, split values that land on different collectors won't be joined. That would be the moment to reconsider.

**Rejected.** Adding Redis because it is a common skill to list. It would be one more service to run, secure and explain, with no job.
