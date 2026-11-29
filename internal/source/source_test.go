package source

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/estate"
	"github.com/Einlanzerous/codedrip/internal/store"
)

var (
	ctx   = context.Background()
	time0 time.Time
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func put(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const mainV1 = "package main\n\nfunc main() {\n\tserve()\n}\n"

// fixture builds a repo with two commits, the second co-authored by Claude.
func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	put(t, dir, "main.go", mainV1)
	put(t, dir, "main_test.go", "package main\n")
	put(t, dir, "docs/a.md", "# Doc\n\nThe port is 4022.\n")
	put(t, dir, "deploy/app.yml", "port: 4022\n")
	put(t, dir, ".env", "TOKEN=abc\n")
	put(t, dir, "sub/.env.local", "TOKEN=abc\n")
	put(t, dir, "server.pem", "-----BEGIN-----\n")
	put(t, dir, "tls.key", "k\n")
	put(t, dir, "creds/token.txt", "t\n")
	put(t, dir, "deploy/secrets/x.yml", "s: 1\n")
	put(t, dir, "bin.dat", "ab\x00cd")
	put(t, dir, "big.txt", strings.Repeat("x", 200*1024+1))
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "first")
	put(t, dir, "main.go", mainV1+"// second\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "second\n\nCo-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>")
	return dir
}

func paths(fs []FileEntry) []string {
	out := make([]string, len(fs))
	for i, f := range fs {
		out[i] = f.Path
	}
	sort.Strings(out)
	return out
}

func TestResolveAndListFiles(t *testing.T) {
	dir := fixture(t)
	tests := []struct {
		name    string
		include []string
		exclude []string
		want    []string
	}{
		{"everything minus secrets, binary and big", nil, nil,
			[]string{"deploy/app.yml", "docs/a.md", "main.go", "main_test.go"}},
		{"include with doublestar", []string{"**/*.go", "docs/**/*.md"}, nil,
			[]string{"docs/a.md", "main.go", "main_test.go"}},
		{"exclude wins", []string{"**/*.go"}, []string{"**/*_test.go"}, []string{"main.go"}},
		{"include cannot reach secrets", []string{"**"}, nil,
			[]string{"deploy/app.yml", "docs/a.md", "main.go", "main_test.go"}},
		{"explicit secret include still refused", []string{".env", "*.pem", "creds/**", "**/secrets/**", "*.dat", "big.txt"}, nil, []string{}},
		{"single file", []string{"deploy/app.yml"}, nil, []string{"deploy/app.yml"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRepo(domain.SourceSpec{ID: "x", Path: dir, Include: tc.include, Exclude: tc.exclude}, t.TempDir())
			sha, err := r.Resolve(ctx, "HEAD")
			if err != nil || len(sha) != 40 {
				t.Fatalf("resolve = %q, %v", sha, err)
			}
			files, err := r.ListFiles(ctx, sha)
			if err != nil {
				t.Fatal(err)
			}
			if got := paths(files); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("files = %v, want %v", got, tc.want)
			}
		})
	}
	r := NewRepo(domain.SourceSpec{ID: "x", Path: dir}, t.TempDir())
	if _, err := r.Resolve(ctx, "no-such-branch"); err == nil {
		t.Error("an unknown pin should fail")
	}
	if _, err := r.Resolve(ctx, "--output=/tmp/x"); err == nil {
		t.Error("an option-shaped pin must not be accepted")
	}
	if sha, err := r.Resolve(ctx, "main"); err != nil || len(sha) != 40 {
		t.Errorf("branch pin = %q, %v", sha, err)
	}
}

func TestListFilesCarriesBlobAndSize(t *testing.T) {
	dir := fixture(t)
	r := NewRepo(domain.SourceSpec{ID: "x", Path: dir, Include: []string{"docs/a.md"}}, t.TempDir())
	sha, _ := r.Resolve(ctx, "HEAD")
	files, _ := r.ListFiles(ctx, sha)
	if len(files) != 1 || files[0].Size != int64(len("# Doc\n\nThe port is 4022.\n")) {
		t.Fatalf("files = %+v", files)
	}
	if want := git(t, dir, "rev-parse", "HEAD:docs/a.md"); files[0].BlobSHA != want {
		t.Errorf("blob = %q, want %q", files[0].BlobSHA, want)
	}
}

