package audible

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Name is an author/narrator entry.
type Name struct {
	Name string `json:"name"`
}

// Series is one series relationship.
type Series struct {
	Title    string `json:"title"`
	Sequence string `json:"sequence"`
}

// Genre is one genre/category entry.
type Genre struct {
	Name string `json:"name"`
}

// Codec is one available AAX encoding.
type Codec struct {
	Name          string `json:"name"`
	EnhancedCodec string `json:"enhanced_codec"`
	Format        string `json:"format"`
}

// LibraryItem is the subset of an Audible library item we use.
type LibraryItem struct {
	ASIN                string   `json:"asin"`
	Title               string   `json:"title"`
	Subtitle            string   `json:"subtitle"`
	Authors             []Name   `json:"authors"`
	Narrators           []Name   `json:"narrators"`
	Series              []Series `json:"series"`
	Genres              []Genre  `json:"genres"`
	PurchaseDate        string   `json:"purchase_date"`
	PublicationDatetime string   `json:"publication_datetime"`
	ContentDeliveryType string   `json:"content_delivery_type"`
	ContentType         string   `json:"content_type"`
	RuntimeLengthMin    int      `json:"runtime_length_min"`
	IsAYCE              bool     `json:"is_ayce"`
	AvailableCodecs     []Codec  `json:"available_codecs"`
	PDFURL              string   `json:"pdf_url"`

	PublisherName        string            `json:"publisher_name"`
	PublisherSummary     string            `json:"publisher_summary"`
	MerchandisingSummary string            `json:"merchandising_summary"`
	ExtendedDescription  string            `json:"extended_product_description"`
	Copyright            string            `json:"copyright"`
	ReleaseDate          string            `json:"release_date"`
	ImageURL             string            `json:"image_url"`
	ProductImages        map[string]string `json:"product_images"`
	CustomerRights       struct {
		IsConsumableOffline bool `json:"is_consumable_offline"`
	} `json:"customer_rights"`
	LibraryStatus struct {
		DateAdded string `json:"date_added"`
	} `json:"library_status"`
}

// Author returns the first author.
func (i LibraryItem) Author() string {
	if len(i.Authors) == 0 {
		return ""
	}
	return i.Authors[0].Name
}

// AuthorNames returns all author names.
func (i LibraryItem) AuthorNames() []string {
	out := make([]string, 0, len(i.Authors))
	for _, a := range i.Authors {
		if a.Name != "" {
			out = append(out, a.Name)
		}
	}
	return out
}

// NarratorNames returns all narrator names.
func (i LibraryItem) NarratorNames() []string {
	out := make([]string, 0, len(i.Narrators))
	for _, n := range i.Narrators {
		if n.Name != "" {
			out = append(out, n.Name)
		}
	}
	return out
}

// FirstSeries returns the first series title and sequence.
func (i LibraryItem) FirstSeries() (string, string) {
	if len(i.Series) == 0 {
		return "", ""
	}
	return i.Series[0].Title, i.Series[0].Sequence
}

// GenreName returns the first genre, defaulting to Audiobook.
func (i LibraryItem) GenreName() string {
	if len(i.Genres) > 0 && i.Genres[0].Name != "" {
		return i.Genres[0].Name
	}
	return "Audiobook"
}

// CoverURLForSize returns the largest available cover URL.
func (i LibraryItem) CoverURLForSize() string {
	for _, size := range []string{"1215", "900", "882", "570", "500"} {
		if u := i.ProductImages[size]; u != "" {
			return u
		}
	}
	for _, u := range i.ProductImages {
		if u != "" {
			return u
		}
	}
	return i.ImageURL
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

// DescriptionText returns a plain-text description.
func (i LibraryItem) DescriptionText() string {
	raw := i.MerchandisingSummary
	if raw == "" {
		raw = i.PublisherSummary
	}
	if raw == "" {
		raw = i.ExtendedDescription
	}
	raw = htmlTag.ReplaceAllString(raw, " ")
	raw = html.UnescapeString(raw)
	return strings.Join(strings.Fields(raw), " ")
}

const defaultResponseGroups = "product_desc, media, product_attrs, relationships, series, categories, customer_rights, pdf_url, library_status"

// Library fetches one page. It returns the items and the total count from the
// total-count response header.
func (c *Client) Library(ctx context.Context, page, numResults int, responseGroups string) ([]LibraryItem, int, error) {
	return c.LibraryPage(ctx, page, numResults, responseGroups, nil)
}

// LibraryPage is Library with additional query parameters (e.g. parent_asin).
func (c *Client) LibraryPage(ctx context.Context, page, numResults int, responseGroups string, extra url.Values) ([]LibraryItem, int, error) {
	if responseGroups == "" {
		responseGroups = defaultResponseGroups
	}
	q := url.Values{}
	q.Set("num_results", strconv.Itoa(numResults))
	q.Set("page", strconv.Itoa(page))
	q.Set("status", "Active")
	q.Set("response_groups", responseGroups)
	for k, vs := range extra {
		for _, v := range vs {
			q.Add(k, v)
		}
	}

	raw, hdr, err := c.APIGet(ctx, "library", q)
	if err != nil {
		return nil, 0, err
	}
	var out struct {
		Items        []LibraryItem `json:"items"`
		TotalResults int           `json:"total_results"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, 0, fmt.Errorf("audible: library JSON: %w", err)
	}
	total := -1
	if v := hdr.Get("total-count"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			total = n
		}
	}
	if total < 0 && out.TotalResults > 0 {
		total = out.TotalResults
	}
	return out.Items, total, nil
}

// RecentLibrary fetches the most recently purchased/added items from Audible.
func (c *Client) RecentLibrary(ctx context.Context, limit int) ([]LibraryItem, error) {
	numResults := limit
	if numResults < 50 {
		numResults = 50
	}
	if numResults > 1000 {
		numResults = 1000
	}
	items, _, err := c.LibraryPage(ctx, 1, numResults, "", url.Values{"sort_by": {"-PurchaseDate"}})
	return items, err
}

// FullLibrary paginates the whole library.
func (c *Client) FullLibrary(ctx context.Context, pageSize int) ([]LibraryItem, error) {
	return c.paginateLibrary(ctx, pageSize, nil)
}

// Children returns the AudioPart child items of a MultiPartBook.
func (c *Client) Children(ctx context.Context, parentASIN string, pageSize int) ([]LibraryItem, error) {
	return c.paginateLibrary(ctx, pageSize, url.Values{"parent_asin": []string{parentASIN}})
}

func (c *Client) paginateLibrary(ctx context.Context, pageSize int, extra url.Values) ([]LibraryItem, error) {
	if pageSize <= 0 || pageSize > 1000 {
		pageSize = 1000
	}
	var all []LibraryItem
	seen := make(map[string]struct{})
	total := -1
	for page := 1; ; page++ {
		items, pageTotal, err := c.LibraryPage(ctx, page, pageSize, "", extra)
		if err != nil {
			return nil, err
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
	return all, nil
}
