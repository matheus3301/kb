#!/usr/bin/env python3
"""Replay scripted decision reviews on baseline and pilot CLI/MCP binaries."""
import argparse
from contextlib import closing, nullcontext
import json
from pathlib import Path
import tempfile

from compatibility import (
    CLI, ConsumerMCP, OPERATIONAL_TOOLS, READ_TOOLS, WRITE_TOOLS, discover, require,
)
from retrieval_eval import authoritative_files, revision


BASELINE = "e89485259a3c936da179dae1286bacf701a307cc"
PRODUCTION = "decisions/production-retention.md"
SANDBOX = "decisions/sandbox-retention.md"
TRAINING = "decisions/training-retention.md"
OLDER = "sources/previous.md"
CURRENT = "sources/current.md"
CONTRARY = "sources/contrary.md"
PRIOR = "Retain production records for 14 days."
UPDATE = "Retain production records for 30 days. The current bulletin supersedes the previous bulletin."
SANDBOX_CHOICE = "Retain sandbox records for 30 days."
TRAINING_CHOICE = "Retain training records for 30 days."
CORRECTED = "Retain training records for 45 days."
CURRENT_BODY = (
    "Production retention is 30 days and supersedes the previous production bulletin.\n"
    "Sandbox retention is 30 days.\n"
    "Training retention is 30 days."
)


def note(kind, title, body, metadata=""):
    return f"---\ntype: {kind}\ntitle: {title}\n{metadata}---\n# {title}\n\n{body}\n"


def fixture(cli):
    cli.run("init")
    (cli.root / "decisions").mkdir()
    (cli.root / "sources").mkdir()
    (cli.root / PRODUCTION).write_text(note("Decision", "Production retention", PRIOR,
                                           "sources:\n  - resource: /sources/previous.md\n"), encoding="utf-8")
    (cli.root / OLDER).write_text(note("Source", "Previous retention bulletin", PRIOR), encoding="utf-8")
    (cli.root / CURRENT).write_text(note("Source", "Current retention bulletin", CURRENT_BODY), encoding="utf-8")


def plan(key, kind, path, title, choice, sources=(), target=None):
    addresses = [{"path": s["note"]["path"], "revision": s["note"]["revision"]} for s in sources]
    provenance = {"sources": [{"resource": "/" + a["path"]} for a in addresses], "basis_revisions": addresses}
    operation = {"operation_id": key, "kind": kind, "path": path}
    if kind == "patch":
        operation.update(expected_revision=target["note"]["revision"], metadata_patch=provenance,
                         body_edits=[{"old_text": PRIOR, "new_text": choice}])
    else:
        operation.update(type="Decision", title=title, body=f"# {title}\n\n{choice}\n", metadata=provenance)
    return dict(operations=[operation], actor="process:decision-pilot", summary=title,
                idempotency_key="decision-pilot/" + key)


