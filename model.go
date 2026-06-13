package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/NimbleMarkets/ntcharts/barchart"
	tslc "github.com/NimbleMarkets/ntcharts/linechart/timeserieslinechart"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// --- styling ------------------------------------------------------------

var (
	colAccent = lipgloss.Color("63")  // purple
	colGood   = lipgloss.Color("42")  // green
	colWarn   = lipgloss.Color("214") // amber
	colBad    = lipgloss.Color("203") // red
	colDim    = lipgloss.Color("244")

	panelStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colAccent).
			Padding(0, 1)

	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
	dimStyle   = lipgloss.NewStyle().Foreground(colDim)
	bigStyle   = lipgloss.NewStyle().Bold(true)
)

// --- messages -----------------------------------------------------------

type statsMsg struct {
	stats Stats
	err   error
}

type tickMsg time.Time

// --- model --------------------------------------------------------------

type model struct {
	client   *Client
	store    *Store
	interval time.Duration

	width, height int
	last          Stats
	haveData      bool
	err           error
	lastPoll      time.Time
}

func newModel(c *Client, st *Store, interval time.Duration) model {
	return model{client: c, store: st, interval: interval}
}

func (m model) Init() tea.Cmd {
	// Fetch immediately, then settle into the polling cadence.
	return tea.Batch(m.fetch(), tick(0))
}

func (m model) fetch() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		s, err := m.client.Fetch(ctx)
		return statsMsg{stats: s, err: err}
	}
}

func tick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			return m, tea.Quit
		case "r":
			return m, m.fetch() // manual refresh; optional convenience
		}
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tickMsg:
		return m, tea.Batch(m.fetch(), tick(m.interval))
	case statsMsg:
		m.lastPoll = time.Now()
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		m.err = nil
		m.last = msg.stats
		m.haveData = true
		_ = m.store.Append(msg.stats) // best-effort persistence
	}
	return m, nil
}

// --- view ---------------------------------------------------------------

func (m model) View() string {
	if m.width == 0 {
		return "starting…"
	}
	if !m.haveData && m.err == nil {
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center,
			dimStyle.Render("contacting OpenRouter…"))
	}

	header := m.renderHeader()
	footer := m.renderFooter()

	// Remaining vertical space goes to charts. Account for borders/padding.
	used := lipgloss.Height(header) + lipgloss.Height(footer)
	chartArea := m.height - used
	if chartArea < 6 {
		chartArea = 6
	}
	lineH := chartArea/2 - 2
	barH := chartArea - lineH - 4
	if lineH < 3 {
		lineH = 3
	}
	if barH < 3 {
		barH = 3
	}

	line := m.renderLineChart(m.width-4, lineH)
	bars := m.renderBars(barH)

	return strings.Join([]string{header, line, bars, footer}, "\n")
}

func (m model) renderHeader() string {
	s := m.last
	w := m.width - 4

	var balance string
	if s.HasCredits {
		col := colGood
		switch {
		case s.Remaining() <= 1:
			col = colBad
		case s.Remaining() <= 5:
			col = colWarn
		}
		balance = bigStyle.Foreground(col).Render(fmt.Sprintf("$%.2f left", s.Remaining()))
	} else {
		balance = dimStyle.Render("balance n/a (needs provisioning key)")
	}

	line1 := fmt.Sprintf("%s   %s",
		balance,
		dimStyle.Render(fmt.Sprintf("used $%.2f / $%.2f purchased", s.TotalUsage, s.TotalCredits)),
	)

	// Budget gauge: usage against purchased credits (or key limit if no credits).
	var frac float64
	var gaugeLabel string
	switch {
	case s.HasCredits && s.TotalCredits > 0:
		frac = s.TotalUsage / s.TotalCredits
		gaugeLabel = fmt.Sprintf("%.1f%% of credits used", frac*100)
	case s.KeyLimit != nil && *s.KeyLimit > 0:
		frac = s.KeyUsage / *s.KeyLimit
		gaugeLabel = fmt.Sprintf("%.1f%% of key limit used", frac*100)
	default:
		gaugeLabel = "no budget/limit set"
	}
	gauge := renderGauge(w-len(gaugeLabel)-3, frac) + " " + dimStyle.Render(gaugeLabel)

	// Key info line.
	keyBits := []string{}
	if s.Label != "" {
		tier := "paid"
		if s.IsFreeTier {
			tier = "free"
		}
		keyBits = append(keyBits, fmt.Sprintf("key: %s (%s)", s.Label, tier))
	}
	if s.KeyLimit != nil {
		keyBits = append(keyBits, fmt.Sprintf("key limit $%.2f", *s.KeyLimit))
	}
	if s.RateLimitReq > 0 {
		keyBits = append(keyBits, fmt.Sprintf("rate %d/%s", s.RateLimitReq, s.RateLimitEvery))
	}
	line3 := dimStyle.Render(strings.Join(keyBits, "   "))

	body := line1 + "\n" + gauge
	if line3 != "" {
		body += "\n" + line3
	}
	return panelStyle.Width(w).Render(titleStyle.Render("ortop — OpenRouter monitor") + "\n" + body)
}

