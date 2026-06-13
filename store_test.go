package main

import (
	"path/filepath"
	"testing"
	"time"
)

// feed cumulative-usage snapshots and confirm per-period spend is the diff.
func TestBucketing(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(filepath.Join(dir, "h.jsonl"))
	if err != nil {
		t.Fatal(err)
	}

	day := 24 * time.Hour
	base := truncDay(time.Now()).Add(-3 * day).Add(12 * time.Hour)
	// cumulative usage climbs by 1, 2, 3 over three consecutive days
	usages := []float64{10, 11, 13, 16}
	for i, u := range usages {
		s.Append(Stats{Fetched: base.Add(time.Duration(i) * day), TotalUsage: u, HasCredits: true})
	}

	daily := s.Daily(14)
	// last three buckets should carry spend 1, 2, 3
	got := map[string]float64{}
	for _, b := range daily {
		got[b.Start.Format("2006-01-02")] = b.Spend
	}
	wantDays := []struct {
		off   int
		spend float64
	}{{-2, 1}, {-1, 2}, {0, 3}}
	for _, w := range wantDays {
		key := truncDay(time.Now()).AddDate(0, 0, w.off).Format("2006-01-02")
		if got[key] != w.spend {
			t.Errorf("day %s: got %.2f spend, want %.2f", key, got[key], w.spend)
		}
	}

	// total weekly spend should equal total daily spend (= 6)
	var weekTotal float64
	for _, b := range s.Weekly(8) {
		weekTotal += b.Spend
	}
	if weekTotal != 6 {
		t.Errorf("weekly total = %.2f, want 6", weekTotal)
	}
}

// a cumulative-usage reset must not produce negative spend.
func TestNoNegativeSpend(t *testing.T) {
	dir := t.TempDir()
	s, _ := OpenStore(filepath.Join(dir, "h.jsonl"))
	now := time.Now()
	s.Append(Stats{Fetched: now.Add(-2 * time.Hour), TotalUsage: 50})
	s.Append(Stats{Fetched: now.Add(-1 * time.Hour), TotalUsage: 5}) // reset
	for _, b := range s.Daily(14) {
		if b.Spend < 0 {
			t.Fatalf("negative spend %.2f", b.Spend)
		}
	}
}
