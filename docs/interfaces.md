# Implementation contract

This document closes implementation gaps in spec v0.3. It originated with
v0.1.0 and includes the v0.4.0 operational interfaces; the public wire version
remains `kb.v1`. `internal/api/types.go` is the shared DTO contract.
This is the checked-out implementation contract, not an assertion that `main`
has been released. Use the installed version's tag and the
[compatibility policy](compatibility.md) for published behavior, qualification
status and separate product, wire, knowledge, configuration, durable-state and
archive versions. Performance corrections do not imply format migrations.

`api.Revision` is SHA-256 of complete file bytes, prefixed `sha256:`. Shared
`api.Generation` hashes sorted scoped Markdown paths joined as path, NUL,
revision, newline. Config and operational files are excluded. Pagination also
binds the effective query/config so a filter change cannot reuse an old cursor.
Use the shared limits in api rather than duplicating transport limits.

## Package ownership

- `internal/api`: shared DTOs, limits and domain provider/codec contracts.
- `internal/filelock`: local advisory shared/exclusive locks.
- `internal/core`: scope, configuration, codec, inventory, lexical search,
  relationships, context, validation, cache and export.
- `internal/write`: transactions, repair, maintenance, recovery and operational
  backup/restore. Depends on provider/codec contracts and locking, not CLI/MCP.
- `internal/cli`, `internal/mcpserver` and `cmd/kb`: adapters and explicit
  composition of `core.Store` and `write.Service`.
- `skills/knowledge-base`: CLI-only operating instructions, installed separately;
  MCP supplies independent initialization and discovery guidance.

Domain behavior stays independent of CLI, MCP, logging backends and agent setup.

## Read core API

`core.ResolveRoot(explicit string) (string, error)` uses the explicit flag first,
then KB_ROOT, then an ancestor `.kb/config.toml`. It never scans the home directory.
For `init`, an explicit root may not exist yet and is created; without an explicit
root or KB_ROOT, init uses the current directory rather than discovery.

`core.Init(ctx context.Context, root string, para bool) (*Store, error)` creates
only missing base files and local config, never overwrites existing notes or
instructions, and is idempotent. The default include is all Markdown `**`; PARA
only changes initial folders/navigation. `.kb`, `.git`, dependency folders and
agent operational folders are always excluded. Optional user includes/excludes
are honored. The default config enables writes and index/log maintenance.

`core.Open(root string) (*Store, error)` opens an initialized base. Store exposes:

```go
Root() string
Config() api.Config
Engine() api.Codec
Snapshot(ctx context.Context) (api.Snapshot, error)
SnapshotUnlocked(ctx context.Context) (api.Snapshot, error)
Status(ctx context.Context) (api.Status, error)
List(ctx context.Context, request api.SearchRequest) (api.SearchResult, error)
Search(ctx context.Context, request api.SearchRequest) (api.SearchResult, error)
Read(ctx context.Context, request api.ReadRequest) (api.ReadResult, error)
Context(ctx context.Context, request api.ContextRequest) (api.ContextResult, error)
Links(ctx context.Context, path, direction string) ([]api.Link, error)
Validate(ctx context.Context, request api.ValidationRequest) (api.ValidationReport, error)
Rebuild(ctx context.Context) (api.Status, error)
Export(ctx context.Context, destination string) (api.ExportResult, error)
```

Read operations acquire the base shared lock. If `.kb/state/pending.json` exists,
return `RECOVERY_REQUIRED` without changing notes. SnapshotUnlocked is called only
by a caller already holding the exclusive lock, and does not acquire another
lock or reject the pending marker. No other public method may bypass locking.
An immutable in-process snapshot can be shared among read workers; changes must
invalidate it by checking the actual file inventory, not by trusting the cache.

`ContextRequest.retrieval` defaults to `strict` for the existing conjunctive
excerpt contract. Explicit `lexical` returns an additive `discovery` object with
`candidates`, `term_limit_reached`, and `degraded`. Cards carry `path`, `revision`,
`matched_terms`, `status` when set, `trust`, `stale`, and `basis_outdated`.
`text` and `sources` stay empty. Candidate limits apply before presentation.
The existing byte and token ceilings apply to the compact encoded candidate
array (an empty array counts as zero). `omitted` counts known cards not returned.
`truncated` also covers the term cap, where the true number omitted is unknown.
Lexical mode rejects `include_links` rather than delivering unrelated neighbors.

