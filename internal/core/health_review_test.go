package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/matheus3301/kb/internal/api"
)

const reviewTestAsOf = "2030-01-01T00:00:00Z"

func basisEntry(path, revision string) map[string]string {
	return map[string]string{"path": path, "revision": revision}
}

func reviewConcept(t *testing.T, s *Store, path string, metadata map[string]any) string {
	t.Helper()
	metadata["type"] = "Reference"
	raw, err := json.Marshal(metadata)
	if err != nil {
		t.Fatal(err)
	}
	text := "---\n" + string(raw) + "\n---\nSynthetic evidence.\n"
	put(t, s, path, text)
	return api.Revision([]byte(text))
}

func reviewStore(t *testing.T, s *Store) api.ValidationReport {
	t.Helper()
	report, err := s.Validate(context.Background(), api.ValidationRequest{Profile: "health", Review: true})
	if err != nil || report.Review == nil {
		t.Fatalf("validation review unavailable: %v", err)
	}
	return report
}

func TestHealthReviewScopedSourceStatesAndMalformedBasis(t *testing.T) {
	s := newStore(t, false)
	config := "version=1\n[content]\ninclude=['**']\nexclude=['excluded/**', 'pruned/?']\n"
	put(t, s, ".kb/config.toml", config)
	s, err := Open(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	s.SetAsOf(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	valid := reviewConcept(t, s, "Samples/Source.md", map[string]any{})
	invalidText := "A Markdown file without frontmatter.\n"
	put(t, s, "invalid.md", invalidText)
	invalidRevision := api.Revision([]byte(invalidText))
	put(t, s, "marker.txt", "Synthetic file")
	for _, name := range []string{"excluded/source.md", "pruned/x/source.md"} {
		put(t, s, name, "Unexamined synthetic text")
	}
	if err := os.Mkdir(filepath.Join(s.Root(), "directory.md"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("Samples", filepath.Join(s.Root(), "linked")); err != nil {
		t.Fatal(err)
	}
	owner := reviewConcept(t, s, "dependent.md", map[string]any{"basis_revisions": []any{
		basisEntry("missing.md", valid), basisEntry("invalid.md", invalidRevision),
		basisEntry("excluded/source.md", valid), basisEntry("pruned/x/source.md", valid),
		basisEntry("linked/Source.md", valid), basisEntry("samples/Source.md", valid),
		basisEntry("directory.md", valid), basisEntry("marker.txt/source.md", valid),
		basisEntry("nested/../Samples/Source.md", valid), basisEntry("/Samples/Source.md", valid),
		basisEntry("choice", valid), basisEntry("https://example.invalid/source.md", valid),
		basisEntry("Samples/Source.md", "not-a-hash"), false, basisEntry("dependent.md", valid),
		basisEntry("Samples/Source.md", valid),
	}})
	reviewConcept(t, s, "follower.md", map[string]any{"basis_revisions": []any{basisEntry("dependent.md", owner)}})
	malformed := reviewConcept(t, s, "malformed.md", map[string]any{"basis_revisions": nil})
	// Reserved Markdown can be observed as a basis source, but is never an owner.
	reviewConcept(t, s, "navigation.md", map[string]any{"basis_revisions": []any{basisEntry("index.md", valid)}})

	review := reviewStore(t, s).Review
	want := []struct{ path, state, reason, revision string }{
		{"directory.md", "invalid", "source_not_file", ""},
		{"excluded/source.md", "unexamined", "out_of_scope", ""},
		{"index.md", "observed", "revision_mismatch", "reserved"},
		{"invalid.md", "invalid", "source_invalid", invalidRevision},
		{"linked/Source.md", "unexamined", "source_symlink", ""},
		{"marker.txt/source.md", "invalid", "source_not_file", ""},
		{"missing.md", "missing", "absent_from_inventory", ""},
		{"pruned/x/source.md", "unexamined", "out_of_scope", ""},
		{"samples/Source.md", "unexamined", "ambiguous_path", ""},
	}
	index, err := os.ReadFile(filepath.Join(s.Root(), "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	want[2].revision = api.Revision(index)
	if len(review.Sources) != len(want) {
		t.Fatalf("unexpected groups: %+v", review.Sources)
	}
	for j, group := range review.Sources {
		expected := want[j]
		if group.Path != expected.path || group.State != expected.state || group.ObservedRevision != expected.revision || len(group.Direct) != 1 {
			t.Fatalf("group %+v, want %+v", group, expected)
		}
		edge := group.Direct[0]
		if len(edge.Evidence) != 1 || edge.Evidence[0].Reason != expected.reason || edge.Depth != 1 {
			t.Fatalf("expected %s direct evidence: %+v", expected.reason, edge)
		}
		if group.Path == "invalid.md" && edge.Evidence[0].ExpectedRevision != invalidRevision {
			t.Fatal("invalid source requires review even when its bytes match", edge)
		}
		if group.State == "unexamined" && len(group.Indirect) != 0 {
			t.Fatal("unexamined source seeded indirect traversal", group)
		}
	}
	gaps := []api.HealthReviewGap{}
	for index, reason := range []string{"invalid_basis_path", "invalid_basis_path", "invalid_basis_path", "invalid_basis_path", "invalid_basis_revision", "invalid_basis_entry", "self_basis"} {
		gaps = append(gaps, api.HealthReviewGap{Path: "dependent.md", Revision: owner, Field: fmt.Sprintf("/basis_revisions/%d", index+8), Reason: reason})
	}
	gaps = append(gaps, api.HealthReviewGap{Path: "malformed.md", Revision: malformed, Field: "/basis_revisions", Reason: "invalid_basis_list"})
	if !reflect.DeepEqual(review.ObservationGaps, gaps) || !review.Completion.AnalysisComplete || !review.Completion.OutputComplete {
		t.Fatalf("unexpected review gaps/completion: %+v %+v", review.ObservationGaps, review.Completion)
	}
	put(t, s, "pruned/x/source.md", "Changed but still unexamined")
	if next := reviewStore(t, s).Review; !reflect.DeepEqual(next, review) {
		t.Fatal("out-of-scope bytes affected the projection")
	}
	put(t, s, ".kb/config.toml", config+"\n[write]\nenabled=false\n")
	if next := reviewStore(t, s).Review; next.Snapshot.ScopeRevision != review.Snapshot.ScopeRevision {
		t.Fatal("running store stopped using startup scope")
	}
	put(t, s, ".kb/config.toml", strings.Replace(config, "'pruned/?'", "'pruned/?', 'unused/**'", 1))
	reopened, err := Open(s.Root())
	if err != nil {
		t.Fatal(err)
	}
	if next := reviewStore(t, reopened).Review; next.Snapshot.Generation != review.Snapshot.Generation || next.Snapshot.ScopeRevision == review.Snapshot.ScopeRevision {
		t.Fatal("scope identity did not change independently of the Markdown generation")
	}
}

func TestHealthReviewLimitsDiscloseOmittedEvidence(t *testing.T) {
	s := newStore(t, false)
	s.SetAsOf(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	old := api.Revision([]byte("prior synthetic bytes"))
	first := reviewConcept(t, s, "a.md", map[string]any{
		"stale_after":     reviewTestAsOf,
		"basis_revisions": []any{basisEntry("one.md", old), basisEntry("one.md", old)},
	})
	second := reviewConcept(t, s, "b.md", map[string]any{
		"stale_after":     reviewTestAsOf,
		"basis_revisions": []any{basisEntry("a.md", first), basisEntry("two.md", old)},
	})
	reviewConcept(t, s, "c.md", map[string]any{"basis_revisions": []any{basisEntry("b.md", second)}})
	for _, name := range []string{"d.md", "e.md"} {
		reviewConcept(t, s, name, map[string]any{"basis_revisions": []any{basisEntry(strings.Repeat("x", 99)+".md", old)}})
	}
	if review := reviewStore(t, s).Review; len(review.Sources) != 3 || len(review.Sources[0].Indirect) != 2 || len(review.TemporalReview) != 2 {
		t.Fatalf("fixture did not expose direct, indirect and expiry evidence: %+v", review)
	}
	for _, tc := range []struct {
		name             string
		limit            func(*api.HealthReviewLimits)
		analysis, output bool
		check            func(*api.HealthReview) bool
	}{
		{"notes", func(l *api.HealthReviewLimits) { l.Notes = 1 }, false, true, func(r *api.HealthReview) bool {
			return len(r.Sources) == 1 && len(r.Sources[0].Indirect) == 0 && len(r.TemporalReview) == 1
		}},
		{"basis_entries", func(l *api.HealthReviewLimits) { l.BasisEntries = 1 }, false, true, func(r *api.HealthReview) bool {
			return len(r.Sources) == 1 && len(r.Sources[0].Direct[0].Evidence) == 1 && len(r.TemporalReview) == 2
		}},
		{"basis_path_bytes", func(l *api.HealthReviewLimits) { l.BasisPathBytes = 100 }, false, true, func(r *api.HealthReview) bool { return len(r.Sources) == 2 && len(r.ObservationGaps) == 2 }},
		{"traversal_edges", func(l *api.HealthReviewLimits) { l.TraversalEdges = 2 }, false, true, func(r *api.HealthReview) bool { return len(r.Sources) == 1 && len(r.Sources[0].Indirect) == 0 }},
		{"depth", func(l *api.HealthReviewLimits) { l.Depth = 2 }, false, true, func(r *api.HealthReview) bool {
			return len(r.Sources[0].Indirect) == 1 && r.Sources[0].Indirect[0].Path == "b.md"
		}},
		{"sources", func(l *api.HealthReviewLimits) { l.Sources = 1 }, false, false, func(r *api.HealthReview) bool { return len(r.Sources) == 1 && r.Sources[0].Path == "one.md" }},
		{"affected", func(l *api.HealthReviewLimits) { l.Affected = 1 }, false, false, func(r *api.HealthReview) bool {
			return len(r.Sources) == 1 && len(r.Sources[0].Direct) == 1 && len(r.Sources[0].Indirect) == 0
		}},
		{"evidence", func(l *api.HealthReviewLimits) { l.Evidence = 1 }, false, false, func(r *api.HealthReview) bool {
			return len(r.Sources) == 1 && len(r.Sources[0].Direct[0].Evidence) == 1
		}},
		{"temporal_review", func(l *api.HealthReviewLimits) { l.TemporalReview = 1 }, true, false, func(r *api.HealthReview) bool {
			return len(r.TemporalReview) == 1 && r.TemporalReview[0].Path == "a.md"
		}},
		{"observation_gaps", func(l *api.HealthReviewLimits) { l.BasisPathBytes, l.ObservationGaps = 100, 1 }, false, false, func(r *api.HealthReview) bool {
			return len(r.ObservationGaps) == 1 && r.ObservationGaps[0].Path == "d.md"
		}},
		{"json_bytes", func(l *api.HealthReviewLimits) { l.JSONBytes = 1400 }, true, false, func(r *api.HealthReview) bool {
			return len(r.Sources) == 1 && len(r.Sources[0].Direct) == 1 && len(r.Sources[0].Indirect) < 2
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := healthReviewLimits
			tc.limit(&limits)
			var review *api.HealthReview
			ctx := context.Background()
			err := s.locked(ctx, func(root *os.Root) error {
				var inventory healthInventory
				snap, err := s.snapshotWithHealthInventory(ctx, root, &inventory)
				if err != nil {
					return err
				}
				review, err = s.healthReview(ctx, snap, inventory, limits)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			want := []string{tc.name}
			if tc.name == "observation_gaps" {
				want = []string{"basis_path_bytes", tc.name}
			}
			c := review.Completion
			encoded, err := json.Marshal(review)
			if err != nil || len(encoded) > limits.JSONBytes || c.AnalysisComplete != tc.analysis || c.OutputComplete != tc.output || !reflect.DeepEqual(c.Reasons, want) || !tc.check(review) {
				t.Fatalf("unexpected limited projection (%d bytes): %s (%v)", len(encoded), encoded, err)
			}
		})
	}
}

func TestHealthReviewCompactJSONCapCountsEscapedBytes(t *testing.T) {
	s := newStore(t, false)
	s.SetAsOf(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	old := api.Revision([]byte("earlier synthetic evidence"))
	entries := make([]any, 110)
	for i := range entries {
		entries[i] = basisEntry("source<&>.md", old)
	}
	const dependents = 24
	for i := dependents - 1; i >= 0; i-- {
		name := fmt.Sprintf("notes/%02d-%s.md", i, strings.Repeat("&", 60))
		reviewConcept(t, s, name, map[string]any{"basis_revisions": entries})
	}
	review := reviewStore(t, s).Review
	raw, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	c := review.Completion
	if len(raw) > api.MaxReadBytes || !c.AnalysisComplete || c.OutputComplete || !reflect.DeepEqual(c.Reasons, []string{"json_bytes"}) || len(review.Sources) != 1 {
		t.Fatalf("compact review cap was not enforced: %d bytes, %+v", len(raw), c)
	}
	direct := review.Sources[0].Direct
	if len(direct) == 0 || len(direct) >= dependents || !strings.HasPrefix(direct[0].Path, "notes/00-") || len(direct[len(direct)-1].Evidence) != len(entries) {
		t.Fatal("cap did not preserve a sorted prefix of complete records")
	}
	if next := reviewStore(t, s).Review; !reflect.DeepEqual(next, review) {
		t.Fatal("warm review packed a different prefix")
	}
}
