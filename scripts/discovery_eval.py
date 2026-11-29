#!/usr/bin/env python3
"""Measure explicit source discovery on the frozen synthetic EN/PT pilot."""
import argparse
import json
import math
from pathlib import Path, PurePosixPath
import random
import statistics
import tempfile
from time import perf_counter_ns

from retrieval_eval import (AS_OF, MCP, authoritative_files, check_context,
                            check_parity, check_purity, cli, document, require, revision)

CORPUS = Path(__file__).resolve().parents[1] / 'testdata/retrieval/discovery.json'
BUDGET = {'max_bytes': 4800, 'max_tokens': 1200}
ARMS = ('strict', 'scripted_rewrite', 'lexical_candidates')


def load_fixture():
    raw = CORPUS.read_bytes()
    fixture = json.loads(raw)
    notes = {}
    for note in fixture['notes']:
        path = PurePosixPath(note['path'])
        require(not path.is_absolute() and '..' not in path.parts and path.as_posix() == note['path']
                and path.suffix == '.md' and note['path'] not in notes, f'invalid fixture path: {path}')
        notes[note['path']] = document({
            'metadata': {'type': 'Reference', 'title': note['title'], 'status': 'stable',
                         **note.get('metadata', {})},
            'body': '# Record\n' + 'Routine trial log entry.\n' * note.get('padding', 0)
            + note['body'] + '\n',
        })
    cases = fixture['cases']
    require(len({case['id'] for case in cases}) == len(cases), 'duplicate case IDs')
    for language in ('en', 'pt'):
        subset = [case for case in cases if case['lang'] == language]
        require(sum(case['gold'] in notes for case in subset) == 12
                and sum(case['gold'] is None for case in subset) == 5, f'invalid {language} split')
    require(len(cases) == 34, 'unexpected scenario count')
    return notes, cases, revision(raw)


def materialize(binary, workspace, notes):
    root = workspace / 'knowledge'
    home = workspace / 'home'
    home.mkdir()
    environment = {'PATH': '', 'HOME': str(home), 'XDG_CONFIG_HOME': str(home / 'config'),
                   'TMPDIR': str(workspace), 'LANG': 'C.UTF-8'}
    cli(binary, root, environment, 'init')
    for path, raw in notes.items():
        target = root / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(raw)
    status = cli(binary, root, environment, 'status')
    require(status['notes'] == len(notes) and not status['degraded'], 'invalid synthetic collection')
    return root, environment


def prepare_native(binary, workspace, notes, cases, digest):
    workspace.mkdir()
    materialize(binary, workspace, notes)
    (workspace / 'project').mkdir()
    order = list(cases)
    random.Random(40).shuffle(order)
    with (workspace / 'prompts.jsonl').open('w', encoding='utf-8') as output:
        for case in order:
            prompt = {key: case[key] for key in ('id', 'lang', 'question', 'prefix') if key in case}
            output.write(json.dumps(prompt, ensure_ascii=False) + '\n')
    (workspace / 'fixture-sha256').write_text(digest + '\n', encoding='ascii')


def measured(call, *args):
    start = perf_counter_ns()
    result = call(*args)
    return result, (perf_counter_ns() - start) / 1_000_000


def judge(case, arm, data, notes):
    excerpts = [source['path'] for source in data['sources']]
    candidates = []
    if arm == 'lexical_candidates':
        discovery = data['discovery']
        require(not discovery['degraded'] and not excerpts and data['text'] == '',
                'discovery emitted source content or reported degraded inventory')
        cards = discovery['candidates']
        require(len(cards) <= 3, 'candidate limit exceeded')
        for card in cards:
            path = card['path']
            require(card['revision'] == revision(notes[path]), f'candidate revision mismatch: {path}')
            require(len(set(card['matched_terms'])) >= 2, f'term-only candidate: {path}')
            candidates.append(path)
        require(len(set(candidates)) == len(candidates), 'duplicate candidate paths')
        card_bytes = len(json.dumps(cards, separators=(',', ':'), ensure_ascii=False).encode()) if cards else 0
        require(card_bytes <= BUDGET['max_bytes'] and data['estimated_tokens'] == (card_bytes + 3) // 4,
                'candidate budget or token estimate violated')
        require(data['truncated'] == (data['omitted'] > 0 or discovery['term_limit_reached']),
                'limited discovery was misreported')
    else:
        require('discovery' not in data, 'strict context returned discovery fields')
        check_context({**BUDGET, 'paths': excerpts, 'truncated': data['truncated'],
                       'omitted': data['omitted'], 'id': case['id']}, data, notes)
    if 'prefix' in case:
        require(all(path.startswith(case['prefix'] + '/') for path in excerpts + candidates), 'scope widened')
    ranked = candidates if arm == 'lexical_candidates' else excerpts
    return {'top3': case['gold'] in ranked[:3] if case['gold'] else None,
            'excerpts': excerpts, 'candidates': candidates, 'truncated': data['truncated'],
            'omitted': data['omitted']}


