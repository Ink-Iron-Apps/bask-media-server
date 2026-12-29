// Command bms is the Bask Media Server.
//
// One binary, one SQLite file, no runtime to install. It scans the folders it
// is pointed at and serves them in the shape Plex clients expect, which is why
// Bask and anything else that speaks that dialect can use it today.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/inknironapps/bask-media-server/internal/admin"
	"github.com/inknironapps/bask-media-server/internal/artwork"
	"github.com/inknironapps/bask-media-server/internal/cloud"
	"github.com/inknironapps/bask-media-server/internal/detect"
	"github.com/inknironapps/bask-media-server/internal/direct"
	"github.com/inknironapps/bask-media-server/internal/domain"
	"github.com/inknironapps/bask-media-server/internal/enrich"
	"github.com/inknironapps/bask-media-server/internal/ffprobe"
	"github.com/inknironapps/bask-media-server/internal/fingerprint"
	"github.com/inknironapps/bask-media-server/internal/history"
	"github.com/inknironapps/bask-media-server/internal/jellyfin"
	"github.com/inknironapps/bask-media-server/internal/jobs"
	"github.com/inknironapps/bask-media-server/internal/metadata/trakt"
	"github.com/inknironapps/bask-media-server/internal/metadata/wikidata"
	"github.com/inknironapps/bask-media-server/internal/nowplaying"
	"github.com/inknironapps/bask-media-server/internal/opensubtitles"
	"github.com/inknironapps/bask-media-server/internal/plexapi"
	"github.com/inknironapps/bask-media-server/internal/scan"
	"github.com/inknironapps/bask-media-server/internal/shelf"
	"github.com/inknironapps/bask-media-server/internal/store"
	"github.com/inknironapps/bask-media-server/internal/subsync"
	"github.com/inknironapps/bask-media-server/internal/subtitles"
	"github.com/inknironapps/bask-media-server/internal/transcode"
	"github.com/inknironapps/bask-media-server/internal/web"
	"github.com/inknironapps/bask-media-server/internal/webhook"
)

// version is stamped by the build; a client shows it and the update path will
// compare it, so it is not cosmetic.
var version = "0.1.0-dev"

type sectionFlag struct {
	specs []string
}

func (s *sectionFlag) String() string { return strings.Join(s.specs, ",") }

func (s *sectionFlag) Set(value string) error {
	if strings.Count(value, ":") < 2 {
		return errors.New(`want "Title:movies|shows|music|photos:/path"`)
	}
	s.specs = append(s.specs, value)
	return nil
}

