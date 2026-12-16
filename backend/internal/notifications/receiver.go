// Package notifications owns the inbound Mercado Libre CBT event inbox.
package notifications

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const Path = "/api/v1/mercadolibre/notifications"
const ingressHeader = "X-Una-Webhook-Ingress"
const maxBody = 16 << 10

// Leave 100ms of the provider's 500ms ACK target for proxy/transport overhead.
const ackBudget = 400 * time.Millisecond

var (
	ErrScope            = errors.New("notification scope not uniquely authorized")
	ErrScopeUnavailable = errors.New("known notification scope temporarily unavailable")
	idPattern           = regexp.MustCompile(`^[1-9][0-9]{0,29}$`)
	messageIDPattern    = regexp.MustCompile(`^[A-Za-z0-9]{16,64}$`)
	itemIDPattern       = regexp.MustCompile(`^[A-Z]{3}[1-9][0-9]{0,29}$`)
)

// Keep the receiver and activation registry on the same fixed allowlist.
var topicPaths = map[string]string{
	"marketplace_orders":    "/marketplace/orders/",
	"marketplace_shipments": "/marketplace/shipments/",
	"marketplace_questions": "/marketplace/questions/",
	"marketplace_messages":  "/marketplace/messages/",
	"marketplace_claims":    "/marketplace/claims/",
	"marketplace_items":     "/marketplace/items/",
}

func ValidResourceID(topic, resource string) bool {
	if _, ok := topicPaths[topic]; !ok {
		return false
	}
	switch topic {
	case "marketplace_messages":
		return messageIDPattern.MatchString(resource)
	case "marketplace_items":
		return itemIDPattern.MatchString(resource) && !strings.HasPrefix(resource, "CBT")
	default:
		return idPattern.MatchString(resource)
	}
}

// Event is an allowlisted hint, never a platform URL or a business update.
type Event struct {
	ApplicationID string
	UserID        string
	Topic         string
	ResourceID    string
	Key           string
	ReceivedAt    time.Time
}

type Sink interface {
	Enqueue(context.Context, Event) error
}

// IDs are strings or integer JSON literals; never float64.
func id(raw json.RawMessage) string {
	s := string(raw)
	if len(s) > 0 && s[0] == '"' {
		if json.Unmarshal(raw, &s) != nil {
			return ""
		}
	}
	if !idPattern.MatchString(s) {
		return ""
	}
	return s
}

type parseRejectReason struct {
	code  string
	topic string
}

func (r parseRejectReason) Error() string { return r.code }

// This log-only allowlist is deliberately wider than topicPaths. A known
// label does not grant admission, activation, or a resource contract.
func safeTopicCode(topic string) string {
	switch topic {
	case "marketplace_orders", "marketplace_shipments", "marketplace_claims",
		"marketplace_items", "marketplace_questions", "marketplace_messages",
		"items", "marketplace_item_competition",
		"marketplace_cbt_item_uptin", "up_migration",
		"marketplace_price_suggestion", "price_suggestion",
		"marketplace_orders_on_site", "fbm_stock_operations", "marketplace_fbm_stock",
		"public_offers", "public_candidates",
		"user_products", "marketplace_user_products",
		"user_products_families", "marketplace_user_products_families":
		return topic
	default:
		return "other"
	}
}

func newParseRejectReason(code, topic string) parseRejectReason {
	return parseRejectReason{code: code, topic: safeTopicCode(topic)}
}

func parseRejectCode(err error) string {
	var reason parseRejectReason
	if errors.As(err, &reason) {
		return reason.code
	}
	return "invalid_notification"
}

func parseRejectTopic(err error) string {
	var reason parseRejectReason
	if errors.As(err, &reason) {
		return reason.topic
	}
	return "other"
}

