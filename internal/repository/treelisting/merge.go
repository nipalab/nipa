package treelisting

import (
	"fmt"
	"slices"
	"strings"
)

// Merge returns the entries of l changed by puts and deletes, in name order:
// a put replaces the entry of its name (whatever its kind) or adds one, and a
// delete drops an entry of l. Everything else is carried over as stored. The
// listing is decoded once (Decode) and the changes are merged into it by
// name, so the cost is the decode plus a copy of the entries, whatever the
// number of changes.
//
// puts and deletes may come in any order. A name put twice, deleted twice,
// both put and deleted, or deleted without being an entry of l is an error
// wrapping ErrInvalidEntry: the caller describes a change against this
// listing, and a change that does not fit it is a bug, not something to
// repair. A nil l is the empty listing. The result is not validated beyond
// that; Encode it to check the put entries.
func (l *Listing) Merge(puts []Entry, deletes []string) ([]Entry, error) {
	var base []Entry
	if l != nil {
		var err error
		if base, err = l.Decode(); err != nil {
			return nil, err
		}
	}
	return MergeEntries(base, puts, deletes)
}

// MergeEntries is Merge over entries already decoded (sorted by name with
// unique names, as Decode returns them).
func MergeEntries(base, puts []Entry, deletes []string) ([]Entry, error) {
	sortedPuts := puts
	if !slices.IsSortedFunc(puts, compareEntries) {
		sortedPuts = slices.Clone(puts)
		SortEntries(sortedPuts)
	}
	for i := 1; i < len(sortedPuts); i++ {
		if sortedPuts[i].Name == sortedPuts[i-1].Name {
			return nil, fmt.Errorf("%w: %q is put twice", ErrInvalidEntry, sortedPuts[i].Name)
		}
	}
	sortedDeletes := deletes
	if !slices.IsSorted(deletes) {
		sortedDeletes = slices.Clone(deletes)
		slices.Sort(sortedDeletes)
	}
	for i := 1; i < len(sortedDeletes); i++ {
		if sortedDeletes[i] == sortedDeletes[i-1] {
			return nil, fmt.Errorf("%w: %q is deleted twice", ErrInvalidEntry, sortedDeletes[i])
		}
	}

	out := make([]Entry, 0, max(0, len(base)+len(sortedPuts)-len(sortedDeletes)))
	p, d := 0, 0
	for i := range base {
		name := base[i].Name
		for p < len(sortedPuts) && sortedPuts[p].Name < name {
			if d < len(sortedDeletes) && sortedDeletes[d] == sortedPuts[p].Name {
				return nil, fmt.Errorf("%w: %q is both put and deleted", ErrInvalidEntry, sortedPuts[p].Name)
			}
			out = append(out, sortedPuts[p])
			p++
		}
		if d < len(sortedDeletes) && sortedDeletes[d] < name {
			return nil, fmt.Errorf("%w: deleted %q is not in the listing", ErrInvalidEntry, sortedDeletes[d])
		}
		deleted := d < len(sortedDeletes) && sortedDeletes[d] == name
		put := p < len(sortedPuts) && sortedPuts[p].Name == name
		switch {
		case deleted && put:
			return nil, fmt.Errorf("%w: %q is both put and deleted", ErrInvalidEntry, name)
		case deleted:
			d++
		case put:
			out = append(out, sortedPuts[p])
			p++
		default:
			out = append(out, base[i])
		}
	}
	if d < len(sortedDeletes) {
		return nil, fmt.Errorf("%w: deleted %q is not in the listing", ErrInvalidEntry, sortedDeletes[d])
	}
	return append(out, sortedPuts[p:]...), nil
}

func compareEntries(a, b Entry) int { return strings.Compare(a.Name, b.Name) }
