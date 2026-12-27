package plexapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/ffprobe"
	"github.com/inknironapps/bask-media-server/internal/nowplaying"
	"github.com/inknironapps/bask-media-server/internal/playback"
	"github.com/inknironapps/bask-media-server/internal/serve"
	"github.com/inknironapps/bask-media-server/internal/store"
	"github.com/inknironapps/bask-media-server/internal/subtitles"
	"github.com/inknironapps/bask-media-server/internal/transcode"
)

// Converting a film for a Plex client.
//
// Plex calls it the universal transcoder and it is two requests with the same
// parameters: "decision" asks what would happen, "start" makes it happen and
// answers with an HLS playlist. What the client can take arrives in a small
// language of its own, X-Plex-Client-Profile-Extra, of which this reads the
// parts that decide anything here: the container, the sound it can decode, and
// the ceilings.
//
// The picture is always encoded again, as H.264, even where the one in the
// file would do. That is what puts a keyframe at the start of every segment,
// which is what lets the playlist cover the whole film from the first second
// and a viewer jump anywhere in it. A client that can play the file as it is
// asks for the file.

// Prober measures a file.
type Prober interface {
	Probe(ctx context.Context, path string) (ffprobe.Info, error)
}

// Transcoder is the part of the transcode manager this presenter uses.
type Transcoder interface {
	Start(req transcode.Request) (*transcode.Session, error)
	Get(id string) (*transcode.Session, bool)
	Stop(id string)
	StopPrefix(prefix string)
	StopOthers(prefix, keep string)
	TouchPrefix(prefix string)
}

const (
	transcodeBase = "/video/:/transcode/universal/"

	// originalCeiling is the bit rate for a client that asked for no smaller
	// a picture but cannot be sent the file.
	originalCeiling = 20_000_000

	decisionDirect     = 1000
	decisionConvert    = 1001
	decisionImpossible = 2000
)

func (s *Server) transcodeRoutes(mux *http.ServeMux, authed func(string, http.HandlerFunc)) {
	authed("GET "+transcodeBase+"decision", s.transcodeDecision)
	authed("GET "+transcodeBase+"start.m3u8", s.transcodeStart)
	authed("GET "+transcodeBase+"ping", s.transcodePing)
	authed("GET "+transcodeBase+"stop", s.transcodeStop)
	authed("GET "+transcodeBase+"session/{session}/{file}", s.transcodeFile)
	// A Chromecast is a web page, and asks permission first.
	mux.HandleFunc("OPTIONS "+transcodeBase, func(w http.ResponseWriter, _ *http.Request) {
		fromAnyPage(w)
		w.Header().Set("Access-Control-Allow-Headers", "Range")
		w.WriteHeader(http.StatusNoContent)
	})
}

// fromAnyPage lets a page from elsewhere read the answer. Nothing is given
// away by it: the address itself carries the credential, and a page that does
// not have that gets nothing.
func fromAnyPage(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range")
}

func (s *Server) converts() bool { return s.Prober != nil && s.Transcoder != nil }

/* ---------- what the client asked for ---------- */

// profile is what a client said about the stream it can take.
type profile struct {
	container string
	audio     []string
	bitRate   int64
	channels  int
}

var profileClause = regexp.MustCompile(`add-([a-z-]+)\(([^)]*)\)`)

func profileFrom(extra string) profile {
	out := profile{container: "mpegts", audio: []string{"aac"}}
	for _, clause := range profileClause.FindAllStringSubmatch(extra, -1) {
		args, err := url.ParseQuery(clause[2])
		if err != nil {
			continue
		}
		switch clause[1] {
		case "transcode-target":
			if args.Get("type") != "videoProfile" {
				continue
			}
			if args.Get("container") == "mp4" {
				out.container = "mp4"
			}
			if codecs := args.Get("audioCodec"); codecs != "" {
				out.audio = strings.Split(strings.ToLower(codecs), ",")
			}
		case "limitation":
			value, err := strconv.ParseInt(args.Get("value"), 10, 64)
			if err != nil || value <= 0 {
				continue
			}
			switch args.Get("name") {
			case "video.bitrate":
				out.bitRate = min(value, 1_000_000) * 1000
			case "audio.channels":
				out.channels = int(min(value, 8))
			}
		}
	}
	return out
}

