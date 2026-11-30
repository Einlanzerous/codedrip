package review

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Einlanzerous/codedrip/internal/domain"
	"github.com/Einlanzerous/codedrip/internal/store"
)

const (
	recallWindow = 30 * 24 * time.Hour
	// driftWindow is how far back the drift list looks.
	driftWindow = 30 * 24 * time.Hour
	driftLimit  = 10
	// secondsPerCard is the estimate behind today's "minutes".
	secondsPerCard = 45
	recentEvents   = 6
	fadingConcepts = 3
	focusServices  = 2
)

// DueCounts is the session size: due reviews plus the new cards the daily
// limit lets in.
type DueCounts struct {
	Total  int `json:"total"`
	Review int `json:"review"`
	New    int `json:"new"`
}

// GridRow is one service of the mastery grid. Cells follow domain.Domains.
type GridRow struct {
	Service string `json:"service"`
	// A cell is the mean retrievability of the service+domain's approved cards
	// that have been reviewed, or null when there are none to average: no
	// approved cards at all (a gap), or only cards never reviewed (those are
	// counted as new in due, and have no retrievability yet).
	Cells []*float64 `json:"cells"`
}

// Drift is a file that changed under cards that quote it.
type Drift struct {
	SourceID string    `json:"source_id"`
	Path     string    `json:"path"`
	OldSHA   string    `json:"old_sha"`
	NewSHA   string    `json:"new_sha"`
	Cards    int       `json:"cards"`
	Concepts []string  `json:"concepts"`
	At       time.Time `json:"at"`
}

// Authorship is a source's AI co-authored commit share.
type Authorship struct {
	SourceID     string `json:"source_id"`
	Service      string `json:"service"`
	AICommits    int    `json:"ai_commits"`
	TotalCommits int    `json:"total_commits"`
}

// Stats is GET /api/v1/stats.
type Stats struct {
	Due          DueCounts    `json:"due"`
	Recall30d    *float64     `json:"recall_30d"`
	TargetRecall float64      `json:"target_recall"`
	Concepts     int          `json:"concepts"`
	Services     int          `json:"services"`
	Stale        int          `json:"stale"`
	Domains      []string     `json:"domains"`
	Grid         []GridRow    `json:"grid"`
	Drift        []Drift      `json:"drift"`
	Authorship   []Authorship `json:"authorship"`
	Gaps         []struct{}   `json:"gaps"`
}

// mean returns the average of vs, or nil when there are none.
func mean(vs []float64) *float64 {
	if len(vs) == 0 {
		return nil
	}
	sum := 0.0
	for _, v := range vs {
		sum += v
	}
	m := sum / float64(len(vs))
	return &m
}

// retrievabilities maps each approved card that has a schedule to its
// retrievability at the snapshot's time.
func (s *Service) retrievabilities(sn *snapshot) map[string]float64 {
	out := make(map[string]float64, len(sn.sched))
	for _, it := range sn.cards {
		if sch, ok := sn.sched[it.ID]; ok {
			out[it.ID] = s.Retrievability(sch, sn.now)
		}
	}
	return out
}

// recall30d is the share of the last 30 days' reviews not rated again. Each
// card's first review is left out: it is the first sight of the card, not a
// test of memory. Nil when nothing qualifies.
func recall30d(sn *snapshot) *float64 {
	since := sn.now.Add(-recallWindow)
	total, kept := 0, 0
	for _, r := range sn.reviews {
		if r.ReviewedAt.Before(since) || r.ReviewedAt.After(sn.now) || sn.first[r.CardID].ID == r.ID {
			continue
		}
		total++
		if r.Rating != domain.Again {
			kept++
		}
	}
	if total == 0 {
		return nil
	}
	v := float64(kept) / float64(total)
	return &v
}

func (s *Service) dueCounts(ses session) DueCounts {
	return DueCounts{Total: len(ses.due) + len(ses.new), Review: len(ses.due), New: len(ses.new)}
}

