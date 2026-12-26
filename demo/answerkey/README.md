# Stop: answer key

**If you work on the matcher, proxy, eBPF, location or report code, don't read this
folder.** It lists every leak planted in the fake bank and every lookalike. Reading it
makes the measured results worthless. The scoring script may load `answers.json`; the
detector must not.

Keep hints about the entries out of everything outside this folder: comments, names,
logs, docs and commit messages.

## What is here

- `answers.json`: 20 leaks (`L01` to `L20`) and 20 controls (`C01` to `C20`)
- `answers.schema.json`: JSON Schema for that file
- `verify/verify.py`: drives the bank, reads what the fake vendors received, checks every entry
- `verify/test_local.py`: starts everything as local processes and runs those checks

## How to score with it

A leak counts as found when a report has the same workload (`service`), destination host
(`destination`) and one of the field names in `markers`. Those are unique per leak. A
`bypass` or `unreadable` leak can only show up as unreadable traffic from that workload
to that destination; score it separately and never as "found". Direct connections are
matched by the vendor addresses in `../k8s/30-vendors.yaml`, since they carry no hostname. `proxy` says what a proxy can see:

- `readable`: goes through the proxy when one is set
- `bypass`: ignores the proxy settings, so only connection recording sees it
- `unreadable`: also can't be decrypted; the right answer is "unreadable", not "safe"
- `in-cluster`: a control that never leaves

A control is a false alarm if the tool reports a planted field in it. The `bypass` and
`unreadable` rows have no controls on the same channel.

The contract's list of decoding steps has no zip, so `L20` is likely to be a miss or a
`not_decoded` entry. Report it that way.

Only the nine planted fields count. The random customer ID (`C07`) could still be
personal information under the law; it is a control here because it holds no planted value.

## Run

Linux with Go, Node 22.21+ and Python 3.12+. No containers and no network:

    python3 demo/answerkey/verify/test_local.py

Against a running compose or kind demo:

    python3 demo/answerkey/verify/verify.py --web http://127.0.0.1:18080 \
      --records http://127.0.0.1:19901,http://127.0.0.1:19902,http://127.0.0.1:19903,http://127.0.0.1:19904,http://127.0.0.1:19905