`filelock.Acquire(ctx context.Context, root string, exclusive bool) (*Lock, error)`
uses `.kb/state/lock` and a context-aware OS advisory lock on supported Linux and
macOS targets. `(*Lock).Close() error` releases resources. Creation of operational
lock/cache files is allowed during reads; notes, config and Git are not changed.
All filesystem operations remain confined to the base. Reject symlinks, traversal,
absolute file arguments and case-fold destination collisions.

The codec's Parse returns diagnostics instead of inventing missing metadata.
Patch supports body replacement, unique exact text edits, metadata patch and
explicit key removal, preserving unrelated presentation. Body-only edits retain
untouched frontmatter spans; generated metadata is refreshed on meaningful edits,
and trust invalidation removes verified. Changes
must never add a human verification claim. Preserve unknown keys and YAML comments.
Create calls Patch with empty input and a create operation. Document replacement
is only for an explicit repair plan; the writer enforces that precondition.

## Write API and recovery

```go
func write.New(provider api.Provider) *Service
func (*Service) Apply(ctx context.Context, plan api.Plan) (api.Receipt, error)
func (*Service) Maintain(ctx context.Context, dryRun bool) (api.Receipt, error)
func (*Service) Recover(ctx context.Context, dryRun bool) (api.Receipt, error)
func (*Service) Backup(ctx context.Context, request api.BackupInput) (api.BackupResult, error)
func (*Service) Restore(ctx context.Context, request api.RestoreInput) (api.BackupResult, error)
```

These additive `kb.v1` operations use the optional adapter `Operator` interface;
existing Reader/Writer interfaces and response shapes are unchanged. They are
write-class operations without note-transaction identity fields or preview.
They use the same exclusive base lock but refuse pending recovery rather than
recovering implicitly. See [operational backups](backups.md) for storage authority,
the versioned archive contract, exclusions, limits and publication boundaries.

`api.Operation.kind` is create, patch or move. Path is always explicit; a front end
may derive a suggested path before constructing the operation. Create requires a
new path and nonempty textual type. Patch/move require expected_revision. Move
uses `to`. Body and body_edits are mutually exclusive. `metadata` is create input;
`metadata_patch` and `remove_metadata_keys` are patch input. `document` is an
explicit complete-file replacement accepted only with `plan.repair: true`.
Repair permits invalid pre-state but requires a conformant post-state. Normal
writes require both states to conform. No automatic migration or invented type.

An apply plan requires nonempty summary, actor and idempotency_key. Missing
operation_id is generated for a single operation, but multi-operation plans need
unique IDs. Dry run does not persist a receipt, modify notes, create directories
for note targets, or update indexes/log. It returns bounded diffs and revisions.
Validate all paths, operations, existing revisions and synthesis dependencies
before publishing any note. At most 50 operations and 4 MiB input; note size at
most 1 MiB. Reject overlapping source/destination paths and multiple operations
on the same path. Update known links and basis_revisions on move, and clear
verified on substantively changed notes. Never touch raw source snapshots.

Use an exclusive lock. Note transactions recover any pending journal before
accepting a new request; operational backup/restore refuse pending recovery.
Check a durable receipt before revalidating retry preconditions.
Request hashing excludes dry_run; the same key and effective request replays the
receipt, while a different request conflicts. Receipts currently have no expiry.

The journal is `.kb/state/pending.json`, written atomically and fsynced before
publication. It stores version, request digest/key, prepared/committed state,
before/after file bytes and the receipt. Replace affected files using same-filesystem
temporaries, sync file and directory metadata, then persist a committed marker.
Before the durable commit marker, recovery rolls back the before-state. After
the marker, recovery rolls forward and reconstructs the durable receipt. Persist
receipts under `.kb/state/receipts/` using a hash of the key, then remove the
pending journal durably. Never report success after partial publication or failed
durability. Interrupted recovery is itself idempotent. Tests must inject failures
at each boundary. Readers outside this tool may see multi-file intermediate
states; external writers do not honor advisory locking, so no absolute isolation
from them is claimed. Recheck their revisions up to the publication boundary.

