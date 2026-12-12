// Package repo is the TUI's repository page, with its readme, files,
// commits, stash, branches and tags tabs.
package repo

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/soft-serve/git"
	"github.com/charmbracelet/soft-serve/internal/termtext"
	"github.com/charmbracelet/soft-serve/pkg/ui/common"
	"github.com/charmbracelet/soft-serve/pkg/ui/components/code"
	"github.com/charmbracelet/soft-serve/pkg/ui/components/footer"
	"github.com/charmbracelet/soft-serve/pkg/ui/components/selector"
	"github.com/charmbracelet/soft-serve/pkg/ui/components/statusbar"
	"github.com/charmbracelet/soft-serve/pkg/ui/components/tabs"
)

type state int

const (
	loadingState state = iota
	readyState
	// failedState is the state of a repository whose reference failed to
	// load. Its tabs still hold what was loaded for the repository shown
	// before, so none of them is shown or gets input.
	failedState
)

// EmptyRepoMsg is a message to indicate that the repository is empty.
type EmptyRepoMsg struct {
	gen uint64
}

func (m EmptyRepoMsg) generation() uint64 { return m.gen }

// genMsg is a message with something loaded for one repository and ref. Its
// generation is the one the repository page was in when the load started.
//
// The repository page starts a new generation whenever it is given another
// repository or ref, and drops a message from an older one: it was loaded
// for a repository or ref the user has left since, and must not be shown in
// place of the current one.
type genMsg interface {
	generation() uint64
}

// Repository is a repository the page shows: the methods of
// proto.Repository it calls, so that soft browse can give it a local
// repository.
type Repository interface {
	Name() string
	ProjectName() string
	Description() string
	IsPrivate() bool
	Open(ctx context.Context) (*git.Repository, error)
}

// OpenedMsg is a message that contains a repository.
type OpenedMsg Repository

// GoBackMsg is a message to go back to the previous view.
type GoBackMsg struct{}

// CopyMsg is a message to indicate copied text.
type CopyMsg struct {
	Text    string
	Message string
}

// SwitchTabMsg is a message to switch to a tab.
type SwitchTabMsg paneID

// Repo is a view for a git repository.
type Repo struct {
	common       *common.Common
	width        int
	height       int
	zonePrefix   string
	selectedRepo Repository
	activeTab    int
	tabs         *tabs.Tabs
	statusbar    *statusbar.Model
	panes        []Pane
	ref          *git.Reference
	state        state
	// spinner turns while the page or one of its tabs loads; ticking is set
	// while its ticks run.
	spinner    spinner.Model
	ticking    bool
	panesReady []bool
	// gen is the generation of the repository and ref shown; see genMsg.
	gen uint64
	// noMenu is set when there is no repository menu to go back to, as in
	// soft browse.
	noMenu bool
	// refLoad is the load of the reference to show: opening another
	// repository cancels it.
	refLoad common.Loader
}

// New returns a new Repo.
func New(c *common.Common, comps ...Pane) *Repo {
	sb := statusbar.New(c)
	ts := make([]string, 0)
	for _, c := range comps {
		ts = append(ts, c.TabName())
	}
	tb := tabs.New(c, ts)
	s := c.NewSpinner()
	r := &Repo{
		common:     c,
		zonePrefix: c.Zone.NewPrefix(),
		tabs:       tb,
		statusbar:  sb,
		panes:      comps,
		state:      loadingState,
		spinner:    s,
		panesReady: make([]bool, len(comps)),
	}
	return r
}

// SetNoMenu tells the repository view that there is no repository menu to go
// back to, so esc at the top of a tab does nothing.
func (r *Repo) SetNoMenu(noMenu bool) {
	r.noMenu = noMenu
}

func (r *Repo) getMargins() (int, int) {
	hh := lipgloss.Height(r.headerView())
	hm := r.common.Styles.Repo.Body.GetVerticalFrameSize() +
		hh +
		r.common.Styles.Repo.Header.GetVerticalFrameSize() +
		r.common.Styles.StatusBar.GetHeight()
	return 0, hm
}

// SetSize implements common.Component.
func (r *Repo) SetSize(width, height int) {
	r.width, r.height = common.ClampSize(width, height)
	_, hm := r.getMargins()
	r.tabs.SetSize(width, height-hm)
	r.statusbar.SetSize(width, height-hm)
	for _, p := range r.panes {
		p.SetSize(width, height-hm)
	}
}

