// Package spotify is the Spotify Web API client: OAuth authorisation
// (refresh token), search, playback control on Connect
// devices (Cheshire stations through librespot). The token comes from
// the same OAuth flow that logs librespot in (the scopes include
// user-modify-playback-state): one login, two consumers.
package spotify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Client is one account's client with automatic access token refresh. The agent's tools, the remote and the
// stop-word pause call it from different goroutines: ReuseTokenSource (x/oauth2) holds the token, it also
// keeps two requests from refreshing the token at once and sets the Bearer header.
type Client struct {
	http *http.Client
}

// New creates an account's client; refreshToken came from linking the account in the hub (OAuthConfig). h is
// the timeout and transport for both the Web API and token refresh (nil means 10 s). rotated is called when Spotify
// issued a new refresh token on refresh (nil if not needed).
func New(conf *oauth2.Config, refreshToken string, h *http.Client, rotated func(string)) *Client {
	if h == nil {
		h = &http.Client{Timeout: 10 * time.Second}
	}
	r := &refresher{conf: conf, ctx: WithHTTP(context.Background(), h), refresh: refreshToken, rotated: rotated}
	src := oauth2.ReuseTokenSourceWithExpiry(nil, r, expiryMargin)
	return &Client{http: &http.Client{Timeout: h.Timeout, Transport: &oauth2.Transport{Source: src, Base: h.Transport}}}
}

// Device is a Connect device.
type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// Track is a track's metadata.
type Track struct {
	Name     string
	Artist   string
	URI      string
	Duration int
}

// Search searches: kind = track | album | playlist | artist, comma-separated is allowed.
func (c *Client) Search(ctx context.Context, kind, query string) (*SearchResult, error) {
	return c.searchPage(ctx, kind, query, 5, 0)
}

func (c *Client) searchPage(ctx context.Context, kind, query string, limit, offset int) (*SearchResult, error) {
	var out SearchResult
	path := fmt.Sprintf("/v1/search?type=%s&limit=%d&offset=%d&q=%s", kind, limit, offset, url.QueryEscape(query))
	err := c.get(ctx, path, &out)
	return &out, err
}

// SearchResult is what /v1/search returns.
type SearchResult struct {
	Tracks    searchSection `json:"tracks"`
	Artists   searchSection `json:"artists"`
	Albums    searchSection `json:"albums"`
	Playlists searchSection `json:"playlists"`
}

type searchSection struct {
	Items []SearchItem `json:"items"`
}

// SearchItem is a found track, artist, album or playlist.
type SearchItem struct {
	Name    string `json:"name"`
	URI     string `json:"uri"`
	Artists []struct {
		Name string `json:"name"`
	} `json:"artists"`
	DurationMs int `json:"duration_ms"`
}

// title is "Artist — Title" or just the name.
func (i SearchItem) title() string {
	if len(i.Artists) > 0 {
		return i.Artists[0].Name + " — " + i.Name
	}
	return i.Name
}

func (i SearchItem) hasArtist(name string) bool {
	for _, a := range i.Artists {
		if sameName(a.Name, name) {
			return true
		}
	}
	return false
}

func (r *SearchResult) items(kind string) []SearchItem {
	switch kind {
	case "artist":
		return r.Artists.Items
	case "album":
		return r.Albums.Items
	case "playlist":
		return r.Playlists.Items
	default:
		return r.Tracks.Items
	}
}

// start plays on the device: transfer, modes, /play. Transfer and start are separate
// requests: a combined PUT /v1/me/player loses context_uri and uris (found on 2026-10-27: the agent said
// "X is playing" while Soloist went on with the previous track).
//
// Modes live in the account, not in the request: shuffle from last time or a track repeat
// turned on from a phone would otherwise outlive it. Their failure does not stop playback and is returned separately.
func (c *Client) start(ctx context.Context, deviceID string, shuffle bool, body map[string]any) (modeErr, err error) {
	if err := c.put(ctx, "/v1/me/player", map[string]any{
		"device_ids": []string{deviceID},
	}); err != nil {
		return nil, err
	}
	modeErr = errors.Join(
		c.put(ctx, "/v1/me/player/shuffle?state="+strconv.FormatBool(shuffle)+"&device_id="+deviceID, nil),
		c.put(ctx, "/v1/me/player/repeat?state=off&device_id="+deviceID, nil),
	)
	return modeErr, c.put(ctx, "/v1/me/player/play?device_id="+deviceID, body)
}

