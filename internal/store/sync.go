package store

import (
	"context"
	"net/url"
	"time"

	"audiliberate/internal/audible"
)

// SyncResult summarizes a library sync.
type SyncResult struct {
	Fetched int  `json:"fetched"`
	New     int  `json:"new"`
	Full    bool `json:"full"`
}

// Sync pulls the library into the DB. Incremental syncs ask Audible only for
// items purchased after the last sync (minus a 7-day overlap).
func (s *Store) Sync(ctx context.Context, client *audible.Client, full bool) (SyncResult, error) {
	result := SyncResult{Full: full}
	var before int
	_ = s.db.QueryRow("SELECT COUNT(*) FROM books").Scan(&before)

	extra := url.Values{"sort_by": {"-PurchaseDate"}}
	if !full {
		if last := s.GetMeta("last_library_sync"); last != "" {
			if t, err := time.Parse(time.RFC3339, last); err == nil {
				cutoff := t.AddDate(0, 0, -7).UTC()
				extra.Set("purchased_after", cutoff.Format("2006-01-02T15:04:05.000Z"))
			}
		}
	}

	const pageSize = 1000
	var all []audible.LibraryItem
	seen := make(map[string]struct{})
	total := -1
	for page := 1; ; page++ {
		items, pageTotal, err := client.LibraryPage(ctx, page, pageSize, "", extra)
		if err != nil {
			return result, err
		}
		if pageTotal >= 0 {
			total = pageTotal
		}
		newOnPage := 0
		for _, it := range items {
			if it.ASIN != "" {
				if _, ok := seen[it.ASIN]; ok {
					continue
				}
				seen[it.ASIN] = struct{}{}
			}
			all = append(all, it)
			newOnPage++
		}
		if len(items) == 0 || (total >= 0 && len(all) >= total) || (page > 1 && newOnPage == 0) || page >= 100 {
			break
		}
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

// SyncRecent fetches the most recently added/purchased items from Audible and
// upserts them into the database without pulling the entire historical catalog.
func (s *Store) SyncRecent(ctx context.Context, client *audible.Client, limit int) (SyncResult, error) {
	var result SyncResult
	var before int
	_ = s.db.QueryRow("SELECT COUNT(*) FROM books").Scan(&before)

	items, err := client.RecentLibrary(ctx, limit)
	if err != nil {
		return result, err
	}
	if err := s.UpsertBooks(items); err != nil {
		return result, err
	}
	result.Fetched = len(items)

	var after int
	_ = s.db.QueryRow("SELECT COUNT(*) FROM books").Scan(&after)
	result.New = after - before

	_ = s.SetMeta("last_library_sync", time.Now().UTC().Format(time.RFC3339))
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
