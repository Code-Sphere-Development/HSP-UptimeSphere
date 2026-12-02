package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const testToken = "tok-0123456789abcdef"

// testNow is the fixed clock of the handlers under test.
var testNow = time.Date(2026, 9, 14, 10, 0, 0, 0, time.UTC)

// fixture loads a JSON file of testdata (derived from the fixtures of the
// Home Assistant integration) as generic JSON the tests can modify.
func fixture(t testing.TB, name string) any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// monitorsPage digs the items out of a monitors page: {"data": {"data": [...]}}.
func monitorsPage(page any) []any {
	return page.(map[string]any)["data"].(map[string]any)["data"].([]any)
}

// call is one request the fake API received.
type call struct {
	Method string
	Path   string // below /api/v1, with the query: "/monitors?page=1"
	Auth   string
}

// fakeAPI emulates UptimeSphere's /api/v1 with an httptest server. Answers
// are keyed by path with query ("/monitors?page=2").
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server

	mu     sync.Mutex
	calls  []call
	status map[string]int
	raw    map[string]string
	data   map[string]any
	token  string
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := newFakeAPIUnstarted(t)
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func newFakeAPIUnstarted(t *testing.T) *fakeAPI {
	f := &fakeAPI{t: t, status: map[string]int{}, raw: map[string]string{}, data: map[string]any{}, token: testToken}
	f.data["/user"] = fixture(t, "user")
	f.data["/dashboard"] = fixture(t, "dashboard")
	f.data["/monitors?page=1"] = fixture(t, "monitors_page1")
	f.data["/monitors?page=2"] = fixture(t, "monitors_page2")
	for _, id := range []string{"1", "2"} {
		f.data["/monitors/"+id+"/uptime"] = fixture(t, "uptime")
		f.data["/monitors/"+id+"/history?limit=1"] = fixture(t, "history")
	}
	// The gateway is a ping monitor: no TLS handshake, no ssl_info.
	h := fixture(t, "history")
	row := monitorsPage(h)[0].(map[string]any)
	row["ssl_info"], row["response_time_ms"], row["http_code"] = nil, float64(12), nil
	f.data["/monitors/2/history?limit=1"] = h
	return f
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1")
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	_, _ = io.Copy(io.Discard, r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, call{r.Method, path, r.Header.Get("Authorization")})
	st, raw, data, token := f.status[path], f.raw[path], f.data[path], f.token
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if st != 0 {
		w.WriteHeader(st)
		if raw == "" {
			raw = "SECRET-BODY"
		}
		_, _ = io.WriteString(w, raw)
		return
	}
	if raw != "" {
		_, _ = io.WriteString(w, raw)
		return
	}
	if data == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(data)
}

func (f *fakeAPI) set(key string, v any) {
	f.mu.Lock()
	f.data[key] = v
	delete(f.raw, key)
	delete(f.status, key)
	f.mu.Unlock()
}

func (f *fakeAPI) setRaw(key, body string) { f.mu.Lock(); f.raw[key] = body; f.mu.Unlock() }
func (f *fakeAPI) setStatus(key string, code int) {
	f.mu.Lock()
	f.status[key] = code
	f.mu.Unlock()
}

// clearStatus undoes setStatus and setRaw.
func (f *fakeAPI) clear(key string) {
	f.mu.Lock()
	delete(f.status, key)
	delete(f.raw, key)
	f.mu.Unlock()
}

func (f *fakeAPI) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Path == path {
			n++
		}
	}
	return n
}

func (f *fakeAPI) allCalls() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

// setStatusOf changes the status of monitor index i (0: Website on page 1,
// 1: Gateway on page 2).
func (f *fakeAPI) setStatusOf(i int, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := "/monitors?page=1"
	if i == 1 {
		key = "/monitors?page=2"
	}
	monitorsPage(f.data[key])[0].(map[string]any)["status"] = status
}

// fakeSink records what the handler reports to the core.
type fakeSink struct {
	mu      sync.Mutex
	devices []pluginsdk.Device
	removed []string
	states  []stateCall
	logs    []string
}

type stateCall struct {
	ExtID    string
	Avail    pluginsdk.Availability
	Reason   string
	Reported any
}

func (s *fakeSink) UpsertDevice(d pluginsdk.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices = append(s.devices, d)
	return nil
}

func (s *fakeSink) RemoveDevice(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removed = append(s.removed, id)
	return nil
}

func (s *fakeSink) StateWithReason(id string, a pluginsdk.Availability, reason string, rep any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states = append(s.states, stateCall{id, a, reason, rep})
	return nil
}

func (s *fakeSink) Logf(level, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, level+" "+format+" "+strings.Join(argStrings(args), " "))
}

func argStrings(args []any) []string {
	var out []string
	for _, a := range args {
		if e, ok := a.(error); ok {
			out = append(out, e.Error())
		} else if s, ok := a.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// take returns and clears the recorded state calls.
func (s *fakeSink) take() []stateCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states
	s.states = nil
	return st
}

func (s *fakeSink) lastState(id string) (stateCall, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.states) - 1; i >= 0; i-- {
		if s.states[i].ExtID == id {
			return s.states[i], true
		}
	}
	return stateCall{}, false
}

// device returns the last upserted device with the given external ID.
func (s *fakeSink) device(id string) (pluginsdk.Device, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.devices) - 1; i >= 0; i-- {
		if s.devices[i].ExternalID == id {
			return s.devices[i], true
		}
	}
	return pluginsdk.Device{}, false
}

func (s *fakeSink) upserts(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, d := range s.devices {
		if d.ExternalID == id {
			n++
		}
	}
	return n
}

func (s *fakeSink) logText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.logs, "\n")
}

// newTestHandler starts a handler against the fake in manual mode (no polling
// loop): the tests call h.round and h.detailRound themselves.
func newTestHandler(t *testing.T, f *fakeAPI, locale string) (*handler, *fakeSink) {
	t.Helper()
	sink := &fakeSink{}
	h := &handler{locale: locale, manual: true, now: func() time.Time { return testNow }}
	raw, _ := json.Marshal(map[string]any{"base_url": f.srv.URL, "token": f.token})
	if err := h.start(context.Background(), sink, raw); err != nil {
		t.Fatal(err)
	}
	return h, sink
}

// reportedOf returns the "value"/"on" map a state call carries.
func reportedOf(t *testing.T, s *fakeSink, id string) stateCall {
	t.Helper()
	c, ok := s.lastState(id)
	if !ok {
		t.Fatalf("no state reported for %s", id)
	}
	return c
}

// wantValue checks an available state with the given value.
func wantValue(t *testing.T, s *fakeSink, id string, want any) {
	t.Helper()
	c := reportedOf(t, s, id)
	m, _ := c.Reported.(map[string]any)
	if c.Avail != pluginsdk.Available || m == nil || m["value"] != want {
		t.Errorf("%s: %+v, want value %v", id, c, want)
	}
}

func wantOn(t *testing.T, s *fakeSink, id string, want bool) {
	t.Helper()
	c := reportedOf(t, s, id)
	m, _ := c.Reported.(map[string]any)
	if c.Avail != pluginsdk.Available || m == nil || m["on"] != want {
		t.Errorf("%s: %+v, want on=%v", id, c, want)
	}
}

func wantUnknown(t *testing.T, s *fakeSink, id string) {
	t.Helper()
	if c := reportedOf(t, s, id); c.Avail != pluginsdk.Unknown || c.Reported != nil {
		t.Errorf("%s: %+v, want unknown without a value", id, c)
	}
}