func TestReadsAreAtTheSHANotTheWorkingTree(t *testing.T) {
	dir := fixture(t)
	r := NewRepo(domain.SourceSpec{ID: "x", Path: dir}, t.TempDir())
	old, _ := r.Resolve(ctx, "HEAD")

	// A new commit and an uncommitted edit: neither may show up at the old SHA.
	put(t, dir, "main.go", "package main\n\n// third\n")
	git(t, dir, "commit", "-q", "-am", "third")
	put(t, dir, "main.go", "UNCOMMITTED")

	got, err := r.ReadFile(ctx, old, "main.go")
	if err != nil || string(got) != mainV1+"// second\n" {
		t.Fatalf("old read = %q, %v", got, err)
	}
	cur, _ := r.Resolve(ctx, "HEAD")
	if cur == old {
		t.Fatal("HEAD should have moved")
	}
	if got, _ := r.ReadFile(ctx, cur, "main.go"); string(got) != "package main\n\n// third\n" {
		t.Errorf("new read = %q (the working tree must not leak in)", got)
	}
	if _, err := r.ReadFile(ctx, old, "nope.go"); err == nil {
		t.Error("a missing file should error")
	}
}

func TestCommitStats(t *testing.T) {
	dir := fixture(t)
	r := NewRepo(domain.SourceSpec{ID: "x", Path: dir}, t.TempDir())
	sha, _ := r.Resolve(ctx, "HEAD")
	st, err := r.CommitStats(ctx, sha)
	if err != nil {
		t.Fatal(err)
	}
	if st.TotalCommits != 2 || st.AICommits != 1 {
		t.Errorf("totals = %d/%d, want 1 AI of 2", st.AICommits, st.TotalCommits)
	}
	if got := st.Files["main.go"]; got.Commits != 2 || got.AICommits != 1 || got.LastCommitAt.IsZero() {
		t.Errorf("main.go = %+v", got)
	}
	if got := st.Files["docs/a.md"]; got.Commits != 1 || got.AICommits != 0 {
		t.Errorf("docs/a.md = %+v", got)
	}
}

func TestAITrailer(t *testing.T) {
	for msg, want := range map[string]bool{
		"x\n\nCo-Authored-By: Claude Opus 4 <noreply@anthropic.com>": true,
		"x\n\nco-authored-by: someone <NOREPLY@ANTHROPIC.COM>":       true,
		"x\n\nCo-authored-by: CLAUDE Code <c@example.com>":           true,
		"x\n\nCo-Authored-By: Alice <alice@example.com>":             false,
		"mentions Claude and noreply@anthropic.com but no trailer":   false,
		"x\n\nSigned-off-by: Claude <c@example.com>":                 false,
	} {
		if got := aiTrailer.MatchString(msg); got != want {
			t.Errorf("%q = %v, want %v", msg, got, want)
		}
	}
}

