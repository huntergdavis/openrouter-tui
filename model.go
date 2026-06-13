package main

import (
	"context"
	"fmt"
	"strconv"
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
	// Below this the panels can't render legibly; ask for a resize rather than
	// drawing a broken or clipped dashboard.
	if m.width < 24 || m.height < 9 {
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center,
			dimStyle.Render(fmt.Sprintf("terminal too small\n%d×%d — need ≥24×9", m.width, m.height)))
	}
	if !m.haveData && m.err == nil {
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center,
			dimStyle.Render("contacting OpenRouter…"))
	}

	header := m.renderHeader()
	footer := m.renderFooter()

	// Charts stack vertically (bottom-style). Daily gets a full-width row so its
	// 14 labelled bars stay legible; weekly+monthly share a row below the
	// scrolling line. Sections are dropped from the layout as height shrinks so
	// what remains is always readable rather than clipped.
	avail := m.height - lipgloss.Height(header) - lipgloss.Height(footer)

	const (
		secLine = iota // balance-over-time scroller
		secDaily
		secWeekMonth
	)
	// Inclusion order favors the day/week/month breakdown the user asked for;
	// the scrolling line is the first thing dropped when vertical space is tight.
	var present []int
	switch {
	case avail >= 15:
		present = []int{secLine, secDaily, secWeekMonth}
	case avail >= 9:
		present = []int{secDaily, secWeekMonth}
	case avail >= 5:
		present = []int{secDaily}
	}

	parts := []string{header}
	if len(present) > 0 {
		n := len(present)
		base, extra := avail/n, avail%n
		var mids []string
		for i, kind := range present {
			h := base
			if i < extra {
				h++ // hand the rounding remainder to the topmost sections
			}
			switch kind {
			case secLine:
				mids = append(mids, m.renderLineChart(m.width, h))
			case secDaily:
				mids = append(mids, buildBarChart("Daily (14d)", m.store.Daily(14), m.width, h, colAccent, dailyLabel))
			case secWeekMonth:
				mids = append(mids, m.renderWeekMonth(h))
			}
		}
		parts = append(parts, fitHeight(strings.Join(mids, "\n"), avail))
	} else {
		// No room for charts; pad so the footer stays pinned to the bottom.
		parts = append(parts, fitHeight("", avail))
	}
	parts = append(parts, footer)
	return strings.Join(parts, "\n")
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
	// On a narrow header, drop the wordy label so the bar still fits on one line.
	if w-len(gaugeLabel)-4 < 8 && frac > 0 {
		gaugeLabel = fmt.Sprintf("%.0f%%", frac*100)
	}
	gauge := renderGauge(w-len(gaugeLabel)-4, frac) + " " + dimStyle.Render(gaugeLabel)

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
	return panelStyle.Width(m.width - 2).Render(titleStyle.Render("ortop — OpenRouter monitor") + "\n" + body)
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

// renderLineChart draws the scrolling balance-over-time panel. w and h are the
// total cell budget for the panel (border + title included).
func (m model) renderLineChart(w, h int) string {
	rows := m.store.Rows()
	title := "Balance over time"
	useRemaining := m.last.HasCredits

	cw, chH := w-4, h-3 // content area inside border (2) + padding (2) / title (1)
	if cw < 1 {
		cw = 1
	}
	if chH < 1 {
		chH = 1
	}
	ch := tslc.New(cw, chH)
	ch.SetStyle(lipgloss.NewStyle().Foreground(colAccent))
	ch.AxisStyle = lipgloss.NewStyle().Foreground(colDim)
	ch.LabelStyle = lipgloss.NewStyle().Foreground(colDim)
	ch.YLabelFormatter = func(_ int, v float64) string { return fmt.Sprintf("$%.0f", v) }

	if len(rows) < 2 {
		inner := dimStyle.Render("collecting data… charts fill in as snapshots accumulate")
		return panelStyle.Width(w - 2).Render(titleStyle.Render(title) + "\n" +
			lipgloss.Place(cw, chH, lipgloss.Center, lipgloss.Center, inner))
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
	return panelStyle.Width(w - 2).Render(titleStyle.Render(title) + "\n" + ch.View())
}

// renderWeekMonth places the weekly and monthly charts side by side, together
// filling the full width. On a very narrow terminal it drops to weekly only.
func (m model) renderWeekMonth(h int) string {
	if m.width < 40 {
		return buildBarChart("Weekly (8w)", m.store.Weekly(8), m.width, h, colGood, weeklyLabel)
	}
	colW := m.width / 2
	wk := buildBarChart("Weekly (8w)", m.store.Weekly(8), colW, h, colGood, weeklyLabel)
	mo := buildBarChart("Monthly (6m)", m.store.Monthly(6), m.width-colW, h, colWarn, monthlyLabel)
	return lipgloss.JoinHorizontal(lipgloss.Top, wk, mo)
}

// fitHeight forces a block to exactly n rows, padding with blank lines or
// truncating, so the footer always lands on the bottom row.
func fitHeight(s string, n int) string {
	if n < 0 {
		n = 0
	}
	var lines []string
	if s != "" {
		lines = strings.Split(s, "\n")
	}
	for len(lines) < n {
		lines = append(lines, "")
	}
	return strings.Join(lines[:n], "\n")
}

func buildBarChart(title string, buckets []Bucket, w, h int, col lipgloss.Color, label func(int, []Bucket) string) string {
	inner := panelStyle.Width(w - 2)
	if len(buckets) == 0 {
		return inner.Height(h).Render(titleStyle.Render(title) + "\n" +
			dimStyle.Render("no data yet"))
	}

	cw, ch := w-4, h-3 // leave room for border (2) + title (1)
	if cw < 1 {
		cw = 1
	}
	if ch < 1 {
		ch = 1
	}
	bc := barchart.New(cw, ch)
	style := lipgloss.NewStyle().Foreground(col)
	var total float64
	for i, b := range buckets {
		total += b.Spend
		bc.Push(barchart.BarData{
			Label: label(i, buckets),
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

// weekdayAbbrev returns a short, unambiguous weekday tag (Sunday and Thursday
// get two letters so they don't collide with Saturday and Tuesday).
func weekdayAbbrev(t time.Time) string {
	switch t.Weekday() {
	case time.Monday:
		return "M"
	case time.Tuesday:
		return "T"
	case time.Wednesday:
		return "W"
	case time.Thursday:
		return "TH"
	case time.Friday:
		return "F"
	case time.Saturday:
		return "S"
	default:
		return "SU"
	}
}

// dailyLabel renders e.g. "M1", "T1", … "S2", "SU2": the weekday plus which
// week of the displayed window it falls in (1 = earliest week shown).
func dailyLabel(i int, bs []Bucket) string {
	base := truncWeek(bs[0].Start)
	target := truncWeek(bs[i].Start)
	wi := 1
	for w := base; w.Before(target); w = w.AddDate(0, 0, 7) {
		wi++
	}
	return weekdayAbbrev(bs[i].Start) + strconv.Itoa(wi)
}

func weeklyLabel(i int, bs []Bucket) string  { return bs[i].Start.Format("1/2") }
func monthlyLabel(i int, bs []Bucket) string { return bs[i].Start.Format("Jan") }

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
