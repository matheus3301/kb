# Fresh-session source-discovery protocol

Prepared for an authorized coordinator run. No native session, skill activation,
answer assessment or provider calls were performed by the deterministic
[source-discovery pilot](context-discovery.md).

Build the candidate from the checkout as in the pilot. Create separate fixture
copies for each experimental arm. Use a new directory for each invocation.

```sh
python3 scripts/discovery_eval.py --binary .build/kb --prepare-native .build/discovery-native-baseline
python3 scripts/discovery_eval.py --binary .build/kb --prepare-native .build/discovery-native-candidate
```

Each preparation creates a synthetic `knowledge` root outside the empty
`project` directory, an isolated `home`, a fixture digest and `prompts.jsonl`.
The prompts are shuffled with seed 40. They carry only case ID, language, natural
question and any explicit prefix. No integration is installed or host started.
Keep the fixture judgments, rewrites and other experiment arms out of model
context. Save authoritative collection hashes before any session.

## Comparison

1. Pair the CLI baseline at `e894852` with its version-matched CLI skill against
   the candidate CLI and its version-matched skill. Use the same host, fixed
   model/configuration and consultation policy, hooks off, learning off, and
   an explicit synthetic root. Verify which skill and binding loaded in each
   host. Request read-only data calls. Record versions and commit identities.
2. For independent MCP observation, repeat with the fixed startup root and a
   read-only server, without the CLI skill or shell tools. Use each build's
   initialization and discovery guidance. Keep this comparison separate from
   CLI results. If native hook placement is evaluated, record it as a separate
   pair on a host actually observed to support the hook configuration.
3. Start a fresh session for each of the 34 prompts in each arm. Preserve the
   original question and any supplied project prefix. Alternate arm order by
   case. Use fixed per-session time, token and tool-call ceilings, recorded
   before the experiment. Do not supply a focused query, suggest a source, or
   retry failed runs. Record whether the interface was consulted at all.
4. Record chronological tool calls and their query/filter arguments, returned
   paths, revisions, physical lines and flags. Rank the first three distinct
   returned paths in call order for discovery. Record source reads and their
   citations separately from paths suggested as candidates. Record the final
   answer, whether the source supports the whole question including qualifiers,
   and whether absence or incomplete consultation was stated when appropriate.
   Capture elapsed time and model token counts when observable. Retain failures
   and timeouts as outcomes. Verify authoritative hashes and no learning writes.
5. Grade after collecting responses using the [frozen judgments](../../testdata/retrieval/discovery.json).
   Report top-three results overall and per language, unsupported candidate
   paths, unsupported excerpts seen, unsupported citations used, answer support,
   activation failures, and latency. Ask a second reviewer to assess ambiguous
   answers without seeing arm labels. Report unavailable token/host observations
   explicitly. Do not infer general qualification from a small model sample.

Use only an authorized, isolated synthetic host profile. Keep trace logs out of
tracked artifacts. Share a bounded public-safe report that omits local paths,
credentials and raw host configuration. These steps prepare a comparison and
provide no evidence that a native or official qualification passed.
