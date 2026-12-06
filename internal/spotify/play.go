// play.go is what «включи X» means. Spotify plays a queue, and if given a single track there is silence
// after it and «дальше» has nothing to skip to: the model answered «Готово» and nothing changed (a live
// case, 2026-11-06). So an artist, album and playlist are played as a context, a song goes with
// other songs by the same artist, and «включи музыку» is a random sample of liked tracks.
//
// Our app lives in Development Mode: since March 2026 it has no /artists/{id}/top-tracks, and
// /search returns at most 10 results per request.
package spotify

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"unicode"

	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

const (
	searchMaxLimit = 10 // the /v1/search ceiling
	artistPages    = 2  // pages of the artist's songs queued after the requested one
	likedPageLimit = 50 // the /v1/me/tracks ceiling
	likedPages     = 2  // random windows over the library: about a hundred tracks, some five hours
)

// ErrNotFound means the search found nothing, there is nothing to play. The model reads it, hence Russian.
var ErrNotFound = errors.New("ничего не нашлось")

// PlayRequest is the person's request.
type PlayRequest struct {
	Query string // the name; empty means liked tracks shuffled
	// Kind is artist, album, playlist or track. Empty: decided by the search results.
	Kind    string
	Shuffle bool // shuffled; for a song and liked tracks the order is set by the queue
}

// Playing is what started playing.
type Playing struct {
	Title string // for the answer to the person
	Queue int    // tracks in the queue; 0 means a context plays: artist, album, playlist
	// Warn means something failed but the music plays: the playback mode was not set, or
	// the library is unavailable and the previous list plays.
	Warn error
}

// Play plays the request on the device.
func (c *Client) Play(ctx context.Context, deviceID string, req PlayRequest) (Playing, error) {
	query := strings.TrimSpace(req.Query)
	switch req.Kind {
	case "artist", "album", "playlist", "track":
	default:
		req.Kind = ""
	}
	if query == "" {
		return c.playLiked(ctx, deviceID)
	}
	if req.Kind == "" {
		return c.playGuess(ctx, deviceID, query, req.Shuffle)
	}
	res, err := c.Search(ctx, req.Kind, query)
	if err != nil {
		return Playing{}, err
	}
	item, ok := pick(res.items(req.Kind), query)
	if !ok {
		return Playing{}, ErrNotFound
	}
	if req.Kind == "track" {
		return c.playTrack(ctx, deviceID, item, res.Tracks.Items)
	}
	return c.playContext(ctx, deviceID, item, req.Shuffle)
}

// playGuess: the phrase does not say what it is: «включи Сплин» and «включи Группа крови» sound the same.
// An artist with exactly this name beats a song whose title contains these words.
func (c *Client) playGuess(ctx context.Context, deviceID, query string, shuffle bool) (Playing, error) {
	res, err := c.Search(ctx, "artist,track", query)
	if err != nil {
		return Playing{}, err
	}
	artist, foundArtist := pick(res.Artists.Items, query)
	if foundArtist && sameName(artist.Name, query) {
		return c.playContext(ctx, deviceID, artist, shuffle)
	}
	if track, ok := pick(res.Tracks.Items, query); ok {
		return c.playTrack(ctx, deviceID, track, res.Tracks.Items)
	}
	if foundArtist {
		return c.playContext(ctx, deviceID, artist, shuffle)
	}
	return Playing{}, ErrNotFound
}

func (c *Client) playContext(ctx context.Context, deviceID string, item SearchItem, shuffle bool) (Playing, error) {
	warn, err := c.start(ctx, deviceID, shuffle, map[string]any{"context_uri": item.URI})
	if err != nil {
		return Playing{}, err
	}
	return Playing{Title: item.title(), Warn: warn}, nil
}

func (c *Client) playTrack(ctx context.Context, deviceID string, track SearchItem, hits []SearchItem) (Playing, error) {
	return c.playList(ctx, deviceID, track.title(), c.trackQueue(ctx, track, hits), nil)
}

// playList plays a ready list of tracks in order: the first must play first.
func (c *Client) playList(ctx context.Context, deviceID, title string, uris []string, warn error) (Playing, error) {
	modeWarn, err := c.start(ctx, deviceID, false, map[string]any{
		"uris":   uris,
		"offset": map[string]int{"position": 0},
	})
	if err != nil {
		return Playing{}, err
	}
	return Playing{Title: title, Queue: len(uris), Warn: errors.Join(warn, modeWarn)}, nil
}

