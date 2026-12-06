package spotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeAPI is Spotify with Development Mode limits: an excessive limit gives 400, like the real one.
type fakeAPI struct {
	t      *testing.T
	liked  []string
	search func(kind, q string, offset int) string

	likedStatus   int // non-zero: how /v1/me/tracks answers
	shuffleStatus int // non-zero: how /v1/me/player/shuffle answers
	playStatus    int // non-zero: how /v1/me/player/play answers

	mu        sync.Mutex
	calls     []string
	plays     []map[string]any
	shuffles  []string
	repeats   []string
	searches  []string
	likedHits int
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query()
	if r.URL.Path != "/api/token" {
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	}
	status := func(code int) {
		if code == 0 {
			code = http.StatusNoContent
		}
		w.WriteHeader(code)
	}
	switch {
	case r.URL.Path == "/api/token":
		tokenJSON(w, map[string]any{"access_token": "test", "expires_in": 3600})
	case r.URL.Path == "/v1/search":
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit < 1 || limit > 10 {
			http.Error(w, `{"error":{"status":400,"message":"Invalid limit"}}`, http.StatusBadRequest)
			return
		}
		offset, _ := strconv.Atoi(q.Get("offset"))
		f.searches = append(f.searches, q.Get("type")+"|"+q.Get("q"))
		_, _ = w.Write([]byte(f.search(q.Get("type"), q.Get("q"), offset)))
	case r.URL.Path == "/v1/me/tracks":
		f.likedHits++
		if f.likedStatus != 0 {
			http.Error(w, "no access", f.likedStatus)
			return
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit < 1 || limit > 50 {
			http.Error(w, "Invalid limit", http.StatusBadRequest)
			return
		}
		offset, _ := strconv.Atoi(q.Get("offset"))
		items := []map[string]any{}
		for i := offset; i < offset+limit && i < len(f.liked); i++ {
			items = append(items, map[string]any{"track": map[string]any{"uri": f.liked[i]}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total": len(f.liked), "items": items})
	case r.URL.Path == "/v1/me/player" && r.Method == http.MethodPut:
		status(0)
	case r.URL.Path == "/v1/me/player/shuffle":
		f.shuffles = append(f.shuffles, q.Get("state"))
		status(f.shuffleStatus)
	case r.URL.Path == "/v1/me/player/repeat":
		f.repeats = append(f.repeats, q.Get("state"))
		status(0)
	case r.URL.Path == "/v1/me/player/play":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.plays = append(f.plays, body)
		status(f.playStatus)
	default:
		f.t.Errorf("request outside the API: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}
}

func newFakeAPI(t *testing.T, f *fakeAPI) *Client {
	t.Helper()
	f.t = t
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return New(OAuthConfig("id", "secret", ""), "refresh", &http.Client{Transport: rewriteTransport{base: srv.URL}}, nil)
}

func (f *fakeAPI) lastPlay(t *testing.T) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.plays) == 0 {
		t.Fatal("/play was not called")
	}
	return f.plays[len(f.plays)-1]
}

func playedURIs(t *testing.T, body map[string]any) []string {
	t.Helper()
	raw, ok := body["uris"].([]any)
	if !ok {
		t.Fatalf("no uris in /play: %v", body)
	}
	out := make([]string, len(raw))
	for i, v := range raw {
		out[i] = v.(string)
	}
	return out
}

func likedURIs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("spotify:track:liked%d", i)
	}
	return out
}

func trackJSON(name, uri, artist string) string {
	return fmt.Sprintf(`{"name":%q,"uri":%q,"artists":[{"name":%q}]}`, name, uri, artist)
}

// A live case, 2026-11-06: «включи музыку» continued the previous one-track list. Now
// a real queue plays, and «дальше» has somewhere to skip to.
func TestPlayLikedIsARealQueue(t *testing.T) {
	f := &fakeAPI{liked: likedURIs(500)}
	c := newFakeAPI(t, f)
	got, err := c.Play(context.Background(), "dev", PlayRequest{})
	if err != nil {
		t.Fatal(err)
	}
	uris := playedURIs(t, f.lastPlay(t))
	if len(uris) < 50 || len(uris) > 100 {
		t.Fatalf("%d tracks in the queue", len(uris))
	}
	if got.Queue != len(uris) || got.Warn != nil {
		t.Fatalf("result %+v", got)
	}
	seen := map[string]bool{}
	for _, uri := range uris {
		if seen[uri] || !slices.Contains(f.liked, uri) {
			t.Fatalf("track %q: repeated or not from the library", uri)
		}
		seen[uri] = true
	}
	if f.likedHits != 1+likedPages {
		t.Fatalf("%d library requests", f.likedHits)
	}
	// The list itself sets the order: shuffle mode from last time would reshuffle it.
	if !slices.Equal(f.shuffles, []string{"false"}) || !slices.Equal(f.repeats, []string{"off"}) {
		t.Fatalf("modes: shuffle %v, repeat %v", f.shuffles, f.repeats)
	}
	if slices.Index(f.calls, "PUT /v1/me/player") > slices.Index(f.calls, "PUT /v1/me/player/play") {
		t.Fatalf("transfer after start: %v", f.calls)
	}
}

func TestPlayLikedSmallLibraryPlaysAll(t *testing.T) {
	f := &fakeAPI{liked: append(likedURIs(3), "spotify:local:файл")}
	c := newFakeAPI(t, f)
	if _, err := c.Play(context.Background(), "dev", PlayRequest{}); err != nil {
		t.Fatal(err)
	}
	uris := playedURIs(t, f.lastPlay(t))
	slices.Sort(uris)
	if !slices.Equal(uris, likedURIs(3)) {
		t.Fatalf("queue %v", uris)
	}
	if f.likedHits != 1 {
		t.Fatalf("%d library requests", f.likedHits)
	}
}

// The sample covers the whole library, not just the most recently added.
func TestPlayLikedSamplesWholeLibrary(t *testing.T) {
	f := &fakeAPI{liked: likedURIs(5000)}
	c := newFakeAPI(t, f)
	beyond := false
	for range 5 {
		if _, err := c.Play(context.Background(), "dev", PlayRequest{}); err != nil {
			t.Fatal(err)
		}
		for _, uri := range playedURIs(t, f.lastPlay(t)) {
			n, _ := strconv.Atoi(strings.TrimPrefix(uri, "spotify:track:liked"))
			beyond = beyond || n >= likedPageLimit
		}
	}
	if !beyond {
		t.Fatal("only the most recently added play")
	}
}

// No access to the library or it is empty: the previous list plays, and the reason is visible in the log.
func TestPlayLikedFallsBackToLastContext(t *testing.T) {
	for name, f := range map[string]*fakeAPI{
		"no access": {likedStatus: http.StatusForbidden},
		"empty":     {},
	} {
		t.Run(name, func(t *testing.T) {
			c := newFakeAPI(t, f)
			got, err := c.Play(context.Background(), "dev", PlayRequest{})
			if err != nil {
				t.Fatal(err)
			}
			if got.Warn == nil || got.Queue != 0 {
				t.Fatalf("result %+v", got)
			}
			if body := f.lastPlay(t); len(body) != 0 {
				t.Fatalf("/play body: %v", body)
			}
		})
	}
}

func TestPlayArtistIsContext(t *testing.T) {
	f := &fakeAPI{search: func(kind, _ string, _ int) string {
		if kind != "artist" {
			t.Errorf("search kind %q", kind)
		}
		return `{"artists":{"items":[{"name":"Сплин Трибьют","uri":"spotify:artist:tribute"},
			{"name":"СПЛИН","uri":"spotify:artist:splean"}]}}`
	}}
	c := newFakeAPI(t, f)
	got, err := c.Play(context.Background(), "dev", PlayRequest{Query: "Сплин", Kind: "artist"})
	if err != nil {
		t.Fatal(err)
	}
	body := f.lastPlay(t)
	if body["context_uri"] != "spotify:artist:splean" || body["uris"] != nil || body["offset"] != nil {
		t.Fatalf("/play body: %v", body)
	}
	if got.Title != "СПЛИН" {
		t.Fatalf("result %+v", got)
	}
	if !slices.Equal(f.shuffles, []string{"false"}) {
		t.Fatalf("shuffle %v", f.shuffles)
	}
}

func TestPlayAlbumAndPlaylistAreContexts(t *testing.T) {
	f := &fakeAPI{search: func(kind, _ string, _ int) string {
		switch kind {
		case "album":
			return `{"albums":{"items":[{"name":"Гранатовый альбом","uri":"spotify:album:1","artists":[{"name":"Сплин"}]}]}}`
		case "playlist":
			// the API really does return null in playlists
			return `{"playlists":{"items":[null,{"name":"Драйв","uri":"spotify:playlist:1"}]}}`
		}
		t.Errorf("search kind %q", kind)
		return `{}`
	}}
	c := newFakeAPI(t, f)
	ctx := context.Background()
	got, err := c.Play(ctx, "dev", PlayRequest{Query: "Гранатовый альбом", Kind: "album", Shuffle: true})
	if err != nil {
		t.Fatal(err)
	}
	if f.lastPlay(t)["context_uri"] != "spotify:album:1" || got.Title != "Сплин — Гранатовый альбом" {
		t.Fatalf("album: %v, %+v", f.lastPlay(t), got)
	}
	if _, err := c.Play(ctx, "dev", PlayRequest{Query: "Драйв", Kind: "playlist"}); err != nil {
		t.Fatal(err)
	}
	if f.lastPlay(t)["context_uri"] != "spotify:playlist:1" {
		t.Fatalf("playlist: %v", f.lastPlay(t))
	}
	// The album was asked shuffled, the playlist not: the previous mode must not outlive the request.
	if !slices.Equal(f.shuffles, []string{"true", "false"}) {
		t.Fatalf("shuffle %v", f.shuffles)
	}
}

// A live case, 2026-11-06: a song without a queue, and «дальше» answered «Готово» into the void.
func TestPlayTrackQueuesOtherSongsOfArtist(t *testing.T) {
	f := &fakeAPI{search: func(_, q string, offset int) string {
		if q == "Группа крови" {
			return `{"tracks":{"items":[` + trackJSON("Группа крови", "spotify:track:blood", "Кино") + `,` +
				trackJSON("Группа крови", "spotify:track:cover", "Кавер-группа") + `]}}`
		}
		if q != `artist:"Кино"` {
			t.Errorf("query %q", q)
		}
		var items []string
		for i := range searchMaxLimit {
			items = append(items, trackJSON(fmt.Sprintf("Песня %d", offset+i), fmt.Sprintf("spotify:track:s%d", offset+i), "Кино"))
		}
		if offset == 0 {
			items[0] = trackJSON("ГРУППА КРОВИ", "spotify:track:remaster", "Кино")      // the same song
			items[1] = trackJSON("Чужая песня", "spotify:track:other", "Другая группа") // not his
		}
		return `{"tracks":{"items":[` + strings.Join(items, ",") + `]}}`
	}}
	c := newFakeAPI(t, f)
	got, err := c.Play(context.Background(), "dev", PlayRequest{Query: "Группа крови", Kind: "track", Shuffle: true})
	if err != nil {
		t.Fatal(err)
	}
	uris := playedURIs(t, f.lastPlay(t))
	if uris[0] != "spotify:track:blood" {
		t.Fatalf("the requested song must play first: %v", uris)
	}
	if len(uris) != 19 || got.Queue != 19 {
		t.Fatalf("%d in the queue: %v", len(uris), uris)
	}
	for _, bad := range []string{"spotify:track:remaster", "spotify:track:other", "spotify:track:cover"} {
		if slices.Contains(uris, bad) {
			t.Fatalf("%s in the queue: %v", bad, uris)
		}
	}
	if got.Title != "Кино — Группа крови" {
		t.Fatalf("result %+v", got)
	}
	// The requested song must stay first, so shuffle is not turned on here.
	if !slices.Equal(f.shuffles, []string{"false"}) {
		t.Fatalf("shuffle %v", f.shuffles)
	}
	body := f.lastPlay(t)
	if offset, _ := body["offset"].(map[string]any); offset["position"] != float64(0) {
		t.Fatalf("offset: %v", body)
	}
}

// A failure of the second search does not deprive the person of the song, and the first search's other results fill the queue.
func TestPlayTrackSurvivesArtistSearchFailure(t *testing.T) {
	calls := 0
	f := &fakeAPI{search: func(_, q string, _ int) string {
		calls++
		if calls > 1 {
			return `not json`
		}
		return `{"tracks":{"items":[` + trackJSON("Песня", "spotify:track:1", "А") + `,` + trackJSON("Другая", "spotify:track:2", "Б") + `]}}`
	}}
	c := newFakeAPI(t, f)
	if _, err := c.Play(context.Background(), "dev", PlayRequest{Query: "Песня", Kind: "track"}); err != nil {
		t.Fatal(err)
	}
	if uris := playedURIs(t, f.lastPlay(t)); !slices.Equal(uris, []string{"spotify:track:1", "spotify:track:2"}) {
		t.Fatalf("queue %v", uris)
	}
}

func TestPlayGuess(t *testing.T) {
	const artists = `"artists":{"items":[{"name":"Сплин","uri":"spotify:artist:splean"}]}`
	const tracks = `"tracks":{"items":[` + `{"name":"Романс","uri":"spotify:track:romance","artists":[{"name":"Сплин"}]}` + `]}`
	cases := []struct {
		name, query, reply string
		wantContext        string
		wantTrack          string
	}{
		{"exact artist name", "сплин", `{` + artists + `,` + tracks + `}`, "spotify:artist:splean", ""},
		{"name does not match: a song", "романс", `{` + artists + `,` + tracks + `}`, "", "spotify:track:romance"},
		{"no songs: an artist", "сплн", `{` + artists + `,"tracks":{"items":[]}}`, "spotify:artist:splean", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAPI{search: func(kind, q string, _ int) string {
				if q == tc.query && kind != "artist,track" {
					t.Errorf("search kind %q", kind)
				}
				if q == tc.query {
					return tc.reply
				}
				return `{}`
			}}
			c := newFakeAPI(t, f)
			if _, err := c.Play(context.Background(), "dev", PlayRequest{Query: tc.query, Kind: "unknown"}); err != nil {
				t.Fatal(err)
			}
			body := f.lastPlay(t)
			if tc.wantContext != "" && body["context_uri"] != tc.wantContext {
				t.Fatalf("/play body: %v", body)
			}
			if tc.wantTrack != "" && playedURIs(t, body)[0] != tc.wantTrack {
				t.Fatalf("/play body: %v", body)
			}
		})
	}
}

func TestPlayNothingFoundStartsNothing(t *testing.T) {
	for _, kind := range []string{"", "artist", "album", "playlist", "track"} {
		f := &fakeAPI{search: func(string, string, int) string { return `{"playlists":{"items":[null]}}` }}
		c := newFakeAPI(t, f)
		_, err := c.Play(context.Background(), "dev", PlayRequest{Query: "ыыы", Kind: kind})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("kind %q: error %v", kind, err)
		}
		if len(f.plays) != 0 || slices.Contains(f.calls, "PUT /v1/me/player") {
			t.Fatalf("kind %q: requests %v", kind, f.calls)
		}
	}
}

// The mode was not set: the music plays anyway, and the log shows why the mode is wrong.
func TestPlayModeFailureDoesNotStopMusic(t *testing.T) {
	f := &fakeAPI{liked: likedURIs(3), shuffleStatus: http.StatusForbidden}
	c := newFakeAPI(t, f)
	got, err := c.Play(context.Background(), "dev", PlayRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Warn == nil || len(f.plays) != 1 {
		t.Fatalf("result %+v, /play %d times", got, len(f.plays))
	}
}

func TestPlayStartFailureIsAnError(t *testing.T) {
	f := &fakeAPI{liked: likedURIs(3), playStatus: http.StatusForbidden}
	c := newFakeAPI(t, f)
	if _, err := c.Play(context.Background(), "dev", PlayRequest{}); err == nil {
		t.Fatal("/play failed but there is no error")
	}
}