// conversion is one film about to be converted, worked out from a request.
type conversion struct {
	item  *domain.Item
	part  domain.Part
	info  ffprobe.Info
	plan  playback.Plan
	width int

	// asIs is whether the client would also take the file.
	asIs bool
}

// errNoPicture is a file with nothing to convert.
var errNoPicture = errors.New("there is no picture in that file")

func (s *Server) conversionFrom(r *http.Request) (*conversion, error) {
	ctx, q := r.Context(), r.URL.Query()
	id, err := ratingKeyOf(q.Get("path"))
	if err != nil {
		return nil, store.ErrNotFound
	}
	item, err := s.db(ctx).Item(ctx, id)
	if err != nil {
		return nil, err
	}
	index := max(intQuery(r, "partIndex"), 0)
	if index >= len(item.Parts) {
		return nil, store.ErrNotFound
	}
	out := &conversion{item: item, part: item.Parts[index], asIs: q.Get("directPlay") == "1"}
	if out.info, err = s.Prober.Probe(ctx, out.part.Path); err != nil {
		return nil, err
	}
	video := out.info.Video()
	if video == nil {
		return nil, errNoPicture
	}

	want := profileFrom(firstOf(q.Get("X-Plex-Client-Profile-Extra"), r.Header.Get("X-Plex-Client-Profile-Extra")))
	plan := playback.Plan{
		Mode: playback.ModeTranscode, VideoCodec: "h264",
		TransportStream: want.container != "mp4",
	}
	var why []string

	out.width, plan.Height = video.Width, fitted(video.Width, video.Height, q.Get("videoResolution"))
	plan.ToneMap(video)
	if plan.Height > 0 {
		out.width = (video.Width*plan.Height/video.Height + 1) / 2 * 2
		why = append(why, fmt.Sprintf("the resolution is limited to %dp", plan.Height))
	}

	plan.VideoBitRate = originalCeiling
	if rate := s.fileRate(out); rate > 0 {
		plan.VideoBitRate = min(rate, originalCeiling)
	}
	ceiling := want.bitRate
	if cred := credFrom(ctx); cred != nil && cred.MaxBitRate > 0 && (ceiling <= 0 || cred.MaxBitRate < ceiling) {
		ceiling = cred.MaxBitRate
	}
	if ceiling > 0 {
		plan.VideoBitRate = min(plan.VideoBitRate, ceiling)
		why = append(why, fmt.Sprintf("the bitrate is limited to %.1f Mbps", float64(ceiling)/1_000_000))
	}

	if err := s.planSound(r, out, want, &plan); err != nil {
		return nil, err
	}
	if q.Get("subtitles") == "burn" {
		if plan.Burn, err = s.chosenBurn(ctx, out); err != nil {
			return nil, err
		}
		if plan.Burn != nil {
			why = append(why, "the subtitle is drawn into the picture")
		}
	}
	if len(why) == 0 {
		why = append(why, "the player asked not to be sent the file")
	}
	plan.Why = strings.Join(why, "; ")
	out.plan = plan
	return out, nil
}

// fileRate is what the file runs at, measured where it does not say.
func (s *Server) fileRate(c *conversion) int64 {
	if c.info.BitRate > 0 {
		return c.info.BitRate
	}
	if c.part.Size > 0 && c.info.Duration > 0 {
		return int64(float64(c.part.Size*8) / c.info.Duration.Seconds())
	}
	return 0
}