// Repository returns the repository the page shows, or nil before one is
// selected.
func (r *Repo) Repository() Repository {
	return r.selectedRepo
}

// Path returns the current component path.
func (r *Repo) Path() string {
	if r.state == failedState {
		return ""
	}
	return r.panes[r.activeTab].Path()
}

func (r *Repo) commonHelp() []key.Binding {
	b := make([]key.Binding, 0)
	back := r.common.KeyMap.Back
	switch {
	case r.Path() != "":
		// esc leaves the current sub-view; the pane says what it goes back to.
		back.SetHelp("esc", "back")
		b = append(b, back)
	case !r.noMenu:
		back.SetHelp("esc", "back to menu")
		b = append(b, back)
	}
	if r.state == failedState {
		// No tab is shown, so there is none to switch to.
		return b
	}
	tab := r.common.KeyMap.Section
	tab.SetHelp("tab", "switch tab")
	b = append(b, tab)
	return b
}

// ShortHelp implements help.KeyMap.
func (r *Repo) ShortHelp() []key.Binding {
	b := r.commonHelp()
	if r.state == failedState {
		return b
	}
	b = append(b, r.panes[r.activeTab].(help.KeyMap).ShortHelp()...)
	return b
}

// FullHelp implements help.KeyMap.
func (r *Repo) FullHelp() [][]key.Binding {
	b := make([][]key.Binding, 0)
	b = append(b, r.commonHelp())
	if r.state == failedState {
		return b
	}
	b = append(b, r.panes[r.activeTab].(help.KeyMap).FullHelp()...)
	return b
}

// Init implements common.Model.
func (r *Repo) Init() tea.Cmd {
	r.state = loadingState
	r.activeTab = 0
	// A tick sent while another page was shown went to that page and
	// stopped the spinner, so start it again. Duplicate ticks are dropped
	// by the spinner.
	r.ticking = true
	return tea.Batch(
		r.tabs.Init(),
		r.statusbar.Init(),
		r.spinner.Tick,
	)
}

// Leave cancels the loads in flight when the user leaves the page for
// another: nobody waits for their results, and the git processes behind
// them, a commit count over the whole history among them, would run on
// until the next repository is opened. Results that are already on their
// way are dropped as out of date. Opening a repository loads everything
// again.
func (r *Repo) Leave() {
	r.gen++
	r.refLoad.Stop()
	for _, p := range r.panes {
		p.stop()
	}
}

// busy reports whether the page or one of its tabs is loading.
func (r *Repo) busy() bool {
	switch r.state {
	case loadingState:
		return true
	case failedState:
		return false
	}
	for _, p := range r.panes {
		if _, ok := p.Loading(); ok {
			return true
		}
	}
	return false
}