// trackQueue is a song followed by other songs of the artist. The artist's context does not do here:
// it cannot start with the wanted song (offset exists only for albums and playlists), and an album often
// turns out to be a one-track single. A search failure does no harm: the song plays anyway.
func (c *Client) trackQueue(ctx context.Context, track SearchItem, hits []SearchItem) []string {
	uris := []string{track.URI}
	seen := map[string]bool{normName(track.Name): true}
	add := func(items []SearchItem, keep func(SearchItem) bool) {
		for _, it := range items {
			name := normName(it.Name)
			if it.URI == "" || seen[name] || !keep(it) {
				continue
			}
			seen[name] = true
			uris = append(uris, it.URI)
		}
	}
	if len(track.Artists) > 0 {
		artist := track.Artists[0].Name
		query := `artist:"` + strings.ReplaceAll(artist, `"`, "") + `"`
		for page := range artistPages {
			res, err := c.searchPage(ctx, "track", query, searchMaxLimit, page*searchMaxLimit)
			if err != nil {
				break
			}
			add(res.Tracks.Items, func(it SearchItem) bool { return it.hasArtist(artist) })
			if len(res.Tracks.Items) < searchMaxLimit {
				break
			}
		}
	}
	if len(uris) == 1 {
		add(hits, func(SearchItem) bool { return true })
	}
	return uris
}

// playLiked is «включи музыку»: liked tracks shuffled (the owner's decision, 2026-10-26). The Web API has no
// "Liked Songs" context, so the list is assembled here. If the library is unavailable or empty,
// whatever played last time continues, which beats silence.
func (c *Client) playLiked(ctx context.Context, deviceID string) (Playing, error) {
	uris, err := c.likedSample(ctx)
	if err == nil && len(uris) > 0 {
		return c.playList(ctx, deviceID, "любимые треки вперемешку", uris, nil)
	}
	warn := errors.New("no liked tracks")
	if err != nil {
		warn = fmt.Errorf("liked tracks unavailable: %w", err)
	}
	modeWarn, err := c.start(ctx, deviceID, true, map[string]any{})
	if err != nil {
		// The transfer failed, but the device may already be active.
		if err := c.Control(ctx, "resume", deviceID); err != nil {
			return Playing{}, err
		}
	}
	return Playing{Title: "прошлый список, любимые треки недоступны", Warn: errors.Join(warn, modeWarn)}, nil
}

// likedSample is a random sample from the whole library, shuffled. Without random windows only
// the most recently added would play.
func (c *Client) likedSample(ctx context.Context) ([]string, error) {
	uris, total, err := c.likedPage(ctx, 0)
	if err != nil {
		return nil, err
	}
	if total > likedPageLimit {
		uris = nil
		for range likedPages {
			page, _, err := c.likedPage(ctx, rand.IntN(total-likedPageLimit+1))
			if err != nil {
				if len(uris) > 0 {
					break
				}
				return nil, err
			}
			uris = append(uris, page...)
		}
	}
	seen := make(map[string]bool, len(uris))
	out := uris[:0]
	for _, uri := range uris {
		if !seen[uri] {
			seen[uri] = true
			out = append(out, uri)
		}
	}
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out, nil
}

// likedPage is a page of "Liked Songs" and how many there are in total. Local files and vanished tracks
// cannot be played, so they are left out of the list.
func (c *Client) likedPage(ctx context.Context, offset int) ([]string, int, error) {
	var out struct {
		Total int `json:"total"`
		Items []struct {
			Track struct {
				URI string `json:"uri"`
			} `json:"track"`
		} `json:"items"`
	}
	path := fmt.Sprintf("/v1/me/tracks?limit=%d&offset=%d", likedPageLimit, offset)
	if err := c.get(ctx, path, &out); err != nil {
		return nil, 0, err
	}
	uris := make([]string, 0, len(out.Items))
	for _, it := range out.Items {
		if strings.HasPrefix(it.Track.URI, "spotify:track:") {
			uris = append(uris, it.Track.URI)
		}
	}
	return uris, out.Total, nil
}

// pick takes a whole-name match, otherwise the first result: Spotify sorts by relevance.
func pick(items []SearchItem, query string) (SearchItem, bool) {
	var first *SearchItem
	for i := range items {
		// A null in playlist search results is common, it arrives as an empty element
		if items[i].URI == "" {
			continue
		}
		if sameName(items[i].Name, query) {
			return items[i], true
		}
		if first == nil {
			first = &items[i]
		}
	}
	if first == nil {
		return SearchItem{}, false
	}
	return *first, true
}

func sameName(a, b string) bool { return normName(a) == normName(b) }

// normName is the name without case, «ё» and surrounding punctuation: STT and the catalog write them differently.
func normName(s string) string {
	return strings.TrimFunc(rutext.Fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}
