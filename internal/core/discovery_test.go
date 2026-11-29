package core

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/matheus3301/kb/internal/api"
)

func TestContextDiscoveryRankingBoundsAndSourceMetadata(t *testing.T) {
	s := newStore(t, true)
	fresh := noteText("Régua térmica", "The thermal gauge uses crystal M2.\n")
	put(t, s, "scope/b.md", fresh)
	put(t, s, "scope/c.md", fresh)
	put(t, s, "scope/d.md", fresh)
	put(t, s, "scope/a.md", "---\ntype: Reference\nstale_after: 2000-01-01T00:00:00Z\n---\nRégua térmica uses crystal M1.\n")
	put(t, s, "scope/retired.md", "---\ntype: Reference\nstatus: deprecated\n---\nRégua térmica uses crystal X1.\n")
	put(t, s, "04_Archive/gauge.md", fresh)
	request := api.ContextRequest{Query: "Qual a regua térmica regua M1 M2 X1 version?", Retrieval: api.ContextLexical}
	result, err := s.Context(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	paths := func(result api.ContextResult) []string {
		var out []string
		for _, c := range result.Discovery.Candidates {
			out = append(out, c.Path)
		}
		return out
	}
	if got := paths(result); !slices.Equal(got, []string{"scope/b.md", "scope/c.md", "scope/d.md"}) ||
		result.Omitted != 1 || !result.Truncated || result.Discovery.TermLimitReached || result.Text != "" || len(result.Sources) != 0 {
		t.Fatalf("candidate-only cap, ranking, or historical defaults failed: %+v, %v", result, got)
	}
	first := result.Discovery.Candidates[0]
	if first.Revision != api.Revision([]byte(fresh)) || first.Stale || !reflect.DeepEqual(first.MatchedTerms, []string{"regua", "termica", "m2"}) {
		t.Fatalf("candidate lost source identity or normalized distinct terms: %+v", first)
	}
	request.Query = "regua termica M1 X1"
	request.Filters.IncludeDeprecated = true
	request.Filters.Prefix = "scope/"
	result, err = s.Context(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(result); !slices.Equal(got, []string{"scope/a.md", "scope/retired.md", "scope/b.md"}) ||
		!result.Discovery.Candidates[0].Stale || result.Discovery.Candidates[1].Status != "deprecated" {
		t.Fatalf("historical candidates lost their status or filtered ranking: %v, %+v", got, result.Discovery)
	}
}
