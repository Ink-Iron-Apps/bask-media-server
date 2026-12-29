// Package plexapi presents the library in the shape Plex clients expect.
//
// This is a presenter and nothing more: it reads domain types from the store
// and writes Plex's vocabulary — MediaContainer, ratingKey, Directory, Video,
// Media, Part — on the way out. Nothing in here is imported by the store or
// the scanner, which is what keeps a second presenter (BMS's own API) a matter
// of adding a package rather than unpicking one.
//
// The shape is reverse-engineered from what the clients actually send and
// accept; python-plexapi is the de-facto written spec. Only the subset Bask
// calls is implemented, because that is the subset that has to be right.
package plexapi

import (
	"compress/gzip"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
)

// container is one MediaContainer response.
//
// Plex serves XML by default and JSON when the client asks for it, with the
// same attribute names in both. One struct with both tag sets keeps the two
// from drifting, which is the usual way a hand-written compatibility layer
// starts failing on one client and not another.
type container struct {
	XMLName xml.Name `xml:"MediaContainer" json:"-"`

	Size                int    `xml:"size,attr" json:"size"`
	TotalSize           int    `xml:"totalSize,attr,omitempty" json:"totalSize,omitempty"`
	Offset              int    `xml:"offset,attr,omitempty" json:"offset,omitempty"`
	Identifier          string `xml:"identifier,attr,omitempty" json:"identifier,omitempty"`
	MachineIdentifier   string `xml:"machineIdentifier,attr,omitempty" json:"machineIdentifier,omitempty"`
	Version             string `xml:"version,attr,omitempty" json:"version,omitempty"`
	FriendlyName        string `xml:"friendlyName,attr,omitempty" json:"friendlyName,omitempty"`
	Claimed             bool   `xml:"claimed,attr,omitempty" json:"claimed,omitempty"`
	Title1              string `xml:"title1,attr,omitempty" json:"title1,omitempty"`
	Title2              string `xml:"title2,attr,omitempty" json:"title2,omitempty"`
	ViewGroup           string `xml:"viewGroup,attr,omitempty" json:"viewGroup,omitempty"`
	MediaTagPrefix      string `xml:"mediaTagPrefix,attr,omitempty" json:"mediaTagPrefix,omitempty"`
	AllowSync           bool   `xml:"allowSync,attr,omitempty" json:"allowSync,omitempty"`
	LibrarySectionID    int64  `xml:"librarySectionID,attr,omitempty" json:"librarySectionID,omitempty"`
	LibrarySectionTitle string `xml:"librarySectionTitle,attr,omitempty" json:"librarySectionTitle,omitempty"`

	// TerminationCode and TerminationText are how a timeline report is
	// answered for a stream somebody has stopped. The code is what a client
	// keys its behaviour off; the text is what it shows the person holding
	// the remote.
	TerminationCode int    `xml:"terminationCode,attr,omitempty" json:"terminationCode,omitempty"`
	TerminationText string `xml:"terminationText,attr,omitempty" json:"terminationText,omitempty"`

	// TranscoderVideo is whether this server can convert a film. A client
	// that is not told assumes that it can, so "no" is said out loud.
	TranscoderVideo *bool `xml:"transcoderVideo,attr,omitempty" json:"transcoderVideo,omitempty"`

	// The verdict on a conversion a client proposed: 1000 is "play the file",
	// 1001 "it will be converted", 2000 and up a refusal. See transcode.go.
	GeneralDecisionCode   int    `xml:"generalDecisionCode,attr,omitempty" json:"generalDecisionCode,omitempty"`
	GeneralDecisionText   string `xml:"generalDecisionText,attr,omitempty" json:"generalDecisionText,omitempty"`
	TranscodeDecisionCode int    `xml:"transcodeDecisionCode,attr,omitempty" json:"transcodeDecisionCode,omitempty"`
	TranscodeDecisionText string `xml:"transcodeDecisionText,attr,omitempty" json:"transcodeDecisionText,omitempty"`

	// Stream is only ever a list of subtitles on offer from a provider, which
	// is the one answer on this surface whose rows are streams rather than
	// items: see [Server.searchSubtitles].
	Stream []stream `xml:"-" json:"Stream,omitempty"`

	// Metadata holds anything out of a library, and Directory what is not:
	// the libraries themselves and the rows of a menu. That is the split in
	// JSON. In XML the elements are named per entry, and a show or a season is
	// a Directory there, which is what the Elem field on entry says.
	Directory []entry `xml:"-" json:"Directory,omitempty"`
	Metadata  []entry `xml:"-" json:"Metadata,omitempty"`

	// Hub is the rows of a home screen, and SearchResult what a search found.
	Hub          []hub   `xml:"-" json:"Hub,omitempty"`
	SearchResult []found `xml:"-" json:"SearchResult,omitempty"`
}

