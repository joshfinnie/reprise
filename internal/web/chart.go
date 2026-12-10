package web

import (
	"fmt"
	"sort"
	"time"
)

type Range struct {
	Key    string
	Label  string
	Phrase string
}

var ranges = []Range{
	{"7d", "Week", "in the last 7 days"},
	{"30d", "Month", "in the last 30 days"},
	{"1y", "Year", "in the last year"},
	{"all", "All time", "in total"},
}

func rangeFor(key string) Range {
	for _, r := range ranges {
		if r.Key == key {
			return r
		}
	}
	return ranges[1]
}

type unit int

const (
	day unit = iota
	week
	month
)

func (u unit) String() string {
	return [...]string{"day", "week", "month"}[u]
}

func (u unit) floor(t time.Time) time.Time {
	t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
	switch u {
	case week:
		return t.AddDate(0, 0, -(int(t.Weekday())+6)%7)
	case month:
		return t.AddDate(0, 0, 1-t.Day())
	}
	return t
}

func (u unit) next(t time.Time) time.Time {
	switch u {
	case week:
		return t.AddDate(0, 0, 7)
	case month:
		return t.AddDate(0, 1, 0)
	}
	return t.AddDate(0, 0, 1)
}

type Bar struct {
	Height  float64
	Count   int
	Label   string
	Tick    string
	Minor   bool
	Current bool
}

type Chart struct {
	Bars    []Bar
	Unit    string
	Current string
	Summary string
	From    string
	To      string
}

const (
	minDays    = 7
	maxTicks   = 12
	dailySpan  = 62 * 24 * time.Hour
	weeklySpan = 2 * 365 * 24 * time.Hour
)

// rangeStart is where a range's totals and top lists begin. The zero time
// means everything.
func rangeStart(key string, now time.Time, loc *time.Location) time.Time {
	today := day.floor(now.In(loc))
	switch key {
	case "7d":
		return today.AddDate(0, 0, -6)
	case "30d":
		return today.AddDate(0, 0, -29)
	case "1y":
		return week.floor(today.AddDate(0, 0, -364))
	}
	return time.Time{}
}

// chartWindow picks the bars for a range. The chart starts at the first
// stored play rather than showing empty time before tracking began, but
// always covers at least a week. The bucket size follows the span shown, so
// a short history gets daily bars even under Year or All time.
func chartWindow(key string, now, first time.Time, loc *time.Location) (time.Time, unit) {
	now = now.In(loc)
	today := day.floor(now)
	start := rangeStart(key, now, loc)
	if !first.IsZero() && first.In(loc).After(start) {
		start = first.In(loc)
	}
	start = day.floor(start)
	if earliest := today.AddDate(0, 0, 1-minDays); start.After(earliest) {
		start = earliest
	}
	u := day
	switch span := now.Sub(start); {
	case key == "7d" || key == "30d" || span <= dailySpan:
	case span <= weeklySpan:
		u = week
	default:
		u = month
	}
	return u.floor(start), u
}

func buildChart(key string, plays []time.Time, now, first time.Time, loc *time.Location) Chart {
	now = now.In(loc)
	start, u := chartWindow(key, now, first, loc)
	var edges []time.Time
	for t := start; !t.After(now); t = u.next(t) {
		edges = append(edges, t)
	}
	counts := make([]int, len(edges))
	for _, p := range plays {
		i := sort.Search(len(edges), func(i int) bool { return edges[i].After(p) }) - 1
		if i >= 0 {
			counts[i]++
		}
	}
	peak := 0
	for _, n := range counts {
		peak = max(peak, n)
	}

	c := Chart{Unit: u.String(), Current: currentLabel(u)}
	busiest := -1
	for i, n := range counts {
		h := 0.0
		if peak > 0 {
			h = float64(n) / float64(peak) * 100
		}
		current := i == len(edges)-1
		name := bucketLabel(u, edges[i], now)
		if current {
			name = c.Current
		}
		c.Bars = append(c.Bars, Bar{Height: h, Count: n, Label: name + ": " + plural(n, "play"), Current: current})
		if n > 0 && (busiest < 0 || n > counts[busiest]) {
			busiest = i
		}
	}
	if busiest >= 0 {
		c.Summary = fmt.Sprintf("Busiest %s: %s (%s)", u, bucketLabel(u, edges[busiest], now), plural(counts[busiest], "play"))
		if busiest == len(edges)-1 {
			c.Summary = fmt.Sprintf("Busiest %s: %s (%s)", u, lowerFirst(c.Current), plural(counts[busiest], "play"))
		}
	}
	c.From = edges[0].Format("Jan 2, 2006")
	c.To = now.Format("Jan 2, 2006")
	placeTicks(c.Bars, edges, u, now)
	return c
}

func currentLabel(u unit) string {
	return map[unit]string{day: "Today so far", week: "This week so far", month: "This month so far"}[u]
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return string(s[0]+'a'-'A') + s[1:]
}

func bucketLabel(u unit, t, now time.Time) string {
	switch u {
	case week:
		end := t.AddDate(0, 0, 6)
		label := t.Format("Jan 2") + " to "
		if end.Month() == t.Month() {
			label += end.Format("2")
		} else {
			label += end.Format("Jan 2")
		}
		if end.Year() != now.Year() {
			label += end.Format(", 2006")
		}
		return label
	case month:
		return t.Format("January 2006")
	}
	if t.Year() != now.Year() {
		return t.Format("Mon, Jan 2, 2006")
	}
	return t.Format("Mon, Jan 2")
}

// placeTicks labels bars that start a calendar period: every day when a
// handful are shown, otherwise each Monday, month, or year. Labels are thinned
// to at most maxTicks, and every other one is marked minor so narrow screens
// can hide it.
func placeTicks(bars []Bar, edges []time.Time, u unit, now time.Time) {
	type tick struct {
		i     int
		label string
	}
	var ticks []tick
	spansYears := edges[0].Year() != now.Year()
	for i, t := range edges {
		var label string
		switch {
		case u == day && i == len(edges)-1 && len(edges) <= 14:
			label = "Today"
		case u == day && len(edges) <= 7:
			label = t.Format("Mon")
		case u == day && len(edges) <= 14:
			label = t.Format("Jan 2")
		case u == day:
			if t.Weekday() == time.Monday {
				label = t.Format("Jan 2")
			}
		case u == week:
			if t.AddDate(0, 0, 6).Month() != t.Month() || t.Day() == 1 {
				m := t.AddDate(0, 0, 6)
				if t.Day() == 1 {
					m = t
				}
				label = m.Format("Jan")
				if spansYears && m.Month() == time.January {
					label = m.Format("2006")
				}
			}
		case u == month:
			if t.Month() == time.January {
				label = t.Format("2006")
			}
		}
		if label != "" {
			ticks = append(ticks, tick{i, label})
		}
	}
	stride := (len(ticks) + maxTicks - 1) / maxTicks
	kept := 0
	for j, t := range ticks {
		if stride > 1 && j%stride != 0 {
			continue
		}
		bars[t.i].Tick = t.label
		bars[t.i].Minor = len(ticks) > 7 && kept%2 == 1
		kept++
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%s %ss", formatInt(n), word)
}

func formatInt(n int) string {
	s := fmt.Sprint(n)
	if n < 0 {
		return "-" + formatInt(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
