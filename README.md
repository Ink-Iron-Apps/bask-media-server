# Bask Media Server

> **Development is paused** (31 December 2026). The released version keeps working, and problems
> that break it or put it at risk still get fixed. New features are not being added, and current
> versions of Bask Media Player do not offer to connect to it.

A media server that belongs to whoever runs it. One Go binary, one SQLite file,
no runtime to install and no account service anywhere.

It serves the library in the shape Plex clients expect, so Bask — and anything
else that speaks that dialect — works against it today. That is a presenter,
not the architecture: BMS's own API is a second presenter over the same domain,
and the Plex vocabulary never reaches storage or scanning.

## What works now

- Movie and show libraries scanned from the folder layout Bask's downloader and
  the usual renamers already produce
- Sections, items, seasons, episodes, search and Continue Watching
- Playback by direct play, with HTTP range requests so seeking works
- Audiobook libraries, with series, narrators, chapters and one place per book
- Playback progress, resume offsets and watched state, per user
- Local accounts and tokens; the first run prints an admin token once
- Libraries per account and per device: an account is given some of the
  libraries, and one of its devices can be narrowed further still
- Parental controls: an age rating ceiling per account, read from the
  certifications a provider carries so one number works across PG-13, 15,
  FSK 16 and TV-MA at once, with a PIN that lifts it for an evening in the
  browser
- Per-account limits on how much of the server one person may take: how many
  streams at once, and how many megabits — the bandwidth limit converts a
  stream down to fit rather than refusing it
- A watchlist, which is a playlist with a reserved name, so it is on the
  television and in Plex without either of them learning anything new
- Favourites, playlists and collections, on both APIs and in the browser
- Collections that fill themselves from rules, with new releases and the
  actors, directors and studios a library has most of offered ready made
- Film series and shared universes as collections, made from Wikidata with no
  key: the Thor films as Thor, and everything Marvel as its universe with the
  series set in it. Off until it is asked for, never touches a collection made
  by hand, and leaves alone any of its own that has been changed or deleted
- Quality on posters, one library at a time: 4K, HDR and Atmos drawn on films
  and series as they are sent, so the artwork itself is never altered
- Two cuts of a film as one film with two versions, named so a client can
  offer the choice
- Trailers and extras: the `Trailers/`, `Featurettes/` and `Deleted Scenes/`
  folders and the `-trailer` filenames, offered beside what they belong to on
  all three surfaces instead of becoming rows in the library
- Hardware encoding where the machine has it: VAAPI, NVENC, QSV,
  VideoToolbox or AMF, proved on the machine before it is used
- Watching and managing in one site: an administrator has a Manage link beside
  the libraries, and the server's own pages open inside the player. An address
  given to the internet has no management on it
- Now Playing in the admin interface: who is watching what, on which device,
  how far in, and whether anything is being converted — with a button that
  stops a stream and tells the client why
- Posters, backdrops and summaries from TMDB, cached on disk under a byte cap
- Fixing what the provider got wrong: correct a title, year or summary by
  hand, or pick the right entry out of the provider's list. A corrected item
  is left alone by later metadata passes, and the filename is still what a
  scan recognises it by
- Skip Intro and Skip Credits: markers read from a file's chapters, and
  measured from the audio a season's episodes share where there are none
- Subtitles in time: the server listens to each video and compares when people
  speak with when the lines of the subtitle files beside it show. One that is
  early, late or made for another frame rate is handed to every client
  corrected, and one that belongs to something else is listed
- Every Bask device on an account in one list with the version it runs, and one
  request that has them all update themselves
- Settings shared by every Bask client signed in to an account, so a change
  made on one device reaches the others
- Posters and details without a key, through a metadata service of Bask's that
  asks TMDB once for everybody. Off until it is turned on, and what it is sent
  is in [docs/METADATA-SERVICE.md](docs/METADATA-SERVICE.md)
- Moving from Plex, Jellyfin or Emby: what was watched and when, resume
  positions, favourites, and the playlists and collections made by hand,
  matched by file path, and the posters, summaries and casts, so no metadata
  key is needed. It is under Settings in the admin interface, changes nothing
  on the other server, and can be run again. Jellyfin and Emby keep only the
  last time each thing was watched, so that is all the history there is to copy
