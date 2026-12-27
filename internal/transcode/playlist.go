package transcode

import "strings"

// Rewrite points a playlist's URIs at where this server serves them,
// carrying the client's token.
//
// ffmpeg writes bare file names, which a player resolves against the playlist
// URL — and the playlist URL is a path this server answers with a playlist,
// not a directory of segments, and resolving drops the query string that
// carried the token. So each URI is written out in full instead.
func Rewrite(body []byte, base, query string) []byte {
	lines := strings.Split(string(body), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
		case strings.HasPrefix(trimmed, "#EXT-X-MAP:"):
			// #EXT-X-MAP:URI="init.mp4" — the initialisation segment, which
			// is a URI inside an attribute rather than a line of its own.
			lines[i] = rewriteAttribute(trimmed, base, query)
		case strings.HasPrefix(trimmed, "#"):
		default:
			lines[i] = base + trimmed + query
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

func rewriteAttribute(line, base, query string) string {
	const marker = `URI="`
	start := strings.Index(line, marker)
	if start < 0 {
		return line
	}
	rest := line[start+len(marker):]
	end := strings.Index(rest, `"`)
	if end < 0 {
		return line
	}
	return line[:start+len(marker)] + base + rest[:end] + query + rest[end:]
}
