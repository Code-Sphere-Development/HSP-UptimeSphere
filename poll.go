package main

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	// failuresBeforeUnavailable: a failed poll keeps the last values until
	// this many in a row have failed (an authentication error counts at once).
	failuresBeforeUnavailable = 3
	// missingBeforeRemoval: a monitor is withdrawn only after it was missing
	// in this many consecutive polls.
	missingBeforeRemoval = 2
	// detailConcurrency keeps the in-flight detail requests low: every
	// request makes UptimeSphere call CodeSphere Accounts.
	detailConcurrency = 4
	// roundTimeout bounds one poll (several requests).
	roundTimeout = 2 * time.Minute
	// detailTimeout bounds one detail round.
	detailTimeout = 10 * time.Minute
)

// health is what the status action tells.
type health struct {
	mu       sync.Mutex
	lastErr  string
	lastOK   time.Time
	connects bool
}

func (h *health) reset() {
	h.mu.Lock()
	h.lastErr, h.lastOK, h.connects = "", time.Time{}, false
	h.mu.Unlock()
}

func (h *health) ok(now time.Time) {
	h.mu.Lock()
	h.lastErr, h.lastOK, h.connects = "", now, true
	h.mu.Unlock()
}

func (h *health) fail(err error) {
	h.mu.Lock()
	h.lastErr, h.connects = err.Error(), false
	h.mu.Unlock()
}

func (h *health) get() (lastErr string, lastOK time.Time, connected bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastErr, h.lastOK, h.connects
}

// detailData is what the slow detail poll fetched for one monitor.
type detailData struct {
	uptime map[string]any // {"24h": float|nil, ...}
	latest map[string]any // newest history row, nil if none
}

// reportedDevice is a device the core was told about.
type reportedDevice struct {
	sig  string
	caps []string
}

// statusChange is a transition to report as an event.
type statusChange struct {
	id       int
	old, new string
	m        monitor
}

// session is the state of one polling loop (one client). Only the loop (or a
// test) calls the rounds; the mutex covers the state markUnavailable also
// touches from other goroutines.
type session struct {
	cl     *client
	out    sink
	locale string
	base   string
	report func(err error, now time.Time) // tells the status of a round

	validated bool // the token passed GET /user
	fails     int  // polls failed in a row (loop only)

	mu          sync.Mutex
	reported    map[string]reportedDevice // by device external ID
	current     map[int]monitor           // monitors of the last poll
	missing     map[int]int               // consecutive polls a known monitor was missing
	last        map[int]string            // status at the last poll; nil before the baseline
	detail      map[int]detailData
	detailTried map[int]bool // detail was requested at least once
	sent        map[string]string
	down        bool
	seq         int64
}

func newSession(cl *client, out sink, locale string) *session {
	return &session{cl: cl, out: out, locale: locale, base: cl.base,
		reported: map[string]reportedDevice{}, current: map[int]monitor{}, missing: map[int]int{},
		detail: map[int]detailData{}, detailTried: map[int]bool{}, sent: map[string]string{}}
}

// state reports a capability unless it is already reported exactly so.
func (s *session) state(id string, avail pluginsdk.Availability, reason string, value any) {
	b, _ := json.Marshal(value)
	sig := string(avail) + "|" + reason + "|" + string(b)
	if s.sent[id] == sig {
		return
	}
	if err := s.out.StateWithReason(id, avail, reason, value); err != nil {
		s.out.Logf("warn", "reporting %s failed: %v", id, err)
		return
	}
	s.sent[id] = sig
}

func (s *session) value(id string, v any) {
	s.state(id, pluginsdk.Available, "", map[string]any{"value": v})
}
func (s *session) unknown(id string) { s.state(id, pluginsdk.Unknown, "", nil) }

