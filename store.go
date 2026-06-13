package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Store is an append-only history of snapshots persisted as JSONL on disk.
// OpenRouter exposes no spend-history endpoint, so we record cumulative usage
// over time ourselves and derive per-period spend by diffing consecutive rows.
type Store struct {
	path string
	rows []Stats
}

// DefaultDataPath returns ~/.local/share/ortop/history.jsonl (honoring
// XDG_DATA_HOME), falling back to ./ortop-history.jsonl if no home is known.
func DefaultDataPath() string {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".local", "share")
		}
	}
	if dir == "" {
		return "ortop-history.jsonl"
	}
	return filepath.Join(dir, "ortop", "history.jsonl")
}

func OpenStore(path string) (*Store, error) {
	s := &Store{path: path}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil // fresh start, no history yet
		}
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var st Stats
		if err := json.Unmarshal(line, &st); err == nil {
			s.rows = append(s.rows, st)
		}
	}
	return s, sc.Err()
}

// Append records a new snapshot both in memory and on disk.
func (s *Store) Append(st Stats) error {
	s.rows = append(s.rows, st)
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return nil
}

func (s *Store) Rows() []Stats { return s.rows }

// Bucket is one period of derived spend (a day, week, or month).
type Bucket struct {
	Start time.Time
	Spend float64
}

// deltas returns the per-snapshot increase in cumulative usage, clamped at 0
// so an occasional reset or reordering can't produce negative spend.
func (s *Store) deltas() []struct {
	t time.Time
	d float64
} {
	out := make([]struct {
		t time.Time
		d float64
	}, 0, len(s.rows))
	for i := 1; i < len(s.rows); i++ {
		d := s.rows[i].TotalUsage - s.rows[i-1].TotalUsage
		if d < 0 {
			d = 0
		}
		out = append(out, struct {
			t time.Time
			d float64
		}{s.rows[i].Fetched, d})
	}
	return out
}

// bucketBy aggregates spend into period buckets keyed by the given truncation
// function, returning the most recent `limit` buckets in chronological order.
// Periods with no recorded data are filled in as zero so charts don't lie by
// omission.
func (s *Store) bucketBy(key func(time.Time) time.Time, next func(time.Time) time.Time, limit int) []Bucket {
	sums := map[time.Time]float64{}
	for _, d := range s.deltas() {
		sums[key(d.t)] += d.d
	}
	if len(sums) == 0 {
		return nil
	}
	// Determine the actual span of recorded data. We never pad before the first
	// snapshot or project past the last — the chart only shows real periods.
	var earliest, latest time.Time
	first := true
	for k := range sums {
		if first {
			earliest, latest, first = k, k, false
			continue
		}
		if k.Before(earliest) {
			earliest = k
		}
		if k.After(latest) {
			latest = k
		}
	}
	// Contiguous period starts across [earliest, latest], keeping the most recent
	// `limit`. Interior gaps (periods the app wasn't running) stay as zero so the
	// time axis is evenly spaced.
	var starts []time.Time
	for t := earliest; !t.After(latest); t = next(t) {
		starts = append(starts, t)
	}
	if len(starts) > limit {
		starts = starts[len(starts)-limit:]
	}
	out := make([]Bucket, 0, len(starts))
	for _, st := range starts {
		out = append(out, Bucket{Start: st, Spend: sums[st]})
	}
	return out
}

func truncDay(t time.Time) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func truncWeek(t time.Time) time.Time {
	d := truncDay(t)
	// ISO-ish week starting Monday.
	wd := (int(d.Weekday()) + 6) % 7
	return d.AddDate(0, 0, -wd)
}

func truncMonth(t time.Time) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
}

func (s *Store) Daily(limit int) []Bucket {
	return s.bucketBy(truncDay, func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }, limit)
}

func (s *Store) Weekly(limit int) []Bucket {
	return s.bucketBy(truncWeek, func(t time.Time) time.Time { return t.AddDate(0, 0, 7) }, limit)
}

func (s *Store) Monthly(limit int) []Bucket {
	return s.bucketBy(truncMonth, func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }, limit)
}
