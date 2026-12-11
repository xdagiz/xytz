package downloader

import (
	"bufio"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	PhaseVideo = "Downloading video"
	PhaseAudio = "Downloading audio"
)

var (
	rePercent1    = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*%`)
	rePercent2    = regexp.MustCompile(`\[download\]\s+(\d+(?:\.\d+)?)%`)
	reSpeed       = regexp.MustCompile(`(\d+(?:\.\d+)?[KMG]?i?B/s)`)
	reETA         = regexp.MustCompile(`ETA\s+(\d+:\d+(?::\d+)?)`)
	reDestination = regexp.MustCompile(`Destination:\s*(.+)`)
	reMerger      = regexp.MustCompile(`\[Merger\] Merging formats into "(.+)"`)
	reFormats     = regexp.MustCompile(`Downloading \d+ format\(s\): (.+)`)
	postPhases    = map[string]string{
		"[Merger]":              "Merging video and audio",
		"[ExtractAudio]":        "Extracting audio",
		"[VideoRemuxer]":        "Remuxing video",
		"[VideoConvertor]":      "Converting video",
		"[Metadata]":            "Embedding metadata",
		"[EmbedThumbnail]":      "Embedding thumbnail",
		"[ThumbnailsConvertor]": "Embedding thumbnail",
		"[EmbedSubtitle]":       "Embedding subtitles",
		"[SubtitlesConvertor]":  "Embedding subtitles",
		"[ffmpeg]":              "Processing",
	}
)

func IsDownloadPhase(phase string) bool {
	return phase == PhaseVideo || phase == PhaseAudio
}

type ProgressParser struct {
	audioOnly bool
	stream    int
}

func NewProgressParser(audioOnly bool) *ProgressParser {
	return &ProgressParser{audioOnly: audioOnly}
}

func (p *ProgressParser) ReadPipe(pipe io.Reader, sendProgress func(float64, string, string, string, string)) {
	reader := bufio.NewReader(pipe)
	var line strings.Builder

	emit := func() {
		if line.Len() == 0 {
			return
		}
		raw := line.String()
		line.Reset()

		percent, speed, eta, status, destination := p.ParseLine(raw)
		if strings.Contains(raw, "[download]") || status != "" || destination != "" {
			sendProgress(percent, speed, eta, status, destination)
		}
	}

	for {
		r, _, err := reader.ReadRune()
		if err != nil {
			emit()
			return
		}

		if r == '\n' || r == '\r' {
			emit()
			continue
		}

		line.WriteRune(r)
	}
}

func (p *ProgressParser) ParseLine(line string) (percent float64, speed, eta, status, destination string) {
	if strings.Contains(line, "[download]") {
		if m := rePercent2.FindStringSubmatch(line); len(m) > 1 {
			percent, _ = strconv.ParseFloat(m[1], 64)
		} else if !strings.Contains(line, "Destination:") {
			if m := rePercent1.FindStringSubmatch(line); len(m) > 1 {
				percent, _ = strconv.ParseFloat(m[1], 64)
			}
		}
	}

	if m := reSpeed.FindStringSubmatch(line); len(m) > 1 {
		speed = m[1]
	}

	if m := reETA.FindStringSubmatch(line); len(m) > 1 {
		eta = m[1]
	}

	if m := reFormats.FindStringSubmatch(line); len(m) > 1 {
		p.stream = 0
	}

	if m := reDestination.FindStringSubmatch(line); len(m) > 1 {
		destination = strings.TrimSpace(m[1])
		if strings.HasPrefix(line, "[download] Destination:") {
			status = p.streamPhase(destination)
		}
	} else if m := reMerger.FindStringSubmatch(line); len(m) > 1 {
		destination = strings.TrimSpace(m[1])
	}

	if status == "" {
		status = postPhase(line)
	}

	return percent, speed, eta, status, destination
}

func (p *ProgressParser) streamPhase(destination string) string {
	phase := PhaseVideo
	if p.audioOnly || p.stream > 0 || isAudioName(destination) {
		phase = PhaseAudio
	}

	p.stream++
	return phase
}

func isAudioName(name string) bool {
	lower := strings.ToLower(name)
	if i := strings.LastIndex(lower, ".f"); i >= 0 && strings.Contains(lower[i:], "audio") {
		return true
	}

	switch strings.ToLower(filepath.Ext(name)) {
	case ".m4a", ".mp3", ".ogg", ".opus", ".wav", ".flac", ".aac":
		return true
	}

	return false
}

func postPhase(line string) string {
	if !strings.HasPrefix(line, "[") {
		return ""
	}

	end := strings.IndexByte(line, ']')
	if end < 0 {
		return ""
	}

	tag := line[:end+1]
	if phase, ok := postPhases[tag]; ok {
		return phase
	}

	if strings.HasPrefix(tag, "[Fixup") {
		return "Fixing container"
	}

	return ""
}
