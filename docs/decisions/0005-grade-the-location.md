# 5. Say how sure the location is

**Decision.** Each destination gets a grade, not just a country. "Confirmed" means the vendor's own address names a region. "Likely" means only a location database says so. Networks that answer from many places are "unknown". Leaving Quebec and leaving Canada are separate answers.

**Why.** An IP address suggests a place and doesn't prove it. A report that printed "United States" for a guess would be wrong some of the time, and no reader could tell when.

**Cost.** More findings end as "unknown", which is less satisfying to read. When the address and the database disagree, the address wins and both are shown. Even "confirmed" is where the request went, not where the vendor keeps the data.

**Rejected.** One "left Canada: yes or no" column: data sent to Ontario has left Quebec and not Canada, and a single answer hides that. Measuring distance by response time: too rough to separate Montreal from the northern United States.
