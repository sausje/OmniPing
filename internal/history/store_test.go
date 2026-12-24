package history

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRing(t *testing.T) {
	g := newRing(16)
	for i := range 40 {
		g.push(int64(i), float32(i))
	}
	if g.n != 16 || g.first() != 24 || g.last() != 39 {
		t.Fatalf("ring holds n=%d first=%d last=%d", g.n, g.first(), g.last())
	}
	if i := g.search(30); i != 6 {
		t.Fatalf("search(30) = %d, want 6", i)
	}
	g = g.resized(20)
	if g.n != 16 || g.first() != 24 {
		t.Fatalf("resize lost data: n=%d first=%d", g.n, g.first())
	}
}

func TestAppendFlushReload(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir, 100)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 10, 13, 23, 58, 0, 0, time.UTC).UnixMilli()
	// 15 minutes at 1 s, crossing midnight; every 7th sample lost.
	for i := range 900 {
		r := float32(1 + i%5)
		if i%7 == 0 {
			r = Lost
		}
		st.Append("a", start+int64(i)*1000, r)
	}
	if err := st.Flush(true); err != nil {
		t.Fatal(err)
	}

	// A fresh store with a small memory must read old data back from disk.
	st2, _ := Open(dir, 50)
	st2.Ensure("a")
	if c := st2.Count("a"); c != 900 {
		t.Fatalf("count after reload = %d, want 900", c)
	}
	res := st2.Query("a", start, start+899_000, 1000, 1000)
	if res.Mode != "raw" || len(res.T) != 900 {
		t.Fatalf("raw query: mode=%s n=%d", res.Mode, len(res.T))
	}
	lost := 0
	for _, r := range res.R {
		if r < 0 {
			lost++
		}
	}
	if lost != 129 {
		t.Fatalf("lost = %d, want 129", lost)
	}

	// One-minute buckets come from the .min files.
	res = st2.Query("a", start, start+899_000, 10, 1000)
	if res.Mode != "buckets" || res.Step != 120_000 {
		t.Fatalf("bucket query: mode=%s step=%d", res.Mode, res.Step)
	}
	total := int32(0)
	for _, n := range res.N {
		total += n
	}
	if total != 900 {
		t.Fatalf("buckets hold %d samples, want 900", total)
	}
	if res.Min[0] != 1 || res.Max[0] != 5 {
		t.Fatalf("first bucket min/max = %v/%v", res.Min[0], res.Max[0])
	}
}

func TestCleanup(t *testing.T) {
	dir := t.TempDir()
	st, _ := Open(dir, 100)
	old := time.Now().AddDate(0, 0, -40).UnixMilli()
	st.Append("a", old, 1)
	st.Append("a", time.Now().UnixMilli(), 1)
	st.Flush(true)
	st.Cleanup(30, 0)
	st2, _ := Open(dir, 100)
	st2.Ensure("a")
	if c := st2.Count("a"); c != 1 {
		t.Fatalf("after cleanup count = %d, want 1", c)
	}
}

func TestTornRecordIsDropped(t *testing.T) {
	dir := t.TempDir()
	st, _ := Open(dir, 100)
	start := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC).UnixMilli()
	st.Append("a", start, 1.5)
	if err := st.Flush(false); err != nil {
		t.Fatal(err)
	}
	// A power cut in the middle of the next write leaves 3 stray bytes.
	name := filepath.Join(dir, "a", "20261013.raw")
	f, err := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte{1, 2, 3})
	f.Close()

	st.Append("a", start+1000, 2.5)
	st.Append("a", start+2000, Lost)
	if err := st.Flush(false); err != nil {
		t.Fatal(err)
	}
	got, err := readRaw(name, 0, start+10_000)
	if err != nil {
		t.Fatal(err)
	}
	want := []Sample{{start, 1.5}, {start + 1000, 2.5}, {start + 2000, Lost}}
	if len(got) != len(want) {
		t.Fatalf("read %d samples, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("sample %d = %v, want %v", i, got[i], want[i])
		}
	}
}

// total counts the samples a query found, raw or in buckets.
func total(res Result) int {
	n := len(res.T)
	for _, x := range res.N {
		n += int(x)
	}
	return n
}

