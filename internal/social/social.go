// Package social builds a short, shareable summary of someone's top artists.
package social

import (
	"fmt"
	"strings"
	"time"

	"github.com/joshfinnie/reprise/internal/store"
)

// Period is a rolling window ending now, named like Last.fm's chart periods.
type Period struct {
	Key    string
	Window time.Duration
	Phrase string
}

const day = 24 * time.Hour

var Periods = []Period{
	{"7day", 7 * day, "in the past week"},
	{"1month", 30 * day, "in the past month"},
	{"3month", 90 * day, "in the past 3 months"},
	{"6month", 180 * day, "in the past 6 months"},
	{"12month", 365 * day, "in the past year"},
	{"overall", 0, "of all time"},
}

func PeriodFor(key string) (Period, error) {
	keys := make([]string, len(Periods))
	for i, p := range Periods {
		if p.Key == key {
			return p, nil
		}
		keys[i] = p.Key
	}
	return Period{}, fmt.Errorf("unknown period %q; use one of %s", key, strings.Join(keys, ", "))
}

// Since returns the start of the window, or the zero time for all time.
func (p Period) Since(now time.Time) time.Time {
	if p.Window == 0 {
		return time.Time{}
	}
	return now.Add(-p.Window)
}

// Post formats artists as a single line, for example:
//
//	♫ My Top 3 played artists in the past week: A (9), B (5), & C (2). Via #Reprise ♫
func Post(artists []store.Ranked, p Period) string {
	var b strings.Builder
	fmt.Fprintf(&b, "♫ My Top %d played artists %s:", len(artists), p.Phrase)
	for i, a := range artists {
		if i > 0 {
			b.WriteString(",")
			if i == len(artists)-1 {
				b.WriteString(" &")
			}
		}
		fmt.Fprintf(&b, " %s (%d)", a.Name, a.Plays)
	}
	b.WriteString(". Via #Reprise ♫")
	return b.String()
}
