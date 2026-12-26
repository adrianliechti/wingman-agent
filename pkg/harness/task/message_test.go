package task

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func blocked(ctx context.Context, _ *Task) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func TestSendRetriesWhileTheAgentStarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRegistry()
		defer r.Close()
		tk, err := r.Launch("d", "explore", blocked)
		if err != nil {
			t.Fatal(err)
		}
		attempts := 0
		tk.SetDeliver(func(string) bool { attempts++; return attempts == 3 })
		if resumed, err := tk.Send(t.Context(), "hi"); err != nil || resumed || attempts != 3 {
			t.Fatalf("Send = %v, %v after %d attempts", resumed, err, attempts)
		}
		tk.SetDeliver(func(string) bool { return false })
		if _, err := tk.Send(t.Context(), "hi"); err == nil {
			t.Fatal("a message no turn accepted was reported as sent")
		}
	})
}

// The agent may finish between the caller's decision and the delivery.
func TestSendResumesAnAgentThatFinishesMeanwhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRegistry()
		defer r.Close()
		tk, err := r.Launch("d", "explore", func(context.Context, *Task) (string, error) {
			time.Sleep(time.Second)
			return "ok", nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var prompt string
		tk.SetDeliver(func(string) bool { return false })
		tk.SetResume(func(p string) error { prompt = p; return nil })
		if resumed, err := tk.Send(t.Context(), "and now?"); err != nil || !resumed || prompt != "and now?" {
			t.Fatalf("Send = %v, %v, prompt %q", resumed, err, prompt)
		}
	})
}

// A message held for a Wait that ends without returning it is still delivered.
func TestCancelledWaitPublishesHeldMessages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRegistry()
		defer r.Close()
		tk, err := r.Launch("d", "explore", blocked)
		if err != nil {
			t.Fatal(err)
		}
		r.mu.Lock()
		r.waiters++
		r.mu.Unlock()
		if err := r.Report(tk, "hello"); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-r.Events():
			t.Fatalf("published while a waiter could return it: %+v", ev)
		default:
		}
		r.endWait(nil, nil, context.Canceled)
		ev := <-r.Events()
		if ev.Kind != KindMessage || ev.Result != "hello" || ev.Status != StatusRunning {
			t.Fatalf("event = %+v", ev)
		}
		if err := r.Report(tk, "again"); err != nil {
			t.Fatal(err)
		}
		if again := <-r.Events(); again.Key() == ev.Key() {
			t.Fatalf("two messages share the key %q", ev.Key())
		}
	})
}

func TestReportNeedsABackgroundRun(t *testing.T) {
	r := NewRegistry()
	defer r.Close()
	_, _, err := r.RunAgent(t.Context(), "", "d", "explore", nil, func(_ context.Context, tk *Task) (string, error) {
		return "", r.Report(tk, "hello")
	})
	if !errors.Is(err, ErrNotBackground) {
		t.Fatalf("error = %v", err)
	}
}

func TestWaitReturnsAMessageSentBeforeIt(t *testing.T) {
	r := NewRegistry()
	defer r.Close()
	tk, err := r.Launch("d", "explore", func(ctx context.Context, _ *Task) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Report(tk, "which prefix?"); err != nil {
		t.Fatal(err)
	}
	r.Publish(Event{ID: "exec-1", Kind: KindCommand})
	result, err := r.Wait(t.Context(), []string{tk.ID}, true, 10*time.Second)
	if err != nil || result.TimedOut || len(result.Messages) != 1 || result.Messages[0].Result != "which prefix?" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if ev := <-r.Events(); ev.ID != "exec-1" {
		t.Fatalf("event = %+v", ev)
	}
	select {
	case ev := <-r.Events():
		t.Fatalf("the message is delivered twice: %+v", ev)
	default:
	}
}
