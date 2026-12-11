package downloader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	log "charm.land/log/v2"
	"github.com/xdagiz/xytz/internal/config"
	"github.com/xdagiz/xytz/internal/spotify"
	"github.com/xdagiz/xytz/internal/types"
	"github.com/xdagiz/xytz/internal/utils"
	"github.com/xdagiz/xytz/internal/ytdlp"
)

const (
	spotifyAudioFormat = "mp3"
	maxCoverBytes      = 5 << 20 // 5 MiB
	unsafeNameChars    = `[\\/?:*"><|\[\]]`
)

var unsafeNameRe = regexp.MustCompile(unsafeNameChars)

func SanitizeFilename(s string) string {
	s = strings.TrimSpace(s)
	s = unsafeNameRe.ReplaceAllString(s, "_")
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " .")

	if s == "" {
		s = "track"
	}

	return s
}

func sanitizeMetadata(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == 0:
			return -1
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case r < 32 || r == 127:
			return -1
		default:
			return r
		}
	}, s)
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

func uniqueAudioPath(dir, baseName, ext string) (string, error) {
	for i := range 999 {
		var candidate string
		if i == 0 {
			candidate = filepath.Join(dir, baseName+"."+ext)
		} else {
			candidate = filepath.Join(dir, fmt.Sprintf("%s (%d).%s", baseName, i+1, ext))
		}

		f, err := os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			f.Close()
			_ = os.Remove(candidate)
			return candidate, nil
		}

		if !os.IsExist(err) {
			return "", err
		}
	}

	timestamped := filepath.Join(dir, fmt.Sprintf("%s-%d.%s", baseName, time.Now().Unix(), ext))
	f, err := os.OpenFile(timestamped, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err == nil {
		f.Close()
		_ = os.Remove(timestamped)
		return timestamped, nil
	}

	return "", err
}

func AlbumTrackDir(dir string, tr types.SpotifyAlbumTrack, multiDisc bool) string {
	if multiDisc && tr.Disc > 0 {
		return filepath.Join(dir, SanitizeFilename(fmt.Sprintf("Disc %d", tr.Disc)))
	}
	return dir
}

func AlbumTrackBasename(tr types.SpotifyAlbumTrack, multiDisc bool) string {
	title := SanitizeFilename(tr.Title)
	num := tr.Order
	if tr.TrackNum > 0 {
		num = tr.TrackNum
	}
	return SanitizeFilename(fmt.Sprintf("%02d - %s", num, title))
}

func AlbumTrackPath(dir string, tr types.SpotifyAlbumTrack, multiDisc bool) string {
	return filepath.Join(AlbumTrackDir(dir, tr, multiDisc), AlbumTrackBasename(tr, multiDisc)+"."+spotifyAudioFormat)
}

func AlbumHasMultipleDiscs(tracks []types.SpotifyAlbumTrack) bool {
	seen := make(map[int]struct{})
	for _, tr := range tracks {
		if tr.Disc <= 0 {
			continue
		}
		seen[tr.Disc] = struct{}{}
		if len(seen) > 1 {
			return true
		}
	}
	return false
}

func durationMatchFilter(seconds float64) string {
	if seconds <= 0 {
		return ""
	}

	tol := 15.0
	if pct := seconds * 0.08; pct > tol {
		tol = pct
	}

	lo := seconds - tol
	if lo < 0 {
		lo = 0
	}

	hi := seconds + tol
	return fmt.Sprintf("duration >= %.0f & duration <= %.0f", lo, hi)
}

func fetchImageToFile(ctx context.Context, rawURL, dest string) error {
	if strings.TrimSpace(rawURL) == "" {
		return fmt.Errorf("empty image url")
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return err
	}

	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("unsupported image url scheme %q", parsed.Scheme)
	}

	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", spotify.SpotifyUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("image fetch failed: status %d", resp.StatusCode)
	}

	out, err := os.Create(dest)
	if err != nil {
		return err
	}

	n, err := io.Copy(out, io.LimitReader(resp.Body, maxCoverBytes+1))
	if err != nil {
		out.Close()
		os.Remove(dest)
		return err
	}

	if n > maxCoverBytes {
		out.Close()
		os.Remove(dest)
		return fmt.Errorf("image too large (>%d bytes)", maxCoverBytes)
	}

	return out.Close()
}

