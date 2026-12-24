package main

// Incidents: what went wrong lately, one entry per problem rather than one
// per host. They come from the measurements themselves, so an outage nobody
// had a rule for is there too, joined with the alerts that belong to it.

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// IncidentHost is a host's part in an incident.
type IncidentHost struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	Lost  int    `json:"lost,omitempty"`
}

// Incident is one problem: a host, or several at the same time.
type Incident struct {
	Start   int64 `json:"start"`
	End     int64 `json:"end"`
	Ongoing bool  `json:"ongoing"`
	// Times is how often it went down in between, and Down the time it was
	// really down. For a single outage that is once, all the time.
	Times  int            `json:"times"`
	Down   int64          `json:"down"`
	Kind   string         `json:"kind"`  // down, loss, latency, ipchange
	Title  string         `json:"title"` // "The internet was down"
	Why    string         `json:"why"`   // where it was, as far as the pings tell
	Hosts  []IncidentHost `json:"hosts"` // the hosts it hit, the longest first
	Of     int            `json:"of"`    // out of this many that were pinged
	Alerts int            `json:"alerts"`
	Held   int            `json:"held"` // alerts held back by an outage rule
	Sent   []Delivery     `json:"sent"` // each channel that got a message, once
	Trace  *Event         `json:"trace,omitempty"`
}

const (
	incidentJoin  = 60_000  // hosts that go down within this time belong together
	incidentAgain = 600_000 // one host going off and on: down again this soon is the same problem
	incidentAlert = 300_000 // an alert can come this long after the outage it is about
	incidentMin   = 10_000  // shorter silences of one host are ordinary packet loss
)

// Incidents finds the incidents between from and to, the newest first.
// ok is false when ctx ended first.
func (a *App) incidents(ctx context.Context, from, to int64) (list []Incident, ok bool) {
	rep, ok := a.buildReport(ctx, from, to, nil, 3, time.Local)
	if !ok {
		return nil, false
	}
	type part struct {
		t *TargetReport
		Outage
		ongoing bool
	}
	var parts []part
	for i := range rep.Targets {
		t := &rep.Targets[i]
		for _, o := range t.Outages {
			on := o.End >= t.Last+t.Interval && to-t.Last <= 3*t.Interval+30_000
			parts = append(parts, part{t, o, on})
		}
	}
	slices.SortStableFunc(parts, func(x, y part) int { return cmp.Compare(x.Start, y.Start) })

	// Join what belongs together: hosts that went down at the same time, one
	// that goes down again right after, and shorter silences within an outage
	// of several hosts. A host that is off for days doesn't swallow the
	// outages of others meanwhile.
	var all []*Incident
	for _, p := range parts {
		var in *Incident
		for i := len(all) - 1; i >= 0 && in == nil; i-- {
			c := all[i]
			mine := slices.ContainsFunc(c.Hosts, func(h IncidentHost) bool { return h.ID == p.t.ID })
			switch {
			case mine && p.Start <= c.End+incidentJoin,
				mine && len(c.Hosts) == 1 && p.Start <= c.End+incidentAgain,
				!mine && p.Start <= c.Start+incidentJoin && p.Start <= c.End,
				len(c.Hosts) > 1 && p.Start <= c.End && p.End <= c.End+incidentJoin:
				in = c
			}
		}
		if in == nil {
			in = &Incident{Kind: "down", Start: p.Start, End: p.Start}
			all = append(all, in)
		}
		// Parts come in order of their start, so what lies past the end so
		// far is new.
		if in.Times == 0 || p.Start > in.End {
			in.Times++
		}
		in.Down += max(0, p.End-max(p.Start, in.End))
		in.End = max(in.End, p.End)
		in.Ongoing = in.Ongoing || p.ongoing
		if i := slices.IndexFunc(in.Hosts, func(h IncidentHost) bool { return h.ID == p.t.ID }); i >= 0 {
			in.Hosts[i].End, in.Hosts[i].Lost = max(in.Hosts[i].End, p.End), in.Hosts[i].Lost+p.Lost
		} else {
			in.Hosts = append(in.Hosts, IncidentHost{ID: p.t.ID, Name: p.t.Name, Start: p.Start, End: p.End, Lost: p.Lost})
		}
	}
	all = slices.DeleteFunc(all, func(in *Incident) bool { return len(in.Hosts) == 1 && in.Down < incidentMin })

	all = a.joinAlerts(all, from, to)
	for _, in := range all {
		slices.SortStableFunc(in.Hosts, func(x, y IncidentHost) int { return cmp.Compare(y.End-y.Start, x.End-x.Start) })
		if in.Kind != "down" {
			in.Times, in.Down = 1, in.End-in.Start
		}
		a.describe(in, rep.Targets)
		if in.Sent == nil {
			in.Sent = []Delivery{}
		}
		list = append(list, *in)
	}
	slices.SortStableFunc(list, func(x, y Incident) int { return cmp.Compare(y.Start, x.Start) })
	return list, true
}