// Control — pause/resume/next/previous.
func (c *Client) Control(ctx context.Context, action, deviceID string) error {
	switch action {
	case "pause", "stop":
		err := c.put(ctx, "/v1/me/player/pause?device_id="+deviceID, nil)
		if err == nil {
			return nil
		}
		// Soloist devices answer 403 "Restriction violated" to
		// pause when already paused (there is no traditional 204 no-op).
		// Not an error: check the state, not playing means stopped.
		if !strings.Contains(err.Error(), "403") {
			return err
		}
		if np, npErr := c.NowPlaying(ctx); npErr == nil && !np.IsPlaying {
			return nil
		}
		return err
	case "resume":
		return c.put(ctx, "/v1/me/player/play?device_id="+deviceID, nil)
	case "next":
		return c.post(ctx, "/v1/me/player/next?device_id="+deviceID, nil)
	case "previous":
		return c.post(ctx, "/v1/me/player/previous?device_id="+deviceID, nil)
	default:
		return fmt.Errorf("spotify: unknown action %q", action)
	}
}

// NowPlaying is what is playing (for «что играет?»).
func (c *Client) NowPlaying(ctx context.Context) (*NowPlaying, error) {
	var out NowPlaying
	err := c.get(ctx, "/v1/me/player", &out)
	return &out, err
}

// NowPlaying — /v1/me/player.
type NowPlaying struct {
	IsPlaying bool `json:"is_playing"`
	Item      struct {
		Name    string `json:"name"`
		URI     string `json:"uri"` // spotify:track:…, for a like from the remote
		Artists []struct {
			Name string `json:"name"`
		} `json:"artists"`
	} `json:"item"`
	Device Device `json:"device"`
}

// Like adds a track to "Liked Songs" (a like from the local remote).
func (c *Client) Like(ctx context.Context, uri string) error {
	return c.put(ctx, libraryPath(uri), nil)
}

// Unlike removes a track from "Liked Songs" (a dislike from the remote).
func (c *Client) Unlike(ctx context.Context, uri string) error {
	return c.reqBody(ctx, http.MethodDelete, libraryPath(uri), nil)
}

// libraryPath writes to the library. PUT and DELETE /me/tracks for apps in Development Mode
// were removed on 2026-03-09 and replaced by /me/library. It takes URIs in a parameter: so says the
// reference, although the example in Spotify's guide looks like a JSON body.
func libraryPath(uri string) string {
	return "/v1/me/library?uris=" + url.QueryEscape(uri)
}

// TrackString — «Artist — Name».
func (n *NowPlaying) TrackString() string {
	if n == nil || n.Item.Name == "" {
		return ""
	}
	names := make([]string, len(n.Item.Artists))
	for i, a := range n.Item.Artists {
		names[i] = a.Name
	}
	return strings.Join(names, ", ") + " — " + n.Item.Name
}

// Profile is whose token this is (/v1/me): the Spotify user id and name.
type Profile struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

// Me is the token owner's profile: the hub tells accounts apart by it.
func (c *Client) Me(ctx context.Context) (Profile, error) {
	var out Profile
	err := c.get(ctx, "/v1/me", &out)
	return out, err
}

// Devices lists the Connect devices.
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	var out struct {
		Devices []Device `json:"devices"`
	}
	err := c.get(ctx, "/v1/me/player/devices", &out)
	return out.Devices, err
}

// --- HTTP calls ---

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.spotify.com"+path, nil)
	if err != nil {
		return err
	}
	return c.do(req, out)
}

func (c *Client) put(ctx context.Context, path string, body any) error {
	return c.reqBody(ctx, "PUT", path, body)
}

func (c *Client) post(ctx context.Context, path string, body any) error {
	return c.reqBody(ctx, "POST", path, body)
}

func (c *Client) reqBody(ctx context.Context, method, path string, body any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.spotify.com"+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.do(req, nil)
}

func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("spotify: %s %s: http %d: %s", req.Method, req.URL.Path, resp.StatusCode, string(body))
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
