package web

// option is one choice offered by a search control: the value the form sends
// and the label shown for it.
type option struct {
	Value, Label string
}

// fields say what the typed text is. Z-Library matches its search against
// titles, authors and ISBNs alike, so the field only tidies the text: an ISBN
// loses its hyphens.
var fields = []option{
	{"general", "General"},
	{"isbn", "ISBN"},
}

// placeholders prompt for whatever the selected field expects.
var placeholders = map[string]string{
	"general": "Search Books",
	"isbn":    "ISBN…",
}

// languages are offered by code, the form's and SEARCH_DEFAULT_LANGUAGES'
// value, and searched by the name Z-Library gives them in languageNames.
var languages = []option{
	{"en", "English"},
	{"es", "Spanish"},
	{"fr", "French"},
	{"de", "German"},
	{"it", "Italian"},
	{"pt", "Portuguese"},
	{"ru", "Russian"},
	{"zh", "Chinese"},
	{"ja", "Japanese"},
	{"ko", "Korean"},
}

// languageNames are the languages' names on Z-Library, from its
// /eapi/info/languages.
var languageNames = map[string]string{
	"en": "english",
	"es": "spanish",
	"fr": "french",
	"de": "german",
	"it": "italian",
	"pt": "portuguese",
	"ru": "russian",
	"zh": "chinese",
	"ja": "japanese",
	"ko": "korean",
}

// formats are the file types Z-Library lists, from its /eapi/info/extensions,
// but for the rare lit and djv.
var formats = []option{
	{"pdf", "PDF"},
	{"epub", "EPUB"},
	{"mobi", "MOBI"},
	{"azw3", "AZW3"},
	{"azw", "AZW"},
	{"fb2", "FB2"},
	{"djvu", "DJVU"},
	{"cbz", "CBZ"},
	{"txt", "TXT"},
	{"rtf", "RTF"},
}

// density is a layout for the results grid, as on fabrary.net/cards: rather
// than one fixed count, each sets the columns at every breakpoint (style.css
// has the numbers), so a density keeps its feel on any screen.
type density struct {
	Value, Label string
	Grid         int  // the icon shows a Grid×Grid layout
	Default      bool // used until one is picked
}

var densities = []density{
	{"few", "Few columns", 2, false},
	{"regular", "Regular columns", 3, true},
	{"many", "Many columns", 4, false},
	{"most", "Most columns", 5, false},
}

// sorts are the orders Z-Library's search answers to. It takes others, such
// as newest, but ignores them.
var sorts = []option{
	{"", "Most popular"},
	{"bestmatch", "Best match"},
	{"year", "Newest (publication year)"},
	{"titleA", "Title (A–Z)"},
	{"filesize", "Largest (filesize)"},
	{"filesizeA", "Smallest (filesize)"},
}
