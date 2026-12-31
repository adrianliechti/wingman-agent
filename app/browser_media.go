// Adapted from Scout app/desktop/media.go (MIT, Adrian Liechti).
package main

import (
	"slices"
	"sync"
	"time"

	"github.com/adrianliechti/go-shell"
	"github.com/adrianliechti/scout/browser"
)

// mediaPlayers are the media types the window plays, as go-shell decodes
// them (shell.Decodes): H.264 and HEVC with AAC, MP3 or Opus in MP4; VP9
// and AV1 where the platform decodes them, in MP4 and WebM; MP3 files.
// nil where it decodes no video, or no audio.
func mediaPlayers() (*browser.VideoPlayer, *browser.AudioPlayer) {
	pick := func(codecs ...string) []string {
		var out []string
		for _, c := range codecs {
			if shell.Decodes(c) {
				out = append(out, c)
			}
		}
		return out
	}
	audio := pick("mp4a.40.2", "mp4a.40.5", "mp4a.40.29", "mp3", "opus")
	mp4 := pick("avc1", "avc3", "hvc1", "hev1", "vp09", "av01")
	var webm []string
	if shell.Decodes("vp09") {
		webm = append(webm, "vp9", "vp09")
	}
	if shell.Decodes("av01") {
		webm = append(webm, "av1", "av01")
	}
	if shell.Decodes("opus") {
		webm = append(webm, "opus")
	}
	var video *browser.VideoPlayer
	if len(mp4) > 0 {
		video = &browser.VideoPlayer{Types: []browser.MediaType{
			{MIME: "video/mp4", Codecs: slices.Concat(mp4, audio)},
			{MIME: "video/quicktime", Codecs: slices.Concat(mp4, audio)},
		}}
		if len(webm) > 0 {
			video.Types = append(video.Types, browser.MediaType{MIME: "video/webm", Codecs: webm})
		}
	}
	var aud *browser.AudioPlayer
	if len(audio) > 0 {
		aud = &browser.AudioPlayer{Types: []browser.MediaType{{MIME: "audio/mp4", Codecs: audio}, {MIME: "audio/x-m4a"}}}
		if shell.Decodes("opus") {
			aud.Types = append(aud.Types, browser.MediaType{MIME: "audio/webm", Codecs: []string{"opus"}})
		}
		if shell.Decodes("mp3") {
			aud.Types = append(aud.Types, browser.MediaType{MIME: "audio/mpeg"}, browser.MediaType{MIME: "audio/mp3"})
		}
	}
	return video, aud
}

// mediaHost plays a tab's media (browser.MediaHost) in go-shell videos,
// whose frames its native page shows where the page's video layers are.
// Without a renderer, or where go-shell plays no video, the media play
// silently.
type mediaHost struct {
	renderer *shell.Renderer
	mu       sync.Mutex
	players  map[int]*mediaPlayer
	muted    bool
}

type mediaPlayer struct {
	video   *shell.Video
	state   browser.MediaPlayback
	updated time.Time
}

// Muting a tab must preserve each element's own volume, muted flag and
// advancing clock. The page only sends a new clock when playback changes.
func (p *mediaPlayer) playback(now time.Time, muted bool) shell.Playback {
	position := p.state.Time + now.Sub(p.updated).Seconds()*p.state.Rate
	return shell.Playback{Time: position, Rate: p.state.Rate, Volume: p.state.Volume, Muted: muted || p.state.Muted}
}

func (h *mediaHost) setMuted(muted bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.muted = muted
	now := time.Now()
	for _, p := range h.players {
		if !p.updated.IsZero() {
			p.video.SetPlayback(p.playback(now, muted))
		}
	}
}

func newMediaHost(r *shell.Renderer) *mediaHost {
	return &mediaHost{renderer: r, players: map[int]*mediaPlayer{}}
}

func shellTrack(t browser.MediaTrack) shell.MediaTrack {
	w, h := t.CodedWidth, t.CodedHeight
	if w <= 0 || h <= 0 {
		w, h = t.Width, t.Height
	}
	return shell.MediaTrack{Video: t.Kind == "video", Codec: t.Codec, Config: t.Config, Timescale: t.Timescale,
		Width: w, Height: h, SampleRate: t.SampleRate, Channels: t.Channels}
}

func shellSamples(samples []browser.MediaSample) []shell.MediaSample {
	out := make([]shell.MediaSample, len(samples))
	for i, s := range samples {
		out[i] = shell.MediaSample{Data: s.Data, DTS: s.DTS, PTS: s.PTS, Duration: s.Duration, Sync: s.Sync, Preroll: s.Preroll}
	}
	return out
}

// video returns a player's video, nil when it has none.
func (h *mediaHost) video(id int) *shell.Video {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.players[id]; p != nil {
		return p.video
	}
	return nil
}

func (h *mediaHost) OpenPlayer(id int, tracks []browser.MediaTrack) {
	if h.renderer == nil {
		return
	}
	list := make([]shell.MediaTrack, len(tracks))
	for i, t := range tracks {
		list[i] = shellTrack(t)
	}
	v, err := h.renderer.NewVideo(list)
	if err != nil {
		return
	}
	h.mu.Lock()
	h.players[id] = &mediaPlayer{video: v}
	h.mu.Unlock()
}

func (h *mediaHost) Enqueue(id, track int, samples []browser.MediaSample) {
	if v := h.video(id); v != nil {
		v.Enqueue(track, shellSamples(samples))
	}
}

func (h *mediaHost) Flush(id int) {
	if v := h.video(id); v != nil {
		v.Flush()
	}
}

func (h *mediaHost) Reformat(id, track int, t browser.MediaTrack) {
	if v := h.video(id); v != nil {
		v.Reformat(track, shellTrack(t))
	}
}

func (h *mediaHost) SetPlayback(id int, p browser.MediaPlayback) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if player := h.players[id]; player != nil {
		player.state = p
		player.updated = time.Now()
		player.video.SetPlayback(player.playback(player.updated, h.muted))
	}
}

func (h *mediaHost) ClosePlayer(id int) {
	h.mu.Lock()
	v := h.players[id]
	delete(h.players, id)
	h.mu.Unlock()
	if v != nil {
		v.video.Close()
	}
}

// close closes the players still open (the tab closed).
func (h *mediaHost) close() {
	h.mu.Lock()
	players := h.players
	h.players = map[int]*mediaPlayer{}
	h.mu.Unlock()
	for _, v := range players {
		v.video.Close()
	}
}

// videoFit is an object-fit as go-shell fits frames.
func videoFit(fit string) shell.VideoFit {
	switch fit {
	case "cover":
		return shell.FitCover
	case "fill":
		return shell.FitFill
	}
	return shell.FitContain // (none and scale-down: as contain)
}
