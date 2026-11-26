package api

import (
	"net/url"
	"strconv"
)

// Paging of the kept histories (owner-4): the audit log, the approvals'
// decisions, Automation's run history and the backups in the bucket take
// ?limit=&offset= and answer with total, how many rows match the filters,
// which the server applies before paging. The rows are in one order, by
// time then id, so the pages of a list never overlap. A client that sends
// no offset reads from the first row, as before; one that sends no limit
// gets what it got before (defLimit, or every row for 0).

// pageArgs reads ?limit= and ?offset=: a limit that is not a number from 1
// is defLimit (every row when that is 0), one past maxLimit is maxLimit,
// and an offset that is not a number from 0 is 0.
func pageArgs(q url.Values, defLimit, maxLimit int) (limit, offset int) {
	limit = defLimit
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
		limit = n
	}
	if maxLimit > 0 && limit > maxLimit {
		limit = maxLimit
	}
	if n, err := strconv.Atoi(q.Get("offset")); err == nil && n > 0 {
		offset = n
	}
	return limit, offset
}

// pageSlice is the rows of one page: from offset, at most limit of them
// (every one after offset for a limit of 0).
func pageSlice[T any](rows []T, limit, offset int) []T {
	if offset >= len(rows) {
		return []T{}
	}
	rows = rows[offset:]
	if limit > 0 && limit < len(rows) {
		rows = rows[:limit]
	}
	return rows
}
