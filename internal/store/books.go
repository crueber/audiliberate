package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"audiliberate/internal/audible"
)

// Book processing status values stored in books.status.
const (
	StatusNew        = "new"
	StatusDownloaded = "downloaded"
	StatusConverted  = "converted"
	StatusDone       = "done"
	StatusFailed     = "failed"
	StatusMissing    = "missing"
)

// Book is one library title or merged multipart parent.
type Book struct {
	ASIN               string
	ParentASIN         string
	Title              string
	Subtitle           string
	Authors            []string
	Narrators          []string
	SeriesTitle        string
	SeriesSequence     string
	Publisher          string
	Description        string
	Copyright          string
	Genre              string
	ReleaseDate        string
	PurchaseDate       string
	DateAdded          string
	RuntimeMin         int
	DeliveryType       string
	ContentType        string
	IsAYCE             bool
	Codecs             []audible.Codec
	CoverURL           string
	PDFURL             string
	Status             string
	StagedSourcePath   string
	StagedVoucherPath  string
	StagedCoverPath    string
	StagedChaptersPath string
	StagedPDFPath      string
	StagedM4BPath      string
	StagedMode         string
	OutputPath         string
	OutputPDFPath      string
	OutputBytes        int64
	Duration           float64
	Chapters           int
	HasCover           bool
	HasPDF             bool
	Mode               string
	Error              string
	FirstSeenAt        time.Time
	LastSeenAt         time.Time
	UpdatedAt          time.Time
}

