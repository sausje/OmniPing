package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

// The preview must say what the live alerts would have done, so both get the
// same made-up pings: ordinary loss, outages of one or all hosts, slow times,
// gaps, and a host that is expected to be off now and then.
func TestPreviewMatchesLiveAlerts(t *testing.T) {
	rules := map[string]func(*Rule){
		"loss":            func(r *Rule) {},
		"loss, 100%":      func(r *Rule) { r.Conds[0].Value = 100 },
		"any with silent": func(r *Rule) { r.Conds = append(r.Conds, Cond{Type: "noreply", On: true, Value: 15}) },
		"all with silent": func(r *Rule) { r.Match = "all"; r.Conds = append(r.Conds, Cond{Type: "noreply", On: true, Value: 7}) },
		"slow":            func(r *Rule) { r.Conds = []Cond{{Type: "latency", On: true, Value: 40, Samples: 8}} },
		"only silent":     func(r *Rule) { r.Conds = []Cond{{Type: "noreply", On: true, Value: 12}} },
	}
	total := 0
	for name, change := range rules {
		for seed := range uint64(4) {
			t.Run(fmt.Sprintf("%s/%d", name, seed), func(t *testing.T) {
				app, _ := outageApp(t)
				app.cfg.update(func(c *Config) error {
					c.Rules[0].Conds = slices.Clone(c.Rules[0].Conds)
					change(c.Rules[0])
					for _, r := range c.Rules {
						r.Actions = nil // only what fires matters here
					}
					c.Targets[3].Off = []OffTime{{Days: "every", From: "14:20", To: "14:25"}}
					return nil
				})
				rng := rand.New(rand.NewPCG(seed, 7))
				ids := []string{"a", "b", "c", "d"}
				down, slow := map[string]int{}, 0
				sec := 0
				for range 2400 {
					sec++
					if rng.IntN(900) == 0 {
						sec += 20 + rng.IntN(200) // OmniPing was away
					}
					if rng.IntN(200) == 0 {
						down[ids[rng.IntN(4)]] = 2 + rng.IntN(40)
					}
					if rng.IntN(500) == 0 { // the internet
						n := 3 + rng.IntN(40)
						down["a"], down["b"], down["c"] = n, n, n
					}
					if rng.IntN(400) == 0 {
						slow = 30
					}
					slow--
					now := t0 + int64(sec)*1000
					for i, id := range ids {
						r := 5 + rng.Float32()
						if slow > 0 {
							r += 60
						}
						if down[id] > 0 || rng.IntN(60) == 0 {
							r = -1
						}
						down[id]--
						at := now + int64(i)*10
						app.store.Append(id, at, r)
						app.alerts.OnSample(id, at)
					}
				}
				end := t0 + int64(sec)*1000 + 1000
				for _, ruleID := range []string{"loss", "net"} {
					var rule Rule
					app.cfg.read(func(c *Config) {
						for _, r := range c.Rules {
							if r.ID == ruleID {
								rule = *r
							}
						}
					})
					var live []string
					for _, e := range app.alerts.Events("", maxEvents) {
						if e.Rule == ruleID && e.Kind == "start" {
							app.alerts.mu.Lock()
							i := slices.IndexFunc(app.alerts.events, func(x *Event) bool { return x.ID == e.ID })
							since := app.alerts.events[i].Since
							app.alerts.mu.Unlock()
							live = append(live, fmt.Sprintf("%7d %s held=%v", (since-t0)/10, e.Target, e.Held != ""))
						}
					}
					p, ok := app.preview(context.Background(), rule, t0, end)
					if !ok {
						t.Fatal("no preview")
					}
					var seen []string
					for _, f := range p.Fires {
						seen = append(seen, fmt.Sprintf("%7d %s held=%v", (f.Start-t0)/10, f.Target, f.Held))
					}
					slices.Sort(live)
					slices.Sort(seen)
					if !slices.Equal(live, seen) {
						t.Errorf("rule %s\nlive    %q\npreview %q", ruleID, live, seen)
					}
					total += len(live)
				}
			})
		}
	}
	if total < 100 {
		t.Errorf("only %d alerts to compare; the made-up pings are too quiet", total)
	}
}

// A request can't ask for more work than a rule from the page would.
func TestRuleIsKeptWithinBounds(t *testing.T) {
	r := Rule{Conds: slices.Repeat([]Cond{{Type: "loss", On: true, Samples: 1 << 40}}, 1000)}
	r.clean()
	if len(r.Conds) != maxConds || r.Conds[0].Samples != 100_000 {
		t.Errorf("%d conditions over %d samples", len(r.Conds), r.Conds[0].Samples)
	}
	if x := newRuleRun(r, 1000); cap(x.wins[0].r) != 0 {
		t.Error("room for samples that aren't there")
	}
}