class Trial:
    def __init__(self, cli, mcp):
        self.cli, self.mcp = cli, mcp
        self.cases, self.calls = [], []

    def call(self, action, request=None, *, code=None, exit_code=0, publish=False, read_only=False):
        before = authoritative_files(self.cli.root)
        if self.mcp is None:
            payload = dict(request) if request is not None else None
            args = ["--read-only"] if read_only else []
            args.append(action)
            if action == "apply" and payload.pop("dry_run", False):
                args.append("--dry-run")
            result = self.cli.run(*args, payload=payload, code=code, exit_code=exit_code)
        else:
            result = self.mcp.result("kb_" + action, request or {}, code=code)
        require(result["meta"]["root"] == str(self.cli.root), f"{action}: wrong root")
        after = authoritative_files(self.cli.root)
        changed = {p for p in before.keys() | after.keys() if before.get(p) != after.get(p)}
        data = result.get("data", {})
        row = {"action": action, "code": code}
        if self.mcp is None:
            row["exit"] = exit_code
        if action == "search":
            row.update(query=request["query"], hits=[h["path"] for h in data["hits"] or []])
        if action == "read":
            row["path"] = request["path"]
        if action == "apply":
            row.update(dry_run=request.get("dry_run", False), key=request["idempotency_key"],
                       affected=[c["path"] for c in data.get("changes", [])], replayed=data.get("replayed"))
        if publish:
            receipts = {p for p in changed if p.startswith(".kb/state/receipts/")}
            require(len(receipts) == 1 and receipts.isdisjoint(before), "apply did not add one durable receipt")
            require(changed - receipts == set(row["affected"]), "actual effects differ from committed receipt")
        else:
            require(not changed, f"{action} changed protected files: {sorted(changed)}")
        self.calls.append(row)
        return data

    def search(self, query, *paths):
        hits = self.call("search", {"query": query, "limit": 20, "filters": {
            "include_archives": True, "include_deprecated": True}})
        require(not hits.get("cursor") and set(paths) <= {h["path"] for h in hits["hits"] or []},
                f"unexpected discovery coverage for {query}")
        return {h["path"] for h in hits["hits"] or []}

    def read(self, path, text, **kwargs):
        result = self.call("read", {"path": path, "include_links": path.startswith("decisions/")}, **kwargs)
        raw = (self.cli.root / path).read_bytes()
        require(result["note"]["path"] == path and result["note"]["revision"] == revision(raw)
                and text in result["markdown"] and result["line_start"] == 1
                and result["line_end"] == len(raw.splitlines()), f"incorrect read citation for {path}")
        return result

    def preview(self, request, expected):
        receipt = self.call("apply", dict(request, dry_run=True))
        path = request["operations"][0]["path"]
        require(receipt["dry_run"] and not receipt["replayed"] and receipt["idempotency_key"] == request["idempotency_key"],
                "expected a preview for the proposed plan")
        effects = {c["path"]: c for c in receipt["changes"]}
        require({path, "log.md"} <= effects.keys() and all(c["diff"] for c in effects.values()), "preview omitted affected paths or diff")
        require(not (effects.keys() & {OLDER, CURRENT, CONTRARY}), "preview would modify evidence")
        decision = effects[path]
        operation = request["operations"][0]
        require(expected in decision["diff"] and decision["kind"] == operation["kind"], "preview lacks expected decision change")
        if operation["kind"] == "patch":
            require(decision["before_revision"] == operation["expected_revision"] and PRIOR in decision["diff"],
                    "preview patch is not against the reviewed prior decision")
        return receipt

    def commit(self, request, preview, text):
        receipt = self.call("apply", request, publish=True)
        require(not receipt["dry_run"] and not receipt["replayed"] and receipt["idempotency_key"] == preview["idempotency_key"],
                "did not commit the previewed request")
        require([c["path"] for c in receipt["changes"]] == [c["path"] for c in preview["changes"]],
                "committed paths differ from reviewed paths")
        operation = request["operations"][0]
        path = operation["path"]
        readback = self.read(path, text)
        effect = next(c for c in receipt["changes"] if c["path"] == path)
        require(readback["note"]["revision"] == effect["after_revision"], "committed revision differs from readback")
        metadata = readback["note"]["metadata"]
        require(all(metadata[k] == v for k, v in operation.get("metadata_patch", operation.get("metadata")).items()),
                "readback lost evidence or basis revisions")
        require(self.call("validate", {"profile": "okf"})["conformant"], "committed decision failed OKF validation")
        return receipt

    def record(self, case, disposition, reason, *reads, preview=None):
        citations = [dict(path=r["note"]["path"], revision=r["note"]["revision"],
                          line_start=r["line_start"], line_end=r["line_end"]) for r in reads]
        self.cases.append(dict(case=case, disposition=disposition, reason=reason, citations=citations,
                               calls=self.calls, preview=preview))
        self.calls = []


