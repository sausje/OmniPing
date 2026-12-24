package main

// The preview of an alert rule: what it would have done over the last days.
// It runs the pings of those days through the same conditions as the live
// alerts (alerts.go), including the time after a gap that doesn't count,
// expected-off times, and other rules that hold alerts back.

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/sausje/omniping/internal/history"
)

// Fire is one time a rule would have fired.
type Fire struct {
	Start  int64  `json:"start"`
	End    int64  `json:"end"`              // 0: still going on
	Target string `json:"target,omitempty"` // empty for an outage rule
	Held   bool   `json:"held,omitempty"`   // held back by an outage rule
}

// Preview is the answer to POST /api/rules/preview.
type Preview struct {
	From  int64  `json:"from"`
	To    int64  `json:"to"`
	Count int    `json:"count"` // alerts that would have been sent
	Held  int    `json:"held"`
	Fires []Fire `json:"fires"` // the newest 500, oldest first
	// Skipped: conditions the history can't tell about (a changed address).
	Skipped bool `json:"skipped,omitempty"`
}

const previewFires = 500

// change is a moment a rule's verdict about one target changed. gone: the
// target doesn't count from then on (expected off).
type change struct {
	t    int64
	v    verdict
	gone bool
	id   int // index of the target
}

// window counts over the last size samples. It grows as they come in, so a
// large size costs nothing without that many samples.
type window struct {
	size int
	r    []float32
	i    int // the oldest sample, once the window is full
	lost int
	sum  float64
}

func (w *window) push(r float32) {
	if len(w.r) < w.size {
		w.r = append(w.r, r)
	} else {
		if old := w.r[w.i]; old < 0 {
			w.lost--
		} else {
			w.sum -= float64(old)
		}
		w.r[w.i] = r
		w.i = (w.i + 1) % w.size
	}
	if r < 0 {
		w.lost++
	} else {
		w.sum += float64(r)
	}
}

func (w *window) reset() { w.r, w.i, w.lost, w.sum = w.r[:0], 0, 0, 0 }

// ruleRun follows the conditions of one rule for one target.
type ruleRun struct {
	conds    []Cond
	wins     []window // per condition; unused for "no reply"
	all      bool
	gap      int64
	last     int64 // newest sample
	from     int64 // samples before this don't count
	reply    int64 // last reply, or the first sample
	verdict  verdict
	off      bool
	started  bool
	settling bool
}

func newRuleRun(r Rule, interval int64) *ruleRun {
	x := &ruleRun{all: r.Match == "all", gap: max(gapMin, 5*interval)}
	for _, c := range r.Conds {
		if !c.On || c.Type == "ipchange" {
			continue
		}
		x.conds, x.wins = append(x.conds, c), append(x.wins, window{size: max(c.Samples, 1)})
	}
	return x
}

// sample takes the next ping and returns the verdict after it.
func (x *ruleRun) sample(s history.Sample, off bool) verdict {
	switch {
	case off:
		x.from = s.T + 1
	case x.last > 0 && s.T-x.last > x.gap:
		x.from = s.T + settle
	}
	x.last = s.T
	if s.R >= 0 || x.reply == 0 {
		x.reply = s.T
	}
	if s.T < x.from {
		for i := range x.wins {
			x.wins[i].reset()
		}
		return unknown
	}
	seen := [3]bool{}
	for i, c := range x.conds {
		w := &x.wins[i]
		v := notMet
		if c.Type == "noreply" {
			ref := x.reply
			if ref < x.from {
				ref = x.from
				if float64(s.T-ref) < c.Value*1000 {
					v = unknown
				}
			}
			if v != unknown && float64(s.T-ref) >= c.Value*1000 {
				v = isMet
			}
		} else {
			w.push(s.R)
			switch n := w.size; {
			case len(w.r) < n:
				v = unknown
			case c.Type == "loss":
				if w.lost > 0 && float64(w.lost)*100/float64(n) >= c.Value {
					v = isMet
				}
			case n > w.lost && w.sum/float64(n-w.lost) >= c.Value:
				v = isMet
			}
		}
		seen[v] = true
	}
	switch {
	case seen[isMet] && (!x.all || !seen[notMet] && !seen[unknown]):
		return isMet
	case seen[notMet] && x.all || !seen[unknown]:
		return notMet
	}
	return unknown
}

// eachVerdict runs a rule over the history of one target and calls fn after
// every ping. It returns false when ctx ended first.
func (a *App) eachVerdict(ctx context.Context, r Rule, t *Target, from, to int64, fn func(at int64, v verdict, off bool)) bool {
	x := newRuleRun(r, int64(cmpOr(t.IntervalMs, a.cfg.settings().IntervalMs)))
	if len(x.conds) == 0 {
		return true
	}
	a.store.Scan(t.ID, from, to, func(c history.Chunk) bool {
		for _, s := range c.Raw {
			off := len(t.Off) > 0 && t.offAt(s.T)
			fn(s.T, x.sample(s, off), off)
		}
		return ctx.Err() == nil
	})
	return ctx.Err() == nil
}