// Update implements common.Model.
func (r *Repo) Update(msg tea.Msg) tea.Cmd {
	if m, ok := msg.(genMsg); ok {
		if m.generation() != r.gen {
			return nil
		}
		// A new ref, or none, is shown: what was loaded for the previous
		// one is out of date from here on. The panes tag their loads with
		// the generation they get here.
		switch m := msg.(type) {
		case RefMsg:
			r.gen++
			m.gen = r.gen
			msg = m
		case EmptyRepoMsg:
			r.gen++
			m.gen = r.gen
			msg = m
		}
	}
	cmds := make([]tea.Cmd, 0)
	// routed is set when the message has already been delivered to the panes
	// it is meant for, so that the active pane does not get it a second time.
	routed := false
	switch msg := msg.(type) {
	case OpenedMsg:
		// Set the state to loading when we get a new repository.
		r.gen++
		r.selectedRepo = msg
		r.ref = nil
		cmds = append(cmds,
			r.Init(),
			// This will set the selected repo in each pane's model.
			r.updateModels(msg),
			updateRefCmd(r.refLoad.Start(r.common.Context()), msg, r.gen),
		)
		routed = true
	case RefMsg:
		r.ref = msg.Ref
		cmds = append(cmds, r.updateModels(msg))
		routed = true
		r.state = readyState
	case tabs.SelectTabMsg:
		r.activeTab = int(msg)
		cmds = append(cmds, r.tabs.Update(msg))
	case tabs.ActiveTabMsg:
		r.activeTab = int(msg)
	case tea.KeyPressMsg, tea.MouseClickMsg:
		if r.state != failedState {
			cmds = append(cmds, r.tabs.Update(msg))
		}
		if msg, ok := msg.(tea.MouseMsg); ok && r.common.Zone.Get(r.zonePrefix+"url").InBounds(msg) {
			// The zone is marked only while there is a command to copy;
			// copying an empty one would clear the clipboard.
			if cmd := r.cloneCmd(); cmd != "" {
				cmds = append(cmds, copyCmd(cmd, "Command copied to clipboard"))
			}
		}
		switch msg := msg.(type) {
		case tea.MouseClickMsg:
			switch msg.Button {
			case tea.MouseLeft:
				switch {
				case r.common.Zone.Get(r.statusbar.HelpZoneID()).InBounds(msg):
					cmds = append(cmds, footer.ToggleFooterCmd)
				}
			case tea.MouseRight:
				switch {
				case r.common.Zone.Get(r.zonePrefix + "main").InBounds(msg):
					cmds = append(cmds, goBackCmd)
				}
			}
		}
		switch msg := msg.(type) {
		case tea.KeyPressMsg:
			switch {
			case key.Matches(msg, r.common.KeyMap.Back):
				cmds = append(cmds, goBackCmd)
			}
		}
	case CopyMsg:
		cmds = append(cmds, tea.SetClipboard(msg.Text))
		r.statusbar.SetMessage(msg.Message)
	case errorMsg:
		routed = true
		if msg.to == paneRepo {
			// No reference of this repository could be loaded.
			r.state = failedState
		} else {
			// The tab that started the load leaves its loading view.
			cmds = append(cmds, r.updatePane(msg.to, msg))
		}
		err := msg.err
		cmds = append(cmds, func() tea.Msg { return common.ErrorMsg{Err: err} })
	case paneMsg:
		// A result goes to the tab that started the load, whichever tab is
		// active now.
		cmds = append(cmds, r.updatePane(msg.pane(), msg))
		routed = true
	case spinner.TickMsg:
		// The spinner is the page's own; no tab gets its ticks.
		routed = true
		if msg.ID == r.spinner.ID() {
			if r.busy() {
				var cmd tea.Cmd
				r.spinner, cmd = r.spinner.Update(msg)
				cmds = append(cmds, cmd)
			} else {
				r.ticking = false
			}
		}
	case tea.WindowSizeMsg:
		// The parent has sized the page, less its own margins, before it
		// passes the message on: msg holds the window's size, which
		// neither the page nor its tabs take.
		cmds = append(cmds, r.updateModels(msg))
		routed = true
	case footer.ToggleFooterMsg:
		// The footer changes the height of every tab, the hidden ones
		// too: the Commits tab loads its page again by its new size.
		cmds = append(cmds, r.updateModels(msg))
		routed = true
	case code.RenderedMsg:
		// A code view's render: the tab whose view it is takes it.
		cmds = append(cmds, r.updateModels(msg))
		routed = true
	case EmptyRepoMsg:
		r.ref = nil
		r.state = readyState
		cmds = append(cmds, r.updateModels(msg))
		routed = true
	case SwitchTabMsg:
		for i, p := range r.panes {
			if p.id() == paneID(msg) {
				cmds = append(cmds, tabs.SelectTabCmd(i))
				break
			}
		}
	}
	if !routed && r.state != failedState {
		active := r.panes[r.activeTab]
		cmds = append(cmds, active.Update(msg))
	}

	// Refresh the status bar on anything that can change what the tabs
	// show: input, a tab or ref change, and every result of a tab's load
	// or render. It must come after the tabs have handled the message. A
	// result for a hidden tab changes nothing the status bar shows, and a
	// refresh would clear a copy notice early.
	switch msg := msg.(type) {
	case paneMsg:
		if r.state == failedState || msg.pane() == paneRepo || msg.pane() == r.panes[r.activeTab].id() {
			r.setStatusBarInfo()
		}
	case code.RenderedMsg:
		// A render of a code view, which only the tab that shows it has.
		if v, ok := r.panes[r.activeTab].(codeView); ok && r.state != failedState && v.ownsRender(msg) {
			r.setStatusBarInfo()
		}
	case OpenedMsg, RefMsg, EmptyRepoMsg, tabs.ActiveTabMsg, GoBackMsg,
		selector.ActiveMsg, tea.KeyPressMsg, tea.MouseClickMsg,
		tea.MouseWheelMsg:
		r.setStatusBarInfo()
	}

	cmds = append(cmds, r.statusbar.Update(msg))

	// Something started loading: turn the spinner.
	if !r.ticking && r.busy() {
		r.ticking = true
		cmds = append(cmds, r.spinner.Tick)
	}

	return tea.Batch(cmds...)
}