Generated indexes use explicit HTML marker regions and preserve manual content.
Do not silently take over unmanaged text. Init supplies managed regions in new
indexes, and Maintain dry run previews changes. One logical write produces one
dated log event; no-op and reads produce none. Preserve older log entries and use
UTC for new dates/timestamps. Cache is disposable; journal/receipts are not.

## Front ends

Agents use CLI + the knowledge-base skill or a self-contained MCP server. MCP
initialization/tool discovery supplies operating guidance, argument semantics
and the output contract independently of skill files. The public tool catalog
is checked against live discovery to prevent documentation drift.

CLI root flag is global. All data commands offer --json and emit one `kb.v1`
envelope with ok, data/error, warnings, and meta (root, generation, index_stale).
Logs go to stderr. Domain exit codes remain as in the spec; a validation report
can have ok=true with conformant=false and CLI exit 1. Use --input FILE or - for
JSON requests, reject unknown fields, and bound stdin. Create/patch/move/archive
wrap one operation into Apply, accepting summary, actor and idempotency_key from
the input alongside operation fields. Apply accepts the Plan directly.

CLI includes init, status, list, search, read, context, links, create, patch, move,
archive, apply, validate, index rebuild, maintain, recover, export, backup, restore,
mcp and version.
Create, patch, move, archive and apply support --dry-run; maintain writes only
with --apply. Recover is explicit and also supports --dry-run. Backup and restore
stage their requested outputs and have no --dry-run mode.
Read defaults to a bounded response; section headings
must be unambiguous or addressed by an explicit section identifier.

MCP uses the official Go SDK over stdio, fixed to the startup root. Its
[runtime-checked catalog](../schemas/kb.v1.tools.json) exposes six read-only tools
or twelve tools with writes enabled, including operational backup and restore,
using the same DTOs, input limits, policy and errors as CLI.
Tools return structuredContent plus compact text. Read-only hides and rejects
writes. Validation findings are report data, while execution failures set isError.
Expose kb://local/ resources without granting filesystem access outside the base.
No generic shell or tool-driven root switching. Both front ends must cancel
operations and release locks when their context ends.

## Release and evidence

Distribution includes four CGO-free binaries (Linux/macOS, amd64/arm64),
checksums, MIT license, English docs and an installable knowledge-base skill.
Only synthetic public fixtures are allowed. Public URLs use this repository or
public upstream sources; local file links may not leave the checkout. Intentional
multilingual search fixtures are labeled synthetic, not user data.

Every acceptance claim references actual tests and recorded evidence. Performance
targets remain measurements to run, never claims inferred from a green CI build.

## Incremental repair and validation (v0.3.0)

`api.Plan.incremental` requires `repair: true` and accepts patches to existing
files only. Every changed file must conform; unchanged invalid files remain
byte-identical, and blocking errors must decrease while any remain. The default
repair path still requires a conformant whole-base final state. Receipt
`repair_progress` records error counts and conformance at that transaction,
including preview, recovery and replay. Revalidate for current state.

Validation includes `clean`, `summary.errors/warnings`, and actionable diagnostics
with stable `rule`, `severity`, `hint`, optional `field`/`line`, and readable file
`revision`. Compatibility `code` and `layer` remain. `strict: true` changes the
CLI-equivalent exit criterion to require no warnings; it does not redefine
format conformance. Both transports use the same DTOs and diagnostics.

## Health review

`kb validate --profile health --review --json` and `kb_validate` with
`{"profile":"health","review":true}` add `data.review` to the existing report.
Omitting `review` or setting it to false leaves the report unchanged.
`review: true` with `okf` or an omitted profile returns `INVALID_INPUT`.
The projection does not change diagnostics, `conformant`, `clean`, or the CLI
exit criterion. MCP validation findings are report data even in strict mode.