- Backups of the database, taken while the server runs — nightly by default,
  on a button in the interface, kept to the newest seven and downloadable, so
  the one thing here that a scan cannot rebuild has copies
- An activity log: who watched what, when, on which device, for how long, and
  what this server had to do to serve it. Opened when a stream starts and kept
  up to date while it runs, so a machine that loses power still has the film;
  the titles and names are written into each row, so the log stays readable
  after a film is deleted or an account removed. Watched is not position: a
  skip to the last ten minutes is a two-hour position and ten minutes
  watched, and time spent paused is subtracted. Administrator only, with one
  button that forgets it
- Webhooks: this server posts to an address of yours when something starts,
  pauses, stops, arrives in the library, or when a background pass finishes or
  fails. Either as a JSON object for something that parses it, or as one line
  of text for a notification service like ntfy. Signed with a secret you set,
  so a receiver on the open internet can tell a real event from anybody who
  learned the address. Nothing about where a viewer is up to is ever sent: a
  position report every ten seconds is not news
- An admin web interface at `/admin`: libraries, scan and detection progress,
  accounts and tokens, served from the binary with nothing to install
- A web interface for watching at `/web`: libraries, search, Continue
  Watching, and a player with Skip Intro
- Conversion on the fly for a client that cannot play a file as it is, and
  direct play — the file itself, untouched — for every client that can
- Searching OpenSubtitles for a subtitle a file does not have, matched by the
  file's own hash so it cannot drift out of time, written beside the media
  where the next scan finds it. Off until a key is saved: nothing about a
  library leaves the machine before that
- Subtitles drawn into the picture where a client cannot draw them itself: a
  PGS track off a Blu-ray is a sequence of images, and burning it in is the
  one thing a server can do that a client cannot
- Subtitles: the sidecar files beside the media and the streams inside it,
  with language, forced and SDH read from where they are written
- Music libraries: artists, albums and tracks from the files' own tags, with
  covers from the folder or from inside the files, and an album that plays in
  the browser while the library is browsed
- Photo libraries: the folder tree as albums, EXIF for when a photograph was
  taken and which way up it goes, and thumbnails made from the originals
  where they are
- A Jellyfin-compatible API, so a client can be pointed straight at this
  server by address — no account service in the middle

## Not yet

- Nothing from the list this project set out with. What comes next is whatever
  the household asks for.

## Installing it

Nothing here needs compiling, and there is no runtime to install first. Each
release carries a binary for every platform, checked against published
SHA-256 sums, and sets the server up to start at boot.

**Linux.** Installs the binary, creates a service account, writes
`/etc/bask-media-server/bms.conf` and enables a systemd service:

```
curl -fsSL https://baskmedia.app/install.sh | sudo sh
```

**Windows.** From an elevated PowerShell. Installs under Program Files and
registers a task that starts the server at boot:

```
irm https://baskmedia.app/install.ps1 | iex
```

**Docker.** The image carries `ffmpeg`, so conversion and marker detection work
with nothing else installed. Nothing in it is specific to any one
installation — no paths, no libraries, no keys — and it runs with no arguments
at all:

```
docker run -d --name bask-media-server \
  -p 32500:32500 \
  -v "$PWD/config:/config" \
  -v bms-data:/var/lib/bask-media-server \
  -v /mnt/media:/mnt/media:ro \
  ghcr.io/ink-iron-apps/bask-media-server:latest
```

It reads `/config/bms.conf` when one is mounted.
`packaging/docker-compose.yml` is the same thing as a compose file.

On the first start it tries to leave an annotated `bms.conf.example` beside it.
A mounted folder belongs to the host, so that only works when the folder is
writable by the container; when it is not, the log says so and gives you this
instead:

```
docker run --rm --entrypoint cat \
  ghcr.io/ink-iron-apps/bask-media-server:latest \
  /usr/share/bask-media-server/bms.conf.example > config/bms.conf
```

