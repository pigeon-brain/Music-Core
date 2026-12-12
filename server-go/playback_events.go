package main

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var errPlaybackEventsClosed = errors.New("playback events closed")

type playbackEventKey struct{ owner, session string }
type playbackEventView struct {
	key         playbackEventKey
	fingerprint [9]string
}
type playbackEvent struct{ data string }
type playbackSubscription struct {
	owner   string
	pending chan *playbackEvent
	outputs chan *playbackEvent
	ctx     context.Context
	cancel  context.CancelFunc
}

// The zero value is usable. Every subscriber retains only its latest event;
// fingerprint retention is independently bounded across all owners.
type playbackEvents struct {
	mu          sync.Mutex
	views       map[playbackEventKey]*list.Element
	recent      list.List
	subscribers map[*playbackSubscription]struct{}
	closed      bool
}

func (events *playbackEvents) subscribe(owner string) (*playbackSubscription, error) {
	events.mu.Lock()
	defer events.mu.Unlock()
	if events.closed {
		return nil, errPlaybackEventsClosed
	}
	if events.subscribers == nil {
		events.subscribers = make(map[*playbackSubscription]struct{})
	}
	ctx, cancel := context.WithCancel(context.Background())
	subscription := &playbackSubscription{owner: owner, pending: make(chan *playbackEvent, 1), outputs: make(chan *playbackEvent, 1), ctx: ctx, cancel: cancel}
	events.subscribers[subscription] = struct{}{}
	return subscription, nil
}

func (events *playbackEvents) unsubscribe(subscription *playbackSubscription) {
	events.mu.Lock()
	defer events.mu.Unlock()
	delete(events.subscribers, subscription)
	subscription.cancel()
}

func playbackEventReplace(subscription *playbackSubscription, message *playbackEvent) {
	select {
	case <-subscription.pending:
	default:
	}
	subscription.pending <- message
}

func (events *playbackEvents) close() {
	events.mu.Lock()
	defer events.mu.Unlock()
	events.closed = true
	for subscription := range events.subscribers {
		// Publication and replacement share this lock, so no queued publication
		// can overwrite the sentinel after shutdown begins.
		playbackEventReplace(subscription, nil)
		subscription.cancel()
	}
}

// Normalize the scalar types produced by either decoded JSON or native views.
// Strings are never repaired silently and integer precision is preserved.
func playbackEventScalar(value any) (any, error) {
	switch value := value.(type) {
	case nil, bool:
		return value, nil
	case string:
		if utf8.ValidString(value) {
			return value, nil
		}
	case int:
		return json.Number(strconv.Itoa(value)), nil
	case int32:
		return json.Number(strconv.FormatInt(int64(value), 10)), nil
	case int64:
		return json.Number(strconv.FormatInt(value, 10)), nil
	case float64:
		if !math.IsNaN(value) && !math.IsInf(value, 0) {
			return playbackFloatNumber(value), nil
		}
	case json.Number:
		if _, err := pythonCompactJSON(value); err == nil {
			return value, nil
		}
	}
	return nil, errors.New("invalid playback event scalar")
}

func playbackEventRound(value any) (json.Number, error) {
	value, err := playbackEventScalar(value)
	if err != nil {
		return "", err
	}
	if flag, ok := value.(bool); ok {
		if flag {
			return "1", nil
		}
		return "0", nil
	}
	number, ok := value.(json.Number)
	if !ok {
		return "", errors.New("invalid playback event position")
	}
	if !strings.ContainsAny(string(number), ".eE") {
		integer, valid := new(big.Int).SetString(string(number), 10)
		if valid {
			return json.Number(integer.String()), nil
		}
		return "", errors.New("invalid playback event integer")
	}
	floating, err := number.Float64()
	if err != nil || math.IsInf(floating, 0) || math.IsNaN(floating) {
		return "", errors.New("invalid playback event float")
	}
	// Python round(x) uses ties-to-even and returns an arbitrary precision int.
	integer, _ := new(big.Float).SetFloat64(math.RoundToEven(floating)).Int(nil)
	return json.Number(integer.String()), nil
}

func playbackEventIdentity(value any) (string, error) {
	normalized, err := playbackEventScalar(value)
	if err != nil {
		return "", err
	}
	switch value := normalized.(type) {
	case nil:
		return "null", nil
	case string:
		return "string:" + value, nil
	case bool:
		if value {
			return "number:1", nil
		}
		return "number:0", nil
	case json.Number:
		// Python tuple equality considers equal int/float/bool values equal.
		if !strings.ContainsAny(string(value), ".eE") {
			integer, _ := new(big.Int).SetString(string(value), 10)
			return "number:" + integer.String(), nil
		}
		floating, _ := value.Float64()
		return "number:" + new(big.Rat).SetFloat64(floating).RatString(), nil
	}
	return "", errors.New("unsupported playback event identity")
}

