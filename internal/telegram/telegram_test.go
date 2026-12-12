package telegram

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bropines/rdpanel/internal/events"
)

const testToken = "123456:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

type botAPI struct {
	mu   sync.Mutex
	got  []url.Values
	path []string
}

func (b *botAPI) server(t *testing.T, status int) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		b.mu.Lock()
		b.got = append(b.got, r.PostForm)
		b.path = append(b.path, r.URL.Path)
		b.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"ok":false,"description":"Bad Request: chat not found"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRunForwardsAlertsOnly(t *testing.T) {
	api := &botAPI{}
	srv := api.server(t, http.StatusOK)
	bus := events.NewBus(nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := New(Config{APIBase: srv.URL, Bus: bus, Resolve: func(context.Context) (string, string, string) { return testToken, "-100123", "" }})
	go svc.Run(ctx)
	time.Sleep(50 * time.Millisecond) // subscribed

	bus.Publish(events.HBBSHealth, events.Health{Component: "hbbs", Up: true}, events.Admins)
	bus.Publish(events.ApprovalChanged, events.Approval{ID: "a"}, events.Admins)
	bus.Publish(events.ApprovalRequested, events.Approval{ID: "a", Requester: "rdmcp", Level: "write", Summary: "fleet_exec: hostname",
		Targets: 3, URL: "https://panel.test/approvals?approval=a"}, events.Admins)

	deadline := time.Now().Add(2 * time.Second)
	for {
		api.mu.Lock()
		n := len(api.got)
		api.mu.Unlock()
		if n >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.got) != 1 {
		t.Fatalf("sent %d messages, want 1", len(api.got))
	}
	if api.path[0] != "/bot"+testToken+"/sendMessage" || api.got[0].Get("chat_id") != "-100123" || api.got[0].Has("message_thread_id") {
		t.Fatalf("request %s %v", api.path[0], api.got[0])
	}
	text := api.got[0].Get("text")
	for _, want := range []string{"rdmcp", "fleet_exec: hostname", "Devices: 3", "https://panel.test/approvals?approval=a"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q: %s", want, text)
		}
	}
}

func TestSendErrorsHideTheToken(t *testing.T) {
	api := &botAPI{}
	srv := api.server(t, http.StatusBadRequest)
	var logs strings.Builder
	svc := New(Config{APIBase: srv.URL, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	err := svc.Send(context.Background(), testToken, "1", "", "x")
	if err == nil || !strings.Contains(err.Error(), "chat not found") || strings.Contains(err.Error(), testToken) {
		t.Fatalf("err: %v", err)
	}
	// Unreachable API: the url.Error would carry the token.
	svc = New(Config{APIBase: "http://127.0.0.1:1"})
	err = svc.Send(context.Background(), testToken, "1", "", "x")
	if err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "AAAA") {
		t.Fatalf("err: %v", err)
	}
}

func TestSendToForumTopic(t *testing.T) {
	api := &botAPI{}
	srv := api.server(t, http.StatusOK)
	svc := New(Config{APIBase: srv.URL})
	if err := svc.Send(context.Background(), testToken, "-100123", "42", "x"); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.got) != 1 || api.got[0].Get("chat_id") != "-100123" || api.got[0].Get("message_thread_id") != "42" {
		t.Fatalf("request %v", api.got)
	}
}

func TestChineseNotifications(t *testing.T) {
	ev := events.Event{Data: events.RelayState{Name: "Tokyo", Health: "degraded"}}
	if got := format(ev, "zh"); got != "中继 Tokyo 的状态：性能下降" {
		t.Fatalf("relay: %q", got)
	}
	if got := TestMessage("zh"); !strings.Contains(got, "测试消息") {
		t.Fatalf("test message: %q", got)
	}

	api := &botAPI{}
	svc := New(Config{APIBase: api.server(t, http.StatusOK).URL})
	if err := svc.Send(context.Background(), testToken, "1", "", strings.Repeat("中", 1400)); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if got := api.got[0].Get("text"); len(got) != 3999 || !utf8.ValidString(got) {
		t.Fatalf("length %d, valid UTF-8 %t", len(got), utf8.ValidString(got))
	}
}

func TestFormat(t *testing.T) {
	if got := Format(events.Event{Data: events.Health{Component: "hbbr", Error: "timeout"}}); got != "hbbr is down: timeout" {
		t.Fatalf("health: %q", got)
	}
	if got := Format(events.Event{Data: events.RelayState{Name: "fra", Health: "offline"}}); got != "Relay fra is offline" {
		t.Fatalf("relay: %q", got)
	}
}