It runs as `1000:1000`, which is the first user on most machines, so media
owned by whoever downloaded it is usually readable as it stands. Where it is
not, `--user "$(id -u):$(id -g)"` is the answer rather than changing the files —
and then the data volume needs to be a directory you own too, because a named
volume is created owned by 1000 from the image. Mount `./data` over
`/var/lib/bask-media-server` and the server says so in its log if you forget.

Hardware encoding needs the device passed in: `--device /dev/dri` for VAAPI and
QSV, the NVIDIA runtime for NVENC.

**macOS, and anything else.** Download the archive for the platform from
[Releases](https://github.com/Ink-Iron-Apps/bask-media-server/releases/latest),
unpack it, and run the binary.

`ffmpeg` and `ffprobe` are found on `PATH` and are needed only for converting
files a client cannot play, measuring durations during a scan, and finding
intro and credits markers. Direct play works without them, and the container
image already has them.

### From source

```
go build ./cmd/bms
```

## Running it

A release installation reads its settings from a file, and
`packaging/bms.conf.example` is the annotated version of it with every setting
and its default. Each one has the same name as the matching flag, so there is
one vocabulary rather than two, and anything given on the command line wins
over the file:

```
db   = /var/lib/bask-media-server/bms.db
addr = 0.0.0.0:32500

section = Movies:movies:/mnt/media/Movies
section = TV Shows:shows:/mnt/media/TV Shows
scan = true
```

```
bms -config /etc/bask-media-server/bms.conf
```

The same thing with no file at all, which is what a first look wants:

```
bms -db ~/bms.db -addr 127.0.0.1:32500 \
    -section "Movies:movies:/mnt/media/Movies" \
    -section "TV Shows:shows:/mnt/media/TV Shows" \
    -section "Music:music:/mnt/media/Music" \
    -section "Photos:photos:/mnt/media/Pictures" \
    -scan
```

Libraries are read from `-section` on the first start only. After that they are
managed from the admin interface, which browses to a folder rather than asking
anyone to type a path.

The first start prints the admin token. Point a client at the address and give
it that token. Under systemd that line is in the journal:

```
journalctl -u bask-media-server | grep 'admin token'
```

Two catch-up passes are opt-in, because each one costs real time the first
time it runs and nothing afterwards:

```
# Posters, backdrops and summaries. Needs a TMDB key, from the flag or
# BMS_TMDB_API_KEY.
./bms -db ~/bms.db -enrich -tmdb-key "$TMDB_KEY"

# Skip Intro and Skip Credits. Needs ffmpeg; decodes the first and last ten
# minutes of each episode once, then compares each season's episodes.
./bms -db ~/bms.db -detect-markers
```

Both are resumable: a season or an item that has been looked at is not looked
at again, and a file that changes puts itself back in the queue.

## The admin interface

Open `http://<server>/admin` and sign in with an admin token — the one printed
on first run, or one issued from the Users page. There is no password store
here and no account service anywhere: the token is the credential, and signing
in exchanges it for a browser session that expires on its own.

From there:

- **Libraries.** Add one by browsing to its folder rather than typing a path,
  rename it, point it somewhere else, or remove it — removing a library
  forgets rows and never deletes a file. A folder that has gone away is
  reported on the row rather than quietly pruning the library on the next scan.
- **Activity.** Start a scan, a metadata pass or marker detection, watch what
  each one is doing, and stop one. Every pass commits as it goes, so stopping
  one keeps what it has already written.
- **Users.** Add accounts, make one an administrator, and issue or revoke a
  token per device. A token is shown once, because only its hash is stored.
  The last administrator cannot be deleted or demoted: there is nothing to
  recover from that but editing the database by hand.
- **Libraries per device.** Under each token is a row of libraries, and the
  ones ticked are the only ones that credential can reach. Ticking all of them
  is stored as no restriction at all, so a library added next month is visible
  to that device rather than quietly missing from it. Beside the label a human
  typed is what the client last called itself, which is how a list of
  credentials reads as a list of devices.
- **Settings.** Rename the server — clients see it immediately and nothing
  else about the server changes — and save the TMDB key so the metadata pass
  can run without a restart.

It is one page, one stylesheet and one script compiled into the binary, so a
release is still a single file and there is no Node, no bundler and no
framework at serve time. Run with `-admin=false` to leave it off entirely.

## Who sees which libraries

Two settings, and a request has to pass both.

**An account** is given some of the libraries, which is the Plex-shaped
question: this person gets the films and the music, that person does not get
the documentaries. Set under Users.

**A device** can be narrowed further, because a token is BMS's per-device
credential — the thing you can revoke for one television without touching
anybody else. Set under that account's Tokens. No second notion of a device is
invented, and nothing depends on the device id a client sends, which the
client writes itself and which changes when somebody reinstalls the app.

The two are combined rather than ranked: a device reaches a library only if
its account allows it *and* its own grants allow it. So a token cannot be used
to widen an account, and two grants that overlap nowhere — the account allowed
the films, the television allowed the music — mean that television reaches
neither. Contradictory instructions resolve to less access, never more.

Either setting left at every library is stored as no restriction at all, so a
library added next month is visible rather than quietly missing.

A restriction applies to every answer, not only the list of libraries:

- The libraries the client is told about, on both APIs.
- Anything addressed by id afterwards. A hidden film is a 404 for its
  metadata, its poster, its playback negotiation, its direct stream and its
  converted stream, and a Plex client's request for the file by part id is a
  404 too — that one never passes through the item it belongs to, so it is the
  door that would otherwise be left open.
- Search, the home screen rows, Next Up and Continue Watching, which are built
  across every library at once and are the other place a hidden library leaks.
- The web interface, which signs in with a token and inherits its restriction,
  so opening a browser on that television shows the same libraries the app on
  it shows.

What it does not do is hide anything from the admin interface, which
administers the server rather than browsing a library.

Two things worth knowing before using it:

- **One token per device.** A token shared between a phone and a television
  cannot tell them apart. Issue each device its own — the admin interface has
  always suggested it, and this is what makes it pay.
- **It is a setting, not a deletion.** Ticking the library back on makes
  everything reachable again, immediately, including a session already open.

Administrators are not narrowed: an administrator administers the server
rather than browsing it, so the setting is not offered for one.

## Watching in a browser

`http://<server>/web` is the same library, for watching rather than
administering. Any account signs in — not only an administrator — with the
token issued for that device, and gets a session of its own.

- Where you left off, the libraries, and search across all of them.
- A show opens on its seasons and a season on its episodes; a film opens on
  Play, or on Resume where you left it.
- The player reports position as it goes, so stopping on a laptop and picking
  up on the television works in both directions, and each account's position
  is its own.
- Skip Intro and Skip Credits come from the markers the detector found, and
  the end of an episode offers the next one.
- An album plays in a bar along the bottom, and a photograph opens over the
  album it is in, with the arrow keys moving through it.

`-web=false` leaves this interface off.

## Subtitles

Both kinds, found by scanning rather than by being told:

- **Beside the file.** `Film (2002).en.srt`, `Film (2002).eng.forced.srt`,
  `Film (2002) - English.srt` — the conventions the renamers in use actually
  write. The language, "forced" and SDH are read out of the name; anything
  else after the title becomes the track's own label, so a commentary track
  is labelled rather than mislabelled.
- **Inside the file.** Every subtitle stream the container declares, with the
  language and the dispositions it carries, read by the same probe that
  measures the file during a scan.

A client is told about both in the shape Plex clients expect: a `Stream` on
the `Part`, with the sidecars carrying a key and the embedded ones not, which
is how a client tells them apart. The text is served from that key in the
format asked for — `.srt` for Bask, `.vtt` for a browser — and an embedded
stream is pulled out of the container on request, which Plex itself refuses
to do.

In the browser they are `<track>` elements, so the browser parses, positions
and times the cues, and the player has a menu to choose one or turn them off.
PGS and VobSub are pictures of words rather than text: they are listed, marked
as pictures, and left to a player that can draw them, which is what a direct
play in Bask does.

Which one a person picks is remembered per account and per file, off included,
so it is the one selected on the next device they use. It is held by what the
subtitle is rather than by its number, because a scan renumbers them.

Where nobody has picked, the best subtitle in the account's own language is
selected: everything said before foreign parts only, one inside the file before
one beside it. That language is English until it is changed under Users, where
it can also be turned off.

The sound works the same way: every language and commentary a file holds is
listed with its codec and channels, the account's preferred language or else
the file's own default is selected until a person picks another, and that pick is theirs on every device. A library scanned
before this existed lists its sound after its next scan.

### Subtitles in time

A file beside a video was often made for another release of it, and then its
lines come early, late, or drift further off as the film goes on. With ffmpeg
present the server checks for that itself: it listens to three short stretches
of each video, finds when somebody is speaking, and works out where the lines
of the file fit best. Start it with "Check subtitles" in the admin interface,
or have it run on its own under Settings.

- One that is clearly out is handed to every client corrected, and drawn
  corrected where it is burned into the picture. The file itself is never
  changed.
- One that follows the speech nowhere belongs to something else. It is listed
  under Subtitles with a way to find another, and is not chosen for anybody
  while there is a better one.
- Where it is not clear, nothing is done: a wrong correction is worse than none.

The Subtitles page lists every correction, and "This is wrong" puts a file back
to what it says. Each file is checked once, and again only when it or its video
changes. Subtitles inside a video were timed with it and are left alone.

## Music

A music library is scanned the other way round from a film one. A film says
what it is in its path, because the tool that fetched it wrote the name there;
a music file carries tags written by whoever published it, and those beat any
reading of `01 - track.mp3`. So the tags decide, the path fills the gaps, and
a file with neither is still filed — under "Unknown Artist", where somebody
can find it — rather than dropped.

- **Artists, albums and tracks**, from `album_artist`, `album`, `track` and
  `disc`. The album artist is what keeps a compilation together instead of
  scattering it across twenty artists, and the performer is kept per track,
  which is the only thing that makes a row of *Now 42* readable.
- **Both multi-disc layouts**: a folder per disc (`CD1`, `Disc 2`) and a
  filename that carries both (`2-05 Closing Time.mp3`). The disc is part of a
  track's identity, because the two discs of an album both have a track 1 and
  nothing else about them differs.
- **Covers from either place.** A `cover.jpg`, `folder.jpg` or the one picture
  in a folder of music is the album's; where there is none, the picture inside
  the files themselves is read — ID3's `APIC`, FLAC's picture block, an MP4
  `covr` atom — because anything ripped from a streaming service has the cover
  only there, and a wall of blank squares is the wrong answer when the picture
  has been there all along. No ffmpeg is needed for any of it.
- **In the browser**, an album plays in a bar along the bottom while the
  library is still being browsed, which is the whole difference between
  listening and watching. It reports position like the video player, so a
  half-heard track resumes where it was.
- **For a client**, tracks are Plex `Track` elements under `album` under
  `artist`, with the album and the artist on every row so a music client needs
  no second request to draw a list.

Playback is the same decision as for video: the browser says what it can
decode and the file is sent untouched wherever it can be. FLAC, MP3, AAC, Opus
and Vorbis play as they are in a current browser; the formats MP4 cannot carry
— WMA, Monkey's Audio, WavPack — are re-encoded, which for audio costs a
fraction of a core.

## Audiobooks

An audiobook library is the kind to choose for books read aloud. The layouts
read are Audiobookshelf's:

```
Author/Series/3 Title [B0CQ328WSQ]/…
Author/Title/…
Author/Title.m4b
```

- **One place per book**, however many files it is in, counted from its
  beginning. A book is finished in its last minute rather than nine tenths of
  the way through, which in a thirty hour book is three hours too soon.
- **Details from beside the book.** `metadata.json` as Audiobookshelf writes
  it, then the `<title>.metadata.json` a downloader keeps from Audible, then
  the files' own tags: subtitle, narrators, series, publisher, description,
  genres and chapters. Nothing is looked up online.
- **Chapters across files.** A list beside the book comes first, then the
  chapters inside its files, and otherwise each file is one.
- **Moving or renaming a book's folder keeps it the same book**, with
  everybody's place in it. Two readings of one novel are two books.

To a client that knows nothing of audiobooks this is a music library, with
authors for artists and books for albums. Bask asks for whole books instead.

## Photographs

The folder tree *is* the metadata. People file photographs in folders that
mean something — a year, a holiday, a person — and anything cleverer would be
a guess over the top of an answer somebody already gave. Every level of the
tree is an album, as deep as it goes, and a loose file at the top of the
library is put in an album named after the library.

- **When it was taken** comes from EXIF `DateTimeOriginal`, falling back to the
  file's mtime, and an album is ordered by it: a folder of holiday pictures
  belongs in the order they happened, not the order of their filenames.
- **Which way up** comes from EXIF `Orientation`, and is applied when a
  thumbnail is made. Without it every photograph taken on an upright phone
  arrives on its side.
- **Nothing is decoded during a scan.** The dimensions come out of the
  format's header and the rest out of the EXIF segment, so a camera roll of
  forty thousand files costs a read of the front of each one.
- **Originals stay where they are.** Only thumbnails are cached, which is what
  keeps the cache's byte cap meaningful: a copy of a photo library would
  double what it costs on disk for pictures that are already on the disk.
- **HEIC and AVIF** are listed and served as they are. Go cannot decode them,
  so they have no dimensions and no thumbnail of our making — a phone and a
  current browser display them directly, and a library that had silently
  omitted half a camera roll would be the worse answer.

Thumbnail caches are skipped by name (`@eaDir`, `.thumbnails` and the hidden
folders), or a library would gain a second copy of itself at a quarter of the
size.

## Away from home

No port has to be opened on the router.
[docs/REMOTE-ACCESS.md](docs/REMOTE-ACCESS.md) has several ways to do it, from
Tailscale, which is free and private, to running a relay of your own so that
viewers need nothing but Bask.

## Two APIs, one library

BMS answers in two vocabularies over the same rows.

The **Plex-compatible API** is at the root, and it is what Bask's existing
client speaks. Its weakness is not the protocol: it is that a Plex client
finds servers through plex.tv, which a server belonging to the person running
it is never going to be on.

The **Jellyfin-compatible API** is the way in that does not need anybody's
account service. A client is told an address and a user, which is the shape a
self-hosted server actually has — so this is what makes BMS reachable from
Bask, from Findroid, from a browser, from anything that speaks it.

```
http://<server>:32500          the address a client is given
Username                       the account's name
Password                       the token issued for that device
```

The password field carries the token, which is deliberate: BMS already has a
credential per device that can be revoked on its own, and inventing a second
secret for the same account would make one of them a lie. Everything else is
Jellyfin's own shape — `/System/Info/Public` to find the server,
`/Users/AuthenticateByName` to sign in, `/Users/{id}/Views` for the
libraries, `BaseItemDto` rows with `RunTimeTicks` and `UserData` — so a
client that has never heard of BMS needs no special case.

What it carries: films, shows, seasons and episodes; artists, albums and
tracks; photo albums and photographs with their dimensions and dates;
posters, covers and thumbnails; subtitles as external streams in the format
asked for; the file itself with range requests; a converted stream for a
client that cannot take the file; and progress, resume, next up and recently
added, per account.

What it does not: Jellyfin's own library management, its plugins, its user
administration, and Live TV. This is the read path a client needs to browse
and play, which is what a server has to offer.

`-jellyfin=false` turns it off.

### Radarr, Sonarr and Lidarr

They connect to BMS the way they connect to any media server, from their own
Settings, Connect page. Nothing is installed in them and nothing about them is
set up here. When one adds, renames or deletes something it says so, and BMS
looks at that one folder a few seconds later instead of at the whole library.

Add **Plex Media Server**:

```
Host, Port      where BMS is, 32500 unless it was changed
Use SSL         on if the address in front of BMS is https
Auth Token      a token issued in BMS for an administrator
Update Library  on
```

The token field is under Show Advanced. Leave Authenticate with Plex.tv alone:
it would replace the token with one for Plex.

**Emby / Jellyfin** works as well, with the same token as the API Key and Send
Notifications off. Use one or the other, not both.

If they run somewhere that sees the files under another path, such as a
container with `/media/movies` where BMS has `P:\Movies`, the path mapping
fields can be filled in but do not have to be. BMS looks for the folder by name
under each of its own library folders.

### Spokarr

Spokarr requests audiobooks and expects an Audiobookshelf server. BMS answers
the part of Audiobookshelf's API that it uses, so it is set up as if it were
one:

```
URL            where BMS is, with /audiobookshelf on the end
Username       an administrator's username in BMS
Password       one of that account's tokens
Library mount  the audiobook library's folder as BMS writes it, with forward
               slashes: S:/Audiobooks
```

It then finds what is already in the library, asks for a scan when a book
arrives, and can tag it and correct its chapters. Two things differ from the
real one. Accounts are not created from Spokarr, because an account here has
tokens rather than a password: make them on the Users page. And only what a
program managing books needs is here, so Audiobookshelf's own apps do not work
with it. Bask is what plays the books.

Looking up chapters sends the book's Audible id to Audnexus, which is where
Audiobookshelf looks too, and only happens when Spokarr asks for it.

## Direct play first, and conversion when there is no other way

The file itself is always the first answer. A direct play costs this server
nothing, keeps every frame and every channel the file has, and is what should
happen almost all of the time — so nothing is converted because of a guess.

How that is decided:

- **Clients say what they can play.** The web page asks the browser itself
  (`canPlayType`), so an MKV of H.264 and AAC is a direct play in a browser
  that opens Matroska, and is converted only where one does not. A Jellyfin
  client sends a device profile — its containers, its codecs, and a ceiling
  on the bit rate — to `/Items/{id}/PlaybackInfo`, and is answered with the
  file or with a stream. A client that says nothing is taken at its word and
  gets the file. A Plex-protocol client asks for a conversion outright, through
  the same `decision` and `start` requests Plex answers: a quality, a subtitle
  drawn into the picture, or the plain H.264 and stereo a Chromecast wants.
- **A bit rate ceiling is a request too.** A quality preset is how most
  clients ask for a conversion: nothing is wrong with the codecs, the link is
  just smaller than the file. The picture comes down to the size that ceiling
  pays for rather than spending the whole budget on a 1080p frame, and the
  client is told why in the names the protocol uses
  (`ContainerBitrateExceedsLimit`, `VideoCodecNotSupported`).
- **Only what has to be converted is.** Dolby Digital inside an H.264 file
  costs the audio and leaves every frame of the picture untouched. A
  container that a client cannot open, with streams it can decode, is a
  *direct stream*: the packets are copied, nothing is re-encoded.
- **High dynamic range is brought down.** An HDR10 or HLG film converted as it
  is comes out grey, so its colours are mapped to what an ordinary screen shows,
  at 1080p at most, because that work is done on the processor. It needs an
  ffmpeg built with zimg, which the usual builds are. Dolby Vision without an
  HDR10 layer is not covered.
- **Conversion is bounded.** Three at a time by default
  (`-transcode-sessions`, and `0` turns it off), each one an ffmpeg in its own
  process group with an idle deadline: a viewer who closes a laptop stops
  costing a core within the minute, and stopping the server kills every one of
  them. See [docs/RESOURCE-BUDGET.md](docs/RESOURCE-BUDGET.md), rule 5.
- **Seeking does not wait.** A converted stream is handed out as HLS over a
  playlist written for the whole runtime, so the scrub bar is right from the
  first second, and seeking ahead moves the encoder to that point rather than
  encoding everything in between.
- **The plan travels in the URL.** What to encode and how is in the query
  string of the playlist a client is given, so there is nothing to expire
  between the negotiation and the first segment, and the values are clamped
  where they are read back. A client that says it has stopped
  (`DELETE /Videos/ActiveEncodings`) frees the core then rather than at the
  idle deadline.

The player says which of the three happened — *Direct play*, *Direct stream*
or *Transcoding*, with the reason — because a server that is quietly
re-encoding everything is the thing people most want to be able to see.

With no ffmpeg, nothing is converted and a file the browser cannot decode is
reported as exactly that, with the file offered for download.

## Resource use

Resource use is a build constraint here, not an afterthought: see
[docs/RESOURCE-BUDGET.md](docs/RESOURCE-BUDGET.md) for the budget, the rules
that keep it, and how it is proved.