func main() {
	var (
		dbPath      = flag.String("db", "bms.db", "path to the library database")
		addr        = flag.String("addr", "127.0.0.1:32500", "address to listen on")
		publicAddr  = flag.String("public-addr", "", "a second address to listen on, with no admin interface, for whatever puts this server on the internet to point at")
		name        = flag.String("name", "Bask Media Server", "name clients show for this server")
		memLimit    = flag.Int64("mem-limit", 256, "soft memory ceiling in MiB; the collector works harder near it")
		scanNow     = flag.Bool("scan", false, "scan every section before serving")
		probe       = flag.Bool("probe", true, "measure durations with ffprobe during a scan")
		enrichNow   = flag.Bool("enrich", false, "ask the metadata provider about anything it has not seen")
		detectNow   = flag.Bool("detect-markers", false, "find intro and credits markers by comparing each season's audio")
		ffmpegPath  = flag.String("ffmpeg", "", "path to ffmpeg, used for marker detection (default: found on PATH)")
		ffprobePath = flag.String("ffprobe", "", "path to ffprobe, used to measure durations and read chapters (default: found on PATH)")
		logPath     = flag.String("log", "", "write the log to this file instead of standard error")
		detectJobs  = flag.Int("detect-workers", 0, "how many files to fingerprint at once (default: half the CPUs)")
		adminUI     = flag.Bool("admin", true, "serve the admin web interface at /admin")
		webUI       = flag.Bool("web", true, "serve the viewing web interface at /web")
		jellyfinAPI = flag.Bool("jellyfin", true, "answer the Jellyfin API, so clients can be pointed straight at this server")
		transcodes  = flag.Int("transcode-sessions", 3, "how many files may be converted at once for clients that cannot play them; 0 turns conversion off")
		accel       = flag.String("hwaccel", "auto", "hardware encoder to convert with: auto, off, or one of vaapi, nvenc, qsv, videotoolbox, amf. Anything other than off falls back to the processor if the hardware does not work")
		artworkDir  = flag.String("artwork", "", "where to cache posters and backdrops (default: beside the database)")
		artworkMB   = flag.Int64("artwork-cache-mb", 512, "cap on the artwork cache in MiB")
		tmdbKey     = flag.String("tmdb-key", "", "TMDB API key or v4 read token; falls back to BMS_TMDB_API_KEY")
		backupEvery = flag.Duration("backup-every", 24*time.Hour, "how often to copy the database; 0 turns it off")
		backupDir   = flag.String("backup-dir", "", "where to write database copies (default: a folder beside the database)")
		keepBackups = flag.Int("keep-backups", 7, "how many database copies to keep")
		configPath  = flag.String("config", "", "read settings from this file; anything also given on the command line wins")
		showVersion = flag.Bool("version", false, "print the version and exit")
		sections    sectionFlag
	)
	flag.Var(&sections, "section", `add a library on first run, as "Title:movies|shows|music|photos:/path" (repeatable)`)
	flag.Parse()

	if *showVersion {
		fmt.Printf("bms %s %s/%s\n", version, runtime.GOOS, runtime.GOARCH)
		return
	}

	// Settings from a file, for an installation that runs as a service.
	//
	// The service unit names a file rather than carrying the whole command
	// line, so changing a library means editing a text file instead of a unit
	// or a scheduled task. Applied after parsing so the command line still
	// wins, which is what makes a one-off override possible without editing
	// the file the service depends on.
	if path := strings.TrimSpace(*configPath); path != "" {
		if err := applyConfig(flag.CommandLine, path); err != nil {
			fmt.Fprintf(os.Stderr, "bms: %v\n", err)
			os.Exit(1)
		}
	}

	// Where the log goes.
	//
	// Standard error by default, which is right for a terminal and for
	// anything that captures a child's output. A path instead, for the case
	// this exists for: a Windows scheduled task has no console, so the only
	// way to keep a log was to wrap the server in cmd.exe and append with
	// ">>". That wrapper is worse than it looks — every start leaves a
	// cmd.exe holding the file open, and the next server's first write
	// contends with it, which presents as a process that is alive, silent
	// and not listening. Opening the file here removes the wrapper and the
	// whole class of problem with it.
	logTo := os.Stderr
	if path := strings.TrimSpace(*logPath); path != "" {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "bms: cannot open the log at %s: %v\n", path, err)
			os.Exit(1)
		}
		defer file.Close()
		logTo = file
	}
	log := slog.New(slog.NewTextHandler(logTo, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	// A soft ceiling rather than a hard one: Go's collector becomes more
	// aggressive as the process approaches it, which is a slower server rather
	// than a dead one. See docs/RESOURCE-BUDGET.md.
	if *memLimit > 0 {
		debug.SetMemoryLimit(*memLimit * 1 << 20)
	}

	key := *tmdbKey
	if key == "" {
		key = os.Getenv("BMS_TMDB_API_KEY")
	}

	if err := run(context.Background(), log, runConfig{
		dbPath:      *dbPath,
		addr:        *addr,
		publicAddr:  *publicAddr,
		name:        *name,
		scanNow:     *scanNow,
		probe:       *probe,
		enrichNow:   *enrichNow,
		detectNow:   *detectNow,
		adminUI:     *adminUI,
		webUI:       *webUI,
		jellyfin:    *jellyfinAPI,
		transcodes:  *transcodes,
		accel:       *accel,
		ffmpegPath:  *ffmpegPath,
		ffprobePath: *ffprobePath,
		detectJobs:  *detectJobs,
		artworkDir:  *artworkDir,
		artworkMB:   *artworkMB,
		tmdbKey:     key,
		backupEvery: *backupEvery,
		backupDir:   *backupDir,
		keepBackups: *keepBackups,
		sections:    sections.specs,
	}); err != nil {
		log.Error("bms stopped", "error", err)
		os.Exit(1)
	}
}

type runConfig struct {
	dbPath     string
	addr       string
	publicAddr string
	name       string
	scanNow    bool
	probe      bool
	enrichNow  bool
	detectNow  bool
	adminUI    bool
	webUI      bool
	jellyfin   bool
	transcodes int
	accel      string
	ffmpegPath string

	// ffprobePath is where ffprobe is, for the same reason ffmpegPath is: a
	// service does not share the PATH of whoever installed it, and Go
	// refuses to run a binary it found relative to the working directory.
	ffprobePath string
	detectJobs  int
	artworkDir  string
	artworkMB   int64
	tmdbKey     string

	// backupEvery is how often the database is copied, backupDir where the
	// copies go and keepBackups how many are kept. The copy is taken while
	// the server runs — see store.Backup — so there is no reason not to do
	// it by default: the one thing here that cannot be rebuilt from the files
	// on disk is this database.
	backupEvery time.Duration
	backupDir   string
	keepBackups int

	sections []string
}

func run(ctx context.Context, log *slog.Logger, cfg runConfig) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Said before it happens, because both of the things that can be slow
	// here are silent otherwise: another process still holding the file, and
	// a write-ahead log to replay after an unclean stop. A server that is
	// alive with a closed port and an empty log is the hardest kind of
	// problem to look at, and this is one line.
	log.Info("opening the library database", "path", cfg.dbPath)
	if read, took := store.Warm(ctx, cfg.dbPath); took > time.Second {
		log.Info("read the library database ahead", "bytes", read, "elapsed", took.Round(time.Millisecond))
	}
	db, err := store.Open(ctx, cfg.dbPath)
	if err != nil {
		return err
	}
	log.Info("library database open")
	defer db.Close()

	machineID, err := machineIdentity(ctx, db)
	if err != nil {
		return err
	}

	// First run: one admin account and one token, printed once. There is no
	// account server to fall back on, by design, so the token is how the first
	// client gets in.
	users, err := db.CountUsers(ctx)
	if err != nil {
		return err
	}
	if users == 0 {
		user, err := db.CreateUser(ctx, "admin", true)
		if err != nil {
			return err
		}
		token, err := db.IssueToken(ctx, user.ID, "first run")
		if err != nil {
			return err
		}
		log.Info("created the admin account; this token is shown once", "token", token)
	}

	if err := addSections(ctx, db, log, cfg.sections); err != nil {
		return err
	}

	// Artwork is a cache beside the database by default, so one path is the
	// whole of this server's state and a backup is a copy of one directory.
	artworkDir := cfg.artworkDir
	if artworkDir == "" {
		artworkDir = filepath.Join(filepath.Dir(cfg.dbPath), "artwork")
	}
	images, err := artwork.New(artworkDir, cfg.artworkMB<<20, 2)
	if err != nil {
		return err
	}

	// The outside tools, found once at startup and shared by the command-line
	// passes and the admin interface alike. Each one is optional: a library
	// with no ffprobe has no durations, a library with no ffmpeg has no
	// detected intros, and both are browsable and playable regardless.
	var prober scan.Prober
	if cfg.probe {
		found, err := ffprobe.New(cfg.ffprobePath)
		if err != nil {
			log.Warn("no ffprobe; durations and chapters will be missing until one is installed", "error", err)
		} else {
			prober = found
		}
	}
	var printer detect.Printer
	if found, err := fingerprint.New(cfg.ffmpegPath); err != nil {
		log.Warn("no ffmpeg; intros cannot be detected from audio until one is installed", "error", err)
	} else {
		printer = found
	}

	// Conversion for clients that cannot play a file as it is. Optional in
	// every direction: no ffmpeg, or -transcode-sessions 0, and every client
	// gets the file itself — which is what almost all of them want anyway.
	var transcoder *transcode.Manager
	if cfg.transcodes > 0 {
		made, err := transcode.New(transcode.Options{
			FFmpeg:      cfg.ffmpegPath,
			Root:        filepath.Join(filepath.Dir(cfg.dbPath), "transcodes"),
			MaxSessions: cfg.transcodes,
			Accel:       cfg.accel,
			Log:         log,
		})
		if err != nil {
			log.Warn("no ffmpeg, so nothing can be converted for a client that cannot play it", "error", err)
		} else {
			transcoder = made
			defer transcoder.Shutdown()
		}
	}

	// One notifier, shared. Nothing is sent unless somebody has added a
	// destination, and an event is queued rather than delivered inline: a
	// viewer pressing play waits for this server, never for somebody else's
	// home automation.
	notifier := webhook.New(webhook.Options{
		DB:  db,
		Log: log,
		Name: func() string {
			// Read each time rather than held: the name is a setting that
			// can change from the admin interface without a restart.
			if stored, err := db.ServerValue(context.Background(), store.KeyFriendlyName); err == nil && stored != "" {
				return stored
			}
			return cfg.name
		},
	})
	defer notifier.Close()

	runner := &jobs.Runner{
		DB:       db,
		Log:      log,
		Prober:   prober,
		Printer:  printer,
		Provider: jobs.TMDBProvider(db, cfg.tmdbKey, 4),
		Groups:   &wikidata.Client{},
		Stories: &trakt.Client{Key: func(ctx context.Context) (string, error) {
			return db.ServerValue(ctx, store.KeyTrakt)
		}},
		Sources:     jobs.ArtworkSources(db, cfg.tmdbKey, 4, log),
		Specials:    jobs.SpecialsPlacement(db, log),
		Artwork:     images,
		Workers:     cfg.detectJobs,
		BackupDir:   cfg.backupDir,
		KeepBackups: cfg.keepBackups,
	}
	if path := ffmpegPath(cfg.ffmpegPath); path != "" {
		runner.Ear = &subsync.Listener{Path: path}
	}
	// What a finished pass and a new item become. The mapping lives here
	// rather than in either package, because the passes read the database the
	// notifier reads and neither should have to import the other.
	runner.Notify = func(notice jobs.Notice) {
		switch notice.Kind {
		case jobs.NoticeAdded:
			if notice.Item != nil {
				notifier.Send(webhook.NewItem(*notice.Item, notice.Section))
			}
		case jobs.NoticeDone:
			notifier.Send(webhook.JobFinished(
				string(notice.Job.Kind), notice.Job.Target, notice.Job.Note,
				notice.Job.Elapsed(), nil))
		case jobs.NoticeFailed:
			notifier.Send(webhook.JobFinished(
				string(notice.Job.Kind), notice.Job.Target, notice.Job.Note,
				notice.Job.Elapsed(), notice.Err))
		}
	}
	// Nothing started here outlives the process: rule 4 of the resource
	// budget, and the reason a job is cancellable in the first place.
	defer runner.Shutdown()

	if cfg.scanNow {
		scanner := &scan.Scanner{DB: db, Prober: prober, Log: log, Artwork: images}
		list, err := db.Sections(ctx)
		if err != nil {
			return err
		}
		for _, section := range list {
			if _, err := scanner.Section(ctx, section); err != nil {
				return fmt.Errorf("scan %s: %w", section.Title, err)
			}
		}
	}

	if cfg.enrichNow {
		provider, err := runner.Provider(ctx)
		if err != nil {
			log.Warn("nothing can be enriched", "error", err)
		} else {
			enricher := &enrich.Enricher{DB: db, Provider: provider, Artwork: images, Log: log}
			if _, err := enricher.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				return err
			}
		}
	}

	// Markers after metadata, and before serving: both are catch-up passes
	// over whatever the scan just found, and a client that connects while one
	// is running simply sees fewer markers than it will later.
	if cfg.detectNow {
		if printer == nil {
			log.Warn("no ffmpeg, so no markers can be detected; install one or pass -ffmpeg")
		} else {
			detector := &detect.Detector{DB: db, Printer: printer, Log: log, Workers: cfg.detectJobs}
			if _, err := detector.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				return err
			}
			if swept, err := db.SweepFingerprints(ctx); err != nil {
				log.Warn("could not sweep stale fingerprints", "error", err)
			} else if swept > 0 {
				log.Info("dropped fingerprints for files that have changed", "count", swept)
			}
		}
	}

	// One converter, shared: it holds a path and a timeout, and the work it
	// does is per request.
	converter := &subtitles.Converter{FFmpeg: ffmpegPath(cfg.ffmpegPath)}

	// One register of who is watching what, shared by every surface, because
	// a household watching on three devices is one list and not three. It
	// holds nothing across a restart by design: a stream is true only while
	// it is happening.
	// One recorder, which is the register's memory. The register holds what
	// is true now and throws it away; this writes down what happened.
	recorder := history.New(history.Options{DB: db, Log: log})

	watching := nowplaying.Options{
		Changes: func(change nowplaying.Change) {
			// The log first, then the notification. A record of the evening
			// is worth more than a message about it, and the two are
			// independent: a webhook nobody configured costs nothing here,
			// and a destination that is down cannot stop the log.
			recorder.Record(change)
			if event, ok := webhook.Playback(change); ok {
				notifier.Send(event)
			}
		},
	}
	if transcoder != nil {
		// Assigned only when there is one, because a nil manager in an
		// interface field is not nil and the register would call it.
		watching.Transcoder = transcoder
	}
	playing := nowplaying.New(watching)

	// One subtitle fetcher, shared. The key is read when it is needed rather
	// than held, so saving one in the admin interface works without a
	// restart — and an empty one means this server never asks anybody
	// anything.
	fetcher := &subtitles.Fetcher{
		DB:  db,
		Log: log,
		Key: func(ctx context.Context) (string, error) {
			return db.ServerValue(ctx, store.KeyOpenSubtitles)
		},
		Login: func(ctx context.Context) (opensubtitles.Login, error) {
			user, err := db.ServerValue(ctx, store.KeySubtitleUser)
			if err != nil || user == "" {
				return opensubtitles.Login{}, err
			}
			password, err := db.ServerValue(ctx, store.KeySubtitlePassword)
			return opensubtitles.Login{Username: user, Password: password}, err
		},
	}
	runner.Shop = fetcher

	// The link to the Bask account service, if this server has ever been
	// claimed. Constructed unconditionally and cheaply: it reads nothing
	// until something asks it to, and an unclaimed server answers every
	// question with "not linked". See docs/CLOUD-ACCOUNTS.md.
	accounts := &cloud.Service{Values: db, Log: log}
	outside := &direct.Service{Values: db, Names: accounts, Log: log}

	api := &plexapi.Server{
		Store: db, Log: log, Name: cfg.name, MachineID: machineID, Version: version,
		Artwork: images, Subtitles: converter, Playing: playing, Fetcher: fetcher,
		Cloud: accounts, Rescan: runner,
	}
	// Assigned only when there is one: a nil in an interface is not nil.
	if transcoder != nil {
		api.Transcoder = transcoder
	}
	if prober != nil {
		api.Prober = prober
	}

	// Where a browser that asks for the root is sent. The watching interface
	// when there is one, because that is what most people opening the
	// address want; the admin panel otherwise, since a server with no
	// watching interface is one being set up. The API still owns the root
	// for every request that is not a browser.
	switch {
	case cfg.webUI:
		api.RootRedirect = "/web/"
	case cfg.adminUI:
		api.RootRedirect = "/admin/"
	}

	// One listener for every surface. The Plex-compatible API owns the root,
	// because that is where clients look for it; the interfaces are mounted
	// under /admin and /web, where Go's mux redirects the bare path to the
	// directory form for a browser by itself.
	handler := http.Handler(api.Handler())
	if cfg.adminUI || cfg.webUI || cfg.jellyfin {
		root := http.NewServeMux()
		// For the programs that look after audiobooks. See internal/shelf.
		root.Handle(shelf.Prefix+"/", (&shelf.Server{Store: db, Log: log, Scan: runner}).Handler())
		if cfg.jellyfin {
			// A second presenter over the same library, for the clients that
			// are told an address rather than an account — which is every
			// client a server like this one can actually be reached by.
			emby := &jellyfin.Server{
				Store: db, Log: log, Name: cfg.name, MachineID: machineID, Version: version,
				Artwork: images, Subtitles: converter, Playing: playing, Fetcher: fetcher,
				Rescan: runner,
			}
			if transcoder != nil {
				emby.Transcoder = transcoder
			}
			if prober != nil {
				// Together these are what lets a client ask for a smaller
				// version of a file: one to measure it, one to convert it.
				emby.Prober = prober
			}
			handler := emby.Handler()
			// Every spelling the presenter claims, and only those. The
			// lower-case courtesy spellings are in that list too, minus the
			// ones the Plex surface owns — which is a decision for the
			// package that knows its own vocabulary rather than for this
			// loop. See jellyfin.Prefixes.
			for _, prefix := range jellyfin.Prefixes() {
				root.Handle(prefix, handler)
			}
		}
		if cfg.adminUI {
			panel := &admin.Server{
				DB:        db,
				Jobs:      runner,
				Log:       log,
				Name:      cfg.name,
				MachineID: machineID,
				Version:   version,
				Artwork:   images,
				Started:   time.Now(),
				Playing:   playing,
				Fetcher:   fetcher,
				Notifier:  notifier,
				// The same directory the passes write to, so the page lists
				// what is actually there rather than where it would guess.
				BackupDir:   cfg.backupDir,
				KeepBackups: cfg.keepBackups,
				Cloud:       accounts,
				Direct:      outside,
			}
			if cfg.webUI {
				panel.Player = "/web/"
			}
			if transcoder != nil {
				panel.Transcoding = transcoder.Sessions
			}
			root.Handle("/admin/", panel.Handler())
		}
		if cfg.webUI {
			viewing := &web.Server{
				Store:   db,
				Log:     log,
				Name:    cfg.name,
				Artwork: images,
				Playing: playing,
			}
			if prober != nil {
				viewing.Prober = prober
			}
			if transcoder != nil {
				viewing.Transcoder = transcoder
			}
			viewing.Subtitles = converter
			if accounts != nil {
				viewing.Accounts, viewing.Resolve = accounts, api.CloudCredential
			}
			root.Handle("/web/", viewing.Handler())
		}
		root.Handle("/", api.Handler())
		handler = root
	}

	servers := []*http.Server{listener(cfg.addr, handler)}
	if cfg.publicAddr != "" {
		servers = append(servers, listener(cfg.publicAddr, withoutAdmin(handler)))
		log.Info("serving without the admin interface", "addr", cfg.publicAddr)
	}

	// Does nothing until it is turned on in the admin interface, which takes
	// effect without a restart.
	outside.Handler = withoutAdmin(handler)
	outsideDone := make(chan struct{})
	go func() {
		defer close(outsideDone)
		outside.Run(ctx)
	}()

	errs := make(chan error, len(servers))
	log.Info("serving", "addr", cfg.addr, "machineIdentifier", machineID, "version", version,
		"admin", cfg.adminUI, "web", cfg.webUI)
	for _, srv := range servers {
		go func() {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errs <- err
				return
			}
			errs <- nil
		}()
	}

	go reportMemory(ctx, log)
	go recordOnSchedule(ctx, recorder, playing)
	if cfg.backupEvery > 0 {
		log.Info("the database will be copied on a timer",
			"every", cfg.backupEvery, "keep", cfg.keepBackups)
		go backupOnSchedule(ctx, runner, cfg.backupEvery, log)
	}

	// The libraries that asked to scan themselves, scanned without being
	// asked. Always started, and not conditional on anything: a server where
	// no library has a schedule has a loop that queries a table of a handful
	// of rows once a minute, which is cheaper than a flag deciding whether
	// to start it — and it means turning a schedule on in the interface
	// takes effect without a restart.
	go runner.Schedule(ctx)

	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
		// What was playing, written down before the process goes. The rows
		// stay marked incomplete on purpose: these streams did not end, the
		// server did.
		recorder.Flush(playing.List())
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var failed error
		for _, srv := range servers {
			failed = errors.Join(failed, srv.Shutdown(shutdownCtx))
		}
		<-outsideDone
		return failed
	}
}

