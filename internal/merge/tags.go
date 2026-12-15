package merge

import (
	"strings"

	"github.com/Eyevinn/mp4ff/mp4"
)

// iTunes atom types are 4-byte MacRoman strings; © is 0xA9.
const (
	tagName        = "\xa9nam"
	tagArtist      = "\xa9ART"
	tagAlbumArtist = "aART"
	tagAlbum       = "\xa9alb"
	tagDate        = "\xa9day"
	tagGenre       = "\xa9gen"
	tagCopyright   = "cprt"
	tagDescription = "desc"
	tagComposer    = "\xa9wrt"
	tagPublisher   = "\xa9pub"
)

// Metadata is the merged output's tag set.
type Metadata struct {
	ASIN        string
	ParentASIN  string
	Title       string
	Subtitle    string
	Authors     []string
	Narrators   []string
	Series      string
	SeriesPart  string
	Publisher   string
	Description string
	Copyright   string
	Genre       string
	Date        string
	Cover       []byte
	CoverType   uint32 // 13 = JPEG, 14 = PNG
	Chapters    []Chapter
}

// Chapter is a merged chapter position and title.
type Chapter struct {
	Start float64
	Title string
}

func (m *Metadata) fillFromTags(tags map[string]string) {
	if m.Title == "" {
		m.Title = tags[tagName]
	}
	if len(m.Authors) == 0 {
		if a := tags[tagArtist]; a != "" {
			m.Authors = []string{a}
		}
	}
	if len(m.Narrators) == 0 {
		if n := tags[tagComposer]; n != "" {
			m.Narrators = []string{n}
		}
	}
	if m.Publisher == "" {
		m.Publisher = tags[tagPublisher]
	}
	if m.Description == "" {
		m.Description = tags[tagDescription]
	}
	if m.Copyright == "" {
		m.Copyright = tags[tagCopyright]
	}
	if m.Genre == "" {
		m.Genre = tags[tagGenre]
	}
	if m.Date == "" {
		m.Date = tags[tagDate]
	}
}

func textItem(ilst *mp4.IlstBox, key, value string) {
	if value == "" {
		return
	}
	item := mp4.NewGenericContainerBox(key)
	item.AddChild(&mp4.DataBox{DataType: mp4.DataTypeUTF8, Data: []byte(value)})
	ilst.AddChild(item)
}

func customItem(ilst *mp4.IlstBox, name, value string) {
	if value == "" {
		return
	}
	item := mp4.NewGenericContainerBox("----")
	item.AddChild(&mp4.MeanBox{Domain: "com.audiliberate"})
	item.AddChild(&mp4.NameBox{FullBox: true, Name: name})
	item.AddChild(&mp4.DataBox{DataType: mp4.DataTypeUTF8, Data: []byte(value)})
	ilst.AddChild(item)
}

func buildUdta(meta Metadata, chapters []Chapter) *mp4.UdtaBox {
	hdlr := &mp4.HdlrBox{HandlerType: "mdir", Name: ""}
	metaBox := mp4.CreateMetaBox(0, hdlr)
	ilst := &mp4.IlstBox{}

	textItem(ilst, tagName, meta.Title)
	textItem(ilst, tagAlbum, meta.Title)
	textItem(ilst, tagArtist, strings.Join(meta.Authors, ", "))
	textItem(ilst, tagAlbumArtist, strings.Join(meta.Authors, ", "))
	textItem(ilst, tagComposer, strings.Join(meta.Narrators, ", "))
	textItem(ilst, tagPublisher, meta.Publisher)
	textItem(ilst, tagDescription, meta.Description)
	textItem(ilst, tagCopyright, meta.Copyright)
	textItem(ilst, tagGenre, meta.Genre)
	textItem(ilst, tagDate, meta.Date)
	if meta.Cover != nil {
		typ := meta.CoverType
		if typ == 0 {
			typ = mp4.DataTypeJPEG
		}
		item := mp4.NewGenericContainerBox("covr")
		item.AddChild(&mp4.DataBox{DataType: typ, Data: meta.Cover})
		ilst.AddChild(item)
	}
	customItem(ilst, "ASIN", meta.ASIN)
	if meta.ParentASIN != "" && meta.ParentASIN != meta.ASIN {
		customItem(ilst, "PARENT_ASIN", meta.ParentASIN)
	}
	customItem(ilst, "SUBTITLE", meta.Subtitle)
	customItem(ilst, "SERIES", meta.Series)
	customItem(ilst, "SERIES_PART", meta.SeriesPart)
	customItem(ilst, "NARRATOR", strings.Join(meta.Narrators, ", "))
	customItem(ilst, "PUBLISHER", meta.Publisher)
	customItem(ilst, "SOURCE", "Audible")

	metaBox.AddChild(ilst)
	udta := &mp4.UdtaBox{}
	udta.AddChild(metaBox)

	if len(chapters) > 0 && len(chapters) <= 255 {
		chpl := &mp4.ChplBox{Version: 1}
		for _, c := range chapters {
			chpl.Chapters = append(chpl.Chapters, mp4.NeroChapter{
				Start: uint64(c.Start*10000000 + 0.5),
				Title: truncateUTF8(c.Title, 255),
			})
		}
		udta.AddChild(chpl)
	}
	return udta
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	end := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		end = i
	}
	return s[:end]
}