// entry is one row inside a container: a section, a show, a season, a movie or
// an episode. One struct again, with omitempty doing the work, because a Plex
// client reads the fields it cares about for the type it asked for and ignores
// the rest.
type entry struct {
	Elem string `xml:"-" json:"-"`

	// Section fields.
	Key   string `xml:"key,attr,omitempty" json:"key,omitempty"`
	Type  string `xml:"type,attr,omitempty" json:"type,omitempty"`
	Title string `xml:"title,attr,omitempty" json:"title,omitempty"`
	Agent string `xml:"agent,attr,omitempty" json:"agent,omitempty"`

	// Books marks an audiobook library. To every other client it is a music
	// library, which is what Plex calls one too; Bask reads this and asks for
	// whole books on the /bask/books routes instead.
	Books bool `xml:"baskBooks,attr,omitempty" json:"baskBooks,omitempty"`

	// Filter, FilterType and FastKey belong to the rows of a filter menu: a
	// Plex client reads which field a row narrows, what sort of value it
	// takes, and — on a value — the listing it stands for.
	Filter     string `xml:"filter,attr,omitempty" json:"filter,omitempty"`
	FilterType string `xml:"filterType,attr,omitempty" json:"filterType,omitempty"`
	FastKey    string `xml:"fastKey,attr,omitempty" json:"fastKey,omitempty"`

	// Size on an entry is how many things are behind it, which is what a
	// filter value carries. Not to be confused with the container's own Size.
	Size int `xml:"size,attr,omitempty" json:"size,omitempty"`

	// DefaultDirection, Default and DescKey belong to a sort menu's rows: a
	// client reads which way an order reads best, which one to start with,
	// and what to send for the reverse.
	DefaultDirection string `xml:"defaultDirection,attr,omitempty" json:"defaultDirection,omitempty"`
	Default          bool   `xml:"default,attr,omitempty" json:"default,omitempty"`
	DescKey          string `xml:"descKey,attr,omitempty" json:"descKey,omitempty"`

	Scanner  string `xml:"scanner,attr,omitempty" json:"scanner,omitempty"`
	Language string `xml:"language,attr,omitempty" json:"language,omitempty"`
	UUID     string `xml:"uuid,attr,omitempty" json:"uuid,omitempty"`

	// Item fields.
	// Subtype is which sort of clip an extra is: trailer, featurette,
	// deleted. Only ever set on an extra, where Type is "clip".
	Subtype string `xml:"subtype,attr,omitempty" json:"subtype,omitempty"`

	RatingKey            string `xml:"ratingKey,attr,omitempty" json:"ratingKey,omitempty"`
	ParentRatingKey      string `xml:"parentRatingKey,attr,omitempty" json:"parentRatingKey,omitempty"`
	GrandparentRatingKey string `xml:"grandparentRatingKey,attr,omitempty" json:"grandparentRatingKey,omitempty"`
	GUID                 string `xml:"guid,attr,omitempty" json:"guid,omitempty"`
	// ContentRating is the rating as the board wrote it. Plex clients draw
	// it beside the title and some of them filter on it.
	ContentRating string `xml:"contentRating,attr,omitempty" json:"contentRating,omitempty"`
	// Studio is who made it. An attribute rather than a tag element,
	// because that is where Plex puts it and where its clients read it.
	Studio           string `xml:"studio,attr,omitempty" json:"studio,omitempty"`
	Summary          string `xml:"summary,attr,omitempty" json:"summary,omitempty"`
	Index            int    `xml:"index,attr,omitempty" json:"index,omitempty"`
	ParentIndex      int    `xml:"parentIndex,attr,omitempty" json:"parentIndex,omitempty"`
	Year             int    `xml:"year,attr,omitempty" json:"year,omitempty"`
	Duration         int64  `xml:"duration,attr,omitempty" json:"duration,omitempty"`
	ViewOffset       int64  `xml:"viewOffset,attr,omitempty" json:"viewOffset,omitempty"`
	ViewCount        int    `xml:"viewCount,attr,omitempty" json:"viewCount,omitempty"`
	LastViewedAt     int64  `xml:"lastViewedAt,attr,omitempty" json:"lastViewedAt,omitempty"`
	AddedAt          int64  `xml:"addedAt,attr,omitempty" json:"addedAt,omitempty"`
	UpdatedAt        int64  `xml:"updatedAt,attr,omitempty" json:"updatedAt,omitempty"`
	Thumb            string `xml:"thumb,attr,omitempty" json:"thumb,omitempty"`
	Art              string `xml:"art,attr,omitempty" json:"art,omitempty"`
	GrandparentArt   string `xml:"grandparentArt,attr,omitempty" json:"grandparentArt,omitempty"`
	ParentTitle      string `xml:"parentTitle,attr,omitempty" json:"parentTitle,omitempty"`
	GrandparentTitle string `xml:"grandparentTitle,attr,omitempty" json:"grandparentTitle,omitempty"`
	GrandparentKey   string `xml:"grandparentKey,attr,omitempty" json:"grandparentKey,omitempty"`
	ParentKey        string `xml:"parentKey,attr,omitempty" json:"parentKey,omitempty"`
	ParentThumb      string `xml:"parentThumb,attr,omitempty" json:"parentThumb,omitempty"`
	GrandparentThumb string `xml:"grandparentThumb,attr,omitempty" json:"grandparentThumb,omitempty"`

	// OriginalTitle is who performs this track when that is not the album's
	// artist, which is the useful half of a row on a compilation. Plex puts
	// the performer here and the clients read it from here.
	OriginalTitle string `xml:"originalTitle,attr,omitempty" json:"originalTitle,omitempty"`

	// OriginallyAvailableAt is the date a thing came out — and, for a
	// photograph, the day it was taken, which is what a client groups a
	// camera roll by.
	OriginallyAvailableAt string `xml:"originallyAvailableAt,attr,omitempty" json:"originallyAvailableAt,omitempty"`
	LibrarySectionID      int64  `xml:"librarySectionID,attr,omitempty" json:"librarySectionID,omitempty"`
	LibrarySectionTitle   string `xml:"librarySectionTitle,attr,omitempty" json:"librarySectionTitle,omitempty"`
	LeafCount             int    `xml:"leafCount,attr,omitempty" json:"leafCount,omitempty"`
	ViewedLeafCount       *int   `xml:"viewedLeafCount,attr,omitempty" json:"viewedLeafCount,omitempty"`
	ChildCount            int    `xml:"childCount,attr,omitempty" json:"childCount,omitempty"`

	// PlaylistKind is Plex's playlistType, which a client's playlist shelf
	// filters on: a music client asking for audio playlists should not be
	// offered a list of films.
	PlaylistKind string `xml:"playlistType,attr,omitempty" json:"playlistType,omitempty"`

	// Smart says a list is built from rules rather than by hand. Always false
	// for a playlist, which is only ever arranged by somebody, and true for a
	// collection that fills itself. Sent either way, because a client that
	// reads no value at all treats some lists as unopenable.
	Smart bool `xml:"smart,attr" json:"smart"`

	// OnDeck is the episode a series would go on with, sent with one series
	// and never in a listing.
	OnDeck *deck `xml:"OnDeck" json:"OnDeck,omitempty"`

	// Guids is this in somebody else's catalogue, where GUID is its name here.
	Guids []guid `xml:"Guid" json:"Guid,omitempty"`

	// PlaylistItemID identifies one line of a playlist rather than the thing
	// on it, because the same track twice is two lines and a client removing
	// one has to be able to say which.
	PlaylistItemID string `xml:"playlistItemID,attr,omitempty" json:"playlistItemID,omitempty"`

	// Genre is what a thing is about, as the tag elements Plex clients read.
	// A list rather than an attribute because a film has several, which is
	// the whole shape of the Plex media tag.
	//
	// Label, Mood and Style are the same shape and the same mechanism: a
	// label is a word somebody here attached, and a mood and a style are
	// what a music client draws beside an album. Plex has no element for a
	// free "tag" on an item — its clients read those from Label — so BMS's
	// tags are sent as labels, which is also how a Plex client would have
	// written them.
	Genre []tag `xml:"Genre,omitempty" json:"Genre,omitempty"`
	Label []tag `xml:"Label,omitempty" json:"Label,omitempty"`
	Mood  []tag `xml:"Mood,omitempty" json:"Mood,omitempty"`
	Style []tag `xml:"Style,omitempty" json:"Style,omitempty"`

	// The credits, as Plex's clients read them. Role carries a character and
	// a photograph, which is why it is its own type; the crew elements are
	// plain tags.
	Director []tag  `xml:"Director,omitempty" json:"Director,omitempty"`
	Writer   []tag  `xml:"Writer,omitempty" json:"Writer,omitempty"`
	Producer []tag  `xml:"Producer,omitempty" json:"Producer,omitempty"`
	Role     []role `xml:"Role,omitempty" json:"Role,omitempty"`

	Media    []media    `xml:"Media,omitempty" json:"Media,omitempty"`
	Location []location `xml:"Location,omitempty" json:"Location,omitempty"`
	Marker   []marker   `xml:"Marker,omitempty" json:"Marker,omitempty"`
	Chapter  []chapter  `xml:"Chapter,omitempty" json:"Chapter,omitempty"`
}