func listener(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// No write timeout on purpose: a response here can be a two-hour film
		// streaming at the speed the client plays it, and a write deadline
		// would cut it off mid-sentence.
		IdleTimeout: 2 * time.Minute,
	}
}

// withoutAdmin is everything the server does except the admin interface, and
// what other programs manage audiobooks with.
//
// A separate listener rather than a rule about where a request came from: a
// tunnel or a proxy makes every request look local, and a header saying
// otherwise is one a stranger can write. The mux tidies a path before it
// matches, so no spelling of /admin gets past it.
func withoutAdmin(handler http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/admin", http.NotFound)
	mux.HandleFunc("/admin/", http.NotFound)
	mux.HandleFunc(shelf.Prefix+"/", http.NotFound)
	mux.Handle("/", handler)
	return mux
}

// ffmpegPath resolves the converter's binary: what was asked for, or
// whatever is on PATH, or nothing — in which case the conversions that need
// no ffmpeg still work and the rest report that they cannot.
func ffmpegPath(configured string) string {
	if configured != "" {
		return configured
	}
	found, err := exec.LookPath("ffmpeg")
	if err != nil {
		return ""
	}
	return found
}

// machineIdentity returns this server's permanent id, creating it once.
//
// Clients key everything they remember on this value, so regenerating it would
// silently orphan every setting and downloaded file on every device.
func machineIdentity(ctx context.Context, db *store.DB) (string, error) {
	const key = "machine_identifier"
	existing, err := db.ServerValue(ctx, key)
	if err != nil {
		return "", err
	}
	if existing != "" {
		return existing, nil
	}

	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate machine identifier: %w", err)
	}
	id := hex.EncodeToString(raw)
	if err := db.SetServerValue(ctx, key, id); err != nil {
		return "", err
	}
	return id, nil
}

