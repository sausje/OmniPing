package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNotificationIsRetriedUntilItGetsThrough(t *testing.T) {
	old := retryAfter
	retryAfter = []time.Duration{10 * time.Millisecond}
	defer func() { retryAfter = old }()

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			http.Error(w, "the internet is down", http.StatusBadGateway)
		}
	}))
	defer srv.Close()

	n := newNotifier(&App{hub: newHub()})
	ch := Channel{Name: "hook", Type: "webhook", Config: map[string]string{"url": srv.URL}}
	var retries atomic.Int32
	done := make(chan error, 1)
	n.Send(ch, Notice{Kind: "end", Title: "test"}, func(err error) { done <- err }, func(error) { retries.Add(1) })
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("delivery failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no final result")
	}
	if calls.Load() != 3 || retries.Load() != 2 {
		t.Fatalf("calls = %d, retries = %d; want 3 and 2", calls.Load(), retries.Load())
	}
}

func TestWindowsNotifications(t *testing.T) {
	ch := Channel{Name: "Windows", Type: "windows", Config: map[string]string{}}
	for _, sh := range []Shell{nil, noShell{}} {
		n := newNotifier(&App{hub: newHub(), shell: sh})
		err := n.SendNow(ch, Notice{Kind: "start", Title: "down"})
		if err == nil || err.Error() != "Windows notifications only work in the Windows app" || !isPermanent(err) {
			t.Errorf("shell %T: err = %v", sh, err)
		}
	}

	sh := &fakeShell{}
	n := newNotifier(&App{hub: newHub(), shell: sh})
	n.SendNow(ch, Notice{Kind: "start", Title: "Router is down", Body: "No replies", Target: Target{ID: "a1"}})
	n.SendNow(ch, Notice{Kind: "end", Title: "Internet is back", Target: Target{Name: "A, B"}})
	n.SendNow(ch, Notice{Kind: "test", Title: "OmniPing test notification"})
	want := []fakeNote{
		{"Router is down", "No replies", "#/target/a1", true},
		{"Internet is back", "", "#/alerts", false},
		{"OmniPing test notification", "", "#/alerts", true},
	}
	if !slices.Equal(sh.notes, want) {
		t.Errorf("notes:\n%+v\nwant\n%+v", sh.notes, want)
	}
}

func TestWindowsChannelNeedsTheWindowsApp(t *testing.T) {
	app, _ := outageApp(t)
	app.engine = newEngine(app)
	save := func(body string) int {
		w := httptest.NewRecorder()
		app.saveChannel(w, httptest.NewRequest("POST", "/api/channels", strings.NewReader(body)))
		return w.Code
	}
	if code := save(`{"type": "windows", "enabled": true}`); code != 400 {
		t.Errorf("an enabled Windows channel without the Windows app: %d, want 400", code)
	}
	if code := save(`{"type": "windows", "enabled": false}`); code != 200 {
		t.Errorf("a turned-off Windows channel: %d, want 200", code)
	}
	app.shell = &fakeShell{}
	if code := save(`{"type": "windows", "enabled": true}`); code != 200 {
		t.Errorf("a Windows channel in the Windows app: %d, want 200", code)
	}
}

// fastRetries makes retries quick for a test.
func fastRetries(t *testing.T, wait time.Duration) {
	old := retryAfter
	retryAfter = []time.Duration{wait}
	t.Cleanup(func() { retryAfter = old })
}

// An alert that could not be sent goes out before the "it's over" that
// follows it, however long its retry still had to wait.
func TestNotificationsKeepTheirOrder(t *testing.T) {
	fastRetries(t, time.Hour)
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	srv.Listener.Close() // nobody answers yet

	n := newNotifier(&App{hub: newHub()})
	ch := Channel{ID: "hook", Type: "webhook", Config: map[string]string{"url": "http://" + addr}}
	failed := make(chan error, 9)
	var wg sync.WaitGroup
	wg.Add(2)
	done := func(err error) {
		if err != nil {
			t.Errorf("delivery failed: %v", err)
		}
		wg.Done()
	}
	n.Send(ch, Notice{Kind: "start"}, done, func(err error) { failed <- err })
	<-failed

	var mu sync.Mutex
	var got []string
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skip("the port was taken meanwhile")
	}
	srv.Listener = ln
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		got = append(got, m["event"].(string))
		mu.Unlock()
	})
	srv.Start()
	defer srv.Close()
	n.Send(ch, Notice{Kind: "end"}, done, nil)
	wg.Wait()
	if !slices.Equal(got, []string{"start", "end"}) {
		t.Errorf("arrived as %v, want start before end", got)
	}
}

// One message the server chokes on must not hold up the others.
func TestRefusedNotificationDoesNotBlock(t *testing.T) {
	fastRetries(t, time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "poison") {
			http.Error(w, "no", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	n := newNotifier(&App{hub: newHub()})
	ch := Channel{ID: "hook", Type: "webhook", Config: map[string]string{"url": srv.URL}}
	n.Send(ch, Notice{Title: "poison"}, nil, nil)
	done := make(chan error, 1)
	n.Send(ch, Notice{Title: "fine"}, func(err error) { done <- err }, nil)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("held up by the message before it")
	}
}

// http.Client turns a redirected POST into a GET without the message, which
// a server may well answer with 200.
func TestRedirectedNotificationIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hook" {
			http.Redirect(w, r, "/elsewhere?token=hunter2", http.StatusMovedPermanently)
		}
	}))
	defer srv.Close()
	n := newNotifier(&App{hub: newHub()})
	err := n.SendNow(Channel{Type: "webhook", Config: map[string]string{"url": srv.URL + "/hook"}}, Notice{})
	if err == nil || !isPermanent(err) || !strings.Contains(err.Error(), srv.URL) || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v, want one that names %s and no token", err, srv.URL)
	}
	// Reading an address follows redirects as usual.
	if err := n.SendNow(Channel{Type: "webhook", Config: map[string]string{"url": srv.URL + "/hook", "method": "GET"}}, Notice{}); err != nil {
		t.Errorf("GET: %v", err)
	}
}

func TestErrorsDoNotShowTokens(t *testing.T) {
	n := newNotifier(&App{hub: newHub()})
	for _, server := range []string{"http://127.0.0.1:1", "http://bad host"} {
		err := n.SendNow(Channel{Type: "gotify", Config: map[string]string{"server": server, "token": "hunter2"}}, Notice{})
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: err = %v", server, err)
		}
	}
	old := `Post "https://api.telegram.org/bot123:hunter2/sendMessage": dial tcp: no such host`
	if got := urlInError.ReplaceAllString(old, ""); got != "dial tcp: no such host" {
		t.Errorf("cleaned up to %q", got)
	}
}
