# 2. The value itself is the marker

**Decision.** There is no hidden tag inside a fake customer's details. Each value is generated so that no other person, field or recent run has it, so finding the value is enough.

**Why.** Apps validate input. A postal code with a tag attached would be rejected, cut or reformatted before it could leak. A value with the right shape goes through like a real one.

**How.** The run's slot (200 of them) and the person (20) make a number from 0 to 3,999. Each field turns that number into a value with a one-to-one mapping, so two slots can't collide. The smallest space is phone numbers: 53 Canadian area codes with 100 reserved 555-01xx numbers each gives 5,300.

**Cost.**

- After 200 runs, slots are reused. The store reuses the one used longest ago.
- Dates of birth, phones and postal codes come from small spaces. An app's own data can hold the same value by chance.
- Going back from a value to a person needs the database or the people file.

**Rejected.** A random ID in every field: it breaks validation. Random values with a lookup table: two runs could share a phone number, and a late leak would be blamed on the wrong run.
