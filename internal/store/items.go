package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

const itemCols = `id, type, kind, state, service, domain, concept, prompt, answer, origin,
	source_id, path, sha, blob_sha, start_line, end_line, excerpt_text, quote,
	claims, citations, checks, block_reason, stale_reason, flag_reason,
	written_by, checked_by, fact_id, created_at, approved_at`

// jsonArray marshals a slice, storing nil as [] so a column never holds null.
func jsonArray[T any](v []T) (string, error) {
	if v == nil {
		return "[]", nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}

// unmarshalArray returns a non-nil slice for any stored array.
func unmarshalArray[T any](s string) ([]T, error) {
	out := []T{}
	if s == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []T{}
	}
	return out, nil
}

func itemArgs(it *domain.Item) ([]any, error) {
	claims, err := jsonArray(it.Claims)
	if err != nil {
		return nil, err
	}
	cites, err := jsonArray(it.Citations)
	if err != nil {
		return nil, err
	}
	checks, err := jsonArray(it.Checks)
	if err != nil {
		return nil, err
	}
	x := it.Excerpt
	return []any{it.ID, string(it.Type), string(it.Kind), string(it.State), it.Service, it.Domain,
		it.Concept, it.Prompt, it.Answer, it.Origin,
		x.SourceID, x.Path, x.SHA, x.BlobSHA, x.StartLine, x.EndLine, x.Text, x.Quote,
		claims, cites, checks, it.BlockReason, it.StaleReason, it.FlagReason,
		it.WrittenBy, it.CheckedBy, it.FactID, fmtTime(it.CreatedAt), fmtTimePtr(it.ApprovedAt)}, nil
}

func scanItem(sc scanner) (domain.Item, error) {
	var it domain.Item
	var typ, kind, state, claims, cites, checks, created string
	var approved sql.NullString
	x := &it.Excerpt
	if err := sc.Scan(&it.ID, &typ, &kind, &state, &it.Service, &it.Domain, &it.Concept,
		&it.Prompt, &it.Answer, &it.Origin,
		&x.SourceID, &x.Path, &x.SHA, &x.BlobSHA, &x.StartLine, &x.EndLine, &x.Text, &x.Quote,
		&claims, &cites, &checks, &it.BlockReason, &it.StaleReason, &it.FlagReason,
		&it.WrittenBy, &it.CheckedBy, &it.FactID, &created, &approved); err != nil {
		return it, err
	}
	it.Type, it.Kind, it.State = domain.ItemType(typ), domain.CardKind(kind), domain.ItemState(state)
	var err error
	if it.Claims, err = unmarshalArray[domain.Claim](claims); err != nil {
		return it, fmt.Errorf("claims: %w", err)
	}
	if it.Citations, err = unmarshalArray[domain.Citation](cites); err != nil {
		return it, fmt.Errorf("citations: %w", err)
	}
	if it.Checks, err = unmarshalArray[domain.Check](checks); err != nil {
		return it, fmt.Errorf("checks: %w", err)
	}
	if it.CreatedAt, err = parseTime(created); err != nil {
		return it, err
	}
	if it.ApprovedAt, err = parseTimePtr(approved); err != nil {
		return it, err
	}
	return it, nil
}

