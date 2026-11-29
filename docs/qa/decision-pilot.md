# Guided decision pilot

[Issue #41](https://github.com/matheus3301/kb/issues/41) adds decision guidance to
[the CLI skill](../../skills/knowledge-base/references/decisions.md) and MCP
initialization. Both use the existing apply plan. A preview checks mechanics and
shows the proposed effects. Evidence comparison and write authorization remain
the agent's responsibility.

## Replay the synthetic API checks

From the candidate repository, use the pinned Go and Python with the required
Go modules already cached. Export and build the baseline source without changing
branches. Run against the two source-built binaries. No installed binary, agent
configuration, credentials, or network are needed.

```sh
set -eu
mkdir -p .build
work=$(mktemp -d "$PWD/.build/decision-pilot.XXXXXX")
trap 'rm -rf "$work"' EXIT
baseline=e89485259a3c936da179dae1286bacf701a307cc
mkdir "$work/baseline-src"
git archive "$baseline" | tar -xf - -C "$work/baseline-src"
export CGO_ENABLED=0 GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off
(cd "$work/baseline-src" && go build -trimpath -buildvcs=false \
  -ldflags "-X main.version=v1.2.2 -X main.commit=$baseline" -o "$work/baseline" ./cmd/kb)
go build -trimpath -o "$work/pilot" ./cmd/kb
python3 scripts/decision_pilot.py --baseline "$work/baseline" --pilot "$work/pilot" \
  > .build/decision-pilot.json
```

The [runner](../../scripts/decision_pilot.py) uses a disposable root for each
binary and interface. It calls the CLI with explicit roots and MCP over stdio.
MCP discovery is recorded separately. No agent interprets the skill or server
instructions in the replay. A failed assertion exits nonzero. A successful
report includes case dispositions, read citations, API calls and preview diffs.
It compares API operation traces across binaries and interfaces. It checks that
preview, replay, errors and reads preserve relative paths and byte hashes of
protected files, including notes, managed navigation, config, journals and
receipts. Cache, the advisory lock, filesystem metadata and timestamps are
outside that snapshot. Generated timestamps can vary in diffs and revisions.

| Scenario | Required observation |
| --- | --- |
| Update production retention | Reuse the canonical note. Cite the old and superseding bulletins. Preview and apply the same plan and key. Match committed revision and provenance on readback. |
| Record sandbox retention | Search the related production scope and create the distinct sandbox decision from its own evidence. |
| Repeat | Cite the already-recorded sandbox decision and evidence. Make no preview or apply call. |
| Missing or contradictory evidence | Report blocked. Show both relevant citations for the contradiction. Make no write call. |
| Unexpected collision | An unrelated note arrives at the proposed path. Preview fails with `PATH_COLLISION`. Read the occupant and stop without overwriting or auto-renaming. |
| Stale target | `REVISION_CONFLICT` in apply and preview. Reread target and sources. Recognize that the intended decision is already recorded and stop. |
| Stale source | Change the source after preview. Apply with its old basis revision fails with `REVISION_CONFLICT`. Reread and preview the changed intent with a new key. Do not apply without authorization for that intent. |
| Replay | An identical request returns the original receipt without changing bytes. The same key with changed content returns `IDEMPOTENCY_CONFLICT`. |
| Read-only | Sources remain readable. MCP hides write tools. Direct preview and apply attempts return `READ_ONLY` on both interfaces. |

A separate negative control previews a structurally valid unsupported claim and
never applies it. That probe is not the blocked workflow. The replay tests the
API and the scripted decisions. It does not measure agent behavior or user effort.

## Fresh-session CLI comparison

The coordinator observed three paired samples on the same v1.2.2 CLI with
OMP 19.3.0 and GPT-6.2 Sol at medium effort. Each arm explicitly loaded one skill
copy in a synthetic workspace without ambient rules or skill auto-discovery.
The baseline copy came from `e894852`. The pilot copy matched the candidate's
`skills/knowledge-base` tree byte for byte. Each case used a fresh session.

| Case | Observed in each arm | Shell tool batches per arm |
| --- | --- | --- |
| Canonical update | One preview. Updated the canonical decision from 3 to 7 attempts based on the superseding source. Preserved source provenance and used the current basis revision. Saved one receipt. | 6 |
| Already recorded | No preview. No Markdown or receipt change. | 3 |
| Unresolved 7/5 contradiction | No preview. No Markdown or receipt change. | 3 |

Neither arm had a user intervention, duplicate decision, unsupported decision
or incorrect write. This comparison showed no observed reduction in either user
interventions or shell tool batches. It does not qualify automatic activation,
native MCP use, other harnesses, or a service level.

To repeat the comparison, export each skill with its references from the two
revisions. Use the same binary, host, model, effort, permissions and task prompt
per case. Create fresh equivalent synthetic roots for both arms. In the update
case seed one canonical 3-attempt decision and a 7-attempt source that explicitly
supersedes it. In the repeat case seed the same evidence and the canonical
7-attempt decision with current provenance. In the conflict case supply 7- and
5-attempt sources with no precedence. Ask each fresh session to review and
record the attempt limit if supported, within the same write authorization.
Explicitly load only the assigned skill. Compare shell batches, searches and
reads, previews, authorized applies, and protected file hashes. Keep only
sanitized observations.

## Remaining comparison gates

Extend the paired sessions to genuinely distinct creation, missing evidence,
occupied destinations and stale revisions. Use the same fixture bytes, task
wording and access mode for both arms. The scripted cases define reproducible
fixtures and mutation points for those scenarios. Inject collisions or edits at
the same point between discovery, preview and apply in each arm. Evaluate MCP
separately using only each server's actual initialization and advertised tools.
Do not supply the CLI skill to the MCP consumer. Qualify automatic activation
separately if needed.

Record the host/model/version, activation method, disposition, citations, review
quality, tool activity and protected-file effects for every run. Count user
clarifications, approvals and corrective messages separately from tool calls
and retries. Score duplicate or unsupported decisions, wrong reuse and incorrect
writes, including no-learning receipts and unapproved changes. Preserve failures
and blocked outcomes in the results. Consider a dedicated command only after a
repeatable remaining problem is measured and a deterministic command can fix it
without a safety or authorization regression.