// fitted is the height at which a picture fits the size a client named,
// "1280x720", or zero where it already does and is left alone.
func fitted(width, height int, within string) int {
	w, h, found := strings.Cut(within, "x")
	maxWidth, widthErr := strconv.Atoi(w)
	maxHeight, heightErr := strconv.Atoi(h)
	if !found || widthErr != nil || heightErr != nil || maxWidth < 16 || maxHeight < 16 || width <= 0 || height <= 0 ||
		width <= maxWidth && height <= maxHeight {
		return 0
	}
	// Rounded down, because the encoder wants even numbers and rounding up
	// would leave the size that was asked for.
	return max(min(maxHeight, height*maxWidth/width)/2*2, 2)
}

// planSound picks the sound and what to do with it: the one the request names,
// else the one this account chose, else the first, carried over untouched
// where the client can decode it.
func (s *Server) planSound(r *http.Request, c *conversion, want profile, plan *playback.Plan) error {
	ctx, wanted := r.Context(), -1
	if id, err := strconv.ParseInt(r.URL.Query().Get("audioStreamID"), 10, 64); err == nil {
		if index, ours := streamIndex(id, c.part.ID); ours {
			wanted = index
		}
	}
	if user := userFrom(ctx); wanted < 0 && user != nil {
		streams, err := s.db(ctx).Streams(ctx, user.ID, []int64{c.item.ID})
		if err != nil {
			return err
		}
		for _, st := range streams[c.item.ID] {
			if st.PartID == c.part.ID && !st.Video && st.Selected {
				wanted = st.Index
			}
		}
	}

	audio := c.info.Audio()
	for i, st := range c.info.Streams {
		if st.Type == "audio" && st.Index == wanted {
			audio = &c.info.Streams[i]
		}
	}
	plan.AudioCodec = "aac"
	if audio == nil {
		return nil
	}
	plan.AudioStream = audio.Index
	fits := want.channels <= 0 || audio.Channels <= want.channels
	if fits && slices.Contains([]string{"aac", "ac3", "eac3", "mp3"}, audio.Codec) && slices.Contains(want.audio, audio.Codec) {
		plan.AudioCodec = "copy"
		return nil
	}
	plan.Channels = min(audio.Channels, 6)
	if want.channels > 0 {
		plan.Channels = min(plan.Channels, want.channels)
	}
	return nil
}

// chosenBurn is the subtitle this account has selected on the file, which is
// how Plex is told which one to draw.
func (s *Server) chosenBurn(ctx context.Context, c *conversion) (*playback.BurnIn, error) {
	user := userFrom(ctx)
	if user == nil {
		return nil, nil
	}
	ids := []int64{c.item.ID}
	found, err := s.db(ctx).Subtitles(ctx, ids)
	if err != nil {
		return nil, err
	}
	chosen, err := s.db(ctx).ChosenSubtitles(ctx, user.ID, ids)
	if err != nil {
		return nil, err
	}
	for _, sub := range found[c.item.ID] {
		if sub.PartID == c.part.ID && chosen[sub.ID] {
			return subtitles.BurnIn(found[c.item.ID], sub), nil
		}
	}
	return nil, nil
}

