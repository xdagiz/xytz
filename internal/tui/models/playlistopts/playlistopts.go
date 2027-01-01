package playlistopts

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	zone "github.com/lrstanley/bubblezone/v2"
	"github.com/xdagiz/xytz/internal/config"
	"github.com/xdagiz/xytz/internal/paths"
	appctx "github.com/xdagiz/xytz/internal/tui/context"
	"github.com/xdagiz/xytz/internal/tui/keys"
	"github.com/xdagiz/xytz/internal/types"
)

type Model struct {
	ctx    *appctx.AppContext
	Width  int
	Height int

	PlaylistURL   string
	PlaylistTitle string
	PlaylistCount int
	SelectedVideo types.VideoItem
	AudioOnly     bool

	Presets     []TemplatePreset
	SelectedIdx int
	prefix      string
}

type StartPlaylistDownloadMsg struct {
	URL           string
	SelectedVideo types.VideoItem
	FormatID      string
	IsAudioTab    bool
	ABR           float64
	Options       types.PlaylistDownloadOptions
}

func NewModel(ctx *appctx.AppContext) Model {
	return Model{
		ctx:         ctx,
		Presets:     Presets(),
		SelectedIdx: 0,
		prefix:      zone.NewPrefix(),
	}
}

func (m *Model) Reset() {
	m.PlaylistURL = ""
	m.PlaylistTitle = ""
	m.PlaylistCount = 0
	m.SelectedVideo = types.VideoItem{}
	m.AudioOnly = false
	m.SelectedIdx = 0
}

func (m Model) Init() tea.Cmd {
	return nil
}

func (m Model) HandleResize(w, h int) Model {
	m.Width = w
	m.Height = h
	return m
}

func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.MouseReleaseMsg:
		if msg.Button == tea.MouseLeft {
			if zone.Get(m.prefix + "mode_video").InBounds(msg) {
				m.AudioOnly = false
				return m, nil
			}
			if zone.Get(m.prefix + "mode_audio").InBounds(msg) {
				m.AudioOnly = true
				return m, nil
			}
			if zone.Get(m.prefix + "confirm").InBounds(msg) {
				return m, m.handleConfirm()
			}
			if zone.Get(m.prefix + "cancel").InBounds(msg) {
				return m, func() tea.Msg {
					return types.GoBackMsg{To: types.StateVideoList}
				}
			}
			for i := range m.Presets {
				if zone.Get(m.prefix + "preset_" + strconv.Itoa(i)).InBounds(msg) {
					m.SelectedIdx = i
					return m, nil
				}
			}
		}

	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, keys.Keys.PlaylistConfirm):
			return m, m.handleConfirm()

		case key.Matches(msg, keys.Keys.PlaylistCancel):
			return m, func() tea.Msg {
				return types.GoBackMsg{To: types.StateVideoList}
			}

		case key.Matches(msg, keys.Keys.PlaylistAudioToggle):
			m.AudioOnly = !m.AudioOnly
			return m, nil

		case key.Matches(msg, keys.Keys.Up):
			m.SelectedIdx--
			if m.SelectedIdx < 0 {
				m.SelectedIdx = len(m.Presets) - 1
			}

		case key.Matches(msg, keys.Keys.Down):
			m.SelectedIdx++
			if m.SelectedIdx >= len(m.Presets) {
				m.SelectedIdx = 0
			}
		}
	}

	return m, nil
}

func (m Model) handleConfirm() tea.Cmd {
	template := CurrentTemplate(m.Presets, m.SelectedIdx)
	if strings.TrimSpace(template) == "" {
		return func() tea.Msg {
			return types.ShowToastMsg{Message: "Output template cannot be empty"}
		}
	}

	options := types.PlaylistDownloadOptions{
		OutputTemplate: template,
	}

	formatID := ""
	if m.AudioOnly {
		formatID = config.AudioOnlyFormatSelector
	}

	return func() tea.Msg {
		return StartPlaylistDownloadMsg{
			URL:           m.PlaylistURL,
			SelectedVideo: m.SelectedVideo,
			FormatID:      formatID,
			IsAudioTab:    m.AudioOnly,
			ABR:           0,
			Options:       options,
		}
	}
}