// Stats derives the learning statistics at now.
func (s *Service) Stats(ctx context.Context, userID string, now time.Time) (Stats, error) {
	sn, err := s.load(ctx, userID, now)
	if err != nil {
		return Stats{}, err
	}
	byState, err := s.st.CountItemsByState(ctx, domain.TypeCard)
	if err != nil {
		return Stats{}, err
	}
	sources, err := s.st.ListSources(ctx)
	if err != nil {
		return Stats{}, err
	}
	drift, err := s.drift(ctx, sn.now)
	if err != nil {
		return Stats{}, err
	}
	rv := s.retrievabilities(sn)

	concepts := map[string]bool{}
	services := map[string]bool{}
	// cells[service][domain] collects retrievabilities; a service is present
	// as soon as it has an approved card.
	cells := map[string]map[string][]float64{}
	for _, it := range sn.cards {
		if it.Concept != "" {
			concepts[it.Concept] = true
		}
		services[it.Service] = true
		if cells[it.Service] == nil {
			cells[it.Service] = map[string][]float64{}
		}
		if r, ok := rv[it.ID]; ok {
			cells[it.Service][it.Domain] = append(cells[it.Service][it.Domain], r)
		}
	}
	names := make([]string, 0, len(services))
	for n := range services {
		names = append(names, n)
	}
	sort.Slice(names, func(i, k int) bool {
		a, b := strings.ToLower(names[i]), strings.ToLower(names[k])
		if a != b {
			return a < b
		}
		return names[i] < names[k]
	})
	grid := make([]GridRow, 0, len(names))
	for _, n := range names {
		row := GridRow{Service: n, Cells: make([]*float64, len(domain.Domains))}
		for i, d := range domain.Domains {
			row.Cells[i] = mean(cells[n][d])
		}
		grid = append(grid, row)
	}

	auth := make([]Authorship, 0, len(sources))
	for _, src := range sources {
		auth = append(auth, Authorship{SourceID: src.ID, Service: src.Service, AICommits: src.AICommits, TotalCommits: src.TotalCommits})
	}
	share := func(a Authorship) float64 {
		if a.TotalCommits == 0 {
			return 0
		}
		return float64(a.AICommits) / float64(a.TotalCommits)
	}
	sort.SliceStable(auth, func(i, k int) bool {
		if si, sk := share(auth[i]), share(auth[k]); si != sk {
			return si > sk
		}
		return auth[i].SourceID < auth[k].SourceID
	})

	return Stats{
		Due:          s.dueCounts(s.plan(sn)),
		Recall30d:    recall30d(sn),
		TargetRecall: s.settings.TargetRecall,
		Concepts:     len(concepts),
		Services:     len(services),
		Stale:        byState[domain.StateStale],
		Domains:      domain.Domains,
		Grid:         grid,
		Drift:        drift,
		Authorship:   auth,
		Gaps:         []struct{}{},
	}, nil
}