func parse(r io.Reader, appID string) (Event, error) {
	var in struct {
		ID            string          `json:"_id"`
		ApplicationID json.RawMessage `json:"application_id"`
		UserID        json.RawMessage `json:"user_id"`
		Topic         string          `json:"topic"`
		Resource      string          `json:"resource"`
		Received      string          `json:"received"`
	}
	d := json.NewDecoder(r)
	if err := d.Decode(&in); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return Event{}, newParseRejectReason("body_too_large", in.Topic)
		}
		return Event{}, newParseRejectReason("invalid_json", in.Topic)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return Event{}, newParseRejectReason("body_too_large", in.Topic)
		}
		return Event{}, newParseRejectReason("invalid_json", in.Topic)
	}
	a, u := id(in.ApplicationID), id(in.UserID)
	if a == "" || a != appID {
		return Event{}, newParseRejectReason("invalid_application_id", in.Topic)
	}
	if u == "" {
		return Event{}, newParseRejectReason("invalid_user_id", in.Topic)
	}
	prefix, supported := topicPaths[in.Topic]
	if !supported {
		return Event{}, newParseRejectReason("unsupported_topic", in.Topic)
	}
	resource, ok := strings.CutPrefix(in.Resource, prefix)
	if !ok {
		return Event{}, newParseRejectReason("invalid_resource_path", in.Topic)
	}
	if !ValidResourceID(in.Topic, resource) {
		return Event{}, newParseRejectReason("invalid_resource_id", in.Topic)
	}
	received, err := time.Parse(time.RFC3339Nano, in.Received)
	if err != nil || received.IsZero() {
		return Event{}, newParseRejectReason("invalid_received", in.Topic)
	}
	// Retry counters and sent timestamps can vary per delivery. An official ID
	// is preferred; only when absent use the original received timestamp.
	identity := "received:" + received.UTC().Format(time.RFC3339Nano)
	if in.ID != "" {
		// Opaque official ID: bounded by the body limit, hashed and never stored raw.
		identity = "id:" + in.ID
	}
	hash := sha256.Sum256([]byte(identity))
	return Event{ApplicationID: a, UserID: u, Topic: in.Topic, ResourceID: resource,
		Key: hex.EncodeToString(hash[:]), ReceivedAt: received.UTC()}, nil
}

// NewReceiver requires a private ingress token injected by a trusted proxy
// AFTER its verified source gate. It is NOT a Mercado Libre signature.
// Never expose this header to untrusted clients or enable before source review.
func NewReceiver(appID, ingressToken string, sink Sink) (http.Handler, error) {
	return NewReceiverForTopics(appID, ingressToken, sink, nil)
}

// NewReceiverForTopics enforces the same explicit topic set as the worker.
// A nil set is the existing all-topic constructor for isolated tests.
func NewReceiverForTopics(appID, ingressToken string, sink Sink, topics []string) (http.Handler, error) {
	allowed := make(map[string]bool)
	if topics == nil {
		for topic := range topicPaths {
			allowed[topic] = true
		}
	} else {
		for _, topic := range topics {
			if _, exists := topicPaths[topic]; !exists || allowed[topic] {
				return nil, errors.New("invalid enabled notification topic")
			}
			allowed[topic] = true
		}
		if len(allowed) == 0 {
			return nil, errors.New("no enabled notification topics")
		}
	}
	if !idPattern.MatchString(appID) || len(ingressToken) < 32 || len(ingressToken) > 256 || sink == nil {
		return nil, errors.New("notification receiver configuration invalid")
	}
	expected := sha256.Sum256([]byte(ingressToken))
	slots := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Connection", "close")
			w.Header().Set("Allow", "POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		provided := sha256.Sum256([]byte(r.Header.Get(ingressHeader)))
		if subtle.ConstantTimeCompare(expected[:], provided[:]) != 1 {
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			log.Printf("notification receiver outcome=slot_exhausted http_status=503")
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		// Budget body reads and persistence together, with headroom for the proxy.
		ctx, cancel := context.WithTimeout(r.Context(), ackBudget)
		defer cancel()
		controller := http.NewResponseController(w)
		deadline, _ := ctx.Deadline()
		if controller.SetReadDeadline(deadline) == nil {
			defer controller.SetReadDeadline(time.Time{})
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		event, err := parse(r.Body, appID)
		if err != nil {
			w.Header().Set("Connection", "close")
			if ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					log.Printf("notification receiver outcome=request_deadline http_status=503")
				} else {
					log.Printf("notification receiver outcome=request_cancelled http_status=503")
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			log.Printf("notification receiver outcome=%s topic=%s http_status=400", parseRejectCode(err), parseRejectTopic(err))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if !allowed[event.Topic] {
			// Never ACK an event for which the operator has disabled processing.
			log.Printf("notification receiver outcome=topic_disabled topic=%s http_status=503", event.Topic)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if err := sink.Enqueue(ctx, event); err != nil {
			if errors.Is(err, ErrScope) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}), nil
}
