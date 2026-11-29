package core

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/matheus3301/kb/internal/api"
)

var healthReviewLimits = api.HealthReviewLimits{
	Notes: 100_000, BasisEntries: 100_000, BasisPathBytes: 4096, TraversalEdges: 100_000,
	Depth: 8, Sources: 100, Affected: 1000, Evidence: 5000,
	TemporalReview: 1000, ObservationGaps: 1000, JSONBytes: api.MaxReadBytes,
}

// healthInventory borrows the scan's case index and records the entries the
// scan skips before reaching that index. No review path is opened separately.
type healthInventory struct {
	seen    map[string]string
	flags   map[string]inventoryFlags
	skipped map[string]skippedPath
	invalid map[string]string
	asOf    time.Time
}

type inventoryFlags uint8

const (
	inventoryDirectory inventoryFlags = 1 << iota
	inventoryAmbiguous
)

type skippedPath struct {
	name           string
	dir, ambiguous bool
}

func (i *healthInventory) observe(key string, dir, collision bool) {
	if !dir && !collision {
		return
	}
	if i.flags == nil {
		i.flags = make(map[string]inventoryFlags)
	}
	if dir {
		i.flags[key] |= inventoryDirectory
	}
	if collision {
		i.flags[key] |= inventoryAmbiguous
	}
}

func (i *healthInventory) skip(name string, dir bool) {
	if i == nil {
		return
	}
	if i.skipped == nil {
		i.skipped = make(map[string]skippedPath)
	}
	key := caseKey(name)
	old := i.skipped[key]
	i.skipped[key] = skippedPath{name: name, dir: dir, ambiguous: old.name != ""}
}

type sourceObservation struct {
	state, reason, revision string
}

func (i healthInventory) pathObservation(name string) sourceObservation {
	folded := caseKey(name)
	// Walk exact and case-folded prefixes together. Folding can change bytes
	// within a component but does not change slash boundaries.
	for next, keyNext := 0, 0; ; {
		part, _, parent := strings.Cut(name[next:], "/")
		keyPart, _, _ := strings.Cut(folded[keyNext:], "/")
		end, keyEnd := next+len(part), keyNext+len(keyPart)
		prefix, key := name[:end], folded[:keyEnd]
		seen, skipped, flags := i.seen[key], i.skipped[key], i.flags[key]
		if flags&inventoryAmbiguous != 0 || skipped.ambiguous || seen != "" && seen != prefix || skipped.name != "" && skipped.name != prefix {
			return sourceObservation{state: "unexamined", reason: "ambiguous_path"}
		}
		if skipped.name != "" {
			if skipped.dir {
				return sourceObservation{state: "unexamined", reason: "out_of_scope"}
			}
			return sourceObservation{state: "unexamined", reason: "source_symlink"}
		}
		if seen == "" {
			return sourceObservation{state: "missing", reason: "absent_from_inventory"}
		}
		if (flags&inventoryDirectory != 0) != parent {
			return sourceObservation{state: "invalid", reason: "source_not_file"}
		}
		if !parent {
			return sourceObservation{}
		}
		next, keyNext = end+1, keyEnd+1
	}
}

func (s *Store) observeBasisSource(snap api.Snapshot, inventory healthInventory, name string) sourceObservation {
	if !s.included(name) {
		return sourceObservation{state: "unexamined", reason: "out_of_scope"}
	}
	if observation := inventory.pathObservation(name); observation.state != "" {
		return observation
	}
	if revision := inventory.invalid[name]; revision != "" {
		return sourceObservation{state: "invalid", reason: "source_invalid", revision: revision}
	}
	j := sort.Search(len(snap.Notes), func(j int) bool { return snap.Notes[j].Path >= name })
	if j < len(snap.Notes) && snap.Notes[j].Path == name {
		return sourceObservation{state: "observed", reason: "revision_mismatch", revision: snap.Notes[j].Revision}
	}
	if raw, readable := snap.Files[name]; readable {
		// Conformant reserved Markdown has no concept record in snap.Notes.
		return sourceObservation{state: "observed", reason: "revision_mismatch", revision: api.Revision(raw)}
	}
	return sourceObservation{state: "invalid", reason: "source_not_file"}
}

type reviewEdge struct {
	owner    *api.Note
	index    int
	expected string
}

type reviewSource struct {
	observation sourceObservation
	edges       []reviewEdge
	seed        bool
}

