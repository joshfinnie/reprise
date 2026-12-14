package social

import (
	"testing"
	"time"

	"github.com/joshfinnie/reprise/internal/store"
)

func artists(names ...string) []store.Ranked {
	out := make([]store.Ranked, len(names))
	for i, n := range names {
		out[i] = store.Ranked{Name: n, Plays: 10 * (len(names) - i)}
	}
	return out
}

func TestPost(t *testing.T) {
	week, _ := PeriodFor("7day")
	all, _ := PeriodFor("overall")
	tests := []struct {
		name    string
		artists []store.Ranked
		period  Period
		want    string
	}{
		{"five", artists("A", "B", "C", "D", "E"), week,
			"♫ My Top 5 played artists in the past week: A (50), B (40), C (30), D (20), & E (10). Via #Reprise ♫"},
		{"two", artists("A", "B"), week,
			"♫ My Top 2 played artists in the past week: A (20), & B (10). Via #Reprise ♫"},
		{"one", artists("A"), week,
			"♫ My Top 1 played artists in the past week: A (10). Via #Reprise ♫"},
		{"all time", artists("A"), all,
			"♫ My Top 1 played artists of all time: A (10). Via #Reprise ♫"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Post(tt.artists, tt.period); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestPeriodFor(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	p, err := PeriodFor("7day")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := p.Since(now), now.Add(-7*24*time.Hour); !got.Equal(want) {
		t.Errorf("Since = %v, want %v", got, want)
	}
	p, _ = PeriodFor("overall")
	if !p.Since(now).IsZero() {
		t.Errorf("overall Since = %v, want zero", p.Since(now))
	}
	if _, err := PeriodFor("week"); err == nil {
		t.Error("PeriodFor(week) succeeded, want error")
	}
}