// tag is one of Plex's media tags: a genre, and the same shape a studio or a
// director would take.
//
// Filter is the query a client appends to the library's own listing to see
// everything carrying this tag, which is how a genre on a film's page
// becomes a link to the rest of the shelf.
type tag struct {
	ID     int64  `xml:"id,attr,omitempty" json:"id,omitempty"`
	Tag    string `xml:"tag,attr" json:"tag"`
	Filter string `xml:"filter,attr,omitempty" json:"filter,omitempty"`
}

// role is one person in the cast: who they are, who they played, and a
// picture.
//
// Its own type rather than a tag, because a cast row draws all three and a
// tag has nowhere to put the last two. The attribute names are Plex's, down
// to "role" meaning the character rather than the job, which reads
// backwards and is what the clients look for.
type role struct {
	ID    int64  `xml:"id,attr,omitempty" json:"id,omitempty"`
	Tag   string `xml:"tag,attr" json:"tag"`
	Role  string `xml:"role,attr,omitempty" json:"role,omitempty"`
	Thumb string `xml:"thumb,attr,omitempty" json:"thumb,omitempty"`
	Order int    `xml:"-" json:"-"`
}

// marker is a stretch a client offers to skip. The attribute names are Plex's,
// down to the millisecond offsets, because that is what the clients read: Bask
// looks for exactly id, type, startTimeOffset and endTimeOffset, and drops any
// marker missing one of them.
type marker struct {
	ID              int64  `xml:"id,attr" json:"id"`
	Type            string `xml:"type,attr" json:"type"`
	StartTimeOffset int64  `xml:"startTimeOffset,attr" json:"startTimeOffset"`
	EndTimeOffset   int64  `xml:"endTimeOffset,attr" json:"endTimeOffset"`
	Final           bool   `xml:"final,attr,omitempty" json:"final,omitempty"`
}