func buildSpotifyYtArgs(outTmpl, searchQuery, ffmpegPath, cb, c, matchFilter string, useFilter bool) []string {
	searchPrefix := "ytsearch1:"
	if useFilter {
		searchPrefix = "ytsearch5:"
	}

	ytArgs := []string{
		searchPrefix + searchQuery,
		"-f", "bestaudio",
		"--no-playlist",
		"-x",
		"--audio-format", spotifyAudioFormat,
		"--audio-quality", "0",
		"--no-mtime",
		"--newline",
		"-R", "10",
		"-o", outTmpl,
	}

	if useFilter && matchFilter != "" {
		ytArgs = append(ytArgs, "--match-filter", matchFilter)
	}

	if cb != "" {
		ytArgs = append(ytArgs, "--cookies-from-browser", cb)
	} else if c != "" {
		ytArgs = append(ytArgs, "--cookies", c)
	}

	if ffmpegPath != "" {
		ytArgs = append(ytArgs, "--ffmpeg-location", ffmpegPath)
	}

	return ytArgs
}

func cleanupStemArtifacts(dir, stem string) {
	if dir == "" || stem == "" {
		return
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	prefix := stem + "."
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
}

func spawnGrouped(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	ytdlp.ConfigureProcessGroup(cmd)
	return cmd
}

func armProcessKill(ctx context.Context, cmd *exec.Cmd) func() {
	if ctx.Err() != nil {
		ytdlp.TerminateProcessAsync(cmd)
		return func() {}
	}
	stop := context.AfterFunc(ctx, func() {
		ytdlp.TerminateProcessAsync(cmd)
	})
	return func() { stop() }
}

type SpotifyRunResult struct {
	Destination   string
	TaggingFailed bool
}

func (dm *DownloadManager) RunSpotifyTrack(req types.StartSpotifyTrackDownloadMsg, cfg *config.Config, onUpdate func(ProgressEvent)) (SpotifyRunResult, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dm.SetContext(ctx, cancel)
	defer dm.Clear(ctx)

	ytdlpPath := "yt-dlp"
	if cfg.YTDLPPath != "" {
		ytdlpPath = cfg.YTDLPPath
	}

	ffmpegPath := cfg.FFmpegPath
	if ffmpegPath == "" {
		if p := utils.GetFFmpegAutoPath(); p != "" {
			ffmpegPath = p
		}
	}

	track := req.Track
	format := spotifyAudioFormat

	downloadPath := cfg.GetSpotifyDownloadPath()
	if req.OutputDir != "" {
		downloadPath = req.OutputDir
		if err := os.MkdirAll(downloadPath, 0o755); err != nil {
			return SpotifyRunResult{}, fmt.Errorf("failed to create output directory: %v", err)
		}
	}

	baseName := SanitizeFilename(fmt.Sprintf("%s - %s", track.Artist, track.Title))
	if req.BaseName != "" {
		baseName = SanitizeFilename(req.BaseName)
	}

	finalPath, err := uniqueAudioPath(downloadPath, baseName, format)
	if err != nil {
		return SpotifyRunResult{}, fmt.Errorf("failed to create output path: %v", err)
	}

	stem := strings.TrimSuffix(filepath.Base(finalPath), "."+format)
	outTmpl := filepath.Join(downloadPath, stem+".%(ext)s")

	fail := func(errMsg string) error {
		cleanupStemArtifacts(downloadPath, stem)
		return errors.New(errMsg)
	}

	failCancelled := func() error {
		cleanupStemArtifacts(downloadPath, stem)
		return context.Canceled
	}

	status := func(label string, percent float64) {
		if onUpdate != nil {
			onUpdate(ProgressEvent{
				Percent: percent,
				Status:  label,
				Title:   track.Title,
			})
		}
	}

	searchQuery := fmt.Sprintf("%s - %s official audio", track.Artist, track.Title)
	searchQuery = strings.NewReplacer(":", "", "\"", "").Replace(searchQuery)

	cb := req.CookiesFromBrowser
	if cb == "" {
		cb = cfg.CookiesBrowser
	}

	c := req.Cookies
	if c == "" {
		c = cfg.CookiesFile
	}

	matchFilter := durationMatchFilter(track.Duration)
	useFilter := matchFilter != ""

	ytArgs := buildSpotifyYtArgs(outTmpl, searchQuery, ffmpegPath, cb, c, matchFilter, useFilter)

	cmd := spawnGrouped(ytdlpPath, ytArgs...)
	dm.SetCmd(cmd)
	dm.SetPaused(false)

	if err := streamDownload(ctx, cmd, track, format, onUpdate); err != nil {
		if ctx.Err() == context.Canceled {
			return SpotifyRunResult{}, failCancelled()
		}

		if !useFilter {
			return SpotifyRunResult{}, fail(fmt.Sprintf("Download error: %v", err))
		}

		status("Retrying without duration filter…", 0)

		cleanupStemArtifacts(downloadPath, stem)

		ytArgs = buildSpotifyYtArgs(outTmpl, searchQuery, ffmpegPath, cb, c, "", false)
		cmd = spawnGrouped(ytdlpPath, ytArgs...)
		dm.SetCmd(cmd)
		dm.SetPaused(false)

		if err2 := streamDownload(ctx, cmd, track, format, onUpdate); err2 != nil {
			if ctx.Err() == context.Canceled {
				return SpotifyRunResult{}, failCancelled()
			}
			return SpotifyRunResult{}, fail(fmt.Sprintf("Download error: %v", err2))
		}
	}

	if _, statErr := os.Stat(finalPath); statErr != nil {
		if ctx.Err() == context.Canceled {
			return SpotifyRunResult{}, failCancelled()
		}
		return SpotifyRunResult{}, fail("yt-dlp produced no audio file")
	}

	status("Fetching cover…", 100)

	coverPath := filepath.Join(downloadPath, stem+".cover.jpg")
	if err := fetchImageToFile(ctx, track.CoverURL, coverPath); err != nil {
		log.Warn("spotify cover fetch failed, continuing without it", "err", err)
		coverPath = ""
	} else if ctx.Err() == context.Canceled {
		return SpotifyRunResult{}, failCancelled()
	}

	taggingFailed := false
	if ffmpegPath != "" {
		status("Processing…", 100)

		if err := tagAudioFile(ctx, dm, ffmpegPath, finalPath, coverPath, track, format); err != nil {
			if ctx.Err() == context.Canceled {
				return SpotifyRunResult{}, failCancelled()
			}
			log.Error("ffmpeg tag/cover step failed, keeping raw audio", "err", err)
			taggingFailed = true
		}
	}

	if coverPath != "" {
		_ = os.Remove(coverPath)
	}

	if ctx.Err() == context.Canceled {
		return SpotifyRunResult{}, failCancelled()
	}

	if cfg.DownloadLyrics {
		status("Fetching lyrics…", 100)
		if ctx.Err() == context.Canceled {
			return SpotifyRunResult{}, failCancelled()
		}
		lrcText, wasInstrumental, err := fetchLyrics(ctx, track.Artist, track.Title, track.Duration)
		if err != nil {
			log.Warn("lyrics fetch failed, skipping", "err", err)
		} else if ctx.Err() == context.Canceled {
			return SpotifyRunResult{}, failCancelled()
		} else if lrcText == "" {
			if wasInstrumental {
				log.Info("no lyrics, instrumental track", "track", track.Title)
			} else {
				log.Info("no lyrics found", "track", track.Title)
			}
		} else {
			if ctx.Err() == context.Canceled {
				return SpotifyRunResult{}, failCancelled()
			}
			path, skipped, werr := writeSidecarLyrics(downloadPath, stem, lrcText)
			if werr != nil {
				log.Warn("lyrics save failed, skipping", "err", werr, "track", track.Title)
			} else if skipped {
				log.Info("lyrics skipped, file exists", "track", track.Title)
			} else if path != "" {
				log.Info("Wrote sidecar lyrics", "path", path)
			} else {
				log.Info("no lyrics found", "track", track.Title)
			}
		}
	}

	if ctx.Err() == context.Canceled {
		return SpotifyRunResult{}, failCancelled()
	}

	return SpotifyRunResult{Destination: finalPath, TaggingFailed: taggingFailed}, nil
}

func runFFmpeg(ffmpegPath string, args []string, ctx context.Context, dm *DownloadManager) error {
	var buf bytes.Buffer

	if ctx.Err() != nil {
		return ctx.Err()
	}

	cmd := spawnGrouped(ffmpegPath, args...)
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if dm != nil {
		dm.SetCmd(cmd)
		dm.SetPaused(false)
	}

	if err := cmd.Start(); err != nil {
		return err
	}
	_ = ytdlp.AttachProcessTree(cmd)
	defer ytdlp.ReleaseProcessTree(cmd)

	stop := armProcessKill(ctx, cmd)
	defer stop()

	if err := cmd.Wait(); err != nil {
		log.Error("ffmpeg failed", "err", err, "out", buf.String())
		return err
	}

	return nil
}

func streamDownload(ctx context.Context, cmd *exec.Cmd, track types.SpotifyTrack, format string, onUpdate func(ProgressEvent)) error {
	pipes, err := newProcPipes()
	if err != nil {
		return err
	}
	pipes.wire(cmd)

	if err := cmd.Start(); err != nil {
		pipes.closeAll()
		return fmt.Errorf("start error: %w", err)
	}

	_ = ytdlp.AttachProcessTree(cmd)
	defer ytdlp.ReleaseProcessTree(cmd)

	stop := armProcessKill(ctx, cmd)
	defer stop()

	var wg sync.WaitGroup
	capErr := stderrCapture{max: 8192}
	readPipe := func(pipe io.Reader) {
		parser := NewProgressParser(true)
		parser.ReadPipe(pipe, func(percent float64, speed, eta, status, destination string) {
			if onUpdate != nil {
				onUpdate(ProgressEvent{
					Percent:       percent,
					Speed:         speed,
					Eta:           eta,
					Status:        status,
					Destination:   destination,
					FileExtension: format,
					Title:         track.Title,
				})
			}
		})
	}

	wg.Go(func() {
		readPipe(pipes.stdoutR)
	})
	wg.Go(func() {
		readPipe(io.TeeReader(pipes.stderrR, &capErr))
	})

	err = pipes.waitDrained(cmd, &wg)
	if err != nil {
		if reason := capErr.lastReason(); reason != "" {
			return fmt.Errorf("%s (%v)", reason, err)
		}
	}
	return err
}

func tagAudioFile(ctx context.Context, dm *DownloadManager, ffmpegPath, finalPath, coverPath string, track types.SpotifyTrack, format string) error {
	taggedTmp := finalPath + ".tmp." + format
	ffArgs := buildSpotifyTagArgs(finalPath, coverPath, taggedTmp, format, track)

	if err := runFFmpeg(ffmpegPath, ffArgs, ctx, dm); err != nil {
		_ = os.Remove(taggedTmp)
		return err
	}

	return os.Rename(taggedTmp, finalPath)
}

func buildSpotifyTagArgs(finalPath, coverPath, taggedTmp, format string, track types.SpotifyTrack) []string {
	ffArgs := []string{"-y", "-i", finalPath}
	if coverPath != "" {
		ffArgs = append(ffArgs, "-i", coverPath)
	}

	ffArgs = append(ffArgs, "-map", "0:a")
	if coverPath != "" {
		ffArgs = append(ffArgs, "-map", "1:v?")
	}

	ffArgs = append(ffArgs, "-c:a", "copy")
	if coverPath != "" {
		ffArgs = append(ffArgs, "-c:v", "mjpeg", "-disposition:v", "attached_pic")
	}

	artist := sanitizeMetadata(track.Artist)
	album := sanitizeMetadata(track.Album)
	title := sanitizeMetadata(track.Title)
	date := sanitizeMetadata(track.ReleaseDate)

	ffArgs = append(ffArgs,
		"-metadata", "artist="+artist,
		"-metadata", "title="+title,
	)

	if album != "" {
		ffArgs = append(ffArgs, "-metadata", "album="+album)
	}

	if track.TrackNum > 0 {
		ffArgs = append(ffArgs, "-metadata", fmt.Sprintf("track=%d", track.TrackNum))
	}

	if track.DiscNum > 0 {
		ffArgs = append(ffArgs, "-metadata", fmt.Sprintf("disc=%d", track.DiscNum))
	}

	if date != "" {
		ffArgs = append(ffArgs, "-metadata", "date="+date)
	}

	if format == spotifyAudioFormat {
		ffArgs = append(ffArgs, "-id3v2_version", "3")
	}

	ffArgs = append(ffArgs, taggedTmp)

	return ffArgs
}
