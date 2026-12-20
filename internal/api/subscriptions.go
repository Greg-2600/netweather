package api

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Greg-2600/netweather/internal/store"
)

// subscriptionItem is the wire shape of one incident webhook subscriber. The
// token is returned so the operator can keep or revoke it; it is the only
// capability the unsubscribe route accepts.
type subscriptionItem struct {
	ID         int64  `json:"id"`
	Token      string `json:"token"`
	URL        string `json:"url"`
	CreatedAt  string `json:"created_at"`
	State      string `json:"state"`
	DisabledAt string `json:"disabled_at,omitempty"`
}

func toSubscriptionItem(s store.Subscription) subscriptionItem {
	item := subscriptionItem{
		ID:        s.ID,
		Token:     s.Token,
		URL:       s.URL,
		CreatedAt: s.CreatedAt.UTC().Format(time.RFC3339),
		State:     "active",
	}
	if !s.DisabledAt.IsZero() {
		item.State = "unsubscribed"
		item.DisabledAt = s.DisabledAt.UTC().Format(time.RFC3339)
	}
	return item
}

func (s *server) handleSubscriptionCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.handleSubscriptionList(w, r)
	case http.MethodPost:
		s.handleSubscriptionCreate(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeError(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed,
			r.Method+" is not allowed on "+r.URL.Path)
	}
}

func (s *server) handleSubscriptionList(w http.ResponseWriter, r *http.Request) {
	if s.deps.Subscriptions == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident subscriptions are not configured")
		return
	}
	limit, err := parseLimit(r.URL.Query().Get("limit"), 50, 200)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, err.Error())
		return
	}
	rows, err := s.deps.Subscriptions.Subscriptions(r.Context(), false, limit)
	if err != nil {
		s.deps.Logger.Error("subscription list failed", "event", "subscription_list_failed",
			"component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident subscriptions unavailable")
		return
	}
	out := make([]subscriptionItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, toSubscriptionItem(row))
	}
	writeData(w, r, out, &Meta{Count: len(out), Limit: limit})
}

type subscriptionRequest struct {
	URL string `json:"url"`
}

func (s *server) handleSubscriptionCreate(w http.ResponseWriter, r *http.Request) {
	if s.deps.Subscriptions == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident subscriptions are not configured")
		return
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		writeError(w, r, http.StatusUnsupportedMediaType, CodeInvalidArgument,
			"Content-Type must be application/json")
		return
	}
	var req subscriptionRequest
	if err := decodeJSONBody(w, r, maxActionBody, &req); err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeError(w, r, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "request body is too large")
			return
		}
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "invalid JSON body: "+err.Error())
		return
	}
	raw := strings.TrimSpace(req.URL)
	if len(raw) == 0 || len(raw) > 2048 {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument, "url must be 1-2048 characters")
		return
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Fragment != "" {
		writeError(w, r, http.StatusBadRequest, CodeInvalidArgument,
			"url must be an absolute http(s) URL without userinfo or a fragment")
		return
	}

	token, err := newSubscriptionToken()
	if err != nil {
		s.deps.Logger.Error("subscription token generation failed", "event", "subscription_token_failed",
			"component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident subscriptions unavailable")
		return
	}
	at := time.Now().UTC()
	id, err := s.deps.Subscriptions.CreateSubscription(r.Context(), token, u.String(), at)
	if err != nil {
		s.deps.Logger.Error("subscription create failed", "event", "subscription_create_failed",
			"component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident subscription unavailable")
		return
	}
	s.deps.Logger.Info("incident subscription created",
		"event", "subscription_created", "component", "http",
		"request_id", requestIDFrom(r), "subscription_id", id)
	writeData(w, r, subscriptionItem{
		ID:        id,
		Token:     token,
		URL:       u.String(),
		CreatedAt: at.Format(time.RFC3339),
		State:     "active",
	}, nil)
}

func (s *server) handleSubscriptionSubtree(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/unsubscribe") {
		s.handleSubscriptionUnsubscribe(w, r)
		return
	}
	writeError(w, r, http.StatusNotFound, CodeNotFound, "no such subscription path")
}

func (s *server) handleSubscriptionUnsubscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed,
			r.Method+" is not allowed on "+r.URL.Path)
		return
	}
	if s.deps.Subscriptions == nil {
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident subscriptions are not configured")
		return
	}
	token := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/subscriptions/"), "/unsubscribe")
	if token == "" || strings.Contains(token, "/") {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such subscription")
		return
	}
	at := time.Now().UTC()
	if err := s.deps.Subscriptions.DisableSubscription(r.Context(), token, at); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "no such subscription")
			return
		}
		s.deps.Logger.Error("subscription unsubscribe failed", "event", "subscription_unsubscribe_failed",
			"component", "http", "error", err)
		writeError(w, r, http.StatusServiceUnavailable, CodeUnavailable, "incident subscription unavailable")
		return
	}
	s.deps.Logger.Info("incident subscription unsubscribed",
		"event", "subscription_unsubscribed", "component", "http", "request_id", requestIDFrom(r))
	writeData(w, r, map[string]string{"state": "unsubscribed"}, nil)
}

func newSubscriptionToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