type healthReviewBuilder struct {
	result               api.HealthReview
	graph                map[string]*reviewSource
	pairs, reasons, work int
}

func (s *Store) healthReview(ctx context.Context, snap api.Snapshot, inventory healthInventory, limits api.HealthReviewLimits) (*api.HealthReview, error) {
	// The schema version identifies the built-in scope policy. Hash the loaded
	// content rules, not current config bytes that might differ in a long-lived server.
	scope, err := json.Marshal(s.config.Content)
	if err != nil {
		return nil, err
	}
	b := healthReviewBuilder{
		graph: make(map[string]*reviewSource),
		result: api.HealthReview{
			SchemaVersion: api.HealthReviewSchemaVersion,
			Snapshot: api.HealthReviewSnapshot{
				Generation: snap.Generation, ScopeRevision: api.Revision(scope), AsOf: inventory.asOf.UTC().Format(time.RFC3339Nano),
			},
			Limits: limits, Completion: api.HealthReviewCompletion{AnalysisComplete: true, OutputComplete: true, Reasons: []string{}},
			Sources: []api.HealthReviewSource{}, TemporalReview: []api.HealthReviewExpiry{}, ObservationGaps: []api.HealthReviewGap{},
		},
	}
	if err := b.scan(ctx, s, snap, inventory); err != nil {
		return nil, err
	}
	seeds := []string{}
	for name, source := range b.graph {
		if source.seed {
			seeds = append(seeds, name)
		}
	}
	slices.Sort(seeds)
	if len(seeds) > limits.Sources {
		b.truncate("sources", true, true)
		seeds = seeds[:limits.Sources]
	}
	for _, name := range seeds {
		group, more := b.walk(ctx, name)
		if len(group.Direct) > 0 {
			b.result.Sources = append(b.result.Sources, group)
		}
		if !more {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.capJSON()
	slices.Sort(b.result.Completion.Reasons)
	return &b.result, nil
}

func (b *healthReviewBuilder) scan(ctx context.Context, s *Store, snap api.Snapshot, inventory healthInventory) error {
	limits := b.result.Limits
	if len(snap.Notes) > limits.Notes {
		b.truncate("notes", true, false)
	}
	remaining := limits.BasisEntries
	for j := range min(len(snap.Notes), limits.Notes) {
		if err := ctx.Err(); err != nil {
			return err
		}
		note := &snap.Notes[j]
		if note.Stale {
			if len(b.result.TemporalReview) == limits.TemporalReview {
				b.truncate("temporal_review", false, true)
			} else {
				stamp, _ := note.Metadata["stale_after"].(string)
				b.result.TemporalReview = append(b.result.TemporalReview, api.HealthReviewExpiry{Path: note.Path, Revision: note.Revision, StaleAfter: stamp})
			}
		}
		value, declared := note.Metadata["basis_revisions"]
		if !declared {
			continue
		}
		entries, list := value.([]any)
		if list && len(entries) == 0 {
			continue
		}
		if remaining == 0 {
			b.truncate("basis_entries", true, false)
			continue
		}
		if inventory.pathObservation(note.Path).state != "" {
			remaining--
			b.gap(note, "/basis_revisions", "ambiguous_owner")
			continue
		}
		if !list {
			remaining--
			b.gap(note, "/basis_revisions", "invalid_basis_list")
			continue
		}
		if len(entries) > remaining {
			b.truncate("basis_entries", true, false)
			entries = entries[:remaining]
		}
		remaining -= len(entries)
		for index, entry := range entries {
			name, revision, reason := basisEvidence(entry, limits.BasisPathBytes)
			if name == note.Path && reason == "" {
				reason = "self_basis"
			}
			if reason != "" {
				b.gap(note, basisField(index), reason)
				continue
			}
			source := b.graph[name]
			if source == nil {
				source = &reviewSource{observation: s.observeBasisSource(snap, inventory, name)}
				b.graph[name] = source
			}
			source.seed = source.seed || source.observation.state != "observed" || source.observation.revision != revision
			source.edges = append(source.edges, reviewEdge{owner: note, index: index, expected: revision})
		}
	}
	return nil
}

func basisEvidence(value any, maxPathBytes int) (name, revision, gap string) {
	entry, ok := value.(map[string]any)
	if !ok {
		return "", "", "invalid_basis_entry"
	}
	name, _ = entry["path"].(string)
	if len(name) > maxPathBytes {
		return "", "", "basis_path_bytes"
	}
	if !strings.HasSuffix(name, ".md") || strings.ContainsAny(name, "\r\n") || validPath(name) != nil {
		return "", "", "invalid_basis_path"
	}
	revision, _ = entry["revision"].(string)
	digest, sha256 := strings.CutPrefix(revision, "sha256:")
	if !sha256 || len(digest) != 64 || strings.ContainsFunc(digest, func(c rune) bool {
		return (c < '0' || c > '9') && (c < 'a' || c > 'f')
	}) {
		return "", "", "invalid_basis_revision"
	}
	return name, revision, ""
}

func basisField(index int) string { return "/basis_revisions/" + strconv.Itoa(index) }

func (b *healthReviewBuilder) gap(note *api.Note, field, reason string) {
	if reason == "basis_path_bytes" {
		b.truncate(reason, true, false)
	}
	if len(b.result.ObservationGaps) == b.result.Limits.ObservationGaps {
		b.truncate("observation_gaps", false, true)
		return
	}
	b.result.ObservationGaps = append(b.result.ObservationGaps, api.HealthReviewGap{Path: note.Path, Revision: note.Revision, Field: field, Reason: reason})
}

// Walk a reverse basis graph in breadth-first order. Multiple declarations or
// shortest routes add evidence to a single dependent. Longer routes add none.
func (b *healthReviewBuilder) walk(ctx context.Context, name string) (api.HealthReviewSource, bool) {
	initial := b.graph[name].observation
	group := api.HealthReviewSource{
		Path: name, State: initial.state, ObservedRevision: initial.revision,
		Direct: []api.HealthReviewDependent{}, Indirect: []api.HealthReviewDependent{},
	}
	nodes := []api.HealthReviewDependent{{Path: name}}
	visited := map[string]int{name: 0}
	more := true
	for head := 0; head < len(nodes) && more; head++ {
		if ctx.Err() != nil {
			return group, false
		}
		parentPath, parentRevision := nodes[head].Path, nodes[head].Revision
		source := b.graph[parentPath]
		if source == nil || head > 0 && initial.state == "unexamined" {
			continue
		}
		depth := nodes[head].Depth + 1
		for _, edge := range source.edges {
			if b.work == b.result.Limits.TraversalEdges {
				b.truncate("traversal_edges", true, false)
				more = false
				break
			}
			b.work++
			if head == 0 && initial.state == "observed" && initial.revision == edge.expected {
				continue
			}
			position, known := visited[edge.owner.Path]
			if known && nodes[position].Depth != depth {
				continue
			}
			if depth > b.result.Limits.Depth {
				b.truncate("depth", true, false)
				continue
			}
			if !known && b.pairs == b.result.Limits.Affected {
				b.truncate("affected", true, true)
				more = false
				break
			}
			if b.reasons == b.result.Limits.Evidence {
				b.truncate("evidence", true, true)
				more = false
				break
			}
			if !known {
				position = len(nodes)
				visited[edge.owner.Path] = position
				nodes = append(nodes, api.HealthReviewDependent{Path: edge.owner.Path, Revision: edge.owner.Revision, Depth: depth})
				b.pairs++
			}
			evidence := api.HealthReviewEvidence{Reason: initial.reason, Field: basisField(edge.index), ExpectedRevision: edge.expected}
			if head > 0 {
				evidence.Reason = "indirect_basis_review"
				evidence.ViaPath = parentPath
				evidence.ViaRevision = parentRevision
			}
			nodes[position].Evidence = append(nodes[position].Evidence, evidence)
			b.reasons++
		}
	}
	indirect := 1
	for indirect < len(nodes) && nodes[indirect].Depth == 1 {
		indirect++
	}
	if indirect > 1 {
		group.Direct = nodes[1:indirect:indirect]
	}
	if indirect < len(nodes) {
		group.Indirect = nodes[indirect:]
		slices.SortFunc(group.Indirect, func(a, b api.HealthReviewDependent) int {
			if a.Depth != b.Depth {
				return a.Depth - b.Depth
			}
			return strings.Compare(a.Path, b.Path)
		})
	}
	return group, more
}

func (b *healthReviewBuilder) truncate(reason string, analysis, output bool) {
	c := &b.result.Completion
	c.AnalysisComplete = c.AnalysisComplete && !analysis
	c.OutputComplete = c.OutputComplete && !output
	if !slices.Contains(c.Reasons, reason) {
		c.Reasons = append(c.Reasons, reason)
	}
}
