package app

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/liuzhch1/pi-mygo/internal/pi"
)

func testApp(t *testing.T) (*app, *chatState) {
	t.Helper()
	a := newApp()
	a.storePath = filepath.Join(t.TempDir(), "state.json")
	project := t.TempDir()
	// Registered after the temp dirs so it runs before their cleanup: persist
	// writes on a goroutine, and a late write breaks RemoveAll.
	t.Cleanup(a.close)
	a.projects = []Project{{Path: project, Name: "demo"}}
	a.activeProject = project
	chat := newChat("chat-1", project, "")
	a.chats[chat.ID] = chat
	a.activeSession = chat.ID
	return a, chat
}

func TestQueueUpdateFillsAndSettleClears(t *testing.T) {
	a, chat := testApp(t)
	chat.Running = true
	a.handleEvent(chat, chat.generation, pi.Event{
		Type:     "queue_update",
		Steering: []string{"use tabs"},
		FollowUp: []string{"then summarise"},
	})
	if len(chat.Queue.Steering) != 1 || chat.Queue.Steering[0] != "use tabs" || len(chat.Queue.FollowUp) != 1 {
		t.Fatalf("queue not stored: steering=%v followUp=%v", chat.Queue.Steering, chat.Queue.FollowUp)
	}
	a.settleChat(chat)
	if chat.Running || len(chat.Queue.Steering) != 0 || len(chat.Queue.FollowUp) != 0 {
		t.Fatalf("settle left state: running=%v queue=%v", chat.Running, chat.Queue)
	}
}

// A stop keeps the queue for the chat's next turn instead of returning it to
// the composer.
func TestStopKeepsQueueAsPending(t *testing.T) {
	a, chat := testApp(t)
	chat.Running = true
	chat.Queue = pi.Queue{Steering: []string{"use tabs"}, FollowUp: []string{"then summarise"}}
	chat.InputDraft = "typed later"
	a.stopTurn(chat)
	if chat.InputDraft != "typed later" {
		t.Fatalf("draft = %q, want the queue to stay out of the composer", chat.InputDraft)
	}
	rows := chat.queuedRows()
	if len(rows) != 1 || rows[0].Text != "then summarise" || rows[0].Behavior != "followUp" {
		t.Fatalf("rows = %+v", rows)
	}
	if len(chat.Messages) != 1 || chat.Messages[0].Role != "user" || messageText(chat.Messages[0]) != "use tabs" {
		t.Fatalf("steer bubble = %+v", chat.Messages)
	}
	if len(chat.Queue.Steering) != 0 || len(chat.Queue.FollowUp) != 0 {
		t.Fatalf("pi's queue not cleared: %v", chat.Queue)
	}
}

func TestDispatchReturnsQueuedTextToDraftWithoutClient(t *testing.T) {
	a, chat := testApp(t)
	chat.Running = true
	a.steer(chat, "use tabs")
	if chat.InputDraft != "use tabs" {
		t.Fatalf("draft = %q, want the returned steer text", chat.InputDraft)
	}
}

func TestComposerShowsOnlyFollowUpsInQueueWhileRunning(t *testing.T) {
	a, chat := testApp(t)
	chat.Running = true
	chat.Queue = pi.Queue{Steering: []string{"use tabs"}, FollowUp: []string{"then summarise"}}

	tt := ui.NewTester(func(c *ui.Context) {
		p := applyTheme(c)
		ui.Column(c).Fill().Children(func() { a.composer(c, chat, p) })
	}, 720, 260)

	for _, want := range []string{"then summarise", "Steer", "Edit queued message", "Delete queued message", "Stop"} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("composer is missing %q", want)
		}
	}
	// Steering and queueing are keyboard-only while a turn runs; the send button
	// turns into the single stop button.
	for _, unwanted := range []string{"use tabs", "Queue after", "Send"} {
		if _, ok := tt.Find(unwanted); ok {
			t.Errorf("running composer still shows %q", unwanted)
		}
	}
}

func TestComposerShowsSendWhenIdle(t *testing.T) {
	a, chat := testApp(t)
	chat.InputDraft = "hello"

	tt := ui.NewTester(func(c *ui.Context) {
		p := applyTheme(c)
		ui.Column(c).Fill().Children(func() { a.composer(c, chat, p) })
	}, 720, 260)

	if _, ok := tt.Find("Send"); !ok {
		t.Fatal("idle composer is missing Send")
	}
	if _, ok := tt.Find("Steer"); ok {
		t.Fatal("idle composer shows Steer")
	}
}

func TestEnterSteersAndAltEnterFollowsUpWhileRunning(t *testing.T) {
	for _, tc := range []struct {
		name string
		mods ui.Modifiers
	}{
		{"enter steers", 0},
		{"alt+enter follows up", ui.Alt},
		{"ctrl+enter follows up", ui.Ctrl},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, chat := testApp(t)
			chat.Running = true
			chat.InputDraft = "use tabs"
			tt := ui.NewTester(func(c *ui.Context) {
				p := applyTheme(c)
				ui.Column(c).Fill().Children(func() { a.composer(c, chat, p) })
			}, 720, 260)
			rect, ok := tt.Find("Message pi")
			if !ok {
				t.Fatal("composer text not found")
			}
			tt.ClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
			tt.Key(tc.mods, ui.KeyEnter)
			// No pi client is attached, so the queued text comes back to the
			// editor instead of being sent.
			if chat.InputDraft != "use tabs" {
				t.Fatalf("draft = %q, want the text back", chat.InputDraft)
			}
		})
	}
}