// upsert reports a device if it is new or its definition changed. false: the
// core was not told, nothing is reported for it.
func (s *session) upsert(d pluginsdk.Device) bool {
	sig := signature(d)
	if r, ok := s.reported[d.ExternalID]; ok && r.sig == sig {
		return true
	}
	if err := s.out.UpsertDevice(d); err != nil {
		s.out.Logf("warn", "reporting device %s failed: %v", d.ExternalID, err)
		return false
	}
	caps := make([]string, 0, len(d.Capabilities))
	for _, c := range d.Capabilities {
		caps = append(caps, c.ExternalID)
	}
	s.reported[d.ExternalID] = reportedDevice{sig: sig, caps: caps}
	return true
}

// fetchPoll reads the monitor list and the dashboard (no state touched).
func (s *session) fetchPoll(ctx context.Context) ([]map[string]any, map[string]any, error) {
	if !s.validated {
		if err := s.cl.user(ctx); err != nil {
			return nil, nil, err
		}
		s.validated = true
	}
	list, err := s.cl.monitors(ctx)
	if err != nil {
		return nil, nil, err
	}
	dash, err := s.cl.dashboard(ctx)
	if err != nil {
		return nil, nil, err
	}
	return list, dash, nil
}

// apply takes a poll's result over: devices added, changed and (after two
// polls without them) withdrawn, states and status-change events. It returns
// the monitors that have no detail data yet.
func (s *session) apply(list []map[string]any, dash map[string]any, now time.Time) []int {
	s.mu.Lock()
	defer s.mu.Unlock()

	cur := map[int]monitor{}
	statuses := map[int]string{}
	for _, raw := range list {
		m := monitor(raw)
		id, ok := m.id()
		if !ok {
			continue // no usable id
		}
		cur[id] = m
		if st, ok := m.status(); ok {
			statuses[id] = st
		}
	}

	// A first poll only sets the baseline: a restart never produces a burst
	// of "changed" events. A monitor seen for the first time has not changed.
	var changes []statusChange
	if s.last != nil {
		for _, id := range sortedIDs(statuses) {
			old, seen := s.last[id]
			if !seen || old == statuses[id] || transient(statuses[id]) || transient(old) {
				continue
			}
			changes = append(changes, statusChange{id, old, statuses[id], cur[id]})
		}
	}
	s.last = statuses

	if s.upsert(instanceDevice(s.base, s.locale)) {
		s.reportInstance(dash)
	}
	for _, id := range sortedIDs(cur) {
		m := cur[id]
		delete(s.missing, id)
		if s.upsert(monitorDevice(m, s.locale)) {
			s.reportMonitor(id, m)
			if d, ok := s.detail[id]; ok {
				s.reportDetail(id, m, d)
			}
		}
	}

	// Withdraw only what was missing in consecutive polls: one odd page or a
	// list read mid-change must not delete a device with its history.
	for _, dev := range s.knownMonitorDevices() {
		id := dev.id
		if _, ok := cur[id]; ok {
			continue
		}
		s.missing[id]++
		if s.missing[id] < missingBeforeRemoval {
			continue
		}
		if err := s.out.RemoveDevice(dev.dev); err != nil {
			s.out.Logf("warn", "withdrawing device %s failed: %v", dev.dev, err)
			continue
		}
		for _, c := range s.reported[dev.dev].caps {
			delete(s.sent, c)
		}
		delete(s.reported, dev.dev)
		delete(s.missing, id)
		delete(s.detail, id)
		delete(s.detailTried, id)
		delete(s.last, id)
	}
	s.current = cur

	for _, c := range changes {
		s.fire(c, now)
	}
	s.down = false

	var need []int
	for _, id := range sortedIDs(cur) {
		if _, ok := s.reported[monitorDeviceID(id)]; ok && !s.detailTried[id] {
			need = append(need, id)
		}
	}
	return need
}

type knownDevice struct {
	id  int
	dev string
}

