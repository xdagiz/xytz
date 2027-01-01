package downloader

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/xdagiz/xytz/internal/config"
	"github.com/xdagiz/xytz/internal/store"
	"github.com/xdagiz/xytz/internal/types"
)

func setupUnfinishedFilePath(t *testing.T) {
	t.Helper()

	t.Setenv("XYTZ_DATA_DIR", t.TempDir())
}

func setupDownloadConfigDir(t *testing.T) {
	t.Helper()

	t.Setenv("XYTZ_CONFIG_DIR", t.TempDir())
}

func TestRunEmptyURL(t *testing.T) {
	setupUnfinishedFilePath(t)

	dm := NewDownloadManager()
	cfg := config.GetDefault()
	cfg.YTDLPPath = "/bin/true"

	_, err := dm.Run(types.DownloadRequest{
		URL:      "",
		FormatID: "best",
	}, cfg, nil)

	if err == nil || !strings.Contains(err.Error(), "empty URL") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunStartError(t *testing.T) {
	setupUnfinishedFilePath(t)

	dm := NewDownloadManager()

	cfg := config.GetDefault()
	cfg.YTDLPPath = filepath.Join(t.TempDir(), "does-not-exist")

	_, err := dm.Run(types.DownloadRequest{
		URL:      "https://www.youtube.com/watch?v=abc",
		FormatID: "best",
	}, cfg, nil)

	if err == nil || !strings.Contains(err.Error(), "start error:") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunEmptyURLDoesNotPersistUnfinished(t *testing.T) {
	setupUnfinishedFilePath(t)
	setupDownloadConfigDir(t)

	dm := NewDownloadManager()

	cfg := config.GetDefault()

	_, err := dm.Run(types.DownloadRequest{
		URL:      "   ",
		FormatID: "best",
		Title:    "Ignored",
	}, cfg, nil)
	if err == nil || !strings.Contains(err.Error(), "empty URL") {
		t.Fatalf("unexpected error: %v", err)
	}

	downloads, err := store.LoadUnfinished()
	if err != nil {
		t.Fatalf("store.LoadUnfinished() error = %v", err)
	}
	if len(downloads) != 0 {
		t.Fatalf("store.LoadUnfinished() len = %d, want 0", len(downloads))
	}
}
