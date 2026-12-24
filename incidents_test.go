package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// incidentApp is outageApp with addresses, so it can tell the internet from
// the local network, and with pings that end now.
func incidentApp(t *testing.T, seconds int, down func(s int, id string) bool) (*App, []Incident) {
	t.Helper()
	old := t0
	t0 = time.Now().UnixMilli() - int64(seconds)*1000
	t.Cleanup(func() { t0 = old })
	app, _ := outageApp(t)
	app.cfg.update(func(c *Config) error {
		for i, ip := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.3", "192.168.1.1"} {
			c.Targets[i].Host, c.Targets[i].IP = ip, ip
		}
		return nil
	})
	run(app, 0, seconds, down)
	list, ok := app.incidents(context.Background(), t0-1000, time.Now().UnixMilli())
	if !ok {
		t.Fatal("no answer")
	}
	return app, list
}

func TestIncidentInternetDown(t *testing.T) {
	// D is off on its own all along: that is a problem of its own.
	_, list := incidentApp(t, 600, func(s int, id string) bool {
		return id != "d" && s >= 200 && s < 290 || id == "b" && s == 295 || id == "d" && s > 400
	})
	if len(list) != 2 {
		t.Fatalf("%d incidents, want 2: %+v", len(list), list)
	}
	d, net := list[0], list[1]
	if net.Title != "Internet down" || len(net.Hosts) != 3 || net.Of != 4 || net.Ongoing {
		t.Errorf("internet: %+v", net)
	}
	if !strings.HasPrefix(net.Why, "D kept answering") {
		t.Errorf("why = %q", net.Why)
	}
	if net.Held != 3 || net.Alerts != 4 || len(net.Sent) != 1 || net.Sent[0].Name != "hook" {
		t.Errorf("alerts %d, held %d, sent %+v", net.Alerts, net.Held, net.Sent)
	}
	if l := net.End - net.Start; l < 90_000 || l > 97_000 {
		t.Errorf("lasted %d ms", l)
	}
	if !d.Ongoing || d.Title != "D is down" || !strings.HasPrefix(d.Why, "Only this host.") {
		t.Errorf("d: %+v", d)
	}
}

func TestIncidentWithoutRules(t *testing.T) {
	old := t0
	defer func() { t0 = old }()
	t0 = time.Now().UnixMilli() - 600_000
	app, _ := outageApp(t)
	app.cfg.update(func(c *Config) error {
		c.Rules = nil
		c.Targets[0].IP, c.Targets[1].IP, c.Targets[2].IP, c.Targets[3].IP = "192.0.2.1", "192.0.2.2", "192.0.2.3", "192.168.1.1"
		return nil
	})
	run(app, 0, 595, func(s int, id string) bool {
		switch {
		case s >= 100 && s < 130:
			return id != "d" // the internet
		case s >= 200 && s < 230:
			return true // everything
		case s >= 300 && s < 330:
			return id == "a" || id == "d"
		case s >= 400 && s < 405:
			return id == "a" // too short
		}
		return s%50 == 0 && id == "b" // ordinary loss
	})
	list, _ := app.incidents(context.Background(), t0-1000, time.Now().UnixMilli())
	var got []string
	for _, in := range list {
		got = append(got, in.Title)
	}
	if strings.Join(got, "; ") != "2 hosts were down; Every host was silent; The internet was down" {
		t.Errorf("got %q", got)
	}
}

// Loss that never becomes an outage only shows because a rule noticed it.
func TestIncidentUnsteady(t *testing.T) {
	_, list := incidentApp(t, 300, func(s int, id string) bool { return id == "d" && s >= 100 && s < 160 && s%2 == 0 })
	if len(list) != 1 || list[0].Kind != "loss" || list[0].Title != "D lost pings" || list[0].Ongoing || list[0].End <= list[0].Start {
		t.Errorf("got %+v", list)
	}
}

// A host that keeps dropping off and coming back is one incident.
func TestIncidentOnAndOff(t *testing.T) {
	_, list := incidentApp(t, 1500, func(s int, id string) bool { return id == "a" && s >= 100 && s < 1300 && s%120 < 30 })
	if len(list) != 1 || list[0].Times != 10 || list[0].Down != 300_000 || list[0].Title != "A was down" {
		t.Errorf("got %+v", list)
	}
}