// knownMonitorDevices lists the monitor devices reported so far, by id.
func (s *session) knownMonitorDevices() []knownDevice {
	var out []knownDevice
	for dev := range s.reported {
		if len(dev) > len("monitor-") && dev[:len("monitor-")] == "monitor-" {
			if id, err := strconv.Atoi(dev[len("monitor-"):]); err == nil {
				out = append(out, knownDevice{id, dev})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// fire reports a status change on the monitor's event capability. seq grows
// with every event and survives restarts (milliseconds of the clock), so the
// same event twice in a row is told apart, also across a restart.
func (s *session) fire(c statusChange, now time.Time) {
	dev := monitorDeviceID(c.id)
	if _, ok := s.reported[dev]; !ok {
		return
	}
	s.seq = max(s.seq+1, now.UnixMilli())
	rep := map[string]any{"event": c.new, "seq": s.seq, "old_status": c.old, "new_status": c.new,
		"monitor_id": c.id, "name": c.m.name()}
	if t := c.m.str("type"); t != "" {
		rep["type"] = t
	}
	if ts, ok := timestamp(c.m["last_checked_at"]); ok {
		rep["last_checked_at"] = ts
	}
	if err := s.out.StateWithReason(capID(dev, keyStatusChange), pluginsdk.Available, "", rep); err != nil {
		s.out.Logf("warn", "reporting the status change of monitor %d failed: %v", c.id, err)
	}
}

func (s *session) reportInstance(dash map[string]any) {
	for _, k := range instanceSensors {
		id := capID(instanceID, k.key)
		if v, ok := asInt(dash[k.field]); ok {
			s.value(id, v)
		} else {
			s.unknown(id)
		}
	}
	id := capID(instanceID, keyAnyDown)
	if off, ok := asInt(dash["offline"]); ok {
		s.state(id, pluginsdk.Available, "", map[string]any{"on": off > 0})
	} else {
		s.unknown(id)
	}
}

// reportMonitor reports what the monitor list carries.
func (s *session) reportMonitor(id int, m monitor) {
	dev := monitorDeviceID(id)
	st, has := m.status()
	if on, ok := reachable(st); has && ok {
		s.state(capID(dev, keyReachable), pluginsdk.Available, "", map[string]any{"on": on})
	} else {
		s.unknown(capID(dev, keyReachable))
	}
	if has && knownStatus(st) {
		s.value(capID(dev, keyStatus), st)
	} else {
		s.unknown(capID(dev, keyStatus))
	}
	for _, f := range []struct{ key, field string }{{keyLastChecked, "last_checked_at"}, {keyNextCheck, "next_check_at"}} {
		if ts, ok := timestamp(m[f.field]); ok {
			s.value(capID(dev, f.key), ts)
		} else {
			s.unknown(capID(dev, f.key))
		}
	}
	// The event capability is available but reports nothing until a change.
	s.state(capID(dev, keyStatusChange), pluginsdk.Available, "", nil)

	// Static facts, each as its own value (the status attributes stay).
	if t := m.target(); t != "" {
		s.value(capID(dev, keyTarget), t)
	}
	if l := m.str("location"); l != "" {
		s.value(capID(dev, keyLocation), l)
	}
	if n, ok := asInt(m["interval_seconds"]); ok {
		s.value(capID(dev, keyCheckInt), n)
	}
	if t := m.str("type"); t != "" {
		s.value(capID(dev, keyMonitorType), t)
	}
}

// reportDetail reports response time, uptime and SSL expiry.
func (s *session) reportDetail(id int, m monitor, d detailData) {
	dev := monitorDeviceID(id)

	rt := capID(dev, keyResponseTime)
	if ms, ok := asInt(d.latest["response_time_ms"]); ok {
		rep := map[string]any{"value": ms}
		if code, ok := asInt(d.latest["http_code"]); ok {
			rep["http_code"] = code
		}
		if e, ok := d.latest["error"].(string); ok && e != "" {
			rep["last_error"] = e
		}
		s.state(rt, pluginsdk.Available, "", rep)
	} else {
		s.unknown(rt)
	}

	// Single values of the latest result, one capability each. The response
	// time above keeps carrying them as attributes.
	if m.isHTTP() {
		hs := capID(dev, keyHTTPStatus)
		if code, ok := asInt(d.latest["http_code"]); ok {
			s.value(hs, code)
		} else {
			s.unknown(hs)
		}
	}
	le := capID(dev, keyLastError)
	if len(d.latest) > 0 {
		// An empty text means: the latest check had no error.
		msg, _ := d.latest["error"].(string)
		rep := map[string]any{"value": msg}
		if msg != "" {
			rep["problem"] = true
		}
		s.state(le, pluginsdk.Available, "", rep)
	} else {
		s.unknown(le)
	}

	for _, p := range uptimePeriods {
		// The API answers null for a window without any result.
		if v, ok := asFloat(d.uptime[p]); ok {
			s.value(capID(dev, uptimeKey(p)), v)
		} else {
			s.unknown(capID(dev, uptimeKey(p)))
		}
	}

	if m.isHTTPS() {
		ssl := capID(dev, keySSLDays)
		// Only checks that completed a TLS handshake carry ssl_info.
		info, _ := d.latest["ssl_info"].(map[string]any)
		exp, iss := capID(dev, keySSLExpiresAt), capID(dev, keySSLIssuer)
		if ts, ok := timestamp(info["expires_at"]); ok {
			s.value(exp, ts)
		} else {
			s.unknown(exp)
		}
		if v, ok := info["issuer"].(string); ok && v != "" {
			s.value(iss, v)
		} else {
			s.unknown(iss)
		}
		if days, ok := asInt(info["expires_in_days"]); ok {
			rep := map[string]any{"value": days}
			if iss, ok := info["issuer"].(string); ok && iss != "" {
				rep["issuer"] = iss
			}
			if ts, ok := timestamp(info["expires_at"]); ok {
				rep["expires_at"] = ts
			}
			s.state(ssl, pluginsdk.Available, "", rep)
		} else {
			s.unknown(ssl)
		}
	}
}

// fetchDetails reads uptime and latest result of the given monitors, at most
// detailConcurrency at a time. A monitor that fails (not for authentication)
// is left out, so its previous values stay.
func (s *session) fetchDetails(ctx context.Context, ids []int) (map[int]detailData, error) {
	var (
		mu    sync.Mutex
		fatal error
		out   = map[int]detailData{}
		wg    sync.WaitGroup
		sem   = make(chan struct{}, detailConcurrency)
	)
	for _, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			up, err := s.cl.uptime(ctx, id)
			var latest map[string]any
			if err == nil {
				latest, err = s.cl.latestResult(ctx, id)
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.Is(err, errAuth) || errors.Is(err, errNoTeam):
				fatal = err // applies to the whole account
			case err != nil:
				if ctx.Err() == nil {
					s.out.Logf("debug", "detail data of monitor %d failed: %v", id, err)
				}
			default:
				out[id] = detailData{uptime: up, latest: latest}
			}
		}()
	}
	wg.Wait()
	if fatal != nil {
		return nil, fatal
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ids) > 0 && len(out) == 0 {
		return nil, errors.New("no detail data could be fetched for any monitor")
	}
	return out, nil
}

// detailFor fetches and reports the detail data of the given monitors.
func (s *session) detailFor(ctx context.Context, ids []int) error {
	if len(ids) == 0 {
		return nil
	}
	got, err := s.fetchDetails(ctx, ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		s.detailTried[id] = true
	}
	if err != nil {
		return err
	}
	for _, id := range sortedIDs(got) {
		m, ok := s.current[id]
		if !ok {
			continue
		}
		s.detail[id] = got[id]
		if _, ok := s.reported[monitorDeviceID(id)]; ok {
			s.reportDetail(id, m, got[id])
		}
	}
	return nil
}

// markUnavailable reports every capability unavailable.
func (s *session) markUnavailable(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return
	}
	devs := make([]string, 0, len(s.reported))
	for dev := range s.reported {
		devs = append(devs, dev)
	}
	sort.Strings(devs)
	for _, dev := range devs {
		for _, c := range s.reported[dev].caps {
			s.state(c, pluginsdk.Unavailable, reason, nil)
		}
	}
	s.down = true
}

func failureReason(err error) (string, bool) {
	switch {
	case errors.Is(err, errAuth):
		return "auth_failed", true
	case errors.Is(err, errNoTeam):
		return "no_team", true
	}
	return pluginsdk.ReasonNoResponse, false
}

// round polls the monitor list and the dashboard once (validating the token
// until it passed), reports the changes, and fetches detail data of monitors
// that have none yet.
func (h *handler) round(ctx context.Context, s *session) {
	ctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	now := h.clock()
	list, dash, err := s.fetchPoll(ctx)
	if err == nil {
		need := s.apply(list, dash, now)
		if derr := s.detailFor(ctx, need); derr != nil {
			h.detailFailed(s, derr, ctx)
		}
	}
	if err != nil {
		reason, immediate := failureReason(err)
		if ctx.Err() == nil || immediate {
			s.out.Logf("warn", "polling UptimeSphere failed: %v", err)
		}
		s.fails++
		if immediate {
			s.validated = false
		}
		if immediate || s.fails >= failuresBeforeUnavailable {
			s.markUnavailable(reason)
		}
	} else {
		s.fails = 0
	}
	s.report(err, now)
}

// detailRound fetches the detail data of every monitor (the slow interval).
func (h *handler) detailRound(ctx context.Context, s *session) {
	ctx, cancel := context.WithTimeout(ctx, detailTimeout)
	defer cancel()
	s.mu.Lock()
	ids := sortedIDs(s.current)
	s.mu.Unlock()
	if err := s.detailFor(ctx, ids); err != nil {
		h.detailFailed(s, err, ctx)
	}
}

// detailFailed logs a failed detail round; a rejected token or missing team
// is as fatal here as in a poll.
func (h *handler) detailFailed(s *session, err error, ctx context.Context) {
	if reason, immediate := failureReason(err); immediate {
		s.out.Logf("warn", "fetching detail data from UptimeSphere failed: %v", err)
		s.validated = false
		s.markUnavailable(reason)
		return
	}
	if ctx.Err() == nil {
		s.out.Logf("warn", "fetching detail data from UptimeSphere failed: %v", err)
	}
}

// report records the outcome of a round in the status.
func (h *handler) report(err error, now time.Time) {
	if err != nil {
		h.health.fail(err)
		return
	}
	h.health.ok(now)
}

// run polls until ctx ends: the monitor list every pollEvery (or when
// asked), the detail data on its own, slower interval.
func (h *handler) run(ctx context.Context, s *session, refresh <-chan struct{}, pollEvery, detailEvery time.Duration) {
	pt := time.NewTicker(pollEvery)
	defer pt.Stop()
	dt := time.NewTicker(detailEvery)
	defer dt.Stop()
	h.round(ctx, s)
	for {
		select {
		case <-ctx.Done():
			return
		case <-pt.C:
			h.round(ctx, s)
		case <-refresh:
			h.round(ctx, s)
		case <-dt.C:
			h.detailRound(ctx, s)
		}
	}
}

// requestRefresh asks the polling loop to poll now; false if not configured.
func (h *handler) requestRefresh() bool {
	h.mu.Lock()
	ch, configured := h.refresh, h.configured
	h.mu.Unlock()
	if !configured {
		return false
	}
	select {
	case ch <- struct{}{}:
	default: // a poll is already requested
	}
	return true
}

func (h *handler) Action(_ context.Context, action string, _ json.RawMessage) (json.RawMessage, error) {
	switch action {
	case "status":
		return json.Marshal(h.status())
	case "refresh":
		return json.Marshal(map[string]any{"requested": h.requestRefresh()})
	}
	return nil, pluginsdk.Errorf("unknown_action", "unknown action %q", action)
}

// status is {configured, connected, last_error, last_success}. last_error is
// the plain-text message of the last failure, never a response body.
func (h *handler) status() map[string]any {
	h.mu.Lock()
	configured := h.configured
	h.mu.Unlock()
	lastErr, lastOK, connected := h.health.get()
	st := map[string]any{"configured": configured, "connected": connected, "last_error": lastErr, "last_success": ""}
	if !lastOK.IsZero() {
		st["last_success"] = lastOK.UTC().Format(time.RFC3339)
	}
	return st
}
