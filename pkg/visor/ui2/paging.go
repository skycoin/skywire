// Package ui2 pkg/visor/ui2/paging.go c3-vis-core
package ui2

import (
	"slices"
	"strconv"
	"strings"
)

// ListPageSize is how many rows a long list renders at once.
const ListPageSize = 100

// ListQuery is the filter text, sort column and page a long list was asked
// for. The pages send it back with every request that redraws the list.
type ListQuery struct {
	Q    string
	Sort string
	Desc bool
	Page int
	// LabelIDs are the keys and IDs whose label matches Q. Labels are kept in the browser, so
	// ui2.js sends them with the search.
	LabelIDs []string
}

// ParseListQuery reads q, label_ids, sort, desc and page through get, which is usually
// a request's FormValue.
func ParseListQuery(get func(string) string) ListQuery {
	q := ListQuery{Q: strings.TrimSpace(get("q")), Sort: get("sort"), Desc: get("desc") != ""}
	if ids := get("label_ids"); ids != "" {
		q.LabelIDs = strings.Split(ids, ",")
	}
	q.Page, _ = strconv.Atoi(get("page")) //nolint:errcheck
	return q
}

// Match reports whether the filter text is in any of fields, ignoring case, or one of them is
// a key or ID whose label matches.
func (q ListQuery) Match(fields ...string) bool {
	if q.Q == "" {
		return true
	}
	needle := strings.ToLower(q.Q)
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), needle) || slices.Contains(q.LabelIDs, f) {
			return true
		}
	}
	return false
}

// Pager is one page of a filtered list.
type Pager struct {
	ListQuery
	Total int
	Size  int
}

// Paginate keeps the rows of the page q asks for, moving an out of range page
// to the nearest one.
func Paginate[T any](rows []T, q ListQuery, size int) ([]T, Pager) {
	p := Pager{ListQuery: q, Total: len(rows), Size: size}
	p.Page = min(max(p.Page, 1), p.Pages())
	return rows[max(p.From()-1, 0):p.To()], p
}

// Pages is the number of pages, at least one.
func (p Pager) Pages() int {
	if p.Size <= 0 || p.Total == 0 {
		return 1
	}
	return (p.Total + p.Size - 1) / p.Size
}

// From is the 1 based index of the page's first row, 0 for an empty list.
func (p Pager) From() int {
	if p.Total == 0 {
		return 0
	}
	return (p.Page-1)*p.Size + 1
}

// To is the 1 based index of the page's last row.
func (p Pager) To() int {
	if p.Size <= 0 {
		return p.Total
	}
	return min(p.Page*p.Size, p.Total)
}

func (p Pager) pageVals(page int) string {
	return `{"page":"` + strconv.Itoa(page) + `"}`
}

// sortVals asks for the list sorted by key, flipping the direction when it
// already is.
func (p Pager) sortVals(key string) string {
	desc := ""
	if p.Sort == key && !p.Desc {
		desc = "1"
	}
	return `{"sort":"` + jsonSafe(key) + `","desc":"` + desc + `","page":"1"}`
}

func (p Pager) sortIcon(key string) string {
	switch {
	case p.Sort != key:
		return ""
	case p.Desc:
		return "arrow_downward"
	}
	return "arrow_upward"
}

func (p Pager) ariaSort(key string) string {
	switch {
	case p.Sort != key:
		return "none"
	case p.Desc:
		return "descending"
	}
	return "ascending"
}

// sortBy orders rows by the column named in q, using keys, a map from column
// to a comparison. An unknown column keeps the order.
func sortBy[T any](rows []T, q ListQuery, keys map[string]func(a, b T) int) {
	c, ok := keys[q.Sort]
	if !ok {
		return
	}
	slices.SortStableFunc(rows, func(a, b T) int {
		if q.Desc {
			return c(b, a)
		}
		return c(a, b)
	})
}