func firstOf(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

/* ---------- the two requests ---------- */

func (s *Server) transcodeDecision(w http.ResponseWriter, r *http.Request) {
	if !s.converts() {
		write(w, r, container{
			GeneralDecisionCode: decisionImpossible,
			GeneralDecisionText: "This server cannot convert video, because it has no ffmpeg.",
		})
		return
	}
	c, err := s.conversionFrom(r)
	if err != nil {
		s.conversionError(w, err)
		return
	}
	version := media{
		ID: c.item.ID, Duration: c.info.Duration.Milliseconds(), Selected: true,
		Container: c.part.Container,
		Part: []part{{
			ID: c.part.ID, Key: "/library/parts/" + strconv.FormatInt(c.part.ID, 10),
			Container: c.part.Container, Duration: c.info.Duration.Milliseconds(), Decision: "directplay",
		}},
	}
	out := container{Size: 1, GeneralDecisionCode: decisionDirect, GeneralDecisionText: "The file plays as it is."}
	if !c.asIs {
		out.GeneralDecisionCode, out.TranscodeDecisionCode = decisionConvert, decisionConvert
		out.GeneralDecisionText = "Converting, because " + c.plan.Why + "."
		version.Container, version.Protocol = containerName(c.plan), "hls"
		version.VideoCodec, version.Width, version.Height = "h264", c.width, c.height()
		version.VideoResolution = resolutionName(c.width, c.height())
		version.Bitrate = int(c.plan.VideoBitRate / 1000)
		version.Part[0].Container, version.Part[0].Decision = version.Container, "transcode"
	}
	out.Metadata = []entry{{
		Elem: elementFor(c.item.Kind), Type: string(c.item.Kind), Title: c.item.Title,
		RatingKey: strconv.FormatInt(c.item.ID, 10), Key: keyFor(c.item.ID), Media: []media{version},
	}}
	write(w, r, out)
}

func containerName(plan playback.Plan) string {
	if plan.TransportStream {
		return "mpegts"
	}
	return "mp4"
}

func (c *conversion) height() int {
	if c.plan.Height > 0 {
		return c.plan.Height
	}
	if video := c.info.Video(); video != nil {
		return video.Height
	}
	return 0
}

func (s *Server) transcodeStart(w http.ResponseWriter, r *http.Request) {
	fromAnyPage(w)
	if !s.converts() {
		http.Error(w, "this server has no ffmpeg", http.StatusNotFound)
		return
	}
	c, err := s.conversionFrom(r)
	if err != nil {
		s.conversionError(w, err)
		return
	}
	key := streamKey(r, c.item.ID)
	if s.refused(w, key) || s.tooManyStreams(w, r, key) {
		return
	}

	// A client keeps its session name when somebody picks another quality or
	// another language, so what is being made is part of the key and the one
	// it no longer wants is stopped first, to free its place.
	prefix := sessionPrefix(r)
	name := fmt.Sprintf("%s%d|%d|%d|%d|%s|%d|%s|%s", prefix, c.part.ID, c.plan.Height, c.plan.VideoBitRate,
		c.plan.AudioStream, c.plan.AudioCodec, c.plan.Channels, containerName(c.plan), c.plan.Burn.Key())
	s.Transcoder.StopOthers(prefix, name)

	offset, _ := strconv.ParseFloat(r.URL.Query().Get("offset"), 64)
	session, err := s.Transcoder.Start(transcode.Request{
		Key: name, Path: c.part.Path, Plan: c.plan, Duration: c.info.Duration,
		StartAt: min(time.Duration(max(offset, 0)*float64(time.Second)), c.info.Duration),
	})
	if errors.Is(err, transcode.ErrBusy) {
		w.Header().Set("Retry-After", "10")
		http.Error(w, "this server is already converting as much as it can", http.StatusServiceUnavailable)
		return
	}
	if err != nil {
		s.fail(w, "start transcoding", err)
		return
	}
	s.report(r, nowplaying.Stream{
		Key: key, ItemID: c.item.ID, Title: c.item.Title, Duration: c.info.Duration,
		Mode: string(c.plan.Mode), Why: c.plan.Why, Session: session.ID,
	})

	bandwidth := c.plan.VideoBitRate + 640_000
	writePlaylist(w, []byte(fmt.Sprintf("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d\nsession/%s/index.m3u8%s\n",
		bandwidth, c.width, c.height(), session.ID, carried(r, c.item.ID))))
}

// carried is what every address inside a playlist has to repeat: a relative
// address drops the query, and a player knows nothing but the address.
func carried(r *http.Request, itemID int64) string {
	q := url.Values{}
	token := firstOf(r.Header.Get(AssertionHeader), r.Header.Get("X-Plex-Token"), r.URL.Query().Get("X-Plex-Token"))
	q.Set("X-Plex-Token", token)
	if client := clientFrom(r); client != "" {
		q.Set("X-Plex-Client-Identifier", client)
	}
	q.Set("item", strconv.FormatInt(itemID, 10))
	return "?" + q.Encode()
}

func writePlaylist(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

func (s *Server) transcodeFile(w http.ResponseWriter, r *http.Request) {
	fromAnyPage(w)
	if s.Transcoder == nil {
		http.Error(w, "this server has no ffmpeg", http.StatusNotFound)
		return
	}
	itemID := int64(intQuery(r, "item"))
	if s.refused(w, streamKey(r, itemID)) {
		return
	}
	session, found := s.Transcoder.Get(r.PathValue("session"))
	// Somebody else's is as good as none.
	if !found || !strings.HasPrefix(session.Key(), accountPrefix(r)) {
		http.Error(w, "that playback session has ended", http.StatusGone)
		return
	}
	session.Touch()

	name := r.PathValue("file")
	if name == "index.m3u8" {
		body, err := session.Playlist(r.Context())
		if err != nil {
			s.segmentError(w, name, err)
			return
		}
		writePlaylist(w, transcode.Rewrite(body, "", carried(r, itemID)))
		return
	}
	path, err := session.Segment(r.Context(), name)
	if err != nil {
		s.segmentError(w, name, err)
		return
	}
	w.Header().Set("Content-Type", transcode.ContentType(name))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if err := serve.File(w, r, path); err != nil {
		s.fail(w, "serve segment", err)
	}
}

/* ---------- keeping it going, and ending it ---------- */

func accountPrefix(r *http.Request) string {
	var account int64
	if user := userFrom(r.Context()); user != nil {
		account = user.ID
	}
	return "plex|" + strconv.FormatInt(account, 10) + "|"
}

// sessionPrefix is what every conversion of one playback is filed under. It
// begins with the account, so that nobody can stop another's by its name.
func sessionPrefix(r *http.Request) string {
	return accountPrefix(r) + firstOf(r.URL.Query().Get("session"), clientFrom(r)) + "|"
}

func (s *Server) transcodePing(w http.ResponseWriter, r *http.Request) {
	if s.Transcoder != nil {
		s.Transcoder.TouchPrefix(sessionPrefix(r))
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) transcodeStop(w http.ResponseWriter, r *http.Request) {
	if s.Transcoder != nil {
		s.Transcoder.StopPrefix(sessionPrefix(r))
	}
	w.WriteHeader(http.StatusOK)
}

// converting is the session behind a stream, or empty for one that is the file
// itself.
func (s *Server) converting(key string) string {
	if s.Playing == nil || s.Transcoder == nil || key == "" {
		return ""
	}
	for _, stream := range s.Playing.List() {
		if stream.Key == key {
			if _, running := s.Transcoder.Get(stream.Session); running {
				return stream.Session
			}
		}
	}
	return ""
}

// stopConverting ends the work behind a stream whose viewer has stopped. A
// Plex client says so on its timeline and nowhere else.
func (s *Server) stopConverting(key string) {
	if session := s.converting(key); session != "" {
		s.Transcoder.Stop(session)
	}
}

func (s *Server) conversionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "no such file", http.StatusNotFound)
	case errors.Is(err, errNoPicture):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		s.fail(w, "plan a conversion", err)
	}
}

func (s *Server) segmentError(w http.ResponseWriter, name string, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		// The client went away, and needs no answer.
	case errors.Is(err, transcode.ErrNoSegment):
		http.Error(w, "no such segment", http.StatusNotFound)
	case errors.Is(err, transcode.ErrNotReady):
		w.Header().Set("Retry-After", "1")
		http.Error(w, "still converting", http.StatusServiceUnavailable)
	default:
		s.logger().Warn("transcode request failed", "what", name, "error", err)
		http.Error(w, "could not convert that", http.StatusInternalServerError)
	}
}
