package main

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/matheus3301/kb/internal/api"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func reviewWrite(t *testing.T, root, name, text string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return api.Revision([]byte(text))
}

func reviewBasis(path, revision string) map[string]string {
	return map[string]string{"path": path, "revision": revision}
}

func reviewNote(metadata map[string]any, body string) string {
	metadata["type"] = "Synthesis"
	encoded, err := json.Marshal(metadata)
	if err != nil {
		panic(err)
	}
	return "---\n" + string(encoded) + "\n---\n" + body
}

func authoritativeReviewImage(t *testing.T, root string) map[string]string {
	t.Helper()
	fixture, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fixture.Close() }()
	image := make(map[string]string)
	err = fs.WalkDir(fixture.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if rel == ".kb/cache" {
			return fs.SkipDir
		}
		if rel == ".kb/state/lock" || entry.IsDir() {
			return nil
		}
		raw, err := fixture.ReadFile(rel)
		if err != nil {
			return err
		}
		image[rel] = api.Revision(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return image
}

func decodeReviewReport(t *testing.T, data any) api.ValidationReport {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var report api.ValidationReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestHealthReviewCLIAndStdioMCPParityAndPurity(t *testing.T) {
	root := realFixture(t) // Includes managed files and durable write receipts.
	const asOf = "2030-01-01T00:00:00Z"
	cli := func(action string, args ...string) []string {
		return append([]string{"--root", root, "--as-of", asOf, action, "--json"}, args...)
	}
	const source = "---\ntype: Reference\n---\n# Evidence\nSynthetic claim.\n"
	first := reviewWrite(t, root, "source.md", source)
	a := reviewWrite(t, root, "a.md", reviewNote(map[string]any{
		"stale_after": asOf, "sources": []any{map[string]string{"resource": "/source.md"}},
		"basis_revisions": []any{reviewBasis("source.md", first), reviewBasis("source.md", first)},
	}, "[Evidence](source.md#evidence)\n"))
	b := reviewWrite(t, root, "b.md", reviewNote(map[string]any{
		"basis_revisions": []any{reviewBasis("source.md", first)},
	}, "Another synthetic synthesis.\n"))
	join := func(b string) string {
		return reviewWrite(t, root, "join.md", reviewNote(map[string]any{
			"basis_revisions": []any{reviewBasis("a.md", a), reviewBasis("b.md", b)},
		}, "Convergent synthesis.\n"))
	}
	join(b)
	reviewWrite(t, root, "link-only.md", "---\ntype: Reference\n---\n[Related](a.md)\n")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := helperCommand(t, "--root", root, "--as-of", asOf, "mcp", "--read-only")
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "health-review-test", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cs.Close(); err != nil {
			t.Error(err)
		}
	}()

	check := func(expectedCode int, strict bool) api.ValidationReport {
		t.Helper()
		before := authoritativeReviewImage(t, root)
		flags := []string{"--profile", "health"}
		req := `{"profile":"health","review":true}`
		if strict {
			flags = append(flags, "--strict")
			req = `{"profile":"health","review":true,"strict":true}`
		}
		code, projected := invoke(t, cli("validate", append(flags, "--review")...), "")
		baseCode, baseline := invoke(t, cli("validate", flags...), "")
		remote := protocolCall(t, cs, "validate", req)
		if code != expectedCode || baseCode != code || !reflect.DeepEqual(projected, remote) {
			t.Fatalf("expected parity and exit %d (CLI %d, baseline %d)\nCLI: %#v\nMCP: %#v", expectedCode, code, baseCode, projected, remote)
		}
		data := projected["data"].(map[string]any)
		report := decodeReviewReport(t, data)
		if report.Review == nil || report.Review.SchemaVersion != "kb.health-review.v1" || report.Review.Snapshot.AsOf != asOf || report.Review.Snapshot.Generation != report.Generation {
			t.Fatalf("invalid projection identity: %+v", report.Review)
		}
		delete(data, "review")
		if !reflect.DeepEqual(projected, baseline) {
			t.Fatal("review changed the default validation report")
		}
		if !reflect.DeepEqual(before, authoritativeReviewImage(t, root)) {
			t.Fatal("validation changed authoritative files")
		}
		return report
	}
	baseline := check(0, false)
	if len(baseline.Review.Sources) != 0 || !reflect.DeepEqual(baseline.Review.TemporalReview, []api.HealthReviewExpiry{{Path: "a.md", Revision: a, StaleAfter: asOf}}) {
		t.Fatalf("an expiry-only result invented or lost evidence: %+v", baseline.Review)
	}
	commentChange := reviewWrite(t, root, "source.md", strings.Replace(source, "type: Reference", "# Synthetic comment\ntype: Reference", 1))
	changed := check(0, false)
	if len(changed.Review.Sources) != 1 {
		t.Fatal(changed.Review.Sources)
	}
	group := changed.Review.Sources[0]
	if group.Path != "source.md" || group.State != "observed" || group.ObservedRevision != commentChange || len(group.Direct) != 2 || len(group.Indirect) != 1 {
		t.Fatalf("comment-only change lost the diamond: %+v", group)
	}
	if group.Direct[0].Path != "a.md" || group.Direct[0].Revision != a || group.Direct[1].Path != "b.md" || group.Direct[1].Revision != b {
		t.Fatal(group.Direct)
	}
	if !reflect.DeepEqual(group.Direct[0].Evidence, []api.HealthReviewEvidence{
		{Reason: "revision_mismatch", Field: "/basis_revisions/0", ExpectedRevision: first},
		{Reason: "revision_mismatch", Field: "/basis_revisions/1", ExpectedRevision: first},
	}) {
		t.Fatal(group.Direct[0])
	}
	indirect := group.Indirect[0]
	if indirect.Path != "join.md" || indirect.Depth != 2 || !reflect.DeepEqual(indirect.Evidence, []api.HealthReviewEvidence{
		{Reason: "indirect_basis_review", Field: "/basis_revisions/0", ExpectedRevision: a, ViaPath: "a.md", ViaRevision: a},
		{Reason: "indirect_basis_review", Field: "/basis_revisions/1", ExpectedRevision: b, ViaPath: "b.md", ViaRevision: b},
	}) {
		t.Fatal(indirect)
	}
	basisPaths := []string{}
	for _, d := range changed.Diagnostics {
		if d.Rule == "BASIS_CHANGED" {
			basisPaths = append(basisPaths, d.Path)
		}
	}
	if !reflect.DeepEqual(basisPaths, []string{"a.md", "b.md"}) {
		t.Fatal("legacy basis diagnostics became transitive", basisPaths)
	}
	if report := check(1, true); !report.Strict || !report.Conformant || report.Clean {
		t.Fatal("review changed strict warning behavior", report)
	}

	// Read revisions, author an independent change and preview it. A later source
	// edit invalidates the reviewed basis even though the target's bytes are unchanged.
	readRevision := func(path string) string {
		t.Helper()
		code, result := invoke(t, cli("read", path), "")
		if code != 0 {
			t.Fatal(code, result)
		}
		return result["data"].(map[string]any)["note"].(map[string]any)["revision"].(string)
	}
	plan, err := json.Marshal(api.Plan{
		Actor: "process:synthetic-review", Summary: "Clarify the synthetic evidence", IdempotencyKey: "review-preview",
		Operations: []api.Operation{{Kind: "patch", Path: "a.md", ExpectedRevision: readRevision("a.md"),
			BodyEdits:     []api.TextEdit{{OldText: "[Evidence]", NewText: "[Reviewed evidence]"}},
			MetadataPatch: map[string]any{"basis_revisions": []any{reviewBasis("source.md", readRevision("source.md"))}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	before := authoritativeReviewImage(t, root)
	code, preview := invoke(t, cli("apply", "--input", "-", "--dry-run"), string(plan))
	if code != 0 || !reflect.DeepEqual(before, authoritativeReviewImage(t, root)) {
		t.Fatal("preview failed or published changes", code, preview)
	}
	edited := false
	for _, entry := range preview["data"].(map[string]any)["changes"].([]any) {
		change := entry.(map[string]any)
		if change["path"] == "a.md" {
			edited = strings.Contains(change["diff"].(string), "[Reviewed evidence]")
		}
	}
	if !edited {
		t.Fatal("preview omitted the authored evidence edit", preview)
	}

	// Introduce a cycle and a distinct expected source revision on the second edge.
	prior := api.Revision([]byte("Another version of synthetic evidence"))
	b = reviewWrite(t, root, "b.md", reviewNote(map[string]any{"basis_revisions": []any{reviewBasis("source.md", prior)}}, "Another synthetic synthesis.\n"))
	joinRevision := join(b)
	cycled := reviewWrite(t, root, "source.md", reviewNote(map[string]any{"basis_revisions": []any{reviewBasis("join.md", joinRevision)}}, "# Evidence\nSynthetic claim.\n"))
	before = authoritativeReviewImage(t, root)
	code, conflict := invoke(t, cli("apply", "--input", "-", "--dry-run"), string(plan))
	if code != 4 || conflict["error"].(map[string]any)["code"] != "REVISION_CONFLICT" || !reflect.DeepEqual(before, authoritativeReviewImage(t, root)) {
		t.Fatal("conflicting preview published changes or missed the stale source", code, conflict)
	}
	review := check(0, false).Review
	if !review.Completion.AnalysisComplete || len(review.Sources) != 1 || len(review.Sources[0].Indirect) != 1 || review.Sources[0].Indirect[0].Path != "join.md" || review.Sources[0].ObservedRevision != cycled || review.Sources[0].Direct[1].Evidence[0].ExpectedRevision != prior {
		t.Fatal("cycle or distinct expected hashes mishandled", review)
	}

	if err := os.Rename(filepath.Join(root, "source.md"), filepath.Join(root, "replacement.md")); err != nil {
		t.Fatal(err)
	}
	missing := check(0, false).Review.Sources
	if len(missing) != 1 || missing[0].Path != "source.md" || missing[0].State != "missing" || missing[0].ObservedRevision != "" || missing[0].Direct[0].Evidence[0].Reason != "absent_from_inventory" {
		t.Fatal("external rename was presented as a byte change or new identity", missing)
	}
	invalidRevision := reviewWrite(t, root, "source.md", "Synthetic invalid Markdown.\n")
	invalid := check(1, false).Review.Sources
	if len(invalid) != 1 || invalid[0].State != "invalid" || invalid[0].ObservedRevision != invalidRevision || invalid[0].Direct[0].Evidence[0].Reason != "source_invalid" {
		t.Fatal("invalid source conflated with a revision mismatch", invalid)
	}

	for _, tc := range []struct {
		flags []string
		req   string
	}{
		{[]string{"--profile", "okf", "--review"}, `{"profile":"okf","review":true}`},
		{[]string{"--review"}, `{"review":true}`},
		{[]string{"--input", "-"}, `{"profile":"health","review":null}`},
	} {
		code, local := invoke(t, cli("validate", tc.flags...), tc.req)
		remote := protocolCall(t, cs, "validate", tc.req)
		if code != 2 || local["error"].(map[string]any)["code"] != "INVALID_INPUT" || !reflect.DeepEqual(local, remote) {
			t.Fatal("invalid review request accepted or adapters disagreed", code, local, remote)
		}
	}
}