// View implements common.Model.
func (r *Repo) View() string {
	wm, hm := r.getMargins()
	hm += r.common.Styles.Tabs.GetHeight() +
		r.common.Styles.Tabs.GetVerticalFrameSize()
	s := r.common.Styles.Repo.Base.
		Width(r.width - wm).
		Height(r.height - hm)
	mainStyle := r.common.Styles.Repo.Body.
		Height(r.height - hm)
	var main string
	var bar string
	switch r.state {
	case loadingState:
		main = fmt.Sprintf("%s loading…", r.spinner.View())
	case failedState:
		// Nothing of the repository to show; the error screen said why.
	case readyState:
		p := r.panes[r.activeTab]
		if text, ok := p.Loading(); ok && text != "" {
			// The same height the tab is given in SetSize.
			_, phm := r.getMargins()
			main = r.common.Styles.SpinnerContainer.
				Height(r.height - phm).
				Render(r.spinner.View() + " " + text)
		} else {
			main = p.View()
		}
		bar = r.statusbar.View()
	}
	main = r.common.Zone.Mark(
		r.zonePrefix+"main",
		mainStyle.Render(main),
	)
	var tabsView string
	if r.state != failedState {
		tabsView = r.tabs.View()
	}
	view := lipgloss.JoinVertical(lipgloss.Left,
		r.headerView(),
		tabsView,
		main,
		bar,
	)
	return s.Render(view)
}

func (r *Repo) headerView() string {
	if r.selectedRepo == nil {
		return ""
	}
	truncate := lipgloss.NewStyle().MaxWidth(r.width)
	header := termtext.Text(r.selectedRepo.ProjectName())
	if header == "" {
		header = r.selectedRepo.Name()
	}
	header = r.common.Styles.Repo.HeaderName.Render(header) +
		" " + common.VisibilityMarker(r.selectedRepo.IsPrivate())
	desc := strings.TrimSpace(termtext.Text(r.selectedRepo.Description()))
	if desc != "" {
		header = lipgloss.JoinVertical(lipgloss.Left,
			header,
			r.common.Styles.Repo.HeaderDesc.Render(desc),
		)
	}
	urlStyle := r.common.Styles.URLStyle.
		Width(r.width - lipgloss.Width(header) - 1).
		Align(lipgloss.Right)
	cmd := r.cloneCmd()
	url := urlStyle.Render(common.TruncateString(cmd, r.width-lipgloss.Width(header)-1))
	if cmd != "" {
		// A click copies the command. Without one, as in soft browse,
		// the header's right half is blank and a click copies nothing.
		url = r.common.Zone.Mark(r.zonePrefix+"url", url)
	}

	header = lipgloss.JoinHorizontal(lipgloss.Top, header, url)

	style := r.common.Styles.Repo.Header.Width(r.width)
	return style.Render(
		truncate.Render(header),
	)
}

// cloneCmd returns the command that clones the repository shown, or "" when
// there is none: no repository, or the command is hidden.
func (r *Repo) cloneCmd() string {
	if r.selectedRepo == nil {
		return ""
	}
	return r.common.CloneCmd(r.common.Config.SSH.PublicURL, r.selectedRepo.Name())
}

func (r *Repo) setStatusBarInfo() {
	if r.selectedRepo == nil {
		return
	}

	active := r.panes[r.activeTab]
	name := r.selectedRepo.Name()
	value := active.StatusBarValue()
	info := active.StatusBarInfo()
	extra := "*"
	if r.ref != nil {
		extra += " " + r.ref.Name().Short()
	}

	r.statusbar.SetStatus(name, value, info, extra)
}

// updatePane delivers msg to the tab id.
func (r *Repo) updatePane(id paneID, msg tea.Msg) tea.Cmd {
	for _, p := range r.panes {
		if p.id() == id {
			return p.Update(msg)
		}
	}
	return nil
}

func (r *Repo) updateModels(msg tea.Msg) tea.Cmd {
	cmds := make([]tea.Cmd, 0)
	for _, b := range r.panes {
		cmds = append(cmds, b.Update(msg))
	}
	return tea.Batch(cmds...)
}

func copyCmd(text, msg string) tea.Cmd {
	return func() tea.Msg {
		return CopyMsg{
			Text:    text,
			Message: msg,
		}
	}
}

func goBackCmd() tea.Msg {
	return GoBackMsg{}
}

func switchTabCmd(id paneID) tea.Cmd {
	return func() tea.Msg {
		return SwitchTabMsg(id)
	}
}
