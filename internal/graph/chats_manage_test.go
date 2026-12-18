package graph

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestValidateTopic(t *testing.T) {
	tests := []struct {
		topic   string
		wantErr string
	}{
		{"proj-x build", ""},
		{strings.Repeat("é", 250), ""},
		{"", "empty"},
		{"   ", "empty"},
		{strings.Repeat("a", 251), "longer than 250"},
		{"proj: x", "':'"},
	}
	for _, tt := range tests {
		err := ValidateTopic(tt.topic)
		if tt.wantErr == "" && err != nil {
			t.Errorf("ValidateTopic(%.20q) = %v, want nil", tt.topic, err)
		}
		if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
			t.Errorf("ValidateTopic(%.20q) = %v, want error containing %q", tt.topic, err, tt.wantErr)
		}
	}
}

func TestCreateGroupChat(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/chats" {
			t.Errorf("request = %s %s, want POST /chats", r.Method, r.URL.Path)
		}
		var body struct {
			ChatType string      `json:"chatType"`
			Topic    string      `json:"topic"`
			Members  []newMember `json:"members"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decoding body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.ChatType != "group" || body.Topic != "proj-x" {
			t.Errorf("chatType, topic = %q, %q; want group, proj-x", body.ChatType, body.Topic)
		}
		want := []string{
			"https://graph.microsoft.com/v1.0/users('me-id')",
			"https://graph.microsoft.com/v1.0/users('anna@example.com')",
			"https://graph.microsoft.com/v1.0/users('o''brien@example.com')",
		}
		if len(body.Members) != len(want) {
			t.Errorf("got %d members, want %d", len(body.Members), len(want))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for i, m := range body.Members {
			if m.User != want[i] {
				t.Errorf("member %d = %q, want %q", i, m.User, want[i])
			}
			if m.ODataType != "#microsoft.graph.aadUserConversationMember" || len(m.Roles) != 1 || m.Roles[0] != "owner" {
				t.Errorf("member %d = %+v, want an aadUserConversationMember owner", i, m)
			}
			if m.VisibleHistoryStart != "" {
				t.Errorf("member %d has visibleHistoryStartDateTime on create", i)
			}
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(t, w, map[string]any{"id": "19:new@thread.v2", "topic": "proj-x", "chatType": "group"})
	})

	chat, err := c.CreateGroupChat(context.Background(), "proj-x", "me-id", []string{"anna@example.com", "o'brien@example.com"})
	if err != nil {
		t.Fatalf("CreateGroupChat: %v", err)
	}
	if chat.ID != "19:new@thread.v2" || chat.ChatType != "group" {
		t.Errorf("chat = %+v", chat)
	}
}

func TestCreateGroupChatRejectsBadInputOffline(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	})
	if _, err := c.CreateGroupChat(context.Background(), "a:b", "me", []string{"x@example.com"}); err == nil {
		t.Error("topic with ':' accepted")
	}
	if _, err := c.CreateGroupChat(context.Background(), "ok", "me", nil); err == nil {
		t.Error("chat with no other members accepted")
	}
}

func TestCreateGroupChatNotRetriedOn503(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	if _, err := c.CreateGroupChat(context.Background(), "ok", "me", []string{"x@example.com"}); err == nil {
		t.Fatal("want error on 503")
	}
	if calls != 1 {
		t.Errorf("POST /chats sent %d times, want 1", calls)
	}
}

func TestCreateGroupChatMissingID(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		writeJSON(t, w, map[string]any{"topic": "ok"})
	})
	if _, err := c.CreateGroupChat(context.Background(), "ok", "me", []string{"x@example.com"}); err == nil {
		t.Error("response without an ID accepted")
	}
}

func TestAddChatMember(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.EscapedPath() != "/chats/19:abc@thread.v2/members" {
			t.Errorf("request = %s %s", r.Method, r.URL.EscapedPath())
		}
		var m newMember
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			t.Errorf("decoding body: %v", err)
		}
		if m.User != "https://graph.microsoft.com/v1.0/users('anna@example.com')" || m.Roles[0] != "owner" {
			t.Errorf("member = %+v", m)
		}
		if m.VisibleHistoryStart != "0001-01-01T00:00:00Z" {
			t.Errorf("visibleHistoryStartDateTime = %q, want all history", m.VisibleHistoryStart)
		}
		w.WriteHeader(http.StatusCreated)
	})
	if err := c.AddChatMember(context.Background(), "19:abc@thread.v2", "anna@example.com"); err != nil {
		t.Fatalf("AddChatMember: %v", err)
	}
}

func TestLeaveChat(t *testing.T) {
	var mu sync.Mutex
	var deleted []string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Query().Get("page") == "":
			writeJSON(t, w, map[string]any{
				"value":           []map[string]any{{"id": "m-anna", "userId": "anna-id"}},
				"@odata.nextLink": "http://" + r.Host + r.URL.Path + "?page=2",
			})
		case r.Method == "GET":
			writeJSON(t, w, map[string]any{"value": []map[string]any{{"id": "m/me", "userId": "me-id"}}})
		case r.Method == "DELETE":
			mu.Lock()
			deleted = append(deleted, r.URL.EscapedPath())
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	})

	if err := c.LeaveChat(context.Background(), "19:abc@thread.v2", "me-id"); err != nil {
		t.Fatalf("LeaveChat: %v", err)
	}
	if len(deleted) != 1 || deleted[0] != "/chats/19:abc@thread.v2/members/m%2Fme" {
		t.Errorf("deleted = %v, want the caller's membership on page 2", deleted)
	}

	err := c.LeaveChat(context.Background(), "19:abc@thread.v2", "stranger")
	if err == nil || !strings.Contains(err.Error(), "not a member") {
		t.Errorf("LeaveChat as non-member = %v, want not-a-member error", err)
	}
	if len(deleted) != 1 {
		t.Errorf("non-member leave sent a DELETE")
	}
}
