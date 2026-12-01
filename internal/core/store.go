package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/matheus3301/kb/internal/api"
	"github.com/matheus3301/kb/internal/filelock"
)

const indexStart = "<!-- kb:index:start -->"
const indexEnd = "<!-- kb:index:end -->"

var alwaysExcluded = map[string]bool{".kb": true, ".git": true, "node_modules": true, "vendor": true, ".claude": true, ".codex": true, ".agents": true, ".obsidian": true, ".venv": true, "venv": true, "__pycache__": true, ".idea": true}

// Store binds all operations to one initialized local base.
// Configure SetAsOf before sharing the store with read workers.
type Store struct {
	root            string
	config          api.Config
	mu              sync.Mutex
	asOf            time.Time
	cached          *api.Snapshot
	searchIndex     *lexicalIndex
	graphGeneration string
	graphLinks      []api.Link
}

func (s *Store) Root() string { return s.root }
func (s *Store) Config() api.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.config
	c.Content.Include = append([]string(nil), c.Content.Include...)
	c.Content.Exclude = append([]string(nil), c.Content.Exclude...)
	return c
}

// IncludesPath reports whether a clean root-relative path belongs to the
// collection's configured content scope. Integration planners use the same
// policy as the inventory before adding agent files inside a collection.
func (s *Store) IncludesPath(p string) bool {
	if validPath(p) != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.included(p)
}

func (s *Store) Engine() api.Codec { return codec{} }

// SetAsOf pins temporal diagnostics; it never supplies generated timestamps.
func (s *Store) SetAsOf(at time.Time) { s.mu.Lock(); defer s.mu.Unlock(); s.asOf = at; s.cached = nil }
func (s *Store) now() time.Time {
	if s.asOf.IsZero() {
		return time.Now()
	}
	return s.asOf
}

func validPath(p string) error {
	if p == "" || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") || !fs.ValidPath(p) || p == "." {
		return fault("INVALID_PATH", "file path must be a clean root-relative path")
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "." || strings.Contains(part, ":") {
			return fault("INVALID_PATH", "unsafe path component")
		}
	}
	return nil
}
func canonicalRoot(root string, create bool) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	// Canonicalize existing ancestors, while refusing a symlink at the requested root.
	// The selected root is intentionally caller-controlled; descendants use os.Root.
	//nolint:gosec // This establishes the explicit filesystem boundary, rather than accessing a note.
	if info, err := os.Lstat(abs); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fault("INVALID_PATH", "base root must not be a symlink")
		}
		if !info.IsDir() {
			return "", fault("INVALID_PATH", "base root must be a directory")
		}
		return filepath.EvalSymlinks(abs)
	} else if !errors.Is(err, os.ErrNotExist) || !create {
		return "", err
	}
	// Resolve the closest existing ancestor, allowing platform temp-directory
	// aliases while retaining the requested new root as a real directory.
	ancestor := filepath.Dir(abs)
	suffix := filepath.Base(abs)
	for {
		//nolint:gosec // Finds the explicit root boundary before opening confined descendants.
		_, err := os.Lstat(ancestor)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		suffix = filepath.Join(filepath.Base(ancestor), suffix)
		ancestor = filepath.Dir(ancestor)
	}
	canonical, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return "", err
	}
	r, err := os.OpenRoot(canonical)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	relative := filepath.ToSlash(suffix)
	if err := safePath(r, relative, true); err != nil {
		return "", err
	}
	if err := r.MkdirAll(relative, 0700); err != nil {
		return "", err
	}
	return filepath.Join(canonical, suffix), nil
}

