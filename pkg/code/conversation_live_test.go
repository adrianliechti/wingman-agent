package code

import (
	"cmp"
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/wingman-agent/internal/provider"
	"github.com/adrianliechti/wingman-agent/pkg/audio"
	"github.com/openai/openai-go/v4"
)

// WINGMAN_URL=http://localhost:4242 WINGMAN_LIVE_REALTIME_MODELS=gpt-realtime-2.1
// go test ./pkg/code -run '^TestLiveConversationDelegation$' -count=1 -v
//
// Use real speech and tool selection, but stop at a fake chat agent. No
// microphone, browser, desktop or project access is needed.
func TestLiveConversationDelegation(t *testing.T) {
	models := strings.FieldsFunc(os.Getenv("WINGMAN_LIVE_REALTIME_MODELS"), func(r rune) bool { return r == ',' })
	if len(models) == 0 {
		t.Skip("set WINGMAN_LIVE_REALTIME_MODELS to run real voice conversations")
	}
	base, token := provider.Wingman("", "")
	client := provider.NewOpenAIClient(base+"/v1", token)
	tts := cmp.Or(os.Getenv("WINGMAN_LIVE_TTS_MODEL"), "gpt-4o-mini-tts")
	for _, tc := range []struct {
		name, spoken string
		want         []string
	}{
		{"computer", "Use the Computer Use assistant to tell me what is on my screen.", []string{"computer", "screen"}},
		{"browser", "Use the Browser Use assistant to read the current page and tell me the headline.", []string{"browser", "headline"}},
		{"window", "What do you see in the window I just shared?", []string{"window"}},
		{"subagent", "Ask a subagent to review the latest change without editing anything.", []string{"sub", "agent", "review", "without", "edit"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			res, err := client.Audio.Speech.New(ctx, openai.AudioSpeechNewParams{
				Model: openai.SpeechModel(tts), Input: tc.spoken,
				Voice:          openai.AudioSpeechNewParamsVoiceUnion{OfString: openai.String("alloy")},
				ResponseFormat: openai.AudioSpeechNewParamsResponseFormatPCM,
			})
			if err != nil {
				t.Fatal(err)
			}
			pcm, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			// A second of silence lets server VAD end the utterance.
			pcm = append(pcm, make([]byte, audio.RealtimeSampleRate*2)...)
			for _, id := range models {
				model := &audio.Realtime{Client: client, Model: strings.TrimSpace(id)}
				t.Run(model.Model, func(t *testing.T) {
					got := liveVoiceRequest(t, model, pcm)
					t.Logf("delegated %q", got)
					for _, word := range tc.want {
						if !strings.Contains(strings.ToLower(got), word) {
							t.Errorf("request lost %q", word)
						}
					}
				})
			}
		})
	}
}

func liveVoiceRequest(t *testing.T, model *audio.Realtime, pcm []byte) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	agent := newTurnManagerTestAgent()
	turns := NewTurnManager(ctx, agent, nil)
	defer turns.Close()
	voice, err := StartConversation(ctx, model, agent, turns, "test", func(event ConversationEvent) error {
		if event.Type == "notice" || event.Type == "error" {
			t.Log(event.Message)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { voice.Close(); <-voice.Done() }()
	for chunk := range slices.Chunk(pcm, audio.RealtimeSampleRate) {
		if err := voice.SendAudio(chunk); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case got := <-agent.starts:
		return got
	case <-voice.Done():
		t.Fatalf("voice ended without delegation: %v", voice.Err())
	case <-ctx.Done():
		t.Fatal("no request reached the chat agent")
	}
	return ""
}