// chapter is a chapter on the timeline. Plex carries the title as `tag`; Bask
// accepts either, and sending both costs nothing and helps anything that only
// reads one.
type chapter struct {
	ID              int64  `xml:"id,attr" json:"id"`
	Index           int    `xml:"index,attr,omitempty" json:"index,omitempty"`
	Tag             string `xml:"tag,attr,omitempty" json:"tag,omitempty"`
	Title           string `xml:"title,attr,omitempty" json:"title,omitempty"`
	StartTimeOffset int64  `xml:"startTimeOffset,attr" json:"startTimeOffset"`
	EndTimeOffset   int64  `xml:"endTimeOffset,attr" json:"endTimeOffset"`
}

type media struct {
	ID              int64  `xml:"id,attr" json:"id"`
	Duration        int64  `xml:"duration,attr,omitempty" json:"duration,omitempty"`
	Container       string `xml:"container,attr,omitempty" json:"container,omitempty"`
	VideoResolution string `xml:"videoResolution,attr,omitempty" json:"videoResolution,omitempty"`
	VideoCodec      string `xml:"videoCodec,attr,omitempty" json:"videoCodec,omitempty"`
	VideoProfile    string `xml:"videoProfile,attr,omitempty" json:"videoProfile,omitempty"`
	VideoFrameRate  string `xml:"videoFrameRate,attr,omitempty" json:"videoFrameRate,omitempty"`

	// Width, Height and AspectRatio are a photograph's, always, and a video's
	// where its streams were asked for.
	Width       int     `xml:"width,attr,omitempty" json:"width,omitempty"`
	Height      int     `xml:"height,attr,omitempty" json:"height,omitempty"`
	AspectRatio float64 `xml:"aspectRatio,attr,omitempty" json:"aspectRatio,omitempty"`

	// AudioCodec and AudioChannels are what a music client puts beside a
	// track — "FLAC · 2.0" — and what it uses to decide whether it can play
	// one without asking the server for anything.
	AudioCodec    string `xml:"audioCodec,attr,omitempty" json:"audioCodec,omitempty"`
	AudioChannels int    `xml:"audioChannels,attr,omitempty" json:"audioChannels,omitempty"`
	Bitrate       int    `xml:"bitrate,attr,omitempty" json:"bitrate,omitempty"`

	// Protocol and Selected are set on the version a conversion will produce.
	Protocol string `xml:"protocol,attr,omitempty" json:"protocol,omitempty"`
	Selected bool   `xml:"selected,attr,omitempty" json:"selected,omitempty"`

	Part []part `xml:"Part" json:"Part"`
}