`review.schema_version` is `kb.health-review.v1`. `snapshot` gives the Markdown
`generation`, the `scope_revision` fingerprint of loaded include/exclude rules
under this schema's scope policy, and one UTC `as_of` instant for expiry.
The projection uses scoped Markdown observations from the validation inventory.
It looks only at declared `basis_revisions` in valid concepts. Reserved Markdown
may be a source. It does not take a second inventory, inspect old versions,
follow symlinks, resolve aliases, retrieve external material or use ordinary
links as dependency edges. Legacy health can still check asset presence outside
the Markdown inventory. Neither generation nor the shared lock establishes
filesystem-wide atomicity against external editors.

`sources` groups findings by the exact declared canonical root-relative `.md`
path. The group supplies the observed revision when known. Each `direct` record
has the dependent path and revision, depth 1, and one evidence record per
qualifying declaration. Its `field` is a JSON pointer to the declaration and
`expected_revision` is the recorded hash. These are the source states and reasons.

| State | Direct reason | Evidence |
| --- | --- | --- |
| `observed` | `revision_mismatch` | In-scope valid Markdown has a different byte revision from the one recorded on this edge. |
| `missing` | `absent_from_inventory` | The exact path was absent from the scoped inventory. No deletion or relocation is inferred. |
| `invalid` | `source_invalid`, `source_not_file` | Readable Markdown failed format or policy checks, or the path cannot name a regular Markdown file. A readable invalid file can still have an observed revision. |
| `unexamined` | `out_of_scope`, `source_symlink`, `ambiguous_path` | The path was excluded, blocked by a symlink, or ambiguous under inventory case matching. No observed revision is attributed to it. |

`indirect` lists unique review candidates at their minimum depth via qualifying
direct dependents. Matching declarations can forward a review question.
Evidence names each shortest-route declaration, its expected revision and the
immediate parent path and observed revision (`via_path`, `via_revision`).
Unexamined sources do not seed indirect traversal. A diamond yields one
dependent per source with both shortest-route witnesses. Traversal does not
enumerate cycles or list a source as its own dependent. An indirect candidate
does not acquire a `BASIS_CHANGED` diagnostic or a transitive `basis_outdated`
flag. Hash mismatches can result from comments. Dependence, claim relevance
and semantic contradictions require inspection of the actual evidence.

`temporal_review` lists elapsed `stale_after` instants with each note's current
revision, independent of the source groups. `observation_gaps` gives owner path,
revision and declaration pointer for malformed lists, entries, paths, hashes,
self references and ambiguous owners. Paths must be literal, clean, root-relative
`.md` paths and recorded revisions use the exact lowercase `sha256:` format.
Unsupported values are not echoed.

Groups and direct dependents are path-ordered. Indirect dependents are ordered
by depth then path. Evidence follows declaration order within each owner and
deterministic breadth-first traversal with path-ordered adjacency. Expiry and
gaps follow owner path, with gaps in declaration order.

| Limit | Maximum |
| --- | ---: |
| Concepts inspected for basis declarations or expiry | 100,000 |
| Basis entries inspected | 100,000 |
| Declared basis path length | 4,096 bytes |
| Edges examined across reverse walks | 100,000 |
| Review depth | 8 |
| Source groups | 100 |
| Source-dependent pairs | 1,000 |
| Direct reasons and indirect witnesses | 5,000 |
| Expiry records and observation gaps | 1,000 each |
| Compact `review` JSON, including limits and completion | 256 KiB |

`completion.reasons` names the limits that omitted evidence. `analysis_complete`
reports whether the bounded inspection and graph walk finished.
`output_complete` reports whether all gathered records and evidence fit the
output caps. A cap can affect both. Inspect both flags and the observation gaps
before concluding that nothing needs review. The byte limit retains complete
records in source order, with direct evidence first, then fits expiry and gaps
in the remaining bytes. No cursor or user-selected caps are provided. These
limits apply only to the added review. Full validation still reads the scoped
inventory and emits its usual diagnostics. A review is not a total I/O, memory
or latency bound.
