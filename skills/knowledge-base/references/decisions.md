# Review and record a decision

## Find the current decision and its evidence

Confirm the selected root with `kb status`. Search the subject and scope before
proposing any path. Search alternative terms and follow relevant links. Check
filters, pagination, archives and deprecated notes when they could hide an
older decision. A vacant path or empty lexical search does not establish that
a decision is new. See [Retrieval](retrieval.md) for search limits.

Use `kb read PATH --include-links` on the likely canonical decision and `kb read
PATH` on each relevant source. Cite the path, `data.note.revision`, and relevant
physical lines from the reads. Compare the scope, alternatives, and what each
source actually supports. Explain supersession only when the evidence establishes
it. Preserve earlier and conflicting sources. State unresolved disagreement and
what would resolve it.

## Choose one disposition

| Disposition | What to propose |
| --- | --- |
| **Reuse** | Patch the canonical note for the same decision when new evidence supports a change. Explain what changes and why. |
| **Create** | Propose an explicit path for a supported, distinct decision after checking related notes. Explain the difference in scope. |
| **Already recorded** | Cite the canonical note and evidence. Report no change. Do not preview or submit an empty or unchanged plan. |
| **Blocked** | Show the available evidence and the gap, conflict, or access restriction. Make no write and state what is needed to continue. |

## Make the proposal reviewable

For reuse or create, prepare one `apply` plan using [Writing](writing.md). Use
the target's current `expected_revision` for a patch and declare each local
source used in `basis_revisions` with its read revision. Keep `sources` links to
the evidence. Record the chosen option, rationale and remaining uncertainty.

Run `kb --root "$ROOT" apply --input plan.json --dry-run` against the selected
root. Show the disposition and reason, evidence citations, root, plan key,
affected paths and bounded diffs, including managed index/log changes. Flag
warnings and any truncated diff. For already recorded or blocked, report that
there is no proposed write or diff.

A preview checks the plan at that moment. It does not establish evidence quality,
reserve the files, or grant write authority. Stop after preview for a preview-only
request. When authorized, apply the same plan with the same `idempotency_key` and
verify the note against the committed receipt.

If an apply response is uncertain, retry the identical plan and key. On
`IDEMPOTENCY_CONFLICT`, inspect the prior request and outcome. On
`REVISION_CONFLICT`, reread the target and sources and reconsider the conclusion.
On `PATH_COLLISION`, read the occupant and reassess reuse or scope. Do not blindly
suffix the path. Stop if the decision is already recorded or no longer supported.
A revised request needs a new key and preview. Confirm that authorization covers
it before applying, especially if the meaning or affected paths changed.