// ResolveRoot selects an explicit root, KB_ROOT, then an ancestor config.
func ResolveRoot(explicit string) (string, error) {
	if explicit != "" {
		abs, err := filepath.Abs(explicit)
		return abs, err
	}
	if root := os.Getenv("KB_ROOT"); root != "" {
		return filepath.Abs(root)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for p := cwd; ; p = filepath.Dir(p) {
		if info, err := os.Lstat(filepath.Join(p, ".kb/config.toml")); err == nil && !info.IsDir() {
			return canonicalRoot(p, false)
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return "", fault("NOT_INITIALIZED", "no ancestor knowledge-base config found")
}
func defaults() api.Config {
	var c api.Config
	c.Version = 1
	c.Content.Include = []string{"**"}
	c.Content.Exclude = []string{}
	c.PARA.Inbox = "00_Inbox"
	c.PARA.Projects = "01_Projects"
	c.PARA.Areas = "02_Areas"
	c.PARA.Resources = "03_Resources"
	c.PARA.Archive = "04_Archive"
	c.Write.Enabled = true
	c.Write.MaintainIndexes = true
	c.Write.MaintainLog = true
	c.Search.AccentFolding = true
	return c
}

// Open validates config and operational paths without changing notes.
func Open(root string) (*Store, error) {
	abs, err := canonicalRoot(root, false)
	if err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	if err := safePath(r, ".kb/config.toml", false); err != nil {
		return nil, err
	}
	raw, err := readLimited(r, ".kb/config.toml", api.MaxNoteBytes)
	if err != nil {
		return nil, err
	}
	c := defaults()
	if err := toml.Unmarshal(raw, &c); err != nil {
		return nil, fault("INVALID_CONFIG", "config is not valid TOML")
	}
	if err := validateConfig(c); err != nil {
		return nil, err
	}
	return &Store{root: abs, config: c}, nil
}
func validateConfig(c api.Config) error {
	if c.Version != 1 {
		return fault("INVALID_CONFIG", "unsupported config version")
	}
	for _, pattern := range append(append([]string(nil), c.Content.Include...), c.Content.Exclude...) {
		if pattern == "" || strings.HasPrefix(pattern, "/") || strings.Contains(pattern, "\\") {
			return fault("INVALID_CONFIG", "scope patterns must be root-relative")
		}
		for _, part := range strings.Split(pattern, "/") {
			if part == ".." {
				return fault("INVALID_CONFIG", "scope pattern traversal")
			}
		}
		if _, err := path.Match(pattern, ""); err != nil {
			return fault("INVALID_CONFIG", "invalid scope pattern")
		}
	}
	seen := map[string]bool{}
	for _, folder := range []string{c.PARA.Inbox, c.PARA.Projects, c.PARA.Areas, c.PARA.Resources, c.PARA.Archive} {
		if err := validPath(folder); err != nil {
			return fault("INVALID_CONFIG", "PARA folder must be relative")
		}
		fold := caseKey(folder)
		if seen[fold] {
			return fault("INVALID_CONFIG", "PARA folders collide")
		}
		seen[fold] = true
	}
	return nil
}

// Init creates only missing local files, and is idempotent.
func Init(ctx context.Context, root string, para bool) (*Store, error) {
	if root == "" {
		root = os.Getenv("KB_ROOT")
		if root == "" {
			var err error
			root, err = os.Getwd()
			if err != nil {
				return nil, err
			}
		}
	}
	abs, err := canonicalRoot(root, true)
	if err != nil {
		return nil, err
	}
	lock, err := filelock.Acquire(ctx, abs, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Close() }()
	r, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	if _, err := r.Lstat(".kb/state/pending.json"); err == nil {
		return nil, fault("RECOVERY_REQUIRED", "pending transaction requires recovery")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	c := defaults()
	raw, err := toml.Marshal(c)
	if err != nil {
		return nil, err
	}
	if err := createMissing(r, ".kb/config.toml", raw); err != nil {
		return nil, err
	}
	initialized, err := Open(abs)
	if err != nil {
		return nil, err
	}
	c = initialized.Config()
	folders := []string{""}
	if para {
		folders = append(folders, c.PARA.Inbox, c.PARA.Projects, c.PARA.Areas, c.PARA.Resources, c.PARA.Archive)
	}
	for _, folder := range folders {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if folder != "" {
			if err := safePath(r, folder, true); err != nil {
				return nil, err
			}
			if err := r.MkdirAll(folder, 0700); err != nil {
				return nil, err
			}
		}
		name := path.Join(folder, "index.md")
		heading := "Knowledge index"
		if folder != "" {
			heading = folder
		}
		text := "# " + heading + "\n\n" + indexStart + "\n" + indexEnd + "\n"
		if folder == "" {
			text = "---\nokf_version: \"0.2\"\n---\n" + text
		}
		if err := createMissing(r, name, []byte(text)); err != nil {
			return nil, err
		}
	}
	if err := createMissing(r, "log.md", []byte("# Knowledge update log\n")); err != nil {
		return nil, err
	}
	return Open(abs)
}
func createMissing(r *os.Root, p string, raw []byte) error {
	if err := safePath(r, p, true); err != nil {
		return err
	}
	f, err := r.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, writeErr := f.Write(raw)
	return errorsJoin(writeErr, f.Close())
}
func caseKey(p string) string { return fold(p, false) }
func safePath(r *os.Root, p string, missing bool) error {
	if err := validPath(p); err != nil {
		return err
	}
	parts := strings.Split(p, "/")
	parent := "."
	for i, part := range parts {
		entries, err := fs.ReadDir(r.FS(), parent)
		if err != nil {
			if missing && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		for _, entry := range entries {
			if entry.Name() != part && caseKey(entry.Name()) == caseKey(part) {
				return fault("PATH_COLLISION", "case-folded path collision")
			}
		}
		name := strings.Join(parts[:i+1], "/")
		info, err := r.Lstat(name)
		if err != nil {
			if missing && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fault("INVALID_PATH", "symlinks are not allowed")
		}
		if i < len(parts)-1 && !info.IsDir() {
			return fault("INVALID_PATH", "path component is not a directory")
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() && !info.IsDir() {
			return fault("INVALID_PATH", "special files are not allowed")
		}
		parent = name
	}
	return nil
}
func readLimited(r *os.Root, p string, limit int) ([]byte, error) {
	f, err := r.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return nil, statErr
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fault("INVALID_PATH", "file must be regular")
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	err = errorsJoin(readErr, f.Close())
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, fault("LIMIT_EXCEEDED", "file exceeds size ceiling")
	}
	return raw, nil
}

// readInventory reuses a bounded scan buffer so freshness checks do not retain
// another complete corpus. Complete bytes are kept even for invalid notes.
func readInventory(r *os.Root, p, displayPath string, scratch []byte) ([]byte, error) {
	f, err := r.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return nil, statErr
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fault("INVALID_PATH", "inventory file must be regular")
	}
	if info.Size() > api.MaxPlanBytes {
		_ = f.Close()
		return nil, &api.DomainError{Code: "LIMIT_EXCEEDED", Message: "scoped file exceeds safe inventory ceiling", Details: map[string]any{"path": displayPath}}
	}
	if info.Size() > int64(len(scratch)-1) {
		scratch = make([]byte, int(info.Size())+1)
	}
	n, readErr := io.ReadFull(f, scratch[:int(info.Size())+1])
	closeErr := f.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if n > int(info.Size()) {
		return nil, fault("CONFLICT", "file grew during inventory; retry the read")
	}
	return scratch[:n], nil
}

func globMatch(pattern, p string) bool {
	if pattern == "**" {
		return true
	}
	parts, values := strings.Split(pattern, "/"), strings.Split(p, "/")
	var match func(int, int) bool
	match = func(i, j int) bool {
		if i == len(parts) {
			return j == len(values)
		}
		if parts[i] == "**" {
			if match(i+1, j) {
				return true
			}
			return j < len(values) && match(i, j+1)
		}
		if j == len(values) {
			return false
		}
		ok, _ := path.Match(parts[i], values[j])
		return ok && match(i+1, j+1)
	}
	return match(0, 0)
}
func (s *Store) included(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if alwaysExcluded[part] {
			return false
		}
	}
	for _, pattern := range s.config.Content.Exclude {
		if globMatch(pattern, p) {
			return false
		}
	}
	if p == "index.md" || p == "log.md" {
		return true
	}
	for _, pattern := range s.config.Content.Include {
		if globMatch(pattern, p) {
			return true
		}
	}
	return false
}
func (s *Store) locked(ctx context.Context, fn func(*os.Root) error) error {
	lock, err := filelock.Acquire(ctx, s.root, false)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	r, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if err := safePath(r, ".kb/state/pending.json", true); err != nil {
		return err
	}
	if _, err := r.Lstat(".kb/state/pending.json"); err == nil {
		return fault("RECOVERY_REQUIRED", "pending transaction requires recovery")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return fn(r)
}
func (s *Store) Snapshot(ctx context.Context) (api.Snapshot, error) {
	snap, err := s.readSnapshot(ctx)
	if err != nil {
		return api.Snapshot{}, err
	}
	return cloneSnapshot(s.withLinks(snap)), nil
}
func (s *Store) readSnapshot(ctx context.Context) (api.Snapshot, error) {
	var out api.Snapshot
	err := s.locked(ctx, func(r *os.Root) error { var err error; out, err = s.snapshot(ctx, r); return err })
	return out, err
}

// SnapshotUnlocked is reserved for callers holding the exclusive writer lock.
func (s *Store) SnapshotUnlocked(ctx context.Context) (api.Snapshot, error) {
	r, err := os.OpenRoot(s.root)
	if err != nil {
		return api.Snapshot{}, err
	}
	defer func() { _ = r.Close() }()
	snap, err := s.snapshot(ctx, r)
	if err != nil {
		return api.Snapshot{}, err
	}
	return cloneSnapshot(s.withLinks(snap)), nil
}
func (s *Store) snapshot(ctx context.Context, r *os.Root) (api.Snapshot, error) {
	return s.snapshotWithHealthInventory(ctx, r, nil)
}

func (s *Store) snapshotWithHealthInventory(ctx context.Context, r *os.Root, inventory *healthInventory) (api.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	files := map[string][]byte{}
	var ds []api.Diagnostic
	seen := map[string]string{}
	unchanged := s.cached != nil
	type readJob struct {
		dir        *os.Root
		path, name string
		order      int
	}
	jobs := make(chan readJob, 8)
	var pending, workers sync.WaitGroup
	var results sync.Mutex
	var readErr error
	readErrorOrder := -1
	nextReadOrder := 0
	for range min(8, runtime.GOMAXPROCS(0)) {
		workers.Go(func() {
			scratch := make([]byte, (64<<10)+1)
			for job := range jobs {
				raw, err := readInventory(job.dir, job.name, job.path, scratch)
				old, exists := []byte(nil), false
				if s.cached != nil {
					old, exists = s.cached.Files[job.path]
				}
				same := exists && bytes.Equal(raw, old)
				if same {
					raw = old
				} else {
					raw = bytesClone(raw)
				}
				results.Lock()
				if err != nil {
					if readErrorOrder < 0 || job.order < readErrorOrder {
						readErr = err
						readErrorOrder = job.order
					}
				} else {
					files[job.path] = raw
					if !same {
						unchanged = false
					}
				}
				results.Unlock()
				pending.Done()
			}
		})
	}
	err := walkInventory(ctx, r, func(dir *os.Root, p string, entry fs.DirEntry) error {
		if !s.included(p) && entry.IsDir() {
			for _, part := range strings.Split(p, "/") {
				if alwaysExcluded[part] {
					inventory.skip(p, true)
					return fs.SkipDir
				}
			}
			for _, pattern := range s.config.Content.Exclude {
				if globMatch(pattern, p) || globMatch(pattern, p+"/") {
					inventory.skip(p, true)
					return fs.SkipDir
				}
			}
		}
		if entry.Type()&os.ModeSymlink != 0 {
			inventory.skip(p, false)
			if s.included(p) {
				ds = append(ds, diagnostic(p, "INVALID_PATH", "symlink excluded from scope", "conformance_errors"))
			}
			return nil
		}
		key := caseKey(p)
		old := seen[key]
		collision := old != "" && old != p
		if collision {
			ds = append(ds, diagnostic(p, "PATH_COLLISION", "case-folded path collision", "conformance_errors"))
		}
		seen[key] = p
		if inventory != nil {
			inventory.observe(key, entry.IsDir(), collision)
		}
		if entry.IsDir() || !strings.HasSuffix(p, ".md") || !s.included(p) {
			return nil
		}
		if !entry.Type().IsRegular() {
			ds = append(ds, diagnostic(p, "INVALID_PATH", "special file excluded", "conformance_errors"))
			return nil
		}
		pending.Add(1)
		jobs <- readJob{dir: dir, path: p, name: entry.Name(), order: nextReadOrder}
		nextReadOrder++
		return nil
	}, pending.Wait)
	close(jobs)
	workers.Wait()
	if readErr != nil {
		return api.Snapshot{}, readErr
	}
	if err != nil {
		return api.Snapshot{}, err
	}
	now := s.now
	if inventory != nil {
		inventory.seen = seen
		inventory.asOf = now()
		now = func() time.Time { return inventory.asOf }
	}
	if unchanged && len(files) == len(s.cached.Files) && reflectDiagnostics(ds, s.cached.Diagnostics) {
		return s.refreshStale(*s.cached, now), nil
	}
	generation := api.Generation(files)
	out := api.Snapshot{Generation: generation, Files: files, Diagnostics: ds, Notes: make([]api.Note, 0, len(files)), Links: []api.Link{}}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var previous map[string]api.Note
	if s.cached != nil {
		previous = make(map[string]api.Note, len(s.cached.Notes))
		for _, note := range s.cached.Notes {
			previous[note.Path] = note
		}
	}
	for _, p := range paths {
		note, reused := previous[p]
		var nds []api.Diagnostic
		if !reused || !bytes.Equal(note.Raw, files[p]) {
			note, nds = (codec{}).Parse(p, files[p])
		}
		out.Diagnostics = append(out.Diagnostics, nds...)
		if !hasErrors(nds) && !reserved(p) {
			note.PARA = s.category(p)
			if stamp, ok := note.Metadata["stale_after"].(string); ok {
				at, err := time.Parse(time.RFC3339Nano, stamp)
				note.Stale = err == nil && !now().Before(at)
			}
			out.Notes = append(out.Notes, note)
		}
	}
	for i := range out.Notes {
		out.Notes[i].BasisOutdated = basisChanged(out.Notes[i], files)
	}
	out.Degraded = hasErrors(out.Diagnostics)
	s.cached = &out
	return out, nil
}
func reflectDiagnostics(scan, all []api.Diagnostic) bool {
	var only []api.Diagnostic
	for _, d := range all {
		if d.Code == "INVALID_PATH" || d.Code == "PATH_COLLISION" || d.Code == "LIMIT_EXCEEDED" {
			only = append(only, d)
		}
	}
	return slices.Equal(scan, only)
}

// Relationships are derived only when requested. Plain search/read/OKF checks
// need neither Markdown graph parsing nor a second copy of graph allocations.
func (s *Store) withLinks(snap api.Snapshot) api.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.graphGeneration != snap.Generation {
		s.graphLinks = buildLinks(snap.Files, snap.Notes)
		s.graphGeneration = snap.Generation
	}
	snap.Links = s.graphLinks
	return snap
}
func cloneSnapshot(in api.Snapshot) api.Snapshot {
	out := in
	out.Files = make(map[string][]byte, len(in.Files))
	for p, b := range in.Files {
		out.Files[p] = bytesClone(b)
	}
	out.Notes = append([]api.Note(nil), in.Notes...)
	for i := range out.Notes {
		out.Notes[i].Raw = out.Files[out.Notes[i].Path]
		out.Notes[i].Tags = append([]string(nil), out.Notes[i].Tags...)
		out.Notes[i].Metadata = cloneMap(out.Notes[i].Metadata)
	}
	out.Diagnostics = append([]api.Diagnostic(nil), in.Diagnostics...)
	out.Links = append([]api.Link(nil), in.Links...)
	return out
}
func bytesClone(b []byte) []byte { return append([]byte(nil), b...) }
func cloneMap(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = cloneValue(v)
	}
	return out
}
func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneMap(x)
	case []any:
		a := make([]any, len(x))
		for i, v := range x {
			a[i] = cloneValue(v)
		}
		return a
	default:
		return v
	}
}
func (s *Store) category(p string) string {
	for _, v := range []struct{ folder, name string }{{s.config.PARA.Inbox, "inbox"}, {s.config.PARA.Projects, "projects"}, {s.config.PARA.Areas, "areas"}, {s.config.PARA.Resources, "resources"}, {s.config.PARA.Archive, "archive"}} {
		if p == v.folder || strings.HasPrefix(p, v.folder+"/") {
			return v.name
		}
	}
	return ""
}