// drift lists recent drift events that still matter: the newest event per
// file, joined to the cards that are stale on that file now. An event whose
// cards have all since been re-verified, regenerated or rejected is dropped.
func (s *Service) drift(ctx context.Context, now time.Time) ([]Drift, error) {
	events, err := s.st.ListEvents(ctx, now.Add(-driftWindow), 0)
	if err != nil {
		return nil, err
	}
	stale := map[string][]domain.Item{} // by source id
	seen := map[string]bool{}
	out := []Drift{}
	for _, e := range events { // newest first
		key := e.SourceID + "\x00" + e.Path
		if e.Kind != "drift" || seen[key] {
			continue
		}
		seen[key] = true
		items, ok := stale[e.SourceID]
		if !ok {
			if items, err = s.st.ItemsForSource(ctx, e.SourceID, domain.StateStale); err != nil {
				return nil, err
			}
			stale[e.SourceID] = items
		}
		cards := 0
		cs := map[string]bool{}
		for _, it := range items {
			if it.Type == domain.TypeCard && it.Excerpt.Path == e.Path {
				cards++
				if it.Concept != "" {
					cs[it.Concept] = true
				}
			}
		}
		if cards == 0 {
			continue
		}
		out = append(out, Drift{
			SourceID: e.SourceID, Path: e.Path, OldSHA: e.OldSHA, NewSHA: e.NewSHA,
			Cards: cards, Concepts: sortedKeys(cs), At: e.At,
		})
		if len(out) == driftLimit {
			break
		}
	}
	return out, nil
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TriageCounts is the size of each Triage queue across facts and cards.
type TriageCounts struct {
	Proposed int `json:"proposed"`
	Stale    int `json:"stale"`
	Flagged  int `json:"flagged"`
}

// TodayDue is the session summary on the Today screen.
type TodayDue struct {
	Total   int      `json:"total"`
	Review  int      `json:"review"`
	New     int      `json:"new"`
	Stale   int      `json:"stale"`
	Minutes int      `json:"minutes"`
	Focus   []string `json:"focus"`
}

// Recent is one event on the Today screen.
type Recent struct {
	Service string    `json:"service"`
	At      time.Time `json:"at"`
	Text    string    `json:"text"`
}

// Fading is a concept the owner is forgetting.
type Fading struct {
	Concept  string   `json:"concept"`
	Recall   float64  `json:"recall"`
	Services []string `json:"services"`
}

// Today is GET /api/v1/today.
type Today struct {
	Date      string               `json:"date"`
	FactCount int                  `json:"fact_count"`
	Services  []store.ServiceCount `json:"services"`
	Due       TodayDue             `json:"due"`
	Triage    TriageCounts         `json:"triage"`
	Recall30d *float64             `json:"recall_30d"`
	Recent    []Recent             `json:"recent"`
	Fading    []Fading             `json:"fading"`
}

// Today derives the Today screen's numbers at now. The date is the local day.
func (s *Service) Today(ctx context.Context, userID string, now time.Time) (Today, error) {
	sn, err := s.load(ctx, userID, now)
	if err != nil {
		return Today{}, err
	}
	services, err := s.st.ServiceCounts(ctx, domain.TypeFact, domain.StateApproved)
	if err != nil {
		return Today{}, err
	}
	facts := 0
	for _, c := range services {
		facts += c.Count
	}
	if services == nil {
		services = []store.ServiceCount{}
	}
	var tri TriageCounts
	var stale int
	for _, typ := range []domain.ItemType{domain.TypeFact, domain.TypeCard} {
		by, err := s.st.CountItemsByState(ctx, typ)
		if err != nil {
			return Today{}, err
		}
		tri.Proposed += by[domain.StateProposed] + by[domain.StateBlocked]
		tri.Stale += by[domain.StateStale]
		tri.Flagged += by[domain.StateFlagged]
		if typ == domain.TypeCard {
			stale = by[domain.StateStale]
		}
	}
	events, err := s.st.ListEvents(ctx, time.Time{}, recentEvents)
	if err != nil {
		return Today{}, err
	}
	recent := make([]Recent, 0, len(events))
	for _, e := range events {
		recent = append(recent, Recent{Service: e.Service, At: e.At, Text: e.Text})
	}

	ses := s.plan(sn)
	counts := s.dueCounts(ses)
	perService := map[string]int{}
	for _, e := range ses.due {
		perService[e.item.Service]++
	}
	for _, it := range ses.new {
		perService[it.Service]++
	}
	return Today{
		Date:      now.In(s.loc).Format("2006-01-02"),
		FactCount: facts,
		Services:  services,
		Due: TodayDue{
			Total: counts.Total, Review: counts.Review, New: counts.New, Stale: stale,
			Minutes: int(math.Ceil(float64(counts.Total*secondsPerCard) / 60)),
			Focus:   topServices(perService, focusServices),
		},
		Triage:    tri,
		Recall30d: recall30d(sn),
		Recent:    recent,
		Fading:    s.fading(sn),
	}, nil
}

// topServices returns up to n services with the most due cards, ties by name.
func topServices(counts map[string]int, n int) []string {
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Slice(names, func(i, k int) bool {
		if counts[names[i]] != counts[names[k]] {
			return counts[names[i]] > counts[names[k]]
		}
		return names[i] < names[k]
	})
	return names[:min(n, len(names))]
}

// fading is the concepts with the lowest mean retrievability among reviewed
// cards, lowest first.
func (s *Service) fading(sn *snapshot) []Fading {
	rv := s.retrievabilities(sn)
	type acc struct {
		rs       []float64
		services map[string]bool
	}
	by := map[string]*acc{}
	for _, it := range sn.cards {
		r, ok := rv[it.ID]
		if !ok || it.Concept == "" {
			continue
		}
		a := by[it.Concept]
		if a == nil {
			a = &acc{services: map[string]bool{}}
			by[it.Concept] = a
		}
		a.rs = append(a.rs, r)
		a.services[it.Service] = true
	}
	out := make([]Fading, 0, len(by))
	for c, a := range by {
		out = append(out, Fading{Concept: c, Recall: *mean(a.rs), Services: sortedKeys(a.services)})
	}
	sort.Slice(out, func(i, k int) bool {
		if out[i].Recall != out[k].Recall {
			return out[i].Recall < out[k].Recall
		}
		return out[i].Concept < out[k].Concept
	})
	return out[:min(fadingConcepts, len(out))]
}

// Concept is one concept of the deck in one service and domain.
type Concept struct {
	Concept string   `json:"concept"`
	Service string   `json:"service"`
	Domain  string   `json:"domain"`
	Cards   int      `json:"cards"`
	Recall  *float64 `json:"recall"`
}

// Concepts lists the approved cards' concepts, grouped by concept, service and
// domain. Recall is the mean retrievability of the group's reviewed cards, null
// when none has been reviewed.
func (s *Service) Concepts(ctx context.Context, userID string, now time.Time) ([]Concept, error) {
	sn, err := s.load(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	rv := s.retrievabilities(sn)
	type key struct{ concept, service, domain string }
	type acc struct {
		cards int
		rs    []float64
	}
	by := map[key]*acc{}
	for _, it := range sn.cards {
		if it.Concept == "" {
			continue
		}
		k := key{it.Concept, it.Service, it.Domain}
		a := by[k]
		if a == nil {
			a = &acc{}
			by[k] = a
		}
		a.cards++
		if r, ok := rv[it.ID]; ok {
			a.rs = append(a.rs, r)
		}
	}
	out := make([]Concept, 0, len(by))
	for k, a := range by {
		out = append(out, Concept{Concept: k.concept, Service: k.service, Domain: k.domain, Cards: a.cards, Recall: mean(a.rs)})
	}
	sort.Slice(out, func(i, k int) bool {
		a, b := out[i], out[k]
		if a.Concept != b.Concept {
			return a.Concept < b.Concept
		}
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		return a.Domain < b.Domain
	})
	return out, nil
}