// Part is one AudioPart of a MultiPartBook.
type Part struct {
	ParentASIN string
	ASIN       string
	Index      int
	RuntimeMin int
	Status     string
	SourcePath string
	OutputPath string
	Bytes      int64
	Error      string
	UpdatedAt  time.Time
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// FromItem converts an API item into a Book.
func FromItem(it audible.LibraryItem) Book {
	seriesTitle, seriesSeq := it.FirstSeries()
	return Book{
		ASIN:           it.ASIN,
		ParentASIN:     it.ASIN,
		Title:          it.Title,
		Subtitle:       it.Subtitle,
		Authors:        it.AuthorNames(),
		Narrators:      it.NarratorNames(),
		SeriesTitle:    seriesTitle,
		SeriesSequence: seriesSeq,
		Publisher:      it.PublisherName,
		Description:    it.DescriptionText(),
		Copyright:      it.Copyright,
		Genre:          it.GenreName(),
		ReleaseDate:    it.ReleaseDate,
		PurchaseDate:   it.PurchaseDate,
		DateAdded:      it.LibraryStatus.DateAdded,
		RuntimeMin:     it.RuntimeLengthMin,
		DeliveryType:   it.ContentDeliveryType,
		ContentType:    it.ContentType,
		IsAYCE:         it.IsAYCE,
		Codecs:         it.AvailableCodecs,
		CoverURL:       it.CoverURLForSize(),
		PDFURL:         it.PDFURL,
		Status:         "new",
	}
}

// ToItem converts a stored book back into the API shape for the pipeline.
func (b Book) ToItem() audible.LibraryItem {
	it := audible.LibraryItem{
		ASIN:                 b.ASIN,
		Title:                b.Title,
		Subtitle:             b.Subtitle,
		PurchaseDate:         b.PurchaseDate,
		ContentDeliveryType:  b.DeliveryType,
		ContentType:          b.ContentType,
		RuntimeLengthMin:     b.RuntimeMin,
		IsAYCE:               b.IsAYCE,
		AvailableCodecs:      b.Codecs,
		PDFURL:               b.PDFURL,
		PublisherName:        b.Publisher,
		MerchandisingSummary: b.Description,
		Copyright:            b.Copyright,
		ReleaseDate:          b.ReleaseDate,
		ImageURL:             b.CoverURL,
	}
	for _, a := range b.Authors {
		it.Authors = append(it.Authors, audible.Name{Name: a})
	}
	for _, n := range b.Narrators {
		it.Narrators = append(it.Narrators, audible.Name{Name: n})
	}
	if b.SeriesTitle != "" {
		it.Series = []audible.Series{{Title: b.SeriesTitle, Sequence: b.SeriesSequence}}
	}
	if b.Genre != "" {
		it.Genres = []audible.Genre{{Name: b.Genre}}
	}
	it.LibraryStatus.DateAdded = b.DateAdded
	return it
}

// UpsertBooks inserts/updates library metadata without clobbering local status.
func (s *Store) UpsertBooks(items []audible.LibraryItem) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	for _, it := range items {
		b := FromItem(it)
		authors, _ := json.Marshal(b.Authors)
		narrators, _ := json.Marshal(b.Narrators)
		codecs, _ := json.Marshal(b.Codecs)
		raw, _ := json.Marshal(it)
		_, err := tx.Exec(`
			INSERT INTO books(
				asin, parent_asin, title, subtitle, authors_json, narrators_json,
				series_title, series_sequence, publisher, description, copyright, genre,
				release_date, purchase_date, date_added, runtime_min, delivery_type,
				content_type, is_ayce, codecs_json, cover_url, pdf_url, raw_json,
				status, first_seen_at, last_seen_at, updated_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'new',?,?,?)
			ON CONFLICT(asin) DO UPDATE SET
				parent_asin=excluded.parent_asin,
				title=excluded.title,
				subtitle=excluded.subtitle,
				authors_json=excluded.authors_json,
				narrators_json=excluded.narrators_json,
				series_title=excluded.series_title,
				series_sequence=excluded.series_sequence,
				publisher=excluded.publisher,
				description=excluded.description,
				copyright=excluded.copyright,
				genre=excluded.genre,
				release_date=excluded.release_date,
				purchase_date=excluded.purchase_date,
				date_added=excluded.date_added,
				runtime_min=excluded.runtime_min,
				delivery_type=excluded.delivery_type,
				content_type=excluded.content_type,
				is_ayce=excluded.is_ayce,
				codecs_json=excluded.codecs_json,
				cover_url=excluded.cover_url,
				pdf_url=excluded.pdf_url,
				raw_json=excluded.raw_json,
				last_seen_at=excluded.last_seen_at,
				updated_at=excluded.updated_at`,
			b.ASIN, b.ParentASIN, b.Title, b.Subtitle, string(authors), string(narrators),
			b.SeriesTitle, b.SeriesSequence, b.Publisher, b.Description, b.Copyright, b.Genre,
			b.ReleaseDate, b.PurchaseDate, b.DateAdded, b.RuntimeMin, b.DeliveryType,
			b.ContentType, boolInt(b.IsAYCE), string(codecs), b.CoverURL, b.PDFURL, string(raw),
			ts, ts, ts,
		)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertParts stores AudioPart children for a multipart parent.
func (s *Store) UpsertParts(parentASIN string, items []audible.LibraryItem) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := now()
	for i, it := range items {
		codecs, _ := json.Marshal(it.AvailableCodecs)
		_, err := tx.Exec(`
			INSERT INTO parts(parent_asin, asin, part_index, runtime_min, title, subtitle, codecs_json, status, updated_at)
			VALUES(?,?,?,?,?,?,?,'new',?)
			ON CONFLICT(parent_asin, asin) DO UPDATE SET
				part_index=excluded.part_index,
				runtime_min=excluded.runtime_min,
				title=excluded.title,
				subtitle=excluded.subtitle,
				codecs_json=excluded.codecs_json,
				updated_at=excluded.updated_at`,
			parentASIN, it.ASIN, i+1, it.RuntimeLengthMin, it.Title, it.Subtitle, string(codecs), ts)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PartItems returns stored AudioPart items without another API call.
func (s *Store) PartItems(parentASIN string) ([]audible.LibraryItem, error) {
	rows, err := s.db.Query(`SELECT asin, part_index, runtime_min, title, subtitle, codecs_json
		FROM parts WHERE parent_asin = ? ORDER BY part_index`, parentASIN)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []audible.LibraryItem
	for rows.Next() {
		var (
			asin, title, subtitle, codecs sql.NullString
			idx, runtime                  int
		)
		if err := rows.Scan(&asin, &idx, &runtime, &title, &subtitle, &codecs); err != nil {
			return nil, err
		}
		it := audible.LibraryItem{
			ASIN:                asin.String,
			Title:               title.String,
			Subtitle:            subtitle.String,
			RuntimeLengthMin:    runtime,
			ContentDeliveryType: "AudioPart",
			ContentType:         "Product",
		}
		_ = json.Unmarshal([]byte(codecs.String), &it.AvailableCodecs)
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountBooks returns the number of stored books.
func (s *Store) CountBooks() int {
	var n int
	_ = s.db.QueryRow("SELECT COUNT(*) FROM books").Scan(&n)
	return n
}

// CountLibraryBooks returns the number of stored non-podcast books.
func (s *Store) CountLibraryBooks() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM books WHERE COALESCE(content_type,'') != 'Podcast' AND COALESCE(delivery_type,'') != 'PodcastParent'`).Scan(&n)
	return n
}

const bookSelectCols = `asin, parent_asin, title, subtitle, authors_json,
	narrators_json, series_title, series_sequence, publisher, description, copyright,
	genre, release_date, purchase_date, date_added, runtime_min, delivery_type,
	content_type, is_ayce, codecs_json, cover_url, pdf_url, status,
	staged_source_path, staged_voucher_path, staged_cover_path, staged_chapters_path, staged_pdf_path,
	staged_m4b_path, staged_mode,
	output_path, output_pdf_path, output_bytes, duration, chapters, has_cover, has_pdf, mode, error, first_seen_at,
	last_seen_at, updated_at`

// ListBooks returns all parent/single books, newest purchase first.
func (s *Store) ListBooks() ([]Book, error) {
	rows, err := s.db.Query(`SELECT ` + bookSelectCols + ` FROM books ORDER BY purchase_date DESC, title`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBooks(rows)
}

// ListRecentBooks returns non-podcast books ordered most recently added first.
// When limit > 0, at most limit rows are returned; when search is non-empty,
// matches title, authors, series, or ASIN case-insensitively.
func (s *Store) ListRecentBooks(limit int, search string) ([]Book, error) {
	query := `SELECT ` + bookSelectCols + ` FROM books
		WHERE COALESCE(content_type,'') != 'Podcast' AND COALESCE(delivery_type,'') != 'PodcastParent'`
	var args []any
	if q := strings.ToLower(strings.TrimSpace(search)); q != "" {
		like := "%" + escapeLike(q) + "%"
		query += ` AND (LOWER(COALESCE(title,'')) LIKE ? ESCAPE '\'
			OR LOWER(COALESCE(authors_json,'')) LIKE ? ESCAPE '\'
			OR LOWER(COALESCE(series_title,'')) LIKE ? ESCAPE '\'
			OR LOWER(asin) LIKE ? ESCAPE '\')`
		args = append(args, like, like, like, like)
	}
	query += ` ORDER BY MAX(COALESCE(date_added,''), COALESCE(purchase_date,'')) DESC, COALESCE(purchase_date,'') DESC, title ASC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBooks(rows)
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func scanBooks(rows *sql.Rows) ([]Book, error) {
	var out []Book
	for rows.Next() {
		b, err := scanBook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// GetBook returns one book or sql.ErrNoRows.
func (s *Store) GetBook(asin string) (Book, error) {
	row := s.db.QueryRow(`SELECT `+bookSelectCols+` FROM books WHERE asin = ?`, asin)
	return scanBook(row)
}

type scanner interface {
	Scan(dest ...any) error
}

func scanBook(sc scanner) (Book, error) {
	var (
		b                                      Book
		authors, narrators, codecs             sql.NullString
		seriesTitle, seriesSeq                 sql.NullString
		publisher, description, copyr          sql.NullString
		genre, releaseDate, purchase           sql.NullString
		dateAdded, delivery, ctype             sql.NullString
		coverURL, pdfURL                       sql.NullString
		stagedSrc, stagedVoucher               sql.NullString
		stagedCover, stagedChapters, stagedPDF sql.NullString
		stagedM4B, stagedMode                  sql.NullString
		outputPath, outputPDF, mode, errText   sql.NullString
		outputBytes, chapters                  sql.NullInt64
		duration                               sql.NullFloat64
		isAYCE, hasCover, hasPDF               sql.NullInt64
		firstSeen, lastSeen, updated           string
	)
	err := sc.Scan(
		&b.ASIN, &b.ParentASIN, &b.Title, &b.Subtitle, &authors, &narrators,
		&seriesTitle, &seriesSeq, &publisher, &description, &copyr, &genre,
		&releaseDate, &purchase, &dateAdded, &b.RuntimeMin, &delivery, &ctype,
		&isAYCE, &codecs, &coverURL, &pdfURL, &b.Status,
		&stagedSrc, &stagedVoucher, &stagedCover, &stagedChapters, &stagedPDF,
		&stagedM4B, &stagedMode,
		&outputPath, &outputPDF, &outputBytes, &duration, &chapters, &hasCover, &hasPDF, &mode, &errText,
		&firstSeen, &lastSeen, &updated,
	)
	if err != nil {
		return b, err
	}
	_ = json.Unmarshal([]byte(authors.String), &b.Authors)
	_ = json.Unmarshal([]byte(narrators.String), &b.Narrators)
	_ = json.Unmarshal([]byte(codecs.String), &b.Codecs)
	b.SeriesTitle = seriesTitle.String
	b.SeriesSequence = seriesSeq.String
	b.Publisher = publisher.String
	b.Description = description.String
	b.Copyright = copyr.String
	b.Genre = genre.String
	b.ReleaseDate = releaseDate.String
	b.PurchaseDate = purchase.String
	b.DateAdded = dateAdded.String
	b.DeliveryType = delivery.String
	b.ContentType = ctype.String
	b.IsAYCE = isAYCE.Int64 != 0
	b.CoverURL = coverURL.String
	b.PDFURL = pdfURL.String
	b.StagedSourcePath = stagedSrc.String
	b.StagedVoucherPath = stagedVoucher.String
	b.StagedCoverPath = stagedCover.String
	b.StagedChaptersPath = stagedChapters.String
	b.StagedPDFPath = stagedPDF.String
	b.StagedM4BPath = stagedM4B.String
	b.StagedMode = stagedMode.String
	b.OutputPath = outputPath.String
	b.OutputPDFPath = outputPDF.String
	b.OutputBytes = outputBytes.Int64
	b.Duration = duration.Float64
	b.Chapters = int(chapters.Int64)
	b.HasCover = hasCover.Int64 != 0
	b.HasPDF = hasPDF.Int64 != 0
	b.Mode = mode.String
	b.Error = errText.String
	b.FirstSeenAt = parseTime(firstSeen)
	b.LastSeenAt = parseTime(lastSeen)
	b.UpdatedAt = parseTime(updated)
	return b, nil
}

// ListParts returns the parts of a parent.
func (s *Store) ListParts(parentASIN string) ([]Part, error) {
	rows, err := s.db.Query(`SELECT parent_asin, asin, part_index, runtime_min, status,
		source_path, output_path, bytes, error, updated_at FROM parts
		WHERE parent_asin = ? ORDER BY part_index`, parentASIN)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Part
	for rows.Next() {
		var p Part
		var source, output, errText sql.NullString
		var bytes sql.NullInt64
		var updated string
		if err := rows.Scan(&p.ParentASIN, &p.ASIN, &p.Index, &p.RuntimeMin, &p.Status,
			&source, &output, &bytes, &errText, &updated); err != nil {
			return nil, err
		}
		p.SourcePath = source.String
		p.OutputPath = output.String
		p.Bytes = bytes.Int64
		p.Error = errText.String
		p.UpdatedAt = parseTime(updated)
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateBookDownloaded records a completed download stage in staging.
func (s *Store) UpdateBookDownloaded(asin, sourcePath, voucherPath, coverPath, mode string) error {
	_, err := s.db.Exec(`UPDATE books SET status=?, staged_source_path=?, staged_voucher_path=?,
		staged_cover_path=?, staged_mode=?, error=NULL, updated_at=? WHERE asin=?`,
		StatusDownloaded, sourcePath, voucherPath, coverPath, mode, now(), asin)
	return err
}

// UpdateBookStagedExtras records optional staged chapters JSON and companion PDF paths.
func (s *Store) UpdateBookStagedExtras(asin, chaptersPath, pdfPath string) error {
	if pdfPath != "" {
		_, err := s.db.Exec(`UPDATE books SET staged_chapters_path=?, staged_pdf_path=?, has_pdf=1, updated_at=? WHERE asin=?`,
			chaptersPath, pdfPath, now(), asin)
		return err
	}
	_, err := s.db.Exec(`UPDATE books SET staged_chapters_path=?, staged_pdf_path=?, updated_at=? WHERE asin=?`,
		chaptersPath, pdfPath, now(), asin)
	return err
}

// UpdateBookPDFOutput records the moved companion PDF path in the destination library.
func (s *Store) UpdateBookPDFOutput(asin, pdfPath string) error {
	_, err := s.db.Exec(`UPDATE books SET output_pdf_path=?, has_pdf=1, updated_at=? WHERE asin=?`,
		pdfPath, now(), asin)
	return err
}

// UpdateBookConverted records a completed conversion to staged M4B.
func (s *Store) UpdateBookConverted(asin, m4bPath string, bytes int64, duration float64, chapters int, hasCover bool, mode string) error {
	_, err := s.db.Exec(`UPDATE books SET status=?, staged_m4b_path=?, output_bytes=?,
		duration=?, chapters=?, has_cover=?, mode=?, error=NULL, updated_at=? WHERE asin=?`,
		StatusConverted, m4bPath, bytes, duration, chapters, boolInt(hasCover), mode, now(), asin)
	return err
}

// UpdateBookMoved records a completed move into the library directory.
func (s *Store) UpdateBookMoved(asin, outputPath string, bytes int64, duration float64, chapters int, hasCover bool, mode string, clearedStaging bool) error {
	if clearedStaging {
		_, err := s.db.Exec(`UPDATE books SET status=?, output_path=?, mode=?, output_bytes=?,
			duration=?, chapters=?, has_cover=?,
			staged_source_path=NULL, staged_voucher_path=NULL, staged_cover_path=NULL,
			staged_chapters_path=NULL, staged_pdf_path=NULL, staged_m4b_path=NULL, staged_mode=NULL,
			error=NULL, updated_at=? WHERE asin=?`,
			StatusDone, outputPath, mode, bytes, duration, chapters, boolInt(hasCover), now(), asin)
		return err
	}
	_, err := s.db.Exec(`UPDATE books SET status=?, output_path=?, mode=?, output_bytes=?,
		duration=?, chapters=?, has_cover=?, error=NULL, updated_at=? WHERE asin=?`,
		StatusDone, outputPath, mode, bytes, duration, chapters, boolInt(hasCover), now(), asin)
	return err
}

// UpdateBookDone records a successful merge/output.
func (s *Store) UpdateBookDone(asin, path, mode string, bytes int64, duration float64, chapters int, hasCover bool) error {
	_, err := s.db.Exec(`UPDATE books SET status='done', output_path=?, mode=?, output_bytes=?,
		duration=?, chapters=?, has_cover=?, error=NULL, updated_at=? WHERE asin=?`,
		path, mode, bytes, duration, chapters, boolInt(hasCover), now(), asin)
	return err
}

// UpdateBookFailed records a failure.
func (s *Store) UpdateBookFailed(asin, message string) error {
	_, err := s.db.Exec(`UPDATE books SET status='failed', error=?, updated_at=? WHERE asin=?`,
		message, now(), asin)
	return err
}

// MarkMissing marks books whose output file vanished.
func (s *Store) MarkMissing() error {
	_, err := s.db.Exec(`UPDATE books SET status='missing', updated_at=? WHERE status='done' AND (output_path IS NULL OR output_path='')`, now())
	return err
}

// UpdatePart records part progress.
func (s *Store) UpdatePart(parentASIN, asin, status, sourcePath, outputPath, errText string, bytes int64) error {
	_, err := s.db.Exec(`UPDATE parts SET status=?, source_path=?, output_path=?, bytes=?, error=?, updated_at=?
		WHERE parent_asin=? AND asin=?`, status, sourcePath, outputPath, bytes, errText, now(), parentASIN, asin)
	return err
}

// MarkBookMissing sets one book missing.
func (s *Store) MarkBookMissing(asin string) error {
	_, err := s.db.Exec(`UPDATE books SET status='missing', updated_at=? WHERE asin=?`, now(), asin)
	return err
}

// ResetBook clears pipeline/output state for asin and any child parts so the
// book can be downloaded, converted, and moved again without removing catalog
// metadata.
func (s *Store) ResetBook(asin string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	ts := now()
	res, err := tx.Exec(`UPDATE books SET status=?, output_path=NULL, output_pdf_path=NULL, output_bytes=NULL,
		duration=NULL, chapters=NULL, has_cover=NULL, mode=NULL,
		staged_source_path=NULL, staged_voucher_path=NULL, staged_cover_path=NULL,
		staged_chapters_path=NULL, staged_pdf_path=NULL, staged_m4b_path=NULL, staged_mode=NULL,
		has_pdf=CASE WHEN pdf_url IS NOT NULL AND pdf_url != '' THEN 1 ELSE 0 END,
		error=NULL, updated_at=? WHERE asin=?`, StatusNew, ts, asin)
	if err != nil {
		return err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return fmt.Errorf("book %s not found", asin)
	}
	if _, err := tx.Exec(`UPDATE parts SET status=?, source_path=NULL, output_path=NULL, bytes=NULL, error=NULL, updated_at=? WHERE parent_asin=?`,
		StatusNew, ts, asin); err != nil {
		return err
	}
	return tx.Commit()
}

// SetBookPath links a reconciled file to a book.
func (s *Store) SetBookPath(asin, path string, bytes int64, duration float64, chapters int, hasCover bool) error {
	return s.UpdateBookDone(asin, path, "reconciled", bytes, duration, chapters, hasCover)
}

// HasOutputPath reports whether any stored book currently points to path as its moved output or companion PDF.
func (s *Store) HasOutputPath(path string) bool {
	var n int
	err := s.db.QueryRow("SELECT COUNT(*) FROM books WHERE output_path = ? OR output_pdf_path = ?", path, path).Scan(&n)
	return err == nil && n > 0
}

// AddUnmatchedFile records a file that couldn't be linked.
func (s *Store) AddUnmatchedFile(path, title, author, asin string, bytes int64, duration float64, chapters int, hasCover bool) error {
	_, err := s.db.Exec(`INSERT INTO unmatched_files(path,title,author,asin,bytes,duration,chapters,has_cover,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET title=excluded.title,author=excluded.author,asin=excluded.asin,
		bytes=excluded.bytes,duration=excluded.duration,chapters=excluded.chapters,
		has_cover=excluded.has_cover,updated_at=excluded.updated_at`,
		path, title, author, asin, bytes, duration, chapters, boolInt(hasCover), now())
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Normalize for title/author matching during reconciliation.
func Normalize(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// MatchKey builds a reconciliation key.
func MatchKey(title, author string) string {
	return Normalize(title) + "|" + Normalize(author)
}