// renderGauge draws a [████░░░░] style bar for a 0..1 fraction.
func renderGauge(width int, frac float64) string {
	if width < 4 {
		width = 4
	}
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	fill := int(frac * float64(width))
	col := colGood
	switch {
	case frac >= 0.9:
		col = colBad
	case frac >= 0.7:
		col = colWarn
	}
	bar := lipgloss.NewStyle().Foreground(col).Render(strings.Repeat("█", fill)) +
		dimStyle.Render(strings.Repeat("░", width-fill))
	return "[" + bar + "]"
}

func (m model) renderLineChart(w, h int) string {
	rows := m.store.Rows()
	title := "Balance over time"
	useRemaining := m.last.HasCredits

	ch := tslc.New(w-2, h)
	ch.SetStyle(lipgloss.NewStyle().Foreground(colAccent))
	ch.AxisStyle = lipgloss.NewStyle().Foreground(colDim)
	ch.LabelStyle = lipgloss.NewStyle().Foreground(colDim)
	ch.YLabelFormatter = func(_ int, v float64) string { return fmt.Sprintf("$%.0f", v) }

	if len(rows) < 2 {
		inner := dimStyle.Render("collecting data… charts fill in as snapshots accumulate")
		return panelStyle.Width(w).Render(titleStyle.Render(title) + "\n" +
			lipgloss.Place(w-2, h-1, lipgloss.Center, lipgloss.Center, inner))
	}
	if !useRemaining {
		title = "Cumulative usage over time"
	}
	for _, r := range rows {
		v := r.TotalUsage
		if useRemaining {
			v = r.Remaining()
		}
		ch.Push(tslc.TimePoint{Time: r.Fetched, Value: v})
	}
	ch.DrawBraille()
	return panelStyle.Width(w).Render(titleStyle.Render(title) + "\n" + ch.View())
}

func (m model) renderBars(h int) string {
	colW := (m.width - 4) / 3
	daily := buildBarChart("Daily (14d)", m.store.Daily(14), colW, h, colAccent)
	weekly := buildBarChart("Weekly (8w)", m.store.Weekly(8), colW, h, colGood)
	monthly := buildBarChart("Monthly (6m)", m.store.Monthly(6), colW, h, colWarn)
	return lipgloss.JoinHorizontal(lipgloss.Top, daily, weekly, monthly)
}

func buildBarChart(title string, buckets []Bucket, w, h int, col lipgloss.Color) string {
	inner := panelStyle.Width(w - 2)
	if len(buckets) == 0 {
		return inner.Height(h).Render(titleStyle.Render(title) + "\n" +
			dimStyle.Render("no data yet"))
	}

	bc := barchart.New(w-4, h-2)
	style := lipgloss.NewStyle().Foreground(col)
	var total float64
	for _, b := range buckets {
		total += b.Spend
		bc.Push(barchart.BarData{
			Label: shortLabel(title, b.Start),
			Values: []barchart.BarValue{{
				Name:  "spend",
				Value: b.Spend,
				Style: style,
			}},
		})
	}
	bc.Draw()
	subtitle := dimStyle.Render(fmt.Sprintf("Σ $%.2f", total))
	return inner.Render(titleStyle.Render(title) + "  " + subtitle + "\n" + bc.View())
}

// shortLabel picks a compact axis label appropriate to the bucket granularity.
func shortLabel(title string, t time.Time) string {
	switch {
	case strings.HasPrefix(title, "Daily"):
		return t.Format("1/2")
	case strings.HasPrefix(title, "Weekly"):
		return t.Format("1/2")
	default:
		return t.Format("Jan")
	}
}

func (m model) renderFooter() string {
	bits := []string{
		dimStyle.Render("q quit"),
		dimStyle.Render("r refresh"),
		dimStyle.Render(fmt.Sprintf("every %s", m.interval)),
	}
	if !m.lastPoll.IsZero() {
		bits = append(bits, dimStyle.Render("updated "+m.lastPoll.Format("15:04:05")))
	}
	if m.err != nil {
		msg := m.err.Error()
		if max := m.width - 60; max > 10 && len(msg) > max {
			msg = msg[:max] + "…"
		}
		bits = append(bits, lipgloss.NewStyle().Foreground(colBad).Render("error: "+msg))
	}
	return " " + strings.Join(bits, dimStyle.Render(" · "))
}
