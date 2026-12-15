package store

import (
	"os"
	"path/filepath"
	"strings"

	"audiliberate/internal/mp4"
)

// ReconcileResult summarizes a library scan.
type ReconcileResult struct {
	Scanned   int `json:"scanned"`
	Linked    int `json:"linked"`
	Unmatched int `json:"unmatched"`
	Missing   int `json:"missing"`
}

// Reconcile links existing .m4b files to DB records by embedded ASIN or by
// normalized title+author, and marks DB records whose files vanished.
func (s *Store) Reconcile(libraryDir string) (ReconcileResult, error) {
	var result ReconcileResult
	books, err := s.ListBooks()
	if err != nil {
		return result, err
	}
	byASIN := map[string]Book{}
	byKey := map[string][]Book{}
	byPath := map[string]Book{}
	linkedASINs := map[string]bool{}
	for _, b := range books {
		byASIN[b.ASIN] = b
		key := MatchKey(b.Title, firstOr(b.Authors, ""))
		byKey[key] = append(byKey[key], b)
		if b.OutputPath != "" {
			byPath[filepath.Clean(b.OutputPath)] = b
		}
	}

	err = filepath.WalkDir(libraryDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".m4b") {
			return nil
		}
		result.Scanned++
		info, err := mp4.ReadInfo(path)
		if err != nil {
			result.Unmatched++
			_ = s.AddUnmatchedFile(path, "", "", "", 0, 0, 0, false)
			return nil
		}
		asin := info.Tags["com.audiliberate:ASIN"]
		if asin == "" {
			asin = info.Tags["ASIN"]
		}
		title := info.Tags["\xa9nam"]
		author := info.Tags["\xa9ART"]
		if author == "" {
			author = info.Tags["aART"]
		}

		if b, ok := byPath[filepath.Clean(path)]; ok {
			if err := s.SetBookPath(b.ASIN, path, info.Bytes, info.Duration, info.Chapters, info.HasCover); err != nil {
				return err
			}
			linkedASINs[b.ASIN] = true
			result.Linked++
			return nil
		}
		if asin != "" {
			if _, ok := byASIN[asin]; ok {
				if err := s.SetBookPath(asin, path, info.Bytes, info.Duration, info.Chapters, info.HasCover); err != nil {
					return err
				}
				linkedASINs[asin] = true
				result.Linked++
				return nil
			}
		}
		key := MatchKey(title, author)
		if matches := byKey[key]; len(matches) == 1 {
			if err := s.SetBookPath(matches[0].ASIN, path, info.Bytes, info.Duration, info.Chapters, info.HasCover); err != nil {
				return err
			}
			linkedASINs[matches[0].ASIN] = true
			result.Linked++
			return nil
		}
		result.Unmatched++
		return s.AddUnmatchedFile(path, title, author, asin, info.Bytes, info.Duration, info.Chapters, info.HasCover)
	})
	if err != nil {
		return result, err
	}

	// Mark DB records whose output file no longer exists.
	for _, b := range books {
		if b.OutputPath == "" || linkedASINs[b.ASIN] {
			continue
		}
		if _, err := os.Stat(b.OutputPath); os.IsNotExist(err) {
			_ = s.MarkBookMissing(b.ASIN)
			result.Missing++
		}
	}
	return result, nil
}

func firstOr(v []string, fallback string) string {
	if len(v) > 0 && v[0] != "" {
		return v[0]
	}
	return fallback
}
