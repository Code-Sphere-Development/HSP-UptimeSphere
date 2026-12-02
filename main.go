// Command plugin-uptimesphere brings an UptimeSphere instance into HomeSphere:
// one device per monitor, the instance dashboard as sensors and a status-change
// event per monitor (see plugin/plugin.yaml). It only reads.
package main

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// sink is what the handler reports to (the SDK client).
type sink interface {
	UpsertDevice(pluginsdk.Device) error
	RemoveDevice(extID string) error
	StateWithReason(extCapID string, avail pluginsdk.Availability, reason string, reported any) error
	Logf(level, format string, args ...any)
}

type handler struct {
	mu         sync.Mutex
	out        sink
	ctx        context.Context
	cfg        config
	configured bool
	sess       *session
	stop       context.CancelFunc // of the polling loop
	refresh    chan struct{}      // asks the loop to poll now
	locale     string             // system language from Welcome ("" means German)
	health     health

	// Seams (zero values select the real ones).
	pollEvery   time.Duration // instead of poll_seconds
	detailEvery time.Duration // instead of detail_minutes
	manual      bool          // no polling loop: tests call round themselves
	now         func() time.Time
}

func main() { pluginsdk.Run("uptimesphere", &handler{}) }

func (h *handler) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

// start returns at once: the token is checked and the first poll happens in
// the background, so the plugin is Ready even while UptimeSphere is
// unreachable. Without a valid configuration nothing is called.
func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	h.mu.Lock()
	h.out, h.ctx = out, ctx
	h.mu.Unlock()
	cfg, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "UptimeSphere plugin not configured: %v", err)
		return nil
	}
	h.begin(cfg)
	return nil
}

// begin (re)starts polling with a new client.
func (h *handler) begin(cfg config) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stop != nil {
		h.stop()
	}
	h.cfg, h.configured = cfg, true
	h.health.reset()
	h.sess = newSession(newClient(cfg.BaseURL, cfg.Token, cfg.VerifyTLS), h.out, h.locale)
	h.sess.report = h.report
	h.refresh = make(chan struct{}, 1)
	if h.manual {
		return
	}
	rctx, cancel := context.WithCancel(h.ctx)
	h.stop = cancel
	poll, detail := h.pollEvery, h.detailEvery
	if poll == 0 {
		poll = cfg.pollEvery()
	}
	if detail == 0 {
		detail = cfg.detailEvery()
	}
	go h.run(rctx, h.sess, h.refresh, poll, detail)
}

// unconfigure stops polling; everything becomes unavailable.
func (h *handler) unconfigure() {
	h.mu.Lock()
	if h.stop != nil {
		h.stop()
		h.stop = nil
	}
	s := h.sess
	h.sess, h.configured = nil, false
	h.health.reset()
	h.mu.Unlock()
	if s != nil {
		s.markUnavailable("not_configured")
	}
}

// ConfigChanged applies a new configuration: polling restarts with a new
// client (and so a new token). Devices that stay are not reported again.
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		h.unconfigure()
		return err
	}
	h.mu.Lock()
	same := h.configured && h.cfg == cfg
	h.mu.Unlock()
	if !same {
		h.begin(cfg)
	}
	return nil
}

func (h *handler) Command(_ context.Context, extCapID, _ string, _ map[string]any) error {
	return pluginsdk.Errorf("invalid_args", "capability %q takes no commands", extCapID)
}

func (h *handler) Snapshot(context.Context, string) ([]byte, string, error) {
	return nil, "", pluginsdk.Errorf("unsupported", "the UptimeSphere plugin has no snapshots")
}