// joinAlerts adds the alerts to the incidents they are about. An alert
// without an outage (packet loss here and there, slow answers, a new
// address) becomes an incident of its own.
func (a *App) joinAlerts(all []*Incident, from, to int64) []*Incident {
	evs := a.alerts.Events("", maxEvents)
	slices.Reverse(evs) // oldest first
	conds := map[string]string{}
	a.cfg.read(func(c *Config) {
		for _, r := range c.Rules {
			conds[r.ID] = r.Name
		}
	})
	open := map[string]*Incident{} // rule/target → the incident its alert is in
	for i := range evs {
		e := &evs[i]
		if e.T < from || e.T > to || e.Kind == "test" {
			continue
		}
		key := e.Rule + "/" + e.Target
		if e.Kind == "end" {
			if in := open[key]; in != nil {
				if in.Kind != "down" {
					in.End, in.Ongoing = max(in.End, e.T), false
					in.Hosts[0].End = in.End
				}
				in.deliver(e)
				delete(open, key)
			}
			continue
		}
		var in *Incident
		for j := len(all) - 1; j >= 0 && in == nil; j-- {
			c := all[j]
			if e.Kind == "ipchange" || e.T < c.Start || (!c.Ongoing && e.T > c.End+incidentAlert) {
				continue
			}
			if e.Target == "" && len(c.Hosts) > 1 || slices.ContainsFunc(c.Hosts, func(h IncidentHost) bool { return h.ID == e.Target }) {
				in = c
			}
		}
		if e.Kind == "trace" {
			// It is about an outage of several hosts, but is noted under the
			// one it went to.
			if in != nil && in.Trace == nil {
				in.Trace = e
			}
			continue
		}
		if in == nil {
			if e.Target == "" {
				continue // an outage rule without an outage: its history is gone
			}
			in = &Incident{Start: e.T, End: e.T, Kind: alertKind(e), Hosts: []IncidentHost{{ID: e.Target, Name: e.TargetName, Start: e.T, End: e.T}}}
			in.Ongoing = e.Kind == "start" && slices.ContainsFunc(a.alerts.Active(), func(x ActiveAlert) bool { return x.Rule == e.Rule && x.Target == e.Target })
			if in.Ongoing {
				in.End = to
			}
			all = append(all, in)
		}
		in.Alerts++
		if e.Held != "" {
			in.Held++
		}
		if e.Target == "" && in.Title == "" {
			in.Title = e.RuleName
		}
		in.deliver(e)
		if e.Kind == "start" {
			open[key] = in
		}
	}
	return all
}

func alertKind(e *Event) string {
	switch {
	case e.Kind == "ipchange":
		return "ipchange"
	case strings.Contains(e.Title, "latency"):
		return "latency"
	}
	return "loss"
}

// deliver notes which channels got a message of e. A failure is only worth
// showing while no message got through that channel.
func (in *Incident) deliver(e *Event) {
	for _, d := range e.Sent {
		i := slices.IndexFunc(in.Sent, func(x Delivery) bool { return x.Channel == d.Channel })
		if i < 0 {
			in.Sent = append(in.Sent, d)
		} else if in.Sent[i].State != "ok" {
			in.Sent[i] = d
		}
	}
}