type part struct {
	ID        int64  `xml:"id,attr" json:"id"`
	Key       string `xml:"key,attr" json:"key"`
	File      string `xml:"file,attr,omitempty" json:"file,omitempty"`
	Size      int64  `xml:"size,attr,omitempty" json:"size,omitempty"`
	Container string `xml:"container,attr,omitempty" json:"container,omitempty"`
	Duration  int64  `xml:"duration,attr,omitempty" json:"duration,omitempty"`
	Decision  string `xml:"decision,attr,omitempty" json:"decision,omitempty"`

	// Exists and Accessible are only sent to a client that asked for the
	// files to be looked at, and only when the disk answered.
	Exists     *bool `xml:"exists,attr,omitempty" json:"exists,omitempty"`
	Accessible *bool `xml:"accessible,attr,omitempty" json:"accessible,omitempty"`

	// Stream describes the tracks inside the file, and the sidecars beside
	// it: the picture, the sound to choose between, and the subtitles.
	Stream []stream `xml:"Stream,omitempty" json:"Stream,omitempty"`
}

// streamType values as Plex numbers them. Clients switch on these integers,
// so they are the wire, not an internal choice.
const (
	streamVideo    = 1
	streamAudio    = 2
	streamSubtitle = 3
)

type stream struct {
	ID         int64  `xml:"id,attr" json:"id"`
	StreamType int    `xml:"streamType,attr" json:"streamType"`
	Index      int    `xml:"index,attr,omitempty" json:"index,omitempty"`
	Codec      string `xml:"codec,attr,omitempty" json:"codec,omitempty"`
	Profile    string `xml:"profile,attr,omitempty" json:"profile,omitempty"`
	Bitrate    int    `xml:"bitrate,attr,omitempty" json:"bitrate,omitempty"`

	// The next two are a sound's, and the ones after them a picture's.
	Channels       int     `xml:"channels,attr,omitempty" json:"channels,omitempty"`
	ChannelLayout  string  `xml:"audioChannelLayout,attr,omitempty" json:"audioChannelLayout,omitempty"`
	Width          int     `xml:"width,attr,omitempty" json:"width,omitempty"`
	Height         int     `xml:"height,attr,omitempty" json:"height,omitempty"`
	BitDepth       int     `xml:"bitDepth,attr,omitempty" json:"bitDepth,omitempty"`
	FrameRate      float64 `xml:"frameRate,attr,omitempty" json:"frameRate,omitempty"`
	ColorTransfer  string  `xml:"colorTrc,attr,omitempty" json:"colorTrc,omitempty"`
	ColorPrimaries string  `xml:"colorPrimaries,attr,omitempty" json:"colorPrimaries,omitempty"`

	Language string `xml:"language,attr,omitempty" json:"language,omitempty"`
	// LanguageCode is the three-letter code; language is what to show.
	LanguageCode    string `xml:"languageCode,attr,omitempty" json:"languageCode,omitempty"`
	Title           string `xml:"title,attr,omitempty" json:"title,omitempty"`
	DisplayTitle    string `xml:"displayTitle,attr,omitempty" json:"displayTitle,omitempty"`
	ExtendedTitle   string `xml:"extendedDisplayTitle,attr,omitempty" json:"extendedDisplayTitle,omitempty"`
	Selected        bool   `xml:"selected,attr,omitempty" json:"selected,omitempty"`
	Default         bool   `xml:"default,attr,omitempty" json:"default,omitempty"`
	Forced          bool   `xml:"forced,attr,omitempty" json:"forced,omitempty"`
	HearingImpaired bool   `xml:"hearingImpaired,attr,omitempty" json:"hearingImpaired,omitempty"`
	// Key is present only for a subtitle that is a file of its own, which is
	// how a Plex client tells a sidecar from a stream in the container, and
	// where it fetches the text from. For a subtitle a provider is offering
	// rather than one that exists, it is the handle to ask for.
	Key string `xml:"key,attr,omitempty" json:"key,omitempty"`

	// The rest are only set on a subtitle a provider is offering: who has it,
	// how well it matches, and whether it was authored against this very
	// file — which is the only one of these a viewer should trust.
	ProviderTitle string  `xml:"providerTitle,attr,omitempty" json:"providerTitle,omitempty"`
	Score         float64 `xml:"score,attr,omitempty" json:"score,omitempty"`
	PerfectMatch  bool    `xml:"perfectMatch,attr,omitempty" json:"perfectMatch,omitempty"`
	Downloaded    bool    `xml:"downloaded,attr,omitempty" json:"downloaded,omitempty"`
}