func addSections(ctx context.Context, db *store.DB, log *slog.Logger, specs []string) error {
	if len(specs) == 0 {
		return nil
	}
	existing, err := db.Sections(ctx)
	if err != nil {
		return err
	}
	have := make(map[string]bool, len(existing))
	for _, s := range existing {
		have[s.Title] = true
	}

	for _, spec := range specs {
		parts := strings.SplitN(spec, ":", 3)
		title, kind, root := parts[0], domain.SectionKind(parts[1]), parts[2]
		if !kind.Valid() {
			return fmt.Errorf("section %q: kind must be movies, shows, music or photos", title)
		}
		if have[title] {
			continue
		}
		if _, err := db.CreateSection(ctx, title, kind, []string{root}); err != nil {
			return err
		}
		log.Info("added section", "title", title, "kind", string(kind), "root", root)
	}
	return nil
}

// backupOnSchedule copies the database on a timer.
//
// Through the job runner rather than by calling the store directly, so a
// scheduled copy is the same thing as one somebody pressed the button for:
// it appears in Activity, it can be cancelled, and two of them cannot run at
// once — a second VACUUM INTO while the first is still writing is two copies
// of a large file on a machine that may not have room for one.
//
// The first copy is taken one interval in, not at startup: a server that is
// restarted repeatedly while somebody is setting it up should not write a
// backup each time.
func backupOnSchedule(ctx context.Context, runner *jobs.Runner, every time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := runner.Start(ctx, jobs.KindBackup, 0); err != nil {
				// Busy means a pass is already running, which is not a
				// failure: the next tick will do it.
				log.Warn("could not start the scheduled backup", "error", err)
			}
		}
	}
}

// historyBeat is how often an open row in the log is brought up to date.
//
// A row's length would otherwise be fixed at the moment the stream started
// and corrected only when it ended, so a machine that lost power mid-film
// would record a film that lasted no time at all. A minute is what that
// failure costs, against one small write a minute per stream.
const historyBeat = time.Minute

// recordOnSchedule keeps the activity log's open rows honest.
func recordOnSchedule(ctx context.Context, recorder *history.Recorder, playing *nowplaying.Registry) {
	ticker := time.NewTicker(historyBeat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// List expires streams nobody has reported, which is what turns
			// a television switched off at the wall into a closed row.
			recorder.Sweep(playing.List())
		}
	}
}

// reportMemory logs resident memory hourly.
//
// A number in a log is how a slow leak gets noticed before the machine starts
// swapping, and it costs one line an hour.
func reportMemory(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var stats runtime.MemStats
			runtime.ReadMemStats(&stats)
			log.Info("memory",
				"heapMB", stats.HeapAlloc>>20,
				"sysMB", stats.Sys>>20,
				"goroutines", runtime.NumGoroutine())
		}
	}
}
