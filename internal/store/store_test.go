package store

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "sub", "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

var ctx = context.Background()

func ts(sec int) time.Time { return time.Date(2026, 11, 1, 10, 0, sec, 123456789, time.UTC) }

func mustSource(t *testing.T, s *Store, id string) {
	t.Helper()
	if err := s.UpsertSource(ctx, &domain.Source{ID: id, Kind: "git", Service: "Svc", Location: "/x", Pin: "HEAD", Sensitivity: domain.Internal}); err != nil {
		t.Fatal(err)
	}
}

func TestOpenCreatesDirAndPragmas(t *testing.T) {
	s := open(t)
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Errorf("journal_mode = %q, %v", mode, err)
	}
	var fk int
	if err := s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign_keys = %d, %v", fk, err)
	}
	var bt int
	if err := s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&bt); err != nil || bt != 5000 {
		t.Errorf("busy_timeout = %d, %v", bt, err)
	}
}

func TestOpenDirPermissions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d", "x.db")
	s, err := Open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	fi, err := os.Stat(filepath.Dir(p))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, %v", fi.Mode().Perm(), err)
	}
}

func TestMigrateIdempotentAndOrdered(t *testing.T) {
	s := open(t)
	fsys := fstest.MapFS{
		"0003_c.up.sql": {Data: []byte(`CREATE TABLE c (n INTEGER); INSERT INTO c VALUES ((SELECT COUNT(*) FROM b));`)},
		"0002_b.up.sql": {Data: []byte(`CREATE TABLE b (n INTEGER); INSERT INTO b VALUES (1);`)},
		"README.md":     {Data: []byte("ignored")},
	}
	for range 2 {
		if err := migrate(ctx, s.db, fsys); err != nil {
			t.Fatal(err)
		}
	}
	// 0003 saw table b, so 0002 ran first; running twice added nothing.
	var n, c int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM b`).Scan(&n)
	_ = s.db.QueryRow(`SELECT n FROM c`).Scan(&c)
	if n != 1 || c != 1 {
		t.Errorf("b rows = %d, c = %d, want 1 and 1", n, c)
	}
	rows, err := s.db.Query(`SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var v string
		_ = rows.Scan(&v)
		got = append(got, v)
	}
	if want := []string{"0001_init", "0002_b", "0002_users", "0003_c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("versions = %v, want %v", got, want)
	}
}

func TestMigrateFailureRollsBack(t *testing.T) {
	s := open(t)
	bad := fstest.MapFS{"0009_bad.up.sql": {Data: []byte(`CREATE TABLE ok (n INTEGER); SELECT nope FROM missing;`)}}
	if err := migrate(ctx, s.db, bad); err == nil {
		t.Fatal("want an error")
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'ok'`).Scan(&n)
	if n != 0 {
		t.Error("a failed migration left its table behind")
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = '0009_bad'`).Scan(&n)
	if n != 0 {
		t.Error("a failed migration was recorded")
	}
}

func TestReopenKeepsData(t *testing.T) {
	p := filepath.Join(t.TempDir(), "r.db")
	s, err := Open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	mustSource(t, s, "a")
	_ = s.Close()
	s, err = Open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if _, err := s.GetSource(ctx, "a"); err != nil {
		t.Fatal(err)
	}
}