type location struct {
	ID   int64  `xml:"id,attr,omitempty" json:"id,omitempty"`
	Path string `xml:"path,attr" json:"path"`
}

// write sends a container as XML or JSON depending on what the client asked
// for, which Plex decides from the Accept header alone.
func write(w http.ResponseWriter, r *http.Request, c container) {
	// A page of films is five times smaller this way, which is most of the
	// wait for somebody on the far end of a home upload.
	w.Header().Add("Vary", "Accept-Encoding")
	if len(c.Metadata)+len(c.Hub)+len(c.SearchResult)+len(c.Directory) > 1 && acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		packed := gzip.NewWriter(w)
		defer packed.Close()
		w = packedWriter{ResponseWriter: w, packed: packed}
	}
	if wantsJSON(r) {
		w.Header().Set("Content-Type", "application/json")
		// A JSON MediaContainer is wrapped in its own name, unlike the XML.
		if err := json.NewEncoder(w).Encode(map[string]container{"MediaContainer": c}); err != nil {
			return
		}
		return
	}

	w.Header().Set("Content-Type", "application/xml;charset=utf-8")
	if _, err := w.Write([]byte(xml.Header)); err != nil {
		return
	}
	if err := encodeXML(w, c); err != nil {
		return
	}
}

type packedWriter struct {
	http.ResponseWriter
	packed *gzip.Writer
}

func (p packedWriter) Write(b []byte) (int, error) { return p.packed.Write(b) }

func acceptsGzip(r *http.Request) bool {
	for _, one := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(one), ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") {
			weight := strings.ReplaceAll(params, " ", "")
			return weight != "q=0" && !strings.HasPrefix(weight, "q=0.0")
		}
	}
	return false
}

func wantsJSON(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	for _, candidate := range []string{"application/json", "text/json"} {
		if len(accept) >= len(candidate) && containsFold(accept, candidate) {
			return true
		}
	}
	return false
}

