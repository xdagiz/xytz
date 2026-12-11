package resumelist

import (
	"testing"
	"time"

	"charm.land/bubbles/v2/list"
	"github.com/xdagiz/xytz/internal/store"
)

func TestLoadItemsPreservesAudioFields(t *testing.T) {
	t.Setenv("XYTZ_DATA_DIR", t.TempDir())

	entry := store.UnfinishedDownload{
		URL:       "https://example.com/song",
		Title:     "Song",
		FormatID:  "251",
		IsAudio:   true,
		ABR:       128,
		Timestamp: time.Now(),
	}

	if err := store.AddUnfinished(entry); err != nil {
		t.Fatalf("AddUnfinished() error = %v", err)
	}

	items, err := loadItems()
	if err != nil {
		t.Fatalf("loadItems() error = %v", err)
	}

	if len(items) != 1 {
		t.Fatalf("loadItems() length = %d, want 1", len(items))
	}

	item, ok := items[0].(Item)
	if !ok {
		t.Fatalf("loadItems() item type = %T, want Item", items[0])
	}

	if !item.IsAudio {
		t.Errorf("IsAudio = false, want true")
	}

	if item.ABR != 128 {
		t.Errorf("ABR = %v, want 128", item.ABR)
	}
}

func TestHandleEnterPreservesAudioFields(t *testing.T) {
	items := []list.Item{Item{
		URL:      "https://example.com/song",
		TitleVal: "Song",
		FormatID: "251",
		IsAudio:  true,
		ABR:      128,
	}}

	m := Model{List: list.New(items, list.NewDefaultDelegate(), 0, 0)}
	m.List.Select(0)

	cmd := m.handleEnter()
	if cmd == nil {
		t.Fatalf("handleEnter() returned nil command")
	}

	msg, ok := cmd().(StartDownloadMsg)
	if !ok {
		t.Fatalf("handleEnter() msg type = %T, want StartDownloadMsg", cmd())
	}

	if !msg.IsAudio {
		t.Errorf("IsAudio = false, want true")
	}

	if msg.ABR != 128 {
		t.Errorf("ABR = %v, want 128", msg.ABR)
	}

	if msg.FormatID != "251" {
		t.Errorf("FormatID = %q, want 251", msg.FormatID)
	}
}
