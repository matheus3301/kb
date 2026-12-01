# Retrieval

## Confirm the collection

Use the configured root consistently. Examples assume `KB_ROOT` already selects
it; add `--root ./example-kb` when an explicit root is appropriate.

```sh
kb version
kb status
kb list --limit 10
```

Inspect `data.root`, inventory diagnostics, `degraded`, and `warnings`. Search,
context, and read use snapshots of current scoped Markdown; search builds its
index in memory. A missing or out-of-date cache marker does not make consultation
incomplete. Do not change roots, initialize, or rebuild state to fix access.

## Search narrowly, then expand

```sh
kb search "project decisions" --limit 5
kb search "deployment" --type Reference --tags operations --has-sources
kb search "retention" --prefix 03_Resources --include-archives --include-deprecated
kb search "quoted phrase" --literal
```

Search is lexical, not semantic. Filters combine across fields with AND and
within one multi-value field with OR. `--type`, `--tags`, `--status`, `--trust`,
and `--para` accept comma-separated values. Use `--stale=true` or `--stale=false`
to request a staleness filter. Defaults omit archives/deprecated notes unless
configuration enables them. An empty result does not establish that the
collection lacks the answer.

`--literal` still operates on lexical candidates; it is not an unrestricted
substring scan. Arbitrary CJK substrings and emoji-only queries have known limits.
Do not promise semantic retrieval or unrestricted Unicode substring search.

Continue list/search with the returned `data.cursor`, unchanged query, filters,
and limit. A generation/query mismatch invalidates the cursor: restart the query
rather than mixing pages from different snapshots. Do not invent cursors.

For a natural-language question, write a short strict query using distinctive
terms and any identifier, version, environment, or time constraint that changes
the answer. Keep the configured root and apply the same explicit project
prefix to each attempt. For example:

```sh
kb search "client handshake timeout v2" --prefix projects/example
kb search "connection deadline v2" --prefix projects/example
```

Try an alternate name for the topic or inspect `kb list` under the same prefix.
If a qualifier is hard to express in search, use the result only as a lead.
Read the source and verify that qualifier before citing it. Do not answer a
versioned or scoped question with a result about another version or project.

## Read the evidence

```sh
kb read 03_Resources/decisions.md --include-links
kb read 03_Resources/decisions.md --section "Project decisions"
kb read 03_Resources/decisions.md --line-start 1 --line-end 5 --raw
kb links 03_Resources/decisions.md --direction incoming
kb context "project decisions" --max-tokens 1000 --max-bytes 16384 --include-links
kb context "How long does the client handshake take in v2?" --prefix projects/example --retrieval lexical
```

Read returns `data.note.revision`, `markdown`, and the returned physical line
range; line numbers include frontmatter. Sections select headings; missing or
ambiguous selections are errors, not empty evidence. `--raw` does not remove the
response envelope. Avoid requesting ranges past the note's actual length.

Context returns `text`, `sources` (paths, revisions, headings, lines), token
estimates, `truncated`, and `omitted`. Preserve citations when summarizing. The
token budget is an estimate, not the model's exact tokenizer. Narrow the query or
read individual notes if excerpts omit the evidence needed for a conclusion.
Context has its own budgets; it does not accept list/search pagination flags.

Use `--retrieval lexical` only to discover leads when focused searches miss.
It returns candidate paths and revisions without excerpt text. Partial
matches can omit qualifiers. Read the candidate before citing it. If a hook
reports insufficient evidence, continue with a focused query and source read.
If it reports incomplete consultation, name the actual reason: a term,
candidate, or byte budget, degraded inventory, uncertain scope, a collection
change during consultation, or unavailable results. Narrow and retry within
the same scope when useful, then read the relevant source. An explicit path
preview can be refused or truncated; check that path and use a focused `read`
if it is in scope. If no source supports the full question, say so.

## Evaluate and finish

Inspect linked source evidence, stale flags, `basis_outdated`, and active trust.
Stale or changed basis means review is needed, not that the claim is false.
Unverified, machine-confirmed, and human-reviewed are different states. State
uncertainty and any degraded/truncated retrieval. Cite the scoped path, observed
revision, and relevant lines; never present an old stored claim as newly verified.

Answer-only retrieval ends here. If nothing new was learned, do not create a
note, duplicate a source, renew verification, or append a log entry. For a durable
correction authorized by the task/workdir policy, read [Writing](writing.md).