// describe writes the title, and says where the problem was.
func (a *App) describe(in *Incident, targets []TargetReport) {
	hit := map[string]bool{}
	for _, h := range in.Hosts {
		hit[h.ID] = true
	}
	var up []string // hosts that were pinged and kept answering
	var upLocal string
	group, wholeGroup := "", len(in.Hosts) > 1
	online, onlineHit, local, localHit := 0, 0, 0, 0
	for i := range targets {
		t := &targets[i]
		if t.Samples == 0 || t.First > in.Start+incidentJoin || t.Last < in.Start {
			continue
		}
		in.Of++
		kind := ""
		if x, ok := a.cfg.target(t.ID); ok {
			kind, _ = kindOf(x.Host, x.IP)
		}
		if kind == kindLocal {
			local++
		} else {
			online++
		}
		// A host that was already going on and off has an incident of its own,
		// but didn't keep answering either.
		silent := !hit[t.ID] && slices.ContainsFunc(t.Outages, func(o Outage) bool { return o.Start < in.End && o.End > in.Start })
		if silent && kind != kindLocal {
			onlineHit++
		}
		if silent {
			continue
		}
		if hit[t.ID] {
			if kind == kindLocal {
				localHit++
			} else {
				onlineHit++
			}
			if group == "" {
				group = t.Group
			}
			wholeGroup = wholeGroup && t.Group != "" && t.Group == group
			continue
		}
		up = append(up, t.Name)
		if kind == kindLocal && upLocal == "" {
			upLocal = t.Name
		}
	}
	for _, t := range targets {
		if wholeGroup && t.Group == group && slices.Contains(up, t.Name) {
			wholeGroup = false
		}
	}
	in.Of = max(in.Of, len(in.Hosts))

	name, was := in.Hosts[0].Name, "was"
	if in.Ongoing {
		was = "is"
	}
	switch in.Kind {
	case "ipchange":
		in.Title = name + " changed address"
		return
	case "latency":
		in.Title = fmt.Sprintf("%s %s slow", name, was)
		in.Why = "It answered, but slower than its rule allows."
		return
	case "loss":
		in.Title = name + " lost pings"
		in.Why = "It kept answering in between, so the connection was unsteady rather than gone."
		return
	}
	internet := online > 1 && onlineHit == online && localHit == 0
	everything := in.Of > 1 && len(in.Hosts) == in.Of && local > 0 && online > 0
	if in.Title == "" {
		were := "were"
		if in.Ongoing {
			were = "are"
		}
		switch {
		case len(in.Hosts) == 1:
			in.Title = fmt.Sprintf("%s %s down", name, was)
		case everything:
			in.Title = fmt.Sprintf("Every host %s silent", was)
		case internet:
			in.Title = fmt.Sprintf("The internet %s down", was)
		case wholeGroup:
			in.Title = fmt.Sprintf("Everything in %s %s down", group, was)
		default:
			in.Title = fmt.Sprintf("%d hosts %s down", len(in.Hosts), were)
		}
	}
	switch {
	case in.Trace != nil && in.Trace.Text != "":
		in.Why, _, _ = strings.Cut(in.Trace.Text, "\n")
	case everything:
		in.Why = "Nothing answered at all, so look at OmniPing's own computer and its connection first."
	case internet && upLocal != "":
		in.Why = fmt.Sprintf("%s kept answering and nothing on the internet did: the line, the modem or your provider.", upLocal)
	case len(in.Hosts) == 1 && len(up) > 0:
		in.Why = "Only this host. " + othersAnswered(len(up))
	case len(up) > 0:
		in.Why = othersAnswered(len(up))
	}
}

func othersAnswered(n int) string {
	if n == 1 {
		return "The other one kept answering."
	}
	return fmt.Sprintf("The other %d kept answering.", n)
}

// incidentCache keeps the last answer for a short while: working it out reads
// a week of history, and every open page asks.
type incidentCache struct {
	days int
	at   time.Time
	list []Incident
}

const incidentFresh = 20 * time.Second

// getIncidents is GET /api/incidents?days=7.
func (a *App) getIncidents(w http.ResponseWriter, r *http.Request) {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || days < 1 {
		days = 7
	}
	days = min(days, 90)
	a.incidentMu.Lock()
	defer a.incidentMu.Unlock()
	if c := a.incidentLast; c.days != days || time.Since(c.at) > incidentFresh {
		to := time.Now().UnixMilli()
		list, ok := a.incidents(r.Context(), to-int64(days)*dayMillis, to)
		if !ok {
			return
		}
		if list == nil {
			list = []Incident{}
		}
		a.incidentLast = incidentCache{days, time.Now(), list}
	}
	to := a.incidentLast.at.UnixMilli()
	writeJSON(w, 200, map[string]any{"from": to - int64(days)*dayMillis, "to": to, "incidents": a.incidentLast.list})
}

const dayMillis = 86_400_000