func (m Model) audioFormat() string {
	if m.ctx != nil && m.ctx.Config != nil {
		if ext := strings.TrimSpace(m.ctx.Config.AudioFormat); ext != "" {
			return ext
		}
	}

	return "mp3"
}

func (m Model) previewExtension() string {
	if m.AudioOnly {
		return m.audioFormat()
	}

	if m.ctx != nil && m.ctx.Config != nil {
		if ext := strings.TrimSpace(m.ctx.Config.VideoFormat); ext != "" {
			return ext
		}
	}

	return "mp4"
}

func (m Model) View() string {
	var s strings.Builder

	s.WriteString(m.ctx.Styles.SectionHeaderStyle.Render(fmt.Sprintf("Download Full Playlist: %s", m.PlaylistTitle)))
	s.WriteRune('\n')
	s.WriteString(lipgloss.NewStyle().Foreground(m.ctx.Styles.AccentSecondaryColor).Render(m.PlaylistURL))
	s.WriteRune('\n')

	s.WriteString(m.ctx.Styles.SectionHeaderStyle.
		Foreground(m.ctx.Styles.AccentPrimaryColor).
		Padding(1, 0).
		Render("Download as"))
	s.WriteRune('\n')

	videoLine := m.ctx.Styles.MutedStyle.Render("○ Video")
	if !m.AudioOnly {
		videoLine = m.ctx.Styles.AccentPrimaryStyle.Render("● Video")
	}
	s.WriteString(zone.Mark(m.prefix+"mode_video", videoLine))
	s.WriteRune('\n')

	audioLabel := fmt.Sprintf("Audio (%s)", m.audioFormat())
	audioLine := m.ctx.Styles.MutedStyle.Render("○ " + audioLabel)
	if m.AudioOnly {
		audioLine = m.ctx.Styles.AccentPrimaryStyle.Render("● " + audioLabel)
	}
	s.WriteString(zone.Mark(m.prefix+"mode_audio", audioLine))
	s.WriteRune('\n')

	s.WriteString(m.ctx.Styles.SectionHeaderStyle.
		Foreground(m.ctx.Styles.AccentPrimaryColor).
		Padding(1, 0).
		Render("Output template"))
	s.WriteRune('\n')

	for i, preset := range m.Presets {
		selected := i == m.SelectedIdx

		var line string
		if selected {
			line = m.ctx.Styles.AccentPrimaryStyle.Render("● " + preset.Name)
		} else {
			line = m.ctx.Styles.MutedStyle.Render("○ " + preset.Name)
		}
		s.WriteString(zone.Mark(m.prefix+"preset_"+strconv.Itoa(i), line))
		s.WriteRune('\n')

		if selected {
			preview := GeneratePreview(
				preset.Template,
				m.PlaylistTitle,
				m.SelectedVideo.VideoTitle,
				m.SelectedVideo.Channel,
				m.previewExtension(),
				m.PlaylistCount,
			)
			if base := paths.DisplayPath(m.ctx.Config.GetDownloadPath()); base != "" {
				preview = base + "/" + preview
			}
			s.WriteString(m.ctx.Styles.MutedStyle.Render("  └─ " + preview))
			s.WriteRune('\n')
		}
	}

	s.WriteRune('\n')
	s.WriteString(zone.Mark(m.prefix+"confirm", m.ctx.Styles.AccentPrimaryStyle.Render("[✓] Confirm")))
	s.WriteString("  ")
	s.WriteString(zone.Mark(m.prefix+"cancel", m.ctx.Styles.MutedStyle.Render("[x] Cancel")))
	s.WriteString("  ")
	toggleHint := "Audio only"
	if m.AudioOnly {
		toggleHint = "Video only"
	}
	s.WriteString(m.ctx.Styles.MutedStyle.Render("[a] " + toggleHint))
	s.WriteRune('\n')

	return lipgloss.NewStyle().Padding(1).Render(s.String())
}
