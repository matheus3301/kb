# Source discovery for natural-language questions

This is a held-out synthetic pilot for [issue #40](https://github.com/matheus3301/kb/issues/40),
separate from the [strict retrieval baseline](retrieval-quality.md). The fixture
uses new scenarios distinct from the discovery proposal's tuning examples.
The implementer authored the notes, judgments and scripted rewrites before
measurement. No independent relevance review or native agent run is claimed.

## Reproduce

From the repository root with the pinned Go and Python versions:

```sh
mkdir -p .build
CGO_ENABLED=0 GOWORK=off GOTOOLCHAIN=local go build -trimpath -o .build/kb ./cmd/kb
python3 scripts/discovery_eval.py --binary .build/kb --output .build/discovery.json
```

The [fixture](../../testdata/retrieval/discovery.json) defines 28 synthetic
concepts, 24 answerable questions (12 EN and 12 PT), and 10 negatives (5 per
language). It includes exact scope collisions, stale and deprecated replaced
decisions, version and environment constraints, weak titles and buried facts.
The negatives share terms with real fixture notes. Some change only a qualifier.
One names an empty project scope and uses terms matching other projects.

The [runner](../../scripts/discovery_eval.py) sets up disposable roots, isolates
home configuration and fixes the staleness clock. All arms share filters and the
4,800-byte / 1,200-estimated-token budget. It runs these arms on both interfaces:

- **Strict** sends the full question unchanged.
- **Scripted rewrite** sends one manually authored focused query to strict
  context. Rewrites can use prior knowledge of the note language and terms.
- **Lexical candidates** sends the full question with `retrieval: "lexical"`.
  Paths are ranked leads. No note content or answer is generated.

Top-three rate counts answerable cases with the gold path among the first three
excerpt sources or candidate paths. On negatives, any emitted excerpt or
candidate is unsupported for the question. The report counts both affected
cases and returned items, and separates off-gold positives. It checks exact
CLI/MCP data parity, source bytes, citation ranges, revisions, candidate counts,
budget and read-only purity. A rank is not evidence that lines answer the
question. A candidate path always needs a separate source read.

Latency is one observation per case and arm, alternating arm order by case.
CLI includes fresh subprocess startup and JSON decoding. MCP uses a persistent
initialized stdio server, excluding initialization. Report median and
nearest-rank p95 in milliseconds. These measurements exclude model time,
manual rewrite authoring, and follow-up reads. They are small-corpus observations
with shared caches, not a tail-latency SLA or large-corpus qualification.

## Observed source-build run

macOS arm64 with Go 1.27.4 and Python 3.12.16. The fixture SHA-256 was
`586cf1b48570fef6c118ffa72b0daabbec77a016109d5d58674987f4883a1a33`.

| Approach | Top three overall | EN | PT | Negative cases with excerpts (items) | Negative cases with candidates (items) | CLI median / p95 ms | MCP median / p95 ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Strict | 0/24 | 0/12 | 0/12 | 0/10 (0) | 0/10 (0) | 12.845 / 16.770 | 3.342 / 4.013 |
| Scripted rewrite | 24/24 | 12/12 | 12/12 | 0/10 (0) | 0/10 (0) | 12.636 / 15.754 | 3.312 / 5.298 |
| Lexical candidates | 21/24 | 10/12 | 11/12 | 0/10 (0) | 9/10 (10) | 12.096 / 15.394 | 3.092 / 3.831 |

All 102 CLI/MCP pairs matched. The collection and isolated home were unchanged.
Lexical discovery missed three vocabulary gaps (`en05`, `en12`, `pt12`). It
respected the empty `projects/south` prefix, and suggested topical leads for
the other nine negatives despite unsupported qualifiers. The stale token
decision appeared alongside the current decision in the scripted and lexical
arms. It did not count as the current answer.

## Rollout gates

Default context and strict search are unchanged. The hook supplies lexical
paths only, never lexical excerpts. The only prompt-triggered excerpt is a
preview of an exact source path selected by the user.

Future default or automatic lexical excerpt rollout requires at least 90%
top-three accuracy overall and in each language on frozen evaluation data and
zero unsupported automatic excerpts across all negatives. Suppressing excerpts
by design in the explicit candidate arm does not establish that gate. It
remains unpassed. Preserve strict regression, parity, scope and budget checks.
Separate the [native agent experiment](context-discovery-native.md) from these
scripted measurements before claiming an improvement in agent behavior.
