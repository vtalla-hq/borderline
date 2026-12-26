# 3. The safety check returns something you must hold

**Decision.** `guard.Check` returns a `guard.Pass`. Code that reads traffic takes a Pass as a parameter, and only `guard.Check` can make a valid one.

**Why.** "Remember to call the check" is a rule people forget, and here forgetting means reading someone's decrypted traffic. With a Pass, code that skips the check doesn't compile, or is refused when it starts.

The check fails closed: a missing label, a wrong value, no permission or no cluster all stop the program. It repeats during the run, because a label can be removed.

**Limits.** This prevents mistakes, not misuse. Anyone who can label a namespace, or edit this code, can get past it.

**Rejected.** A `--i-know-what-i-am-doing` flag: it ends up in a script and is never read again. A list of allowed cluster names: it is right on the day it's written.
