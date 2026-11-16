package store

import (
	"context"
	"net/url"
	"time"

	"audiliberate/internal/audible"
)

// SyncResult summarizes a library sync.
type SyncResult struct {
	Fetched int
	New     int
	Full    bool
}

// Sync pulls the library into the DB. Incremental syncs ask Audible only for
// items purchased after the last sync (minus a 7-day overlap).
func (s *Store) Sync(ctx context.Context, client *audible.Client, full bool) (SyncResult, error) {
	result := SyncResult{Full: full}
	var before int
	_ = s.db.QueryRow("SELECT COUNT(*) FROM books").Scan(&before)

	extra := url.Values{}
	if !full {
		if last := s.GetMeta("last_library_sync"); last != "" {
			if t, err := time.Parse(time.RFC3339, last); err == nil {
				cutoff := t.AddDate(0, 0, -7).UTC()
				extra.Set("purchased_after", cutoff.Format("2006-01-02T15:04:05.000Z"))
			}
		}
	}

	var all []audible.LibraryItem
	page := 1
	for {
		items, total, err := client.LibraryPage(ctx, page, 1000, "", extra)
		if err != nil {
			return result, err
		}
		all = append(all, items...)
		if len(items) == 0 || len(all) >= total {
			break
		}
		page++
	}
	if err := s.UpsertBooks(all); err != nil {
		return result, err
	}
	result.Fetched = len(all)

	var after int
	_ = s.db.QueryRow("SELECT COUNT(*) FROM books").Scan(&after)
	result.New = after - before

	now := time.Now().UTC().Format(time.RFC3339)
	_ = s.SetMeta("last_library_sync", now)
	if full {
		_ = s.SetMeta("last_full_sync", now)
	}
	return result, nil
}

// SyncParts fetches and stores the AudioPart children of a parent.
func (s *Store) SyncParts(ctx context.Context, client *audible.Client, parentASIN string) ([]audible.LibraryItem, error) {
	children, err := client.Children(ctx, parentASIN, 1000)
	if err != nil {
		return nil, err
	}
	if err := s.UpsertParts(parentASIN, children); err != nil {
		return nil, err
	}
	return children, nil
}
