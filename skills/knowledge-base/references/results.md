# CLI results and errors

## Parse the result

CLI data commands emit one `kb.v1` JSON envelope on stdout by default; `--json`
is optional. Command help is text rather than a data envelope.
Diagnostics belong on stderr. Inspect these fields:

| Field | Meaning |
| --- | --- |
| `schema_version` | Currently `kb.v1`; do not assume another shape is equivalent. |
| `ok`, `data`, `error` | Success data or structured failure (`code`, `message`, optional `details`, `retryable`). |
| `warnings` | Advisories, including incomplete/degraded results. |
| `meta` | Root, snapshot generation, and disposable cache-marker status when available. |

In a successful `status` response, `data.index_stale` reports whether
`.kb/cache/generation` is missing or differs from the examined snapshot. The
`status` command does its own marker check and can fail if that check fails.
For other successful results, `meta.index_stale` can also stay `true` when
the marker check fails; it does not mean retrieval used old Markdown.
Neither flag calls for an automatic rebuild. Report actual limits from warnings,
degraded inventory, truncation/omissions, or errors instead. Cache-marker
status is separate from a stale cursor or note staleness.

Use error codes, not message-string matching. Validation can return `ok: true`
and `conformant: false`, with exit 1. Search success with warnings or context
`truncated: true` is not an exhaustive answer. Read also has diagnostics and can
truncate Markdown or bounded link neighborhoods. Preserve source citations and
acknowledge omissions. Do not interpret a byte-truncated excerpt as a full note.

Numbers in unknown metadata can require more precision than ordinary binary
floating point. Do not copy the entire returned metadata object into a patch;
submit intended changes only, or use a parser preserving exact numeric tokens.

## Failures and next actions

| Code/family | Response |
| --- | --- |
| `INVALID_INPUT`, invalid plan/unknown fields | Fix the request using installed help; do not retry unchanged. |
| `NOT_FOUND`, missing note/section | Inspect paths, scope, filters, and section identifiers. |
| `AMBIGUOUS_SECTION` | Use an explicit returned section ID. |
| `STALE_CURSOR`, `INVALID_CURSOR` | Restart pagination with a consistent query; do not merge snapshots. |
| `REVISION_CONFLICT` | Reread and reconcile; use a revised request and new key. |
| `IDEMPOTENCY_CONFLICT` | Same key has different content; inspect the earlier operation before choosing a new key. |
| `DESTINATION_EXISTS`, `CASE_COLLISION` | Inspect destination content; never silently overwrite. |
| Path/symlink/access/read-only/write-disabled errors | Respect the boundary; fix authorized setup rather than bypassing permissions. |
| `RECOVERY_REQUIRED`, `RECOVERY_FAILED` | Inspect recovery; preserve evidence. See [Maintenance](maintenance.md). |
| `LIMIT_EXCEEDED` or format/policy findings | Narrow retrieval or prepare a deliberate bounded repair. |

CLI exit codes: 0 success; 1 validation/conformance failure; 2 invalid request or
other unmapped domain failure; 3 missing resource; 4 revision/idempotency or the
named destination/case conflicts; 5 path/access/read-only restriction; 6 I/O,
locking, cancellation, or recovery failure. Other collision codes may map to 2;
always inspect `error.code`. `retryable` is advisory, not permission to blindly
repeat a changed write. For uncertain outcomes, identical request plus identical
key is the safe replay mechanism.

## Budgets

- List/search: 10 hits per page by default, at most 100; query at most 4,096 runes.
- Context: default 2,000 estimated tokens, maximum 16,000; response at most 256 KiB.
- Read: response at most 256 KiB, including metadata; inspect diagnostics.
- Note: maximum 1 MiB. A scoped source file over 4 MiB aborts inventory explicitly.
- JSON input/plan: at most 4 MiB; plan at most 50 operations, one operation per path.

Budgets bound output, not the amount of evidence needed to justify a conclusion.
Narrow and read again when necessary. Limits and flags may change: prefer the
installed binary's help and observed responses over assumptions from newer docs.