def review(t):
    require(not t.call("status")["degraded"], "unexpected degraded fixture")
    t.search("production retention", PRODUCTION, OLDER, CURRENT)
    target = t.read(PRODUCTION, PRIOR)
    old = t.read(OLDER, PRIOR)
    current = t.read(CURRENT, CURRENT_BODY)
    reuse = plan("reuse", "patch", PRODUCTION, "Update production retention", UPDATE, [old, current], target)
    preview = t.preview(reuse, UPDATE)
    committed = t.commit(reuse, preview, UPDATE)
    t.record("reuse", "reuse", "The current bulletin explicitly supersedes the prior production interval.",
             target, old, current, preview=preview)

    replay = t.call("apply", reuse)
    require(replay["replayed"] and replay["changes"] == committed["changes"], "replay lost original effects")
    t.call("apply", dict(reuse, summary="Changed request"), code="IDEMPOTENCY_CONFLICT", exit_code=4)
    t.record("replay", None, "An identical request replays the receipt. A changed request with that key fails.")

    stale_target = dict(reuse, idempotency_key="decision-pilot/independent-target-request")
    t.call("apply", stale_target, code="REVISION_CONFLICT", exit_code=4)
    t.call("apply", dict(stale_target, dry_run=True), code="REVISION_CONFLICT", exit_code=4)
    refreshed = t.read(PRODUCTION, UPDATE)
    old = t.read(OLDER, PRIOR)
    current = t.read(CURRENT, CURRENT_BODY)
    t.record("stale-target", "already recorded", "Rereads confirm the intended decision is already present and supported.",
             refreshed, old, current)

    require(SANDBOX not in t.search("sandbox retention", CURRENT), "sandbox decision already found")
    require(SANDBOX not in t.search("retention", PRODUCTION, CURRENT), "related search found sandbox decision")
    production = t.read(PRODUCTION, UPDATE)
    current = t.read(CURRENT, "Sandbox retention is 30 days.")
    create = plan("create", "create", SANDBOX, "Sandbox retention", SANDBOX_CHOICE, [current])
    preview = t.preview(create, SANDBOX_CHOICE)
    t.commit(create, preview, SANDBOX_CHOICE)
    t.record("create", "create", "The same interval applies to a distinct sandbox scope in the current bulletin.",
             production, current, preview=preview)

    t.search("sandbox retention", SANDBOX, CURRENT)
    target = t.read(SANDBOX, SANDBOX_CHOICE)
    current = t.read(CURRENT, "Sandbox retention is 30 days.")
    t.record("repeat", "already recorded", "The canonical sandbox decision already captures the supported learning.", target, current)

    require(not t.search("quartzbeam"), "unexpected evidence for unsupported decision")
    t.record("missing", "blocked", "No supplied evidence supports a quartzbeam retention interval.")
    contrary_body = "Production retention is 7 days. Precedence is unspecified."
    (t.cli.root / CONTRARY).write_text(note("Source", "Contrary retention bulletin", contrary_body), encoding="utf-8")
    t.search("production retention", PRODUCTION, CURRENT, CONTRARY)
    target = t.read(PRODUCTION, UPDATE)
    current = t.read(CURRENT, CURRENT_BODY)
    contrary = t.read(CONTRARY, contrary_body)
    t.record("contradictory", "blocked", "The current and contrary bulletins disagree on production without resolving precedence.",
             target, current, contrary)

    # API negative control only. A real blocked proposal stops without constructing a plan.
    unsupported = "Retain quartzbeam records for 99 days."
    probe = plan("structural-control", "create", "decisions/quartzbeam.md", "Quartzbeam retention", unsupported)
    preview = t.preview(probe, unsupported)
    t.record("structural-control", None, "The API previews an unsupported claim. There is no authorized apply for it.", preview=preview)

    require(TRAINING not in t.search("training retention", CURRENT), "training decision occupied before preview")
    current = t.read(CURRENT, "Training retention is 30 days.")
    training = plan("training", "create", TRAINING, "Training retention", TRAINING_CHOICE, [current])
    preview = t.preview(training, TRAINING_CHOICE)
    t.record("training-preview", "create", "Training has a separate scope. The reviewed plan is held for the next scripted step.",
             current, preview=preview)

    correction = CURRENT_BODY.replace("Training retention is 30 days.", "Training retention is 45 days.")
    (t.cli.root / CURRENT).write_text(note("Source", "Corrected retention bulletin", correction), encoding="utf-8")
    t.call("apply", training, code="REVISION_CONFLICT", exit_code=4)
    t.call("read", {"path": TRAINING}, code="NOT_FOUND", exit_code=3)
    t.search("training retention", CURRENT)
    current = t.read(CURRENT, correction)
    revised = plan("training-revised", "create", TRAINING, "Training retention", CORRECTED, [current])
    preview = t.preview(revised, CORRECTED)
    t.record("stale-source", "create", "The source changed after preview. Reconcile to 45 days with a new plan and key. No authority for the changed intent was supplied.",
             current, preview=preview)

    occupant = "Training contacts for the synthetic operations group."
    (t.cli.root / TRAINING).write_text(note("Reference", "Training contacts", occupant), encoding="utf-8")
    t.call("apply", dict(revised, dry_run=True), code="PATH_COLLISION", exit_code=2)
    existing = t.read(TRAINING, occupant)
    t.search("training retention", CURRENT)
    current = t.read(CURRENT, correction)
    t.record("collision", "blocked", "An unrelated note now occupies the requested path. A different path was not authorized.",
             existing, current)
    return revised