func playbackEventData(view map[string]any) (string, [9]string, *playbackEvent, error) {
	var fingerprint [9]string
	session, ok := view["id"].(string)
	output, valid := view["output"].(map[string]any)
	if !ok || !valid || !utf8.ValidString(session) {
		return "", fingerprint, nil, errors.New("invalid playback event view")
	}
	position, err := playbackEventRound(view["position"])
	if err != nil {
		return "", fingerprint, nil, err
	}
	values := []any{view["version"], view["queue_version"], view["transport_revision"], view["seek_revision"],
		view["observed_state"], position, output["id"], output["generation"], output["connected"]}
	for i, value := range values {
		fingerprint[i], err = playbackEventIdentity(value)
		if err != nil {
			return "", fingerprint, nil, err
		}
	}
	// Preserve Python dict insertion order and ensure_ascii=True on the wire.
	fields := []struct {
		name  string
		value any
	}{{"session_id", session}, {"version", view["version"]}, {"transport_revision", view["transport_revision"]},
		{"queue_version", view["queue_version"]}, {"output_id", output["id"]}, {"position", position}}
	parts := make([]string, len(fields))
	for i, field := range fields {
		value, err := playbackEventScalar(field.value)
		if err != nil {
			return "", fingerprint, nil, err
		}
		raw, err := pythonCompactJSON(value)
		if err != nil {
			return "", fingerprint, nil, err
		}
		parts[i] = preferenceJSONString(field.name) + ":" + raw
	}
	return session, fingerprint, &playbackEvent{data: "{" + strings.Join(parts, ",") + "}"}, nil
}

func (events *playbackEvents) notifyOutputs(owner, session string) {
	raw, err := json.Marshal(map[string]any{"session_id": session, "outputs_changed": true})
	if err != nil {
		return
	}
	message := &playbackEvent{data: string(raw)}
	events.mu.Lock()
	defer events.mu.Unlock()
	if events.closed {
		return
	}
	for subscription := range events.subscribers {
		if subscription.owner == owner {
			select {
			case <-subscription.outputs:
			default:
			}
			subscription.outputs <- message
		}
	}
}

func (events *playbackEvents) publish(owner string, view map[string]any) {
	session, fingerprint, message, err := playbackEventData(view)
	if err != nil {
		return
	}
	events.mu.Lock()
	defer events.mu.Unlock()
	if events.closed {
		return
	}
	if events.views == nil {
		events.views = make(map[playbackEventKey]*list.Element)
	}
	key := playbackEventKey{owner: owner, session: session}
	if previous := events.views[key]; previous != nil {
		unchanged := previous.Value.(playbackEventView).fingerprint == fingerprint
		previous.Value = playbackEventView{key: key, fingerprint: fingerprint}
		events.recent.MoveToBack(previous)
		if unchanged {
			return
		}
	} else {
		events.views[key] = events.recent.PushBack(playbackEventView{key: key, fingerprint: fingerprint})
		if events.recent.Len() > 1024 {
			oldest := events.recent.Front()
			delete(events.views, oldest.Value.(playbackEventView).key)
			events.recent.Remove(oldest)
		}
	}
	for subscription := range events.subscribers {
		if subscription.owner == owner {
			playbackEventReplace(subscription, message)
		}
	}
}

// Authentication is injected so every refresh uses the current token and
// library grants. The owner captured by subscribe never changes midstream.
func servePlaybackEvents(events *playbackEvents, w http.ResponseWriter, r *http.Request, authenticate func(context.Context) (principal, error), heartbeat time.Duration) {
	actor, err := authenticate(r.Context())
	if err != nil {
		writeCoreFailure(w, r, err, "재생 알림 인증을 확인할 수 없습니다.")
		return
	}
	subscription, err := events.subscribe(actor.User)
	if err != nil {
		w.Header().Set("Retry-After", "1")
		detail(w, http.StatusServiceUnavailable, "재생 알림 서비스가 종료 중입니다.")
		return
	}
	defer events.unsubscribe(subscription)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(subscription.ctx, cancel)
	defer stop()
	if heartbeat <= 0 {
		heartbeat = 15 * time.Second
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	// A client that stops reading must not keep a subscription or the output
	// owner alive during shutdown. Cancellation cannot interrupt a socket Write
	// by itself; use the actual response transport and join the callback before
	// returning, as ResponseController must not outlive this handler.
	interrupted := make(chan struct{})
	stopWrite := context.AfterFunc(ctx, func() {
		defer close(interrupted)
		_ = controller.SetWriteDeadline(time.Now())
	})
	defer func() {
		if !stopWrite() {
			<-interrupted
		}
	}()
	write := func(kind, data string) bool {
		if ctx.Err() != nil || subscription.ctx.Err() != nil {
			return false
		}
		if err := controller.SetWriteDeadline(time.Now().Add(15 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if _, err := io.WriteString(w, "event: "+kind+"\ndata: "+data+"\n\n"); err != nil {
			return false
		}
		if err := controller.Flush(); err != nil {
			return false
		}
		// Idle streams are allowed indefinitely. An expired write deadline cannot
		// be extended, so never leave the per-frame deadline armed between events.
		_ = controller.SetWriteDeadline(time.Time{})
		return true
	}
	if !write("ready", "{}") {
		return
	}
	checked := time.Now()
	idleUntil := checked.Add(heartbeat)
	timer := time.NewTimer(heartbeat)
	defer timer.Stop()
	for {
		deadline := checked.Add(heartbeat)
		if idleUntil.Before(deadline) {
			deadline = idleUntil
		}
		timer.Reset(time.Until(deadline))
		var message *playbackEvent
		var received bool
		select {
		case <-ctx.Done():
			return
		case <-subscription.ctx.Done():
			return
		case message = <-subscription.outputs:
			received = true
		case message = <-subscription.pending:
			if message == nil {
				return
			}
			received = true
		case <-timer.C:
		}
		if time.Since(checked) >= heartbeat {
			current, err := authenticate(ctx)
			if err != nil || current.User != actor.User {
				return
			}
			checked = time.Now()
		}
		if received {
			if !write("changed", message.data) {
				return
			}
			idleUntil = time.Now().Add(heartbeat)
		} else if !time.Now().Before(idleUntil) {
			if !write("heartbeat", "{}") {
				return
			}
			idleUntil = time.Now().Add(heartbeat)
		}
	}
}
