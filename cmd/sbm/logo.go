//go:build linux

package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/erikgeiser/promptkit"
	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
)

const logoDuration = 600 * time.Millisecond

// Equal 9-column faces. Each ID describes a rigid piece of a stroke.
var logoTiles = [...]string{
	"kkklllmmm" + "    " + "oooppqqr " + "    " + "ss     tt",
	"kk       " + "    " + "oo     rr" + "    " + "ssuu vvtt",
	"ggghhhyyy" + "    " + "iiijjjhh " + "    " + "ff uuv ee",
	"       yy" + "    " + "bb     dd" + "    " + "ff  u  ee",
	"AAABBBaaa" + "    " + "bbCCCddd " + "    " + "ff     ee",
}

const landingOrder = "ABCabdfeyuhgvijopqrstkml"
const faceWidth = 35

type logoGrid [len(logoTiles)][faceWidth]byte

// Trace the outline on the cell lattice, offset to the lower right. Box
// drawing characters join at cell edges, including around the inner counters.
func (g *logoGrid) outline(x, y int) rune {
	solid := func(x, y int) bool { return y >= 0 && y < len(g) && x >= 0 && x < faceWidth && g[y][x] != 0 }
	x--
	nw, ne, sw, se := solid(x-1, y-1), solid(x, y-1), solid(x-1, y), solid(x, y)
	mask := 0
	if nw != ne {
		mask |= 1
	}
	if ne != se {
		mask |= 2
	}
	if sw != se {
		mask |= 4
	}
	if nw != sw {
		mask |= 8
	}
	return [...]rune{' ', '│', '─', '└', '│', '│', '┌', '├', '─', '┘', '─', '┴', '┐', '┤', '┬', '┼'}[mask]
}

func logoFrame(d display, elapsed time.Duration) string {
	var grid logoGrid
	done := elapsed >= logoDuration
	for i, id := range []byte(landingOrder) {
		landing := 220*time.Millisecond + time.Duration(i)*(logoDuration-220*time.Millisecond)/time.Duration(len(landingOrder)-1)
		progress := max(0.0, min(1.0, float64(elapsed-landing+220*time.Millisecond)/float64(220*time.Millisecond)))
		offset := len(grid) - int(float64(len(grid))*progress*progress)
		for y, row := range logoTiles {
			if y < offset {
				continue
			}
			for x := range len(row) {
				if row[x] == id {
					grid[y-offset][x] = id
				}
			}
		}
	}
	var out strings.Builder
	for y := 0; y <= len(grid); y++ {
		for x := 0; x < faceWidth+2; x++ {
			if y < len(grid) && x < faceWidth && grid[y][x] != 0 {
				out.WriteRune('█')
			} else if done {
				out.WriteRune(grid.outline(x, y))
			} else {
				out.WriteByte(' ')
			}
		}
		out.WriteByte('\n')
	}
	return out.String() + "\n" + d.muted("SBM "+version+i18n.T("logo.subtitle")) + "\n\n"
}

type logoTick time.Time
type inspection struct {
	plan   unitsetup.Plan
	err    error
	result string
}
type logoModel struct {
	ui        display
	work      tea.Cmd
	inspected inspection
	start     time.Time
	elapsed   time.Duration
}

func tickLogo() tea.Cmd {
	return tea.Tick(time.Second/40, func(t time.Time) tea.Msg { return logoTick(t) })
}
func (m *logoModel) Init() tea.Cmd {
	m.start = time.Now()
	return tea.Batch(tickLogo(), m.work)
}
func (m *logoModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case logoTick:
		if m.elapsed < logoDuration {
			m.elapsed = time.Time(v).Sub(m.start)
			if m.elapsed < logoDuration {
				return m, tickLogo()
			}
		}
		if m.inspected.result != "" {
			return m, tea.Quit
		}
		return m, nil
	case inspection:
		m.inspected = v
		if v.result != "" && m.elapsed < logoDuration {
			return m, nil
		}
		m.elapsed = logoDuration
		return m, tea.Quit
	case tea.KeyMsg:
		m.elapsed = logoDuration
		if v.String() == "ctrl+c" || v.String() == "esc" {
			m.inspected.err = promptkit.ErrAborted
			return m, tea.Quit
		}
		if m.inspected.result != "" {
			return m, tea.Quit
		}
	case tea.MouseMsg:
		m.elapsed = logoDuration
		if m.inspected.result != "" {
			return m, tea.Quit
		}
	}
	return m, nil
}
func (m *logoModel) View() string {
	view := logoFrame(m.ui, m.elapsed)
	return view + m.inspected.result
}
func inspectWithLogo(ctx context.Context, ui display, env unitsetup.Environment, r unitsetup.Request, bound bool) (inspection, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ui.beginInteraction()
	m := &logoModel{ui: ui, work: func() tea.Msg {
		p, err := env.Inspect(ctx, r)
		done := inspection{plan: p, err: err}
		if err != nil || !bound || !p.Installed || !p.ProfilesReady || p.Recovery || p.Undo {
			return done
		}
		groups := 0
		env.OnGroups = func(n int) { groups = n }
		if done.err = env.VerifyInstalled(ctx, p, r); done.err != nil {
			return done
		}
		label, detail := i18n.T("init.stopped"), p.Unit
		if p.Running {
			label = i18n.T("init.verified")
			detail = fmt.Sprintf(i18n.T("init.group.count"), p.Unit, groups)
		}
		done.result = ui.completed(label, detail) + "\n"
		return done
	}}
	_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithOutput(ui)).Run()
	if err != nil {
		return inspection{}, err
	}
	return m.inspected, m.inspected.err
}