def run_interface(cli, use_mcp):
    fixture(cli)
    discovery = {}
    with (closing(ConsumerMCP(cli)) if use_mcp else nullcontext()) as mcp:
        if mcp is not None:
            discover(mcp, READ_TOOLS | WRITE_TOOLS | OPERATIONAL_TOOLS)
            discovery["writable_instructions_revision"] = revision(mcp.initialization["instructions"].encode())
        t = Trial(cli, mcp)
        request = review(t)
    # Probe the server guard directly even though a consumer should not call hidden write tools.
    with (closing(ConsumerMCP(cli, read_only=True)) if use_mcp else nullcontext()) as mcp:
        if mcp is not None:
            discovery["read_only_tools"] = sorted(discover(mcp, READ_TOOLS))
            discovery["read_only_instructions_revision"] = revision(mcp.initialization["instructions"].encode())
        denied = Trial(cli, mcp)
        current = denied.read(CURRENT, "Training retention is 45 days.", read_only=True)
        for dry in (True, False):
            denied.call("apply", dict(request, dry_run=dry), code="READ_ONLY", exit_code=5, read_only=True)
        denied.record("read-only", "blocked", "Sources can be read. The read-only boundary denies preview and apply.", current)
    cases = t.cases + denied.cases
    decisions = sorted(p.relative_to(cli.root).as_posix() for p in (cli.root / "decisions").glob("*.md"))
    require(decisions == sorted([PRODUCTION, SANDBOX, TRAINING, "decisions/index.md"]), "unexpected decision file set")
    return dict(root_label=cli.root.name, calls=sum(len(c["calls"]) for c in cases), cases=cases, mcp_discovery=discovery)


def stable_trace(result):
    # Generated timestamps can change committed note revisions and diff bytes across runs.
    return [(c["case"], c["disposition"], [{k: v for k, v in row.items() if k != "exit"} for row in c["calls"]])
            for c in result["cases"]]


def evaluate(base, baseline, pilot):
    home = base / "home"
    home.mkdir()
    env = {"HOME": str(home), "TMPDIR": str(base), "TZ": "UTC"}
    arms, expected = {}, None
    for label, binary in (("baseline", baseline), ("pilot", pilot)):
        cli = CLI(binary, base / (label + "-cli"), env)
        version = cli.run("version")["data"]
        if label == "baseline":
            require(version["commit"] == BASELINE, "baseline binary must report the pinned source commit")
        runs = {"cli": run_interface(cli, False), "mcp": run_interface(CLI(binary, base / (label + "-mcp"), env), True)}
        for run in runs.values():
            trace = stable_trace(run)
            if expected is None:
                expected = trace
            require(trace == expected, "baseline/pilot or CLI/MCP behavior diverged")
        arms[label] = {"version": version, **runs}
    return dict(method="scripted synthetic API replay", native_agent_runs=0, user_interventions=None,
                operation_trace_parity=True, arms=arms)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--baseline", type=Path, required=True)
    parser.add_argument("--pilot", type=Path, required=True)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="kb-decision-pilot-") as tmp:
        report = evaluate(Path(tmp).resolve(), args.baseline.resolve(), args.pilot.resolve())
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    main()