func TestGrep(t *testing.T) {
	dir := fixture(t)
	r := NewRepo(domain.SourceSpec{ID: "x", Path: dir}, t.TempDir())
	sha, _ := r.Resolve(ctx, "HEAD")
	all := []string{"docs/a.md", "deploy/app.yml", "main.go"}

	hits, err := r.Grep(ctx, sha, []string{"PORT"}, all, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []Hit{{"deploy/app.yml", 1, "port: 4022"}, {"docs/a.md", 3, "The port is 4022."}}
	if !reflect.DeepEqual(hits, want) {
		t.Errorf("hits = %+v, want %+v", hits, want)
	}
	// Restricted to the listed files: the same match in an unlisted file is dropped.
	if hits, _ = r.Grep(ctx, sha, []string{"port"}, []string{"docs/a.md"}, 10); len(hits) != 1 {
		t.Errorf("restricted hits = %+v", hits)
	}
	if hits, _ = r.Grep(ctx, sha, []string{"port"}, all, 1); len(hits) != 1 {
		t.Errorf("limit hits = %+v", hits)
	}
	// Terms are literals, not patterns or options.
	if hits, err = r.Grep(ctx, sha, []string{"-v", "a.*b"}, all, 10); err != nil || len(hits) != 0 {
		t.Errorf("literal hits = %+v, %v", hits, err)
	}
	if hits, err = r.Grep(ctx, sha, []string{"nothing-matches-this"}, all, 10); err != nil || hits != nil {
		t.Errorf("no match = %+v, %v", hits, err)
	}
}

func TestMirrorCloneThenFetch(t *testing.T) {
	remote := fixture(t)
	mirrors := t.TempDir()
	r := NewRepo(domain.SourceSpec{ID: "rem", URL: remote, Pin: "main"}, mirrors)

	if err := r.Update(ctx); err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(mirrors, "rem.git")
	if _, err := os.Stat(filepath.Join(mirror, "HEAD")); err != nil {
		t.Fatalf("no bare mirror: %v", err)
	}
	first, err := r.Resolve(ctx, "main")
	if err != nil || first != git(t, remote, "rev-parse", "main") {
		t.Fatalf("mirror at %q, %v", first, err)
	}

	put(t, remote, "docs/b.md", "new\n")
	git(t, remote, "add", "-A")
	git(t, remote, "commit", "-q", "-m", "third")
	if now, _ := r.Resolve(ctx, "main"); now != first {
		t.Fatal("the mirror moved without a fetch")
	}
	if err := r.Update(ctx); err != nil {
		t.Fatal(err)
	}
	second, _ := r.Resolve(ctx, "main")
	if second == first || second != git(t, remote, "rev-parse", "main") {
		t.Errorf("after fetch = %q, want the remote's new head", second)
	}
	// Files come out of the mirror at the pinned SHA, with no working tree anywhere.
	files, err := r.ListFiles(ctx, second)
	if err != nil || !contains(paths(files), "docs/b.md") {
		t.Errorf("files = %v, %v", paths(files), err)
	}
	if got, err := r.ReadFile(ctx, first, "main.go"); err != nil || string(got) != mainV1+"// second\n" {
		t.Errorf("old read via mirror = %q, %v", got, err)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// treeDigest hashes every file under dir (path, mode, content): any write,
// even a lock file or a gc, changes it.
func treeDigest(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		info, err := d.Info()
		if err != nil {
			return err
		}
		h.Write([]byte(rel + "|" + info.Mode().String() + "|"))
		if d.Type().IsRegular() {
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			if _, err := io.Copy(h, f); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(h.Sum(nil))
}

func newSyncer(t *testing.T, specs ...domain.SourceSpec) (*Syncer, *store.Store) {
	t.Helper()
	root := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(root, "e.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for i := range specs {
		if specs[i].Kind == "" {
			specs[i].Kind = "git"
		}
		if specs[i].Pin == "" {
			specs[i].Pin = "HEAD"
		}
		if specs[i].Sensitivity == "" {
			specs[i].Sensitivity = domain.Internal
		}
		if specs[i].Service == "" {
			specs[i].Service = strings.ToUpper(specs[i].ID)
		}
	}
	est := &estate.Estate{ID: "t", Store: filepath.Join(root, "e.db"), Sources: specs}
	return NewSyncer(st, est, slog.New(slog.NewJSONHandler(io.Discard, nil))), st
}

func TestPathSourceIsNeverWritten(t *testing.T) {
	dir := fixture(t)
	// Leave a dirty working tree and a stale index behind: the cases where a
	// careless git call would write.
	put(t, dir, "main.go", "dirty\n")
	put(t, dir, "untracked.txt", "u\n")
	gitDir := filepath.Join(dir, ".git")
	beforeTree := treeDigest(t, dir)
	beforeRefs := git(t, dir, "for-each-ref")
	beforePacked, _ := os.ReadFile(filepath.Join(gitDir, "packed-refs"))
	beforeLog, _ := os.ReadFile(filepath.Join(gitDir, "logs", "HEAD"))

	sy, st := newSyncer(t, domain.SourceSpec{ID: "p", Path: dir})
	for range 2 {
		res, err := sy.Sync(ctx)
		if err != nil || len(res) != 1 || res[0].Err != nil {
			t.Fatalf("sync = %+v, %v", res, err)
		}
	}
	if _, err := st.GetSource(ctx, "p"); err != nil {
		t.Fatal(err)
	}

	if treeDigest(t, dir) != beforeTree {
		t.Error("the repository directory changed during sync")
	}
	if got := git(t, dir, "for-each-ref"); got != beforeRefs {
		t.Errorf("refs changed:\n%s\nvs\n%s", beforeRefs, got)
	}
	if got, _ := os.ReadFile(filepath.Join(gitDir, "packed-refs")); !bytes.Equal(got, beforePacked) {
		t.Error("packed-refs changed")
	}
	if got, _ := os.ReadFile(filepath.Join(gitDir, "logs", "HEAD")); !bytes.Equal(got, beforeLog) {
		t.Error("the reflog changed")
	}
}

func TestSyncRecordsSourceAndFiles(t *testing.T) {
	dir := fixture(t)
	sy, st := newSyncer(t, domain.SourceSpec{ID: "p", Path: dir, Include: []string{"**/*.go", "docs/**/*.md"}})
	res, err := sy.Sync(ctx)
	if err != nil || len(res) != 1 || res[0].Err != nil {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	if res[0].Files != 3 || res[0].AICommits != 1 || res[0].TotalCommits != 2 || res[0].SHA != git(t, dir, "rev-parse", "HEAD") {
		t.Errorf("result = %+v", res[0])
	}
	src, _ := st.GetSource(ctx, "p")
	if src.FileCount != 3 || src.SyncedAt == nil || src.SyncError != "" || src.Location != dir || src.AICommits != 1 {
		t.Errorf("source = %+v", src)
	}
	f, err := st.GetFile(ctx, "p", "main.go")
	if err != nil || f.Commits != 2 || f.AICommits != 1 || f.LastCommitAt == nil {
		t.Errorf("file = %+v, %v", f, err)
	}
}

func TestSyncFailureIsolatedAndRemovedSourcesMarked(t *testing.T) {
	good := fixture(t)
	sy, st := newSyncer(t,
		domain.SourceSpec{ID: "bad", Path: filepath.Join(t.TempDir(), "missing")},
		domain.SourceSpec{ID: "good", Path: good},
	)
	// A source from an earlier config that is gone now.
	_ = st.UpsertSource(ctx, &domain.Source{ID: "old", Kind: "git", Service: "Old", Location: "/o", Pin: "HEAD", Sensitivity: domain.Internal})

	res, err := sy.Sync(ctx)
	if err != nil || len(res) != 2 {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	if res[0].Err == nil || res[1].Err != nil || res[1].Files == 0 {
		t.Errorf("results = %+v", res)
	}
	bad, _ := st.GetSource(ctx, "bad")
	if bad.SyncError == "" || bad.SyncedAt != nil {
		t.Errorf("bad source = %+v", bad)
	}
	list, _ := st.ListSources(ctx)
	if len(list) != 2 {
		t.Errorf("sources = %+v (old should be marked removed)", list)
	}
	if _, err := st.GetSource(ctx, "old"); err != nil {
		t.Errorf("the removed source must stay readable: %v", err)
	}
}

func TestSyncRunsOnceAtATime(t *testing.T) {
	sy, _ := newSyncer(t)
	sy.mu.Lock()
	if _, err := sy.Sync(ctx); !errors.Is(err, ErrBusy) {
		t.Errorf("err = %v, want ErrBusy", err)
	}
	sy.mu.Unlock()
	if _, err := sy.Sync(ctx); err != nil {
		t.Errorf("idle sync = %v", err)
	}
}

func seedItem(t *testing.T, st *store.Store, repo *Repo, sourceID, path string, typ domain.ItemType, state domain.ItemState, quote string) domain.Item {
	t.Helper()
	src, err := st.GetSource(ctx, sourceID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := repo.ReadFile(ctx, src.SHA, path)
	if err != nil {
		t.Fatal(err)
	}
	blob, _ := repo.BlobSHA(ctx, src.SHA, path)
	lines := strings.Count(string(data), "\n")
	it := domain.Item{Type: typ, State: state, Service: "P", Domain: "Architecture", Prompt: "p", Answer: "a", WrittenBy: "m/x",
		Excerpt: domain.Excerpt{SourceID: sourceID, Path: path, SHA: src.SHA, BlobSHA: blob, StartLine: 1, EndLine: lines, Text: strings.TrimRight(string(data), "\n"), Quote: quote}}
	if state == domain.StateApproved {
		now := src.SyncedAt.UTC()
		it.ApprovedAt = &now
	}
	if err := st.CreateItem(ctx, &it); err != nil {
		t.Fatal(err)
	}
	return it
}

func TestDrift(t *testing.T) {
	dir := fixture(t)
	sy, st := newSyncer(t, domain.SourceSpec{ID: "p", Path: dir, Include: []string{"**/*.go", "docs/**/*.md", "deploy/*.yml"}})
	if _, err := sy.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	repo, _ := sy.Repo("p")

	changedA := seedItem(t, st, repo, "p", "main.go", domain.TypeCard, domain.StateApproved, "serve()")
	changedB := seedItem(t, st, repo, "p", "main.go", domain.TypeFact, domain.StateProposed, "serve()")
	rejected := seedItem(t, st, repo, "p", "main.go", domain.TypeCard, domain.StateRejected, "serve()")
	flagged := seedItem(t, st, repo, "p", "main.go", domain.TypeCard, domain.StateFlagged, "serve()")
	untouched := seedItem(t, st, repo, "p", "docs/a.md", domain.TypeCard, domain.StateApproved, "4022")
	gone := seedItem(t, st, repo, "p", "deploy/app.yml", domain.TypeCard, domain.StateApproved, "4022")

	// Nothing changed yet: a second sync leaves everything alone.
	if _, err := sy.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if ev, _ := st.ListEvents(ctx, time0, 0); len(ev) != 0 {
		t.Fatalf("events without a change: %+v", ev)
	}

	oldBlob := changedA.Excerpt.BlobSHA
	put(t, dir, "main.go", "package main\n\n// moved\nfunc main() {\n\tserve()\n}\n")
	git(t, dir, "rm", "-q", "deploy/app.yml")
	git(t, dir, "commit", "-q", "-am", "change main, drop the manifest")
	newBlob := git(t, dir, "rev-parse", "HEAD:main.go")

	if res, err := sy.Sync(ctx); err != nil || res[0].Err != nil {
		t.Fatalf("sync = %+v, %v", res, err)
	}
	state := func(id string) domain.Item {
		it, err := st.GetItem(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	for _, id := range []string{changedA.ID, changedB.ID} {
		it := state(id)
		want := "source changed: " + oldBlob[:7] + " -> " + newBlob[:7]
		if it.State != domain.StateStale || it.StaleReason != want {
			t.Errorf("%s: state %s reason %q, want stale %q", id, it.State, it.StaleReason, want)
		}
	}
	if it := state(gone.ID); it.State != domain.StateStale || !strings.HasSuffix(it.StaleReason, "-> removed") {
		t.Errorf("deleted file: %s %q", it.State, it.StaleReason)
	}
	if got := state(untouched.ID).State; got != domain.StateApproved {
		t.Errorf("item on an untouched file = %s, want approved", got)
	}
	if got := state(rejected.ID).State; got != domain.StateRejected {
		t.Errorf("rejected item = %s", got)
	}
	if got := state(flagged.ID).State; got != domain.StateFlagged {
		t.Errorf("flagged item = %s", got)
	}

	events, _ := st.ListEvents(ctx, time0, 0)
	if len(events) != 2 {
		t.Fatalf("events = %+v, want one per changed file", events)
	}
	var main store.Event
	for _, e := range events {
		if e.Path == "main.go" {
			main = e
		}
	}
	if main.Kind != "drift" || main.SourceID != "p" || main.OldSHA != oldBlob || main.NewSHA != newBlob ||
		!strings.Contains(main.Text, "1 card and 1 fact") {
		t.Errorf("main.go event = %+v", main)
	}

	// Re-syncing does not repeat the event: the items are stale now.
	_, _ = sy.Sync(ctx)
	if events, _ = st.ListEvents(ctx, time0, 0); len(events) != 2 {
		t.Errorf("events after a repeat sync = %d, want 2", len(events))
	}
}

func TestReverify(t *testing.T) {
	dir := fixture(t)
	sy, st := newSyncer(t, domain.SourceSpec{ID: "p", Path: dir, Include: []string{"**/*.go"}})
	_, _ = sy.Sync(ctx)
	repo, _ := sy.Repo("p")

	surviving := seedItem(t, st, repo, "p", "main.go", domain.TypeCard, domain.StateApproved, "serve()")
	vanishing := seedItem(t, st, repo, "p", "main.go", domain.TypeCard, domain.StateProposed, "serve()")
	oldSHA := surviving.Excerpt.SHA

	// Insert two lines above the quote: it survives but its lines move.
	put(t, dir, "main.go", "// a\n// b\npackage main\n\nfunc main() {\n\tserve()\n}\n// second\n")
	git(t, dir, "commit", "-q", "-am", "shift")
	_, _ = sy.Sync(ctx)

	got, err := sy.Reverify(ctx, state(t, st, surviving.ID))
	if err != nil {
		t.Fatal(err)
	}
	head := git(t, dir, "rev-parse", "HEAD")
	if got.State != domain.StateApproved || got.StaleReason != "" || got.Excerpt.SHA != head || got.Excerpt.SHA == oldSHA {
		t.Errorf("reverified = %+v", got)
	}
	if got.Excerpt.BlobSHA != git(t, dir, "rev-parse", "HEAD:main.go") {
		t.Errorf("blob not re-pinned: %q", got.Excerpt.BlobSHA)
	}
	// The old excerpt was the whole 6-line file with the quote on line 4 (three
	// lines above, two below); the new one keeps that width around the quote,
	// now on line 6, so it starts at the package line and ends at the last.
	if got.Excerpt.StartLine != 3 || got.Excerpt.EndLine != 8 || !strings.HasPrefix(got.Excerpt.Text, "package main") || !strings.HasSuffix(got.Excerpt.Text, "// second") {
		t.Errorf("excerpt = %d-%d %q", got.Excerpt.StartLine, got.Excerpt.EndLine, got.Excerpt.Text)
	}
	if saved := state(t, st, surviving.ID); !reflect.DeepEqual(saved, got) {
		t.Errorf("not persisted:\n%+v\n%+v", saved, got)
	}

	// An unapproved item returns to proposed, not approved.
	pr, err := sy.Reverify(ctx, state(t, st, vanishing.ID))
	if err != nil || pr.State != domain.StateProposed {
		t.Errorf("proposed reverify = %s, %v", pr.State, err)
	}

	// Now the quote disappears.
	stale := state(t, st, vanishing.ID)
	stale.State, stale.StaleReason = domain.StateStale, "source changed"
	_ = st.UpdateItem(ctx, &stale)
	put(t, dir, "main.go", "package main\n")
	git(t, dir, "commit", "-q", "-am", "remove")
	_, _ = sy.Sync(ctx)
	before := state(t, st, vanishing.ID)
	if _, err := sy.Reverify(ctx, before); !errors.Is(err, ErrQuoteGone) {
		t.Fatalf("err = %v, want ErrQuoteGone", err)
	}
	if after := state(t, st, vanishing.ID); !reflect.DeepEqual(after, before) {
		t.Errorf("a failed reverify changed the item:\n%+v\n%+v", before, after)
	}
}

func state(t *testing.T, st *store.Store, id string) domain.Item {
	t.Helper()
	it, err := st.GetItem(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func TestContextLines(t *testing.T) {
	for _, tc := range []struct {
		name          string
		x             domain.Excerpt
		before, after int
	}{
		{"quote alone", domain.Excerpt{Text: "a", Quote: "a"}, 0, 0},
		{"context both sides", domain.Excerpt{Text: "x\ny\nq\nz", Quote: "q"}, 2, 1},
		{"multi-line quote", domain.Excerpt{Text: "x\nq1\nq2\ny\nz", Quote: "q1\nq2"}, 1, 2},
		{"trailing newline", domain.Excerpt{Text: "x\nq\n", Quote: "q\n"}, 1, 0},
		{"quote missing", domain.Excerpt{Text: "x", Quote: "q"}, 0, 0},
	} {
		if b, a := contextLines(tc.x); b != tc.before || a != tc.after {
			t.Errorf("%s: %d/%d, want %d/%d", tc.name, b, a, tc.before, tc.after)
		}
	}
}