// CreateItem inserts an item, filling its id and creation time when empty.
func (s *Store) CreateItem(ctx context.Context, it *domain.Item) error {
	it.ID = idOr(it.ID)
	it.CreatedAt = nowIfZero(it.CreatedAt)
	args, err := itemArgs(it)
	if err != nil {
		return fmt.Errorf("store: create item: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO items (`+itemCols+`) VALUES (`+
		strings.TrimSuffix(strings.Repeat("?, ", len(args)), ", ")+`)`, args...)
	if err != nil {
		return fmt.Errorf("store: create item: %w", err)
	}
	return nil
}

// GetItem returns one item.
func (s *Store) GetItem(ctx context.Context, id string) (domain.Item, error) {
	it, err := scanItem(s.db.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items WHERE id = ?`, id))
	if err != nil {
		return it, notFound(err)
	}
	return it, nil
}

// UpdateItem rewrites the whole row of an existing item.
func (s *Store) UpdateItem(ctx context.Context, it *domain.Item) error {
	args, err := itemArgs(it)
	if err != nil {
		return fmt.Errorf("store: update item: %w", err)
	}
	// itemCols starts with id; the SET list is every column after it.
	cols := strings.Split(strings.Join(strings.Fields(itemCols), " "), ", ")
	set := make([]string, 0, len(cols)-1)
	for _, c := range cols[1:] {
		set = append(set, c+" = ?")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE items SET `+strings.Join(set, ", ")+` WHERE id = ?`,
		append(args[1:], it.ID)...)
	if err != nil {
		return fmt.Errorf("store: update item: %w", err)
	}
	return affected(res)
}

func affected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetItemState moves an item to a state. reason is stored in the column that
// belongs to the state (stale, blocked or flagged) and ignored otherwise; the
// stale reason is cleared whenever the item leaves stale.
func (s *Store) SetItemState(ctx context.Context, id string, state domain.ItemState, reason string) error {
	stale := ""
	if state == domain.StateStale {
		stale = reason
	}
	q := `UPDATE items SET state = ?, stale_reason = ?`
	args := []any{string(state), stale}
	switch state {
	case domain.StateBlocked:
		q += `, block_reason = ?`
		args = append(args, reason)
	case domain.StateFlagged:
		q += `, flag_reason = ?`
		args = append(args, reason)
	}
	res, err := s.db.ExecContext(ctx, q+` WHERE id = ?`, append(args, id)...)
	if err != nil {
		return fmt.Errorf("store: set item state: %w", err)
	}
	return affected(res)
}

// ItemFilter narrows ListItems. Zero fields match everything; a zero Limit is
// no limit.
type ItemFilter struct {
	Types    []domain.ItemType
	States   []domain.ItemState
	Service  string
	SourceID string
	Path     string
	Limit    int
	Offset   int
}

func (f ItemFilter) where() (string, []any) {
	var conds []string
	var args []any
	in := func(col string, n int, add func()) {
		if n == 0 {
			return
		}
		conds = append(conds, col+" IN (?"+strings.Repeat(",?", n-1)+")")
		add()
	}
	in("type", len(f.Types), func() {
		for _, t := range f.Types {
			args = append(args, string(t))
		}
	})
	in("state", len(f.States), func() {
		for _, st := range f.States {
			args = append(args, string(st))
		}
	})
	if f.Service != "" {
		conds = append(conds, "service = ?")
		args = append(args, f.Service)
	}
	if f.SourceID != "" {
		conds = append(conds, "source_id = ?")
		args = append(args, f.SourceID)
	}
	if f.Path != "" {
		conds = append(conds, "path = ?")
		args = append(args, f.Path)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// ListItems returns a page of items, newest first, and the total that match.
func (s *Store) ListItems(ctx context.Context, f ItemFilter) ([]domain.Item, int, error) {
	where, args := f.where()
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM items`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: count items: %w", err)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+itemCols+` FROM items`+where+` ORDER BY created_at DESC, id LIMIT ? OFFSET ?`,
		append(args, limitOrAll(f.Limit), f.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("store: list items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	items := []domain.Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("store: list items: %w", err)
		}
		items = append(items, it)
	}
	return items, total, rows.Err()
}

// CountItemsByState counts items of a type per state.
func (s *Store) CountItemsByState(ctx context.Context, typ domain.ItemType) (map[domain.ItemState]int, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT state, COUNT(*) FROM items WHERE type = ? GROUP BY state`, string(typ))
	if err != nil {
		return nil, fmt.Errorf("store: count items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.ItemState]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, fmt.Errorf("store: count items: %w", err)
		}
		out[domain.ItemState(st)] = n
	}
	return out, rows.Err()
}

// ServiceCount is how many items a service has.
type ServiceCount struct {
	Service string `json:"name"`
	Count   int    `json:"count"`
}

// ServiceCounts counts items of a type and state per service, most first.
func (s *Store) ServiceCounts(ctx context.Context, typ domain.ItemType, state domain.ItemState) ([]ServiceCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT service, COUNT(*) AS n FROM items
		WHERE type = ? AND state = ? GROUP BY service ORDER BY n DESC, service`,
		string(typ), string(state))
	if err != nil {
		return nil, fmt.Errorf("store: service counts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ServiceCount
	for rows.Next() {
		var c ServiceCount
		if err := rows.Scan(&c.Service, &c.Count); err != nil {
			return nil, fmt.Errorf("store: service counts: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ItemsForSource returns a source's items in any of the given states, oldest
// first. Drift uses it to find what a changed file affects.
func (s *Store) ItemsForSource(ctx context.Context, sourceID string, states ...domain.ItemState) ([]domain.Item, error) {
	items, _, err := s.ListItems(ctx, ItemFilter{SourceID: sourceID, States: states})
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return items, nil
}