// Once memory is full its oldest samples go; from then on they have to come
// from disk again, also without a restart in between.
func TestHistoryOlderThanMemory(t *testing.T) {
	st, _ := Open(t.TempDir(), 100)
	start := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC).UnixMilli()
	for i := range 1000 {
		st.Append("a", start+int64(i)*1000, 1)
	}
	if err := st.Flush(true); err != nil {
		t.Fatal(err)
	}
	if n := total(st.Query("a", start, start+999_000, 5000, 1000)); n != 1000 {
		t.Errorf("query found %d samples, want 1000", n)
	}
	n := 0
	st.Scan("a", start, start+999_000, func(c Chunk) bool { n += len(c.Raw); return true })
	if n != 1000 {
		t.Errorf("scan found %d samples, want 1000", n)
	}
}

// Raw samples are deleted after RawDays; the one-minute summaries are then
// all there is, whatever the time span asked for.
func TestQueryOnlySummariesLeft(t *testing.T) {
	dir := t.TempDir()
	st, _ := Open(dir, 100)
	start := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC).UnixMilli()
	for i := range 3600 {
		st.Append("a", start+int64(i)*1000, 1)
	}
	later := start + 5*dayMs
	st.Append("a", later, 1)
	if err := st.Flush(true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "a", "20261013.raw")); err != nil {
		t.Fatal(err)
	}
	check := func(st *Store, when string) {
		t.Helper()
		for _, maxPoints := range []int{100, 900, 100_000} {
			res := st.Query("a", start, start+3_599_000, maxPoints, 1000)
			if res.Mode != "buckets" || res.Step < minMs || total(res) != 3600 {
				t.Errorf("%s, max %d: mode=%s step=%d with %d samples, want 3600 in buckets of a minute or more", when, maxPoints, res.Mode, res.Step, total(res))
			}
		}
	}
	check(st, "running")
	// After a restart everything left in .raw fits in memory.
	st2, _ := Open(dir, 100)
	st2.Ensure("a")
	check(st2, "restarted")
}

// The other way around: summaries kept shorter than the samples.
func TestQueryOnlyRawLeft(t *testing.T) {
	dir := t.TempDir()
	st, _ := Open(dir, 100)
	start := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC).UnixMilli()
	for i := range 3600 {
		st.Append("a", start+int64(i)*1000, 1)
	}
	st.Flush(true)
	if err := os.Remove(filepath.Join(dir, "a", "20261013.min")); err != nil {
		t.Fatal(err)
	}
	if n := total(st.Query("a", start, start+3_599_000, 10, 1000)); n != 3600 {
		t.Errorf("found %d samples, want 3600", n)
	}
}

// A last result that comes in after a target was deleted must not bring its
// folder back.
func TestAppendAfterRemove(t *testing.T) {
	dir := t.TempDir()
	st, _ := Open(dir, 100)
	st.Append("a", 1_000_000, 1)
	st.Flush(true)
	if err := st.Remove("a"); err != nil {
		t.Fatal(err)
	}
	st.Append("a", 1_001_000, 1)
	st.Flush(true)
	if _, err := os.Stat(filepath.Join(dir, "a")); err == nil {
		t.Error("the folder of a removed target came back")
	}
	st.Ensure("a") // added again, as after restoring a backup
	st.Append("a", 1_002_000, 1)
	if n := st.Count("a"); n != 1 {
		t.Errorf("count = %d after adding it again, want 1", n)
	}
}

// When one of the day files can't be written, trying again must not store
// the other day twice.
func TestFlushRetryKeepsSamplesOnce(t *testing.T) {
	dir := t.TempDir()
	st, _ := Open(dir, 100)
	midnight := time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC).UnixMilli()
	for i := range 20 {
		st.Append("a", midnight-10_000+int64(i)*1000, 1)
	}
	block := filepath.Join(dir, "a", "20261014.raw")
	if err := os.MkdirAll(block, 0o755); err != nil { // a folder in its place
		t.Fatal(err)
	}
	if err := st.Flush(false); err == nil {
		t.Fatal("no error for a file that can't be written")
	}
	os.Remove(block)
	if err := st.Flush(true); err != nil {
		t.Fatal(err)
	}
	st2, _ := Open(dir, 100)
	st2.Ensure("a")
	if n := st2.Count("a"); n != 20 {
		t.Errorf("%d samples on disk, want 20", n)
	}
}