func TestSources(t *testing.T) {
	s := open(t)
	at := ts(1)
	src := domain.Source{ID: "a", Kind: "git", Service: "A", Location: "/a", Pin: "main",
		Sensitivity: domain.Private, SHA: strings.Repeat("a", 40), FileCount: 3, SyncedAt: &at, AICommits: 2, TotalCommits: 5}
	if err := s.UpsertSource(ctx, &src); err != nil {
		t.Fatal(err)
	}
	mustSource(t, s, "b")
	got, err := s.GetSource(ctx, "a")
	if err != nil || !reflect.DeepEqual(got, src) {
		t.Fatalf("got %+v, %v want %+v", got, err, src)
	}
	src.SyncError = "boom"
	src.FileCount = 4
	if err := s.UpsertSource(ctx, &src); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GetSource(ctx, "a"); got.SyncError != "boom" || got.FileCount != 4 {
		t.Errorf("upsert did not replace: %+v", got)
	}
	if _, err := s.GetSource(ctx, "zzz"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}

	if err := s.MarkSourcesRemovedExcept(ctx, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	list, _ := s.ListSources(ctx)
	if len(list) != 1 || list[0].ID != "a" {
		t.Errorf("list = %+v, want only a", list)
	}
	if _, err := s.GetSource(ctx, "b"); err != nil {
		t.Errorf("a removed source must stay readable: %v", err)
	}
	mustSource(t, s, "b") // upsert brings it back
	if list, _ = s.ListSources(ctx); len(list) != 2 {
		t.Errorf("list = %+v, want both", list)
	}
	_ = s.MarkSourcesRemovedExcept(ctx, nil)
	if list, _ = s.ListSources(ctx); len(list) != 0 {
		t.Errorf("empty keep-list should remove all, got %+v", list)
	}
}

func TestFiles(t *testing.T) {
	s := open(t)
	mustSource(t, s, "a")
	mustSource(t, s, "b")
	last := ts(5)
	if err := s.ReplaceFiles(ctx, "a", []domain.File{
		{Path: "z.go", BlobSHA: "1", Size: 10, Commits: 3, AICommits: 1, LastCommitAt: &last},
		{Path: "a.go", BlobSHA: "2", Size: 20},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFiles(ctx, "b", []domain.File{{Path: "keep.go", BlobSHA: "9"}}); err != nil {
		t.Fatal(err)
	}
	files, _ := s.ListFiles(ctx, "a")
	if len(files) != 2 || files[0].Path != "a.go" || files[1].Path != "z.go" {
		t.Fatalf("files = %+v", files)
	}
	f, err := s.GetFile(ctx, "a", "z.go")
	if err != nil || f.SourceID != "a" || f.Commits != 3 || f.AICommits != 1 || !f.LastCommitAt.Equal(last) {
		t.Errorf("file = %+v, %v", f, err)
	}
	// Replacing swaps the set and leaves other sources alone.
	_ = s.ReplaceFiles(ctx, "a", []domain.File{{Path: "new.go", BlobSHA: "3"}})
	if files, _ = s.ListFiles(ctx, "a"); len(files) != 1 || files[0].Path != "new.go" {
		t.Errorf("after replace = %+v", files)
	}
	if files, _ = s.ListFiles(ctx, "b"); len(files) != 1 {
		t.Errorf("b was touched: %+v", files)
	}
	if _, err := s.GetFile(ctx, "a", "z.go"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	// A failing insert rolls the whole replace back.
	err = s.ReplaceFiles(ctx, "a", []domain.File{{Path: "x", BlobSHA: "1"}, {Path: "x", BlobSHA: "2"}})
	if err == nil {
		t.Fatal("duplicate path should fail")
	}
	if files, _ = s.ListFiles(ctx, "a"); len(files) != 1 || files[0].Path != "new.go" {
		t.Errorf("rollback failed: %+v", files)
	}
}

func newItem(typ domain.ItemType, state domain.ItemState, svc, path string, sec int) *domain.Item {
	return &domain.Item{
		Type: typ, State: state, Service: svc, Domain: "Security", Prompt: "p", Answer: "a",
		WrittenBy: "gemma/x", CreatedAt: ts(sec),
		Excerpt: domain.Excerpt{SourceID: "src", Path: path, SHA: strings.Repeat("a", 40),
			BlobSHA: strings.Repeat("b", 40), StartLine: 1, EndLine: 3, Text: "t", Quote: "q"},
	}
}

func TestItemRoundTripAndNilSlices(t *testing.T) {
	s := open(t)
	mustSource(t, s, "src")
	it := newItem(domain.TypeCard, domain.StateProposed, "Argosy", "a.go", 1)
	it.Kind = domain.KindRecall
	if err := s.CreateItem(ctx, it); err != nil {
		t.Fatal(err)
	}
	if len(it.ID) != 32 {
		t.Errorf("generated id = %q, want 32 hex chars", it.ID)
	}
	got, err := s.GetItem(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Claims == nil || got.Citations == nil || got.Checks == nil {
		t.Errorf("nil slices must come back as empty arrays: %+v", got)
	}
	var raw string
	_ = s.db.QueryRow(`SELECT claims || citations || checks FROM items WHERE id = ?`, it.ID).Scan(&raw)
	if raw != "[][][]" {
		t.Errorf("stored = %q, want [][][]", raw)
	}

	idx := 0
	approved := ts(9)
	it.Claims = []domain.Claim{{Text: "c", Status: domain.Verified, Citation: &idx}}
	it.Citations = []domain.Citation{{Kind: domain.CiteEstate, Label: "l", SourceID: "src", Path: "a.go", Resolved: true}}
	it.Checks = []domain.Check{{ID: domain.CheckQuote, Outcome: domain.CheckPass, Title: "t", Detail: "d"}}
	it.State, it.ApprovedAt, it.Concept = domain.StateApproved, &approved, "concept"
	if err := s.UpdateItem(ctx, it); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetItem(ctx, it.ID)
	if !reflect.DeepEqual(got, *it) {
		t.Errorf("round trip:\n got %+v\nwant %+v", got, *it)
	}
	if err := s.UpdateItem(ctx, &domain.Item{ID: "nope", Excerpt: domain.Excerpt{SourceID: "src"}, CreatedAt: ts(1)}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing = %v, want ErrNotFound", err)
	}
	if _, err := s.GetItem(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("get missing = %v", err)
	}
}

func TestItemForeignKey(t *testing.T) {
	s := open(t)
	if err := s.CreateItem(ctx, newItem(domain.TypeFact, domain.StateProposed, "A", "a.go", 1)); err == nil {
		t.Fatal("an item with no source row should be refused")
	}
}

func TestSetItemState(t *testing.T) {
	s := open(t)
	mustSource(t, s, "src")
	it := newItem(domain.TypeCard, domain.StateApproved, "A", "a.go", 1)
	_ = s.CreateItem(ctx, it)
	if err := s.SetItemState(ctx, it.ID, domain.StateStale, "source changed: aaa -> bbb"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetItem(ctx, it.ID)
	if got.State != domain.StateStale || got.StaleReason != "source changed: aaa -> bbb" {
		t.Errorf("stale: %+v", got)
	}
	_ = s.SetItemState(ctx, it.ID, domain.StateFlagged, "wrong")
	got, _ = s.GetItem(ctx, it.ID)
	if got.StaleReason != "" || got.FlagReason != "wrong" {
		t.Errorf("flagged should clear the stale reason: %+v", got)
	}
	_ = s.SetItemState(ctx, it.ID, domain.StateBlocked, "quote gone")
	if got, _ = s.GetItem(ctx, it.ID); got.BlockReason != "quote gone" {
		t.Errorf("blocked: %+v", got)
	}
	if err := s.SetItemState(ctx, "nope", domain.StateStale, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestListItemsAndCounts(t *testing.T) {
	s := open(t)
	mustSource(t, s, "src")
	for i, it := range []*domain.Item{
		newItem(domain.TypeFact, domain.StateApproved, "Argosy", "a.go", 1),
		newItem(domain.TypeFact, domain.StateApproved, "Argosy", "b.go", 2),
		newItem(domain.TypeFact, domain.StateApproved, "Purser", "a.go", 3),
		newItem(domain.TypeCard, domain.StateProposed, "Argosy", "a.go", 4),
		newItem(domain.TypeCard, domain.StateStale, "Purser", "c.go", 5),
	} {
		if err := s.CreateItem(ctx, it); err != nil {
			t.Fatalf("item %d: %v", i, err)
		}
	}
	tests := []struct {
		name  string
		f     ItemFilter
		n     int
		total int
	}{
		{"all", ItemFilter{}, 5, 5},
		{"cards", ItemFilter{Types: []domain.ItemType{domain.TypeCard}}, 2, 2},
		{"states", ItemFilter{States: []domain.ItemState{domain.StateProposed, domain.StateStale}}, 2, 2},
		{"service", ItemFilter{Service: "Argosy"}, 3, 3},
		{"path", ItemFilter{SourceID: "src", Path: "a.go"}, 3, 3},
		{"combined", ItemFilter{Types: []domain.ItemType{domain.TypeFact}, States: []domain.ItemState{domain.StateApproved}, Service: "Purser"}, 1, 1},
		{"page", ItemFilter{Limit: 2, Offset: 1}, 2, 5},
		{"past end", ItemFilter{Limit: 2, Offset: 10}, 0, 5},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items, total, err := s.ListItems(ctx, tc.f)
			if err != nil || len(items) != tc.n || total != tc.total {
				t.Fatalf("len=%d total=%d err=%v, want %d/%d", len(items), total, err, tc.n, tc.total)
			}
		})
	}
	items, _, _ := s.ListItems(ctx, ItemFilter{})
	if items[0].CreatedAt.Before(items[4].CreatedAt) {
		t.Error("want newest first")
	}

	counts, err := s.CountItemsByState(ctx, domain.TypeFact)
	if err != nil || counts[domain.StateApproved] != 3 || len(counts) != 1 {
		t.Errorf("counts = %v, %v", counts, err)
	}
	sc, err := s.ServiceCounts(ctx, domain.TypeFact, domain.StateApproved)
	want := []ServiceCount{{"Argosy", 2}, {"Purser", 1}}
	if err != nil || !reflect.DeepEqual(sc, want) {
		t.Errorf("service counts = %v, %v", sc, err)
	}
	forSrc, err := s.ItemsForSource(ctx, "src", domain.StateApproved)
	if err != nil || len(forSrc) != 3 || forSrc[0].CreatedAt.After(forSrc[2].CreatedAt) {
		t.Errorf("items for source = %d, %v (want oldest first)", len(forSrc), err)
	}
}

func TestSchedulesAndReviews(t *testing.T) {
	s := open(t)
	mustSource(t, s, "src")
	card := newItem(domain.TypeCard, domain.StateApproved, "A", "a.go", 1)
	other := newItem(domain.TypeCard, domain.StateApproved, "A", "b.go", 2)
	_ = s.CreateItem(ctx, card)
	_ = s.CreateItem(ctx, other)

	const me, alice = domain.LocalUserID, "alice@example.com"
	last := ts(3)
	sch := domain.Schedule{UserID: me, CardID: card.ID, Due: ts(10), Stability: 2.5, Difficulty: 5.1, ElapsedDays: 1,
		ScheduledDays: 4, Reps: 2, Lapses: 1, FSRSState: 2, LastReview: &last}
	if err := s.PutSchedule(ctx, &sch); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSchedule(ctx, me, card.ID)
	if err != nil || !reflect.DeepEqual(got, sch) {
		t.Fatalf("got %+v, %v", got, err)
	}
	sch.Reps = 3
	sch.Due = ts(30)
	_ = s.PutSchedule(ctx, &sch)
	if got, _ = s.GetSchedule(ctx, me, card.ID); got.Reps != 3 {
		t.Errorf("put did not replace: %+v", got)
	}
	_ = s.PutSchedule(ctx, &domain.Schedule{UserID: me, CardID: other.ID, Due: ts(20)})
	if _, err := s.GetSchedule(ctx, me, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
	// The same card has an independent row for a second user.
	if err := s.PutSchedule(ctx, &domain.Schedule{UserID: alice, CardID: card.ID, Due: ts(1), Reps: 9}); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.GetSchedule(ctx, me, card.ID); got.Reps != 3 {
		t.Errorf("alice's schedule replaced mine: %+v", got)
	}
	if _, err := s.GetSchedule(ctx, alice, other.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a card I scheduled is new to alice, err = %v", err)
	}
	if err := s.PutSchedule(ctx, &domain.Schedule{CardID: card.ID, Due: ts(1)}); !errors.Is(err, ErrNoUser) {
		t.Errorf("a schedule with no user: err = %v", err)
	}
	due, err := s.ListDue(ctx, me, ts(25), 10)
	if err != nil || len(due) != 1 || due[0].CardID != other.ID {
		t.Errorf("due = %+v, %v", due, err)
	}
	if due, _ = s.ListDue(ctx, me, ts(40), 1); len(due) != 1 || due[0].CardID != other.ID {
		t.Errorf("limit/order = %+v", due)
	}
	if all, _ := s.ListSchedules(ctx, me); len(all) != 2 {
		t.Errorf("all = %d", len(all))
	}
	if all, _ := s.ListSchedules(ctx, alice); len(all) != 1 || all[0].Reps != 9 {
		t.Errorf("alice's = %+v", all)
	}

	r1 := domain.Review{UserID: me, CardID: card.ID, Rating: domain.Good, Suggested: domain.Hard, Answer: "x", ReviewedAt: ts(5)}
	r2 := domain.Review{UserID: me, CardID: card.ID, Rating: domain.Again, ReviewedAt: ts(15)}
	r3 := domain.Review{UserID: me, CardID: other.ID, Rating: domain.Easy}
	r4 := domain.Review{UserID: alice, CardID: card.ID, Rating: domain.Hard, ReviewedAt: ts(16)}
	for _, r := range []*domain.Review{&r2, &r1, &r3, &r4} {
		if err := s.AddReview(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if r3.ID == "" || r3.ReviewedAt.IsZero() {
		t.Error("id and time should be filled")
	}
	list, _ := s.ListReviews(ctx, me, card.ID)
	if len(list) != 2 || list[0].ID != r1.ID || !reflect.DeepEqual(list[0], r1) {
		t.Errorf("reviews = %+v", list)
	}
	since, _ := s.ReviewsSince(ctx, me, ts(10))
	if len(since) != 2 || since[0].ID != r2.ID {
		t.Errorf("since = %+v", since)
	}
	if all, _ := s.ListAllReviews(ctx, alice); len(all) != 1 || all[0].ID != r4.ID {
		t.Errorf("alice's log = %+v", all)
	}
	if err := s.AddReview(ctx, &domain.Review{UserID: me, CardID: card.ID, Rating: "meh"}); err == nil {
		t.Error("a rating outside the set should be refused")
	}
	if err := s.AddReview(ctx, &domain.Review{CardID: card.ID, Rating: domain.Good}); !errors.Is(err, ErrNoUser) {
		t.Errorf("a review with no user: err = %v", err)
	}
	if err := s.RecordReview(ctx, &domain.Schedule{UserID: me, CardID: card.ID, Due: ts(1)},
		&domain.Review{UserID: alice, CardID: card.ID, Rating: domain.Good}); !errors.Is(err, ErrNoUser) {
		t.Errorf("a schedule and review of two users: err = %v", err)
	}
}

func TestLearns(t *testing.T) {
	s := open(t)
	mustSource(t, s, "src")
	fact := newItem(domain.TypeFact, domain.StateApproved, "A", "a.go", 1)
	_ = s.CreateItem(ctx, fact)
	if err := s.AddLearn(ctx, domain.LocalUserID, fact.ID, ts(1)); err != nil {
		t.Fatal(err)
	}
	if err := s.AddLearn(ctx, domain.LocalUserID, fact.ID, ts(2)); !errors.Is(err, ErrExists) {
		t.Errorf("second learn: err = %v", err)
	}
	if err := s.AddLearn(ctx, "alice@example.com", fact.ID, ts(2)); err != nil {
		t.Errorf("another user's learn: %v", err)
	}
	if got, _ := s.LearnedBy(ctx, "bob@example.com"); len(got) != 0 {
		t.Errorf("bob learned %v", got)
	}
	if err := s.DeleteLearn(ctx, "alice@example.com", fact.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.LearnedBy(ctx, "alice@example.com"); len(got) != 0 {
		t.Errorf("delete left %v", got)
	}
	if got, _ := s.LearnedBy(ctx, domain.LocalUserID); !got[fact.ID] {
		t.Errorf("mine = %v", got)
	}
	if err := s.AddLearn(ctx, "", fact.ID, ts(1)); !errors.Is(err, ErrNoUser) {
		t.Errorf("no user: err = %v", err)
	}
}

// TestMigrateUsersKeepsProgress builds a store at schema 0001 the way a real
// one looked before progress was per user, then runs the real migrator over it.
func TestMigrateUsersKeepsProgress(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "old.db")+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	schema1, err := fs.ReadFile(migrationFS, "0001_init.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db, fstest.MapFS{"0001_init.up.sql": {Data: schema1}}); err != nil {
		t.Fatal(err)
	}
	const at = "2026-11-01T10:00:00.000000000Z"
	for _, q := range []string{
		`INSERT INTO sources (id, kind, service, location, pin, sensitivity) VALUES ('src', 'git', 'A', '/x', 'HEAD', 'internal')`,
		// a learned fact with a live card, a fact whose learned card was
		// rejected, and a plain card
		`INSERT INTO items (id, type, state, service, domain, prompt, answer, source_id, path, sha, blob_sha,
			start_line, end_line, excerpt_text, quote, written_by, fact_id, created_at) VALUES
			('f1', 'fact', 'approved', 'A', 'Data', 'p', 'a', 'src', 'a.go', 's', 'b', 1, 2, 't', 'q', 'w', '', '` + at + `'),
			('f2', 'fact', 'approved', 'A', 'Data', 'p', 'a', 'src', 'a.go', 's', 'b', 1, 2, 't', 'q', 'w', '', '` + at + `'),
			('c1', 'card', 'approved', 'A', 'Data', 'p', 'a', 'src', 'a.go', 's', 'b', 1, 2, 't', 'q', 'w', 'f1', '` + at + `'),
			('c2', 'card', 'rejected', 'A', 'Data', 'p', 'a', 'src', 'a.go', 's', 'b', 1, 2, 't', 'q', 'w', 'f2', '` + at + `'),
			('c3', 'card', 'approved', 'A', 'Data', 'p', 'a', 'src', 'b.go', 's', 'b', 1, 2, 't', 'q', 'w', '', '` + at + `')`,
		`INSERT INTO schedules (card_id, due, stability, difficulty, elapsed_days, scheduled_days, reps, lapses, fsrs_state, last_review)
			VALUES ('c1', '` + at + `', 2.5, 5, 1, 4, 2, 0, 2, '` + at + `'), ('c3', '` + at + `', 1, 6, 0, 1, 1, 1, 1, NULL)`,
		`INSERT INTO reviews (id, card_id, rating, suggested, answer, reviewed_at)
			VALUES ('r1', 'c1', 'good', 'hard', 'x', '` + at + `'), ('r2', 'c3', 'again', '', '', '` + at + `')`,
		`INSERT INTO threads (id, mode, title, created_at, updated_at) VALUES ('t1', 'explain', 'q', '` + at + `', '` + at + `')`,
		`INSERT INTO messages (id, thread_id, role, state, created_at) VALUES ('m1', 't1', 'user', 'done', '` + at + `')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}

	for range 2 { // the second run must be a no-op
		if err := migrate(ctx, db, migrationFS); err != nil {
			t.Fatal(err)
		}
	}
	s := &Store{db: db}
	schs, err := s.ListSchedules(ctx, domain.LocalUserID)
	if err != nil || len(schs) != 2 || schs[0].Reps+schs[1].Reps != 3 {
		t.Fatalf("schedules = %+v, %v", schs, err)
	}
	c1, err := s.GetSchedule(ctx, domain.LocalUserID, "c1")
	if err != nil || c1.Stability != 2.5 || c1.ScheduledDays != 4 || c1.LastReview == nil {
		t.Errorf("c1 = %+v, %v", c1, err)
	}
	revs, _ := s.ListAllReviews(ctx, domain.LocalUserID)
	if len(revs) != 2 || revs[0].UserID != domain.LocalUserID || revs[0].Suggested != domain.Hard {
		t.Errorf("reviews = %+v", revs)
	}
	ths, _ := s.ListThreads(ctx, domain.LocalUserID)
	if len(ths) != 1 || ths[0].UserID != domain.LocalUserID {
		t.Errorf("threads = %+v", ths)
	}
	if msgs, _ := s.ListMessages(ctx, "t1"); len(msgs) != 1 {
		t.Errorf("messages = %+v", msgs)
	}
	learned, _ := s.LearnedBy(ctx, domain.LocalUserID)
	if !reflect.DeepEqual(learned, map[string]bool{"f1": true}) {
		t.Errorf("learned = %v, want f1 only (f2's card was rejected)", learned)
	}
	var orphans int
	_ = db.QueryRow(`SELECT COUNT(*) FROM schedules WHERE user_id != 'local'`).Scan(&orphans)
	if orphans != 0 {
		t.Errorf("%d schedules not the owner's", orphans)
	}
	// The new key holds a second user's row for the same card.
	if err := s.PutSchedule(ctx, &domain.Schedule{UserID: "alice@example.com", CardID: "c1", Due: ts(1)}); err != nil {
		t.Fatal(err)
	}
	if schs, _ := s.ListSchedules(ctx, domain.LocalUserID); len(schs) != 2 {
		t.Errorf("owner's schedules = %d after alice's", len(schs))
	}
	var fk int
	_ = db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&fk)
	if fk != 0 {
		t.Errorf("%d foreign key violations", fk)
	}
}

func TestJobs(t *testing.T) {
	s := open(t)
	if _, err := s.NextJob(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty queue err = %v", err)
	}
	old := &domain.Job{Kind: domain.JobGenerate, Sensitivity: domain.Internal, Payload: []byte(`{"a":1}`), CreatedAt: ts(1)}
	waiting := &domain.Job{Kind: domain.JobCheck, State: domain.JobWaiting, Sensitivity: domain.Private, Payload: []byte(`{}`), CreatedAt: ts(2)}
	done := &domain.Job{Kind: domain.JobChat, State: domain.JobDone, Payload: []byte(`{}`), Result: []byte(`{"ok":true}`),
		Redactions: map[string]int{"token": 2}, CreatedAt: ts(0)}
	for _, j := range []*domain.Job{waiting, old, done} {
		if err := s.CreateJob(ctx, j); err != nil {
			t.Fatal(err)
		}
	}
	if old.State != domain.JobQueued || old.ID == "" {
		t.Errorf("defaults: %+v", old)
	}
	gotDone, _ := s.GetJob(ctx, done.ID)
	if !reflect.DeepEqual(gotDone, done) {
		t.Errorf("done job round trip:\n got %+v\nwant %+v", gotDone, done)
	}

	j, err := s.NextJob(ctx)
	if err != nil || j.ID != old.ID || j.State != domain.JobRunning || j.Attempts != 1 || j.StartedAt == nil {
		t.Fatalf("first = %+v, %v", j, err)
	}
	stored, _ := s.GetJob(ctx, old.ID)
	if stored.State != domain.JobRunning || stored.Attempts != 1 || stored.StartedAt == nil || string(stored.Payload) != `{"a":1}` {
		t.Errorf("stored = %+v", stored)
	}
	j2, err := s.NextJob(ctx)
	if err != nil || j2.ID != waiting.ID {
		t.Fatalf("second = %+v, %v (want the waiting job)", j2, err)
	}
	if _, err := s.NextJob(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("drained queue err = %v", err)
	}

	fin := time.Now().UTC()
	j.State, j.Result, j.Provider, j.FinishedAt = domain.JobDone, []byte(`{"x":1}`), "gemma/x", &fin
	if err := s.UpdateJob(ctx, j); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetJob(ctx, j.ID); got.State != domain.JobDone || string(got.Result) != `{"x":1}` || got.FinishedAt == nil {
		t.Errorf("update: %+v", got)
	}
	if err := s.UpdateJob(ctx, &domain.Job{ID: "nope", CreatedAt: ts(1)}); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
	if _, err := s.GetJob(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}

	list, _ := s.ListJobs(ctx, []domain.JobState{domain.JobDone}, 10)
	if len(list) != 2 {
		t.Errorf("done jobs = %d", len(list))
	}
	if list, _ = s.ListJobs(ctx, nil, 2); len(list) != 2 {
		t.Errorf("limit = %d", len(list))
	}

	if err := s.RequeueRunning(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetJob(ctx, waiting.ID); got.State != domain.JobQueued {
		t.Errorf("running job not requeued: %s", got.State)
	}
	if got, _ := s.GetJob(ctx, old.ID); got.State != domain.JobDone {
		t.Errorf("a done job must stay done: %s", got.State)
	}
}

func TestThreadsAndMessages(t *testing.T) {
	s := open(t)
	me := domain.LocalUserID
	t1 := domain.Thread{UserID: me, Mode: domain.ModeExplain, Title: "one", CreatedAt: ts(1), UpdatedAt: ts(1)}
	t2 := domain.Thread{UserID: me, Mode: domain.ModeDeeper, Title: "two", CreatedAt: ts(2), UpdatedAt: ts(2)}
	theirs := domain.Thread{UserID: "alice@example.com", Mode: domain.ModeDeeper, Title: "three", CreatedAt: ts(3), UpdatedAt: ts(3)}
	_ = s.CreateThread(ctx, &t1)
	_ = s.CreateThread(ctx, &t2)
	_ = s.CreateThread(ctx, &theirs)
	list, _ := s.ListThreads(ctx, me)
	if len(list) != 2 || list[0].ID != t2.ID {
		t.Fatalf("threads = %+v", list)
	}
	if err := s.CreateThread(ctx, &domain.Thread{Mode: domain.ModeExplain, Title: "x"}); !errors.Is(err, ErrNoUser) {
		t.Errorf("a thread with no user: err = %v", err)
	}
	if err := s.TouchThread(ctx, t1.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ = s.ListThreads(ctx, me); list[0].ID != t1.ID {
		t.Error("touch should move the thread to the front")
	}
	got, err := s.GetThread(ctx, t2.ID)
	if err != nil || !reflect.DeepEqual(got, t2) {
		t.Errorf("thread = %+v, %v", got, err)
	}
	if _, err := s.GetThread(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
	if err := s.TouchThread(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}

	user := domain.Message{ThreadID: t1.ID, Role: "user", State: "done", Body: "hi", CreatedAt: ts(1)}
	asst := domain.Message{ThreadID: t1.ID, Role: "assistant", State: "pending", CreatedAt: ts(2)}
	_ = s.AddMessage(ctx, &asst)
	_ = s.AddMessage(ctx, &user)
	msgs, _ := s.ListMessages(ctx, t1.ID)
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Claims == nil || msgs[1].Sources == nil {
		t.Fatalf("messages = %+v", msgs)
	}
	idx := 0
	asst.State, asst.Body, asst.Provider = "done", "answer", "gemma/x"
	asst.Claims = []domain.Claim{{Text: "c", Status: domain.Inferred, Citation: &idx}}
	asst.Sources = []domain.Excerpt{{SourceID: "s", Path: "p", Quote: "q"}}
	if err := s.UpdateMessage(ctx, &asst); err != nil {
		t.Fatal(err)
	}
	msgs, _ = s.ListMessages(ctx, t1.ID)
	asst.Citations = []domain.Citation{}
	if !reflect.DeepEqual(msgs[1], asst) {
		t.Errorf("update:\n got %+v\nwant %+v", msgs[1], asst)
	}
	if err := s.UpdateMessage(ctx, &domain.Message{ID: "nope", ThreadID: t1.ID, Role: "user", State: "done", CreatedAt: ts(1)}); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
	if err := s.AddMessage(ctx, &domain.Message{ThreadID: "nope", Role: "user", State: "done"}); err == nil {
		t.Error("a message needs its thread")
	}
}

func TestEvents(t *testing.T) {
	s := open(t)
	for i, e := range []Event{
		{Kind: "drift", Service: "A", SourceID: "a", Path: "x", OldSHA: "1", NewSHA: "2", Text: "old", At: ts(1)},
		{Kind: "drift", Service: "B", Text: "new", At: ts(20)},
	} {
		if err := s.AddEvent(ctx, &e); err != nil || e.ID == "" {
			t.Fatalf("event %d: %v", i, err)
		}
	}
	all, err := s.ListEvents(ctx, time.Time{}, 0)
	if err != nil || len(all) != 2 || all[0].Text != "new" || all[1].OldSHA != "1" {
		t.Fatalf("all = %+v, %v", all, err)
	}
	if since, _ := s.ListEvents(ctx, ts(10), 10); len(since) != 1 {
		t.Errorf("since = %+v", since)
	}
	if lim, _ := s.ListEvents(ctx, time.Time{}, 1); len(lim) != 1 {
		t.Errorf("limit = %+v", lim)
	}
}

func TestTimestampsAreFixedWidthUTC(t *testing.T) {
	loc := time.FixedZone("x", 3600)
	a := fmtTime(time.Date(2026, 1, 1, 0, 0, 0, 5, loc))
	b := fmtTime(time.Date(2026, 1, 1, 0, 0, 0, 500000000, time.UTC))
	if len(a) != len(b) || !strings.HasSuffix(a, "Z") || a >= b {
		t.Errorf("a=%q b=%q", a, b)
	}
	if !strings.HasPrefix(a, "2025-12-31T23:00:00") {
		t.Errorf("not converted to UTC: %q", a)
	}
}