def aggregate(rows):
    positive = [row for row in rows if row['top3'] is not None]
    negative = [row for row in rows if row['top3'] is None]
    totals = {'answerable': len(positive), 'negatives': len(negative),
              'top3': sum(row['top3'] for row in positive)}
    for item in ('excerpts', 'candidates'):
        totals['negatives_with_' + item] = sum(bool(row[item]) for row in negative)
        totals['unsupported_negative_' + item] = sum(len(row[item]) for row in negative)
        totals['off_gold_positive_' + item] = sum(path != row['gold'] for row in positive for path in row[item])
    for transport in ('cli', 'mcp'):
        samples = sorted(row[transport + '_ms'] for row in rows)
        totals[transport + '_ms'] = {'median': round(statistics.median(samples), 3),
                                     'p95': round(samples[math.ceil(.95 * len(samples)) - 1], 3)}
    return totals


def exercise(binary, notes, cases, digest):
    rows = {arm: [] for arm in ARMS}
    with tempfile.TemporaryDirectory(prefix='kb-discovery-eval-') as directory:
        workspace = Path(directory).resolve()
        root, environment = materialize(binary, workspace, notes)
        identity = cli(binary, root, environment, 'version')
        before = authoritative_files(root)
        connection = MCP(binary, root, environment)
        try:
            connection.initialize()
            for i, case in enumerate(cases):
                for arm in ARMS[i % len(ARMS):] + ARMS[:i % len(ARMS)]:
                    query = case['rewrite'] if arm == 'scripted_rewrite' else case['question']
                    request = {**BUDGET, 'query': query}
                    if 'prefix' in case:
                        request['filters'] = {'prefix': case['prefix']}
                    if arm == 'lexical_candidates':
                        request['retrieval'] = 'lexical'
                    first, cli_ms = measured(cli, binary, root, environment, 'context', request)
                    second, mcp_ms = measured(connection.call, 'context', request)
                    check_parity(first, second)
                    rows[arm].append({**{key: case[key] for key in ('id', 'lang', 'gold')},
                                      **judge(case, arm, first, notes),
                                      'cli_ms': round(cli_ms, 3), 'mcp_ms': round(mcp_ms, 3)})
        finally:
            connection.close()
        check_purity(before, authoritative_files(root))
        require(not list((workspace / 'home').iterdir()), 'retrieval changed synthetic home')
    return {'fixture_sha256': digest, 'as_of': AS_OF, 'binary': identity, 'notes': len(notes),
            'cli_mcp_parity_cases': len(cases) * len(ARMS), 'query_purity': True,
            'arms': {arm: {'overall': aggregate(values),
                           **{lang: aggregate([row for row in values if row['lang'] == lang])
                              for lang in ('en', 'pt')}, 'cases': values}
                     for arm, values in rows.items()}}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary', type=Path, required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--output', type=Path, help='write deterministic-arm measurements as JSON')
    mode.add_argument('--prepare-native', type=Path, help='create fixture and blind prompts in a new directory')
    args = parser.parse_args()
    binary = str(args.binary.resolve(strict=True))
    notes, cases, digest = load_fixture()
    if args.prepare_native is not None:
        prepare_native(binary, args.prepare_native.resolve(), notes, cases, digest)
        return
    report = exercise(binary, notes, cases, digest)
    args.output.write_text(json.dumps(report, indent=2) + '\n', encoding='utf-8')
    for arm, data in report['arms'].items():
        print(arm, json.dumps(data['overall']))
    print(f"{report['cli_mcp_parity_cases']} exact CLI/MCP pairs; synthetic collection and home unchanged")


if __name__ == '__main__':
    main()