// outageFires works out when an outage rule would have fired. ok is false
// when ctx ended first.
func (a *App) outageFires(ctx context.Context, r Rule, from, to int64) (fires []Fire, ok bool) {
	targets := a.watchedBy(r)
	var chs []change
	for i := range targets {
		last, gone, begun := unknown, false, false
		if !a.eachVerdict(ctx, r, &targets[i], from, to, func(at int64, v verdict, off bool) {
			if !begun || v != last || off != gone {
				begun, last, gone = true, v, off
				chs = append(chs, change{at, v, off, i})
			}
		}) {
			return nil, false
		}
	}
	slices.SortStableFunc(chs, func(x, y change) int { return cmp.Compare(x.t, y.t) })
	return togetherFires(chs, len(targets)), true
}

func (a *App) watchedBy(r Rule) []Target {
	return slices.DeleteFunc(a.cfg.targets(), func(t Target) bool { return t.Paused || !r.Scope.covers(&t) })
}

func cmpOr(x, y int) int {
	if x > 0 {
		return x
	}
	return y
}

// togetherFires works out when an outage rule fired: while every target that
// counts meets its conditions.
func togetherFires(chs []change, n int) []Fire {
	var fires []Fire
	state := make([]verdict, n)
	in := make([]bool, n) // has samples, and isn't expected to be off
	firing := false
	for _, c := range chs {
		state[c.id], in[c.id] = c.v, !c.gone
		some, all, unsure := false, true, false
		for i := range state {
			if !in[i] {
				continue
			}
			some = true
			all = all && state[i] != notMet
			unsure = unsure || state[i] == unknown
		}
		switch {
		case !some || all && unsure:
		case all && !firing:
			firing = true
			fires = append(fires, Fire{Start: c.t})
		case !all && firing:
			firing = false
			fires[len(fires)-1].End = c.t
		}
	}
	return fires
}

// preview works out what r would have done between from and to. ok is false
// when ctx ended first.
func (a *App) preview(ctx context.Context, r Rule, from, to int64) (p Preview, ok bool) {
	p = Preview{From: from, To: to, Fires: []Fire{}}
	p.Skipped = slices.ContainsFunc(r.Conds, func(c Cond) bool { return c.On && c.Type == "ipchange" })
	if r.Together {
		fires, ok := a.outageFires(ctx, r, from, to)
		if !ok {
			return p, false
		}
		p.Fires = append(p.Fires, fires...)
		p.Count = len(p.Fires)
		p.Fires = p.Fires[max(0, len(p.Fires)-previewFires):]
		return p, true
	}

	// Outage rules hold back the alerts of their targets.
	var holders []Rule
	a.cfg.read(func(c *Config) {
		for _, x := range c.Rules {
			if x.Enabled && x.Together && x.ID != r.ID {
				holders = append(holders, *x)
			}
		}
	})
	held := map[string][]Fire{} // by rule
	for _, x := range holders {
		if held[x.ID], ok = a.outageFires(ctx, x, from, to); !ok {
			return p, false
		}
	}
	for _, t := range a.watchedBy(r) {
		over := slices.DeleteFunc(slices.Clone(holders), func(x Rule) bool { return !x.Scope.covers(&t) })
		grace := a.grace(over, &t)
		next := make([]int, len(over)) // per rule, the first of its fires that isn't over yet
		holding := func(at int64) bool {
			on := false
			for i, x := range over {
				fires := held[x.ID]
				for next[i] < len(fires) && fires[next[i]].End != 0 && fires[next[i]].End <= at {
					next[i]++
				}
				on = on || next[i] < len(fires) && fires[next[i]].Start <= at
			}
			return on
		}
		// The same steps as Alerts.OnSample.
		var pending int64
		var now *Fire
		finish := func() {
			p.Fires = append(p.Fires, *now)
			if now.Held {
				p.Held++
			} else {
				p.Count++
			}
			now = nil
		}
		if !a.eachVerdict(ctx, r, &t, from, to, func(at int64, v verdict, off bool) {
			switch {
			case off || v == unknown:
			case v == isMet && now == nil:
				if pending == 0 {
					pending = at
				}
				if on := holding(at); on || at-pending >= grace {
					now, pending = &Fire{Start: pending, Target: t.ID, Held: on}, 0
				}
			case v == notMet && now != nil:
				now.End = at
				finish()
			case v == notMet:
				pending = 0
			}
		}) {
			return p, false
		}
		if now != nil {
			finish()
		}
	}
	slices.SortStableFunc(p.Fires, func(x, y Fire) int { return cmp.Compare(x.Start, y.Start) })
	p.Fires = p.Fires[max(0, len(p.Fires)-previewFires):]
	return p, true
}

// previewRule is POST /api/rules/preview, with the rule as it is being
// edited.
func (a *App) previewRule(w http.ResponseWriter, r *http.Request) {
	var rule Rule
	if err := readJSON(r, &rule); err != nil {
		fail(w, 400, err.Error())
		return
	}
	rule.clean()
	to := time.Now().UnixMilli()
	if p, ok := a.preview(r.Context(), rule, to-7*dayMillis, to); ok {
		writeJSON(w, 200, p)
	}
}