// InventoryStatus describes the scoped Markdown snapshot without cache metadata.
type InventoryStatus struct {
	Generation string
	Invalid    int
	Degraded   bool
}

func inventoryStatusOf(snap api.Snapshot) InventoryStatus {
	invalid := map[string]bool{}
	for _, d := range snap.Diagnostics {
		if d.Layer == "conformance_errors" || d.Layer == "policy_findings" {
			invalid[d.Path] = true
		}
	}
	return InventoryStatus{Generation: snap.Generation, Invalid: len(invalid), Degraded: snap.Degraded}
}

// InventoryStatus inspects current scoped Markdown without reading the cache
// marker or building a relationship graph.
func (s *Store) InventoryStatus(ctx context.Context) (InventoryStatus, error) {
	snap, err := s.readSnapshot(ctx)
	if err != nil {
		return InventoryStatus{}, err
	}
	return inventoryStatusOf(snap), nil
}

func statusOf(root string, snap api.Snapshot) api.Status {
	inventory := inventoryStatusOf(snap)
	excluded := []string{"operational directories", "dependency directories", "agent directories", "out-of-scope files", "non-Markdown source artifacts"}
	return api.Status{Root: root, Generation: inventory.Generation, Notes: len(snap.Notes), Invalid: inventory.Invalid, Degraded: inventory.Degraded, IndexStale: true, Diagnostics: append([]api.Diagnostic(nil), snap.Diagnostics...), Excluded: excluded}
}
func (s *Store) Status(ctx context.Context) (api.Status, error) {
	var out api.Status
	err := s.locked(ctx, func(r *os.Root) error {
		snap, err := s.snapshot(ctx, r)
		if err != nil {
			return err
		}
		out = statusOf(s.root, snap)
		if err := safePath(r, ".kb/cache/generation", true); err != nil {
			return err
		}
		raw, err := readLimited(r, ".kb/cache/generation", 1024)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		out.IndexStale = string(raw) != snap.Generation
		return nil
	})
	return out, err
}

// IndexStale compares the disposable marker to an already examined snapshot.
// Response metadata must not rescan the entire collection after an operation.
func (s *Store) IndexStale(ctx context.Context, generation string) (bool, error) {
	stale := true
	err := s.locked(ctx, func(r *os.Root) error {
		if err := safePath(r, ".kb/cache/generation", true); err != nil {
			return err
		}
		raw, err := readLimited(r, ".kb/cache/generation", 1024)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		stale = string(raw) != generation
		return nil
	})
	return stale, err
}

var _ api.Provider = (*Store)(nil)

func (s *Store) refreshStale(snap api.Snapshot, now func() time.Time) api.Snapshot {
	var notes []api.Note
	for i, note := range snap.Notes {
		stamp, ok := note.Metadata["stale_after"].(string)
		if !ok {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, stamp)
		stale := err == nil && !now().Before(at)
		if stale != note.Stale {
			if notes == nil {
				notes = append([]api.Note(nil), snap.Notes...)
			}
			notes[i].Stale = stale
		}
	}
	if notes != nil {
		snap.Notes = notes
		s.cached = &snap
	}
	return snap
}
