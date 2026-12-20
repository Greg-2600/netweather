package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/Greg-2600/netweather/internal/incidents"
	"github.com/Greg-2600/netweather/internal/store"
)

// SubscriptionStore is the persistence a Dispatcher needs. It is deliberately
// narrow so the delivery path can be tested without a database.
type SubscriptionStore interface {
	Subscriptions(ctx context.Context, activeOnly bool, limit int) ([]store.Subscription, error)
	MarkSubscriptionEvent(ctx context.Context, id int64, event string) (bool, error)
}

// Dispatcher delivers incident events to every active operator subscription.
// It is best-effort like the single-URL notifier: a failed delivery is logged
// and never blocks detection. A repeated event is suppressed by the store, so
// a retry cannot deliver the same update twice.
type Dispatcher struct {
	Store  SubscriptionStore
	Client *http.Client
	Logger *slog.Logger
}

// NewDispatcher builds a Dispatcher. A nil store disables delivery.
func NewDispatcher(st SubscriptionStore, logger *slog.Logger) *Dispatcher {
	if st == nil {
		return nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Dispatcher{
		Store:  st,
		Client: &http.Client{Timeout: 10 * time.Second},
		Logger: logger,
	}
}

// Notify sends event to every active subscriber, skipping one that already saw
// the same event key. The unsubscribe token travels in the payload so a receiver
// can revoke itself through the documented endpoint.
func (d *Dispatcher) Notify(ctx context.Context, event string, inc store.Incident) {
	if d == nil {
		return
	}
	subs, err := d.Store.Subscriptions(ctx, true, 200)
	if err != nil {
		d.Logger.Warn("subscription list failed", "event", "subscription_list_failed", "error", err)
		return
	}
	key := event + ":" + inc.ID
	for _, sub := range subs {
		fresh, err := d.Store.MarkSubscriptionEvent(ctx, sub.ID, key)
		if err != nil {
			d.Logger.Warn("subscription dedupe failed", "event", "subscription_dedupe_failed",
				"subscription_id", sub.ID, "error", err)
			continue
		}
		if !fresh {
			continue
		}
		d.deliver(ctx, sub, event, inc)
	}
}

func (d *Dispatcher) deliver(ctx context.Context, sub store.Subscription, event string, inc store.Incident) {
	body, err := json.Marshal(payload{
		Event:            event,
		Incident:         inc,
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
		UnsubscribeToken: sub.Token,
	})
	if err != nil {
		d.Logger.Warn("subscription marshal failed", "event", "subscription_marshal_failed", "error", err)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.URL, bytes.NewReader(body))
	if err != nil {
		d.Logger.Warn("subscription request build failed", "event", "subscription_build_failed", "error", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.Client.Do(req)
	if err != nil {
		d.Logger.Warn("subscription delivery failed", "event", "subscription_failed",
			"subscription_id", sub.ID, "error", err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		d.Logger.Warn("subscription rejected", "event", "subscription_rejected",
			"subscription_id", sub.ID, "status", resp.StatusCode)
	}
}

// WrapSinkSubscriptions wraps an incidents.Sink so an incident open reaches
// every active subscription.
func WrapSinkSubscriptions(sink incidents.Sink, d *Dispatcher) incidents.Sink {
	if d == nil {
		return sink
	}
	return &subscriptionSink{sink: sink, dispatcher: d}
}

type subscriptionSink struct {
	sink       incidents.Sink
	dispatcher *Dispatcher
}

func (w *subscriptionSink) HasOpenIncident(ctx context.Context, scope, value string) (bool, error) {
	return w.sink.HasOpenIncident(ctx, scope, value)
}

func (w *subscriptionSink) OpenIncident(ctx context.Context, inc store.Incident, targetIDs []string, attrs []store.Attribution) error {
	if err := w.sink.OpenIncident(ctx, inc, targetIDs, attrs); err != nil {
		return err
	}
	w.dispatcher.Notify(ctx, "incident_opened", inc)
	return nil
}

// WrapReconcilerSubscriptions wraps an incidents.Reconciler so an incident
// close reaches every active subscription.
func WrapReconcilerSubscriptions(r incidents.Reconciler, d *Dispatcher) incidents.Reconciler {
	if d == nil {
		return r
	}
	return &subscriptionReconciler{r: r, dispatcher: d}
}

type subscriptionReconciler struct {
	r          incidents.Reconciler
	dispatcher *Dispatcher
}

func (w *subscriptionReconciler) OpenIncidents(ctx context.Context) ([]store.Incident, error) {
	return w.r.OpenIncidents(ctx)
}

func (w *subscriptionReconciler) CloseIncident(ctx context.Context, id, reason string, at time.Time) error {
	var inc store.Incident
	if list, err := w.r.OpenIncidents(ctx); err == nil {
		for _, c := range list {
			if c.ID == id {
				inc = c
				break
			}
		}
	}
	if err := w.r.CloseIncident(ctx, id, reason, at); err != nil {
		return err
	}
	if inc.ID != "" {
		inc.ClosedAt = at
		w.dispatcher.Notify(ctx, "incident_closed", inc)
	}
	return nil
}
