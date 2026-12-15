package storefronturls

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"tabcommerce.io/api/internal/persistence/postgres/sqlc"
)

type redirectGraph struct {
	out map[string]Redirect
	in  map[string]int64
	use map[string]RouteUse
}

// Ignore only the row being replaced, on both sides of the graph.
func (g redirectGraph) check(source, local string, old Redirect) error {
	if source == "/" || source == "/collections/all" {
		return ErrRedirectOccupied
	}
	switch g.use[source] {
	case RouteVacant:
	case RouteCanonical:
		return ErrRedirectOccupied
	default:
		return ErrRedirectUnavailable
	}
	if dup, ok := g.out[source]; ok && dup.ID != old.ID {
		return ErrRedirectOccupied
	}
	previous, _, _ := strings.Cut(old.Target, "?")
	incoming := g.in[source]
	if old.ID != "" && previous == source {
		incoming--
	}
	if incoming > 0 {
		return ErrRedirectChain
	}
	if local == "" {
		return nil
	}
	if local == source {
		return ErrRedirectChain
	}
	if dest, ok := g.out[local]; ok && dest.ID != old.ID {
		return ErrRedirectChain
	}
	if local == "/" || local == "/collections/all" {
		return nil
	}
	switch g.use[local] {
	case RouteVacant, RouteCanonical:
		return nil
	default:
		return ErrRedirectUnavailable
	}
}

func (e RedirectEditor) apply(ctx context.Context, tx pgx.Tx, s RedirectScope, action string, m Mutation, last int64, ref *RedirectResource, partialImport bool) (*ImportReport, int64, error) {
	q := sqlc.New(tx)
	var ids []int64
	var rows []ImportRow
	switch action {
	case "record_alias":
		if ref == nil {
			return nil, last, ErrRedirectInvalid
		}
		if e.Canonicals == nil {
			return nil, last, ErrRedirectUnavailable
		}
		resolved, err := e.Canonicals(ctx, tx, s, []RedirectResource{*ref})
		if err != nil {
			return nil, last, err
		}
		path, known := resolved[*ref]
		if !known {
			return nil, last, ErrRedirectUnavailable
		}
		if path != "" {
			if p, ok := redirectPath(path); !ok || p != path {
				return nil, last, ErrRedirectUnavailable
			}
		}
		rows = []ImportRow{{Source: m.Source, Target: path}}
	case "save":
		if m.Mode != "shopify" {
			return nil, last, ErrRedirectInvalid
		}
		return nil, last, nil
	case "delete":
		if len(m.IDs) < 1 || len(m.IDs) > 250 {
			return nil, last, ErrRedirectInvalid
		}
		for _, raw := range m.IDs {
			id, ok := positiveID(raw)
			if !ok {
				return nil, last, ErrRedirectInvalid
			}
			ids = append(ids, id)
		}
		return nil, last, q.RedirectRemove(ctx, sqlc.RedirectRemoveParams{SourceID: s.SourceID, Ids: ids})
	case "update":
		id, ok := positiveID(m.ID)
		if !ok {
			return nil, last, ErrRedirectInvalid
		}
		ids = []int64{id}
		fallthrough
	case "redirect":
		rows = []ImportRow{{Source: m.Source, Target: m.Target}}
	case "import":
		rows = m.Rows
		if len(rows) < 1 || len(rows) > 500 {
			return nil, last, ErrRedirectInvalid
		}
	default:
		return nil, last, ErrRedirectInvalid
	}
	pathSet := map[string]bool{}
	for _, r := range rows {
		if p, ok := redirectPath(r.Source); ok {
			pathSet[p] = true
		}
		if _, p, ok := redirectTarget(r.Target); ok && p != "" {
			pathSet[p] = true
		}
	}
	paths := slices.Sorted(maps.Keys(pathSet))
	g := redirectGraph{out: map[string]Redirect{}, in: map[string]int64{}}
	if len(paths) > 0 {
		if e.Routes == nil {
			return nil, last, ErrRedirectUnavailable
		}
		var err error
		g.use, err = e.Routes(ctx, tx, s, paths)
		if err != nil {
			return nil, last, err
		}
	}
	candidates, err := q.RedirectCandidates(ctx, sqlc.RedirectCandidatesParams{SourceID: s.SourceID, Paths: paths, Ids: ids})
	if err != nil {
		return nil, last, err
	}
	var update Redirect
	for _, r := range candidates {
		g.out[r.Source] = Redirect(r)
		if action == "update" && r.ID == m.ID {
			update = Redirect(r)
		}
	}
	if action == "update" && update.ID == "" {
		return nil, last, ErrRedirectMissing
	}
	incoming, err := q.RedirectIncoming(ctx, sqlc.RedirectIncomingParams{SourceID: s.SourceID, Paths: paths})
	if err != nil {
		return nil, last, err
	}
	for _, r := range incoming {
		g.in[r.Path] = r.Edges
	}
	var report *ImportReport
	if partialImport {
		report = &ImportReport{Failed: []ImportFailed{}}
	}
	changes := map[string]Redirect{}
	for i, r := range rows {
		from, srcOK := redirectPath(r.Source)
		target, local, dstOK := redirectTarget(r.Target)
		if ref != nil && r.Target == "" {
			dstOK = true
		} // A known absent identity has no outgoing edge.
		old := update
		if report != nil && m.Overwrite {
			old = g.out[from]
		}
		var invalid error
		if !srcOK || !dstOK {
			invalid = ErrRedirectInvalid
		} else {
			invalid = g.check(from, local, old)
		}
		if invalid != nil {
			if report == nil || errors.Is(invalid, ErrRedirectUnavailable) {
				return nil, last, invalid
			}
			source := []rune(r.Source)
			report.Failed = append(report.Failed, ImportFailed{Row: i + 1, Source: string(source[:min(len(source), 1024)]), Error: invalid.Error()})
			continue
		}
		id := old.ID
		if id == "" {
			last++
			id = strconv.FormatInt(last, 10)
			if report != nil {
				report.Created++
			}
		} else {
			delete(g.out, old.Source)
			if oldPath, _, _ := strings.Cut(old.Target, "?"); strings.HasPrefix(oldPath, "/") {
				g.in[oldPath]--
			}
			if report != nil {
				report.Replaced++
			}
		}
		row := Redirect{ID: id, Source: from, Target: target, Kind: "manual", ResourceID: "0"}
		if ref != nil {
			row.Kind, row.ResourceID, row.Target = ref.Kind, ref.ID, ""
		}
		g.out[from] = row
		changes[id] = row
		if local != "" {
			g.in[local]++
		}
	}
	return report, last, putRedirectRows(ctx, q, s, slices.Collect(maps.Values(changes)))
}

func putRedirectRows(ctx context.Context, q *sqlc.Queries, s RedirectScope, rows []Redirect) error {
	if len(rows) == 0 {
		return nil
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	return q.RedirectPutRows(ctx, sqlc.RedirectPutRowsParams{SourceID: s.SourceID, Entries: b})
}