func containsFold(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if equalFold(haystack[i:i+len(needle)], needle) {
			return true
		}
	}
	return false
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// encodeXML writes the container with each entry under its own element name.
//
// encoding/xml cannot choose an element name per slice member, and Plex's
// clients care: a section is a <Directory>, a movie is a <Video>. The entries
// are therefore marshalled one at a time with a name supplied, which is also
// why the container's own slices are tagged xml:"-".
func encodeXML(w http.ResponseWriter, c container) error {
	enc := xml.NewEncoder(w)
	start := xml.StartElement{Name: xml.Name{Local: "MediaContainer"}, Attr: containerAttrs(c)}
	if err := enc.EncodeToken(start); err != nil {
		return err
	}
	for _, offered := range c.Stream {
		if err := enc.EncodeElement(offered, xml.StartElement{Name: xml.Name{Local: "Stream"}}); err != nil {
			return err
		}
	}
	for _, group := range [][]entry{c.Directory, c.Metadata} {
		for _, e := range group {
			if err := enc.EncodeElement(e, xml.StartElement{Name: xml.Name{Local: elementName(e)}}); err != nil {
				return err
			}
		}
	}
	for _, row := range c.Hub {
		if err := enc.EncodeElement(row, xml.StartElement{Name: xml.Name{Local: "Hub"}}); err != nil {
			return err
		}
	}
	for _, one := range c.SearchResult {
		result := xml.StartElement{Name: xml.Name{Local: "SearchResult"}, Attr: []xml.Attr{{
			Name: xml.Name{Local: "score"}, Value: strconv.FormatFloat(one.Score, 'f', 3, 64),
		}}}
		if err := enc.EncodeToken(result); err != nil {
			return err
		}
		if err := enc.EncodeElement(one.Metadata, xml.StartElement{Name: xml.Name{Local: elementName(one.Metadata)}}); err != nil {
			return err
		}
		if err := enc.EncodeToken(result.End()); err != nil {
			return err
		}
	}
	if err := enc.EncodeToken(start.End()); err != nil {
		return err
	}
	return enc.Flush()
}

func containerAttrs(c container) []xml.Attr {
	var attrs []xml.Attr
	add := func(name, value string) {
		if value != "" {
			attrs = append(attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
		}
	}
	add("size", strconv.Itoa(c.Size))
	if c.TotalSize > 0 {
		add("totalSize", strconv.Itoa(c.TotalSize))
	}
	if c.Offset > 0 {
		add("offset", strconv.Itoa(c.Offset))
	}
	add("identifier", c.Identifier)
	add("machineIdentifier", c.MachineIdentifier)
	add("version", c.Version)
	add("friendlyName", c.FriendlyName)
	if c.Claimed {
		add("claimed", "1")
	}
	add("title1", c.Title1)
	add("title2", c.Title2)
	add("viewGroup", c.ViewGroup)
	add("mediaTagPrefix", c.MediaTagPrefix)
	if c.AllowSync {
		add("allowSync", "1")
	}
	if c.LibrarySectionID > 0 {
		add("librarySectionID", strconv.FormatInt(c.LibrarySectionID, 10))
	}
	add("librarySectionTitle", c.LibrarySectionTitle)
	// The attributes here are written by hand rather than from the struct
	// tags, so a field added to the container is invisible in XML until it is
	// added to this list as well. That is how the termination went out as an
	// empty MediaContainer the first time.
	if c.TerminationCode > 0 {
		add("terminationCode", strconv.Itoa(c.TerminationCode))
	}
	add("terminationText", c.TerminationText)
	return attrs
}

// elementFor is the XML element name a kind is served as.
//
// Plex names the element after what the thing is, and the clients switch on
// it: anything a client descends into is a Directory, a film or an episode is
// a Video, and music and photographs have elements of their own — a client
// that is handed a <Video> for a track will try to show a picture for it.
func elementFor(kind domain.Kind) string {
	switch kind {
	case domain.KindShow, domain.KindSeason, domain.KindArtist, domain.KindAlbum, domain.KindPhotoAlbum:
		return "Directory"
	case domain.KindTrack:
		return "Track"
	case domain.KindPhoto:
		return "Photo"
	case domain.KindExtra:
		// A Video, like a film: an extra is something a client plays. What
		// makes it an extra is the type and the subtype on the row, which
		// the extras route writes.
		return "Video"
	default:
		return "Video"
	}
}

// container reports whether a kind gathers other things rather than being a
// file, which is what decides whether its key points at its children.
func isContainer(kind domain.Kind) bool { return elementFor(kind) == "Directory" }

// plexType is the type string a client switches on.
func plexType(kind domain.Kind) string { return string(kind) }

func millisOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func keyFor(id int64) string { return fmt.Sprintf("/library/metadata/%d", id) }

// guid is a thing's id in a catalogue such as TMDB's.
type guid struct {
	ID string `xml:"id,attr" json:"id"`
}

// deck holds the one thing that is next.
type deck struct {
	Metadata entry
}

func (d deck) MarshalXML(enc *xml.Encoder, start xml.StartElement) error {
	if err := enc.EncodeToken(start); err != nil {
		return err
	}
	if err := enc.EncodeElement(d.Metadata, xml.StartElement{Name: xml.Name{Local: elementName(d.Metadata)}}); err != nil {
		return err
	}
	return enc.EncodeToken(start.End())
}
