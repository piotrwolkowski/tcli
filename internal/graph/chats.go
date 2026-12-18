package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

type Chat struct {
	ID       string       `json:"id"`
	Topic    string       `json:"topic"`
	ChatType string       `json:"chatType"`
	Members  []ChatMember `json:"members"`
}

type ChatMember struct {
	// ID is the membership ID (needed to remove the member), not the user ID.
	ID          string `json:"id,omitempty"`
	UserID      string `json:"userId"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
}

type chatsResponse struct {
	Value    []Chat `json:"value"`
	NextLink string `json:"@odata.nextLink"`
}

type membersResponse struct {
	Value    []ChatMember `json:"value"`
	NextLink string       `json:"@odata.nextLink"`
}

func (c *Client) ListChatMembers(ctx context.Context, chatID string) ([]ChatMember, error) {
	var members []ChatMember
	path := "/chats/" + url.PathEscape(chatID) + "/members"

	for path != "" {
		var result membersResponse
		if err := c.getJSON(ctx, path, &result); err != nil {
			return nil, err
		}
		members = append(members, result.Value...)
		path = result.NextLink
	}

	return members, nil
}

func (c *Client) ListChats(ctx context.Context) ([]Chat, error) {
	var allChats []Chat
	path := "/me/chats?$expand=members&$top=50"

	for path != "" {
		var result chatsResponse
		if err := c.getJSON(ctx, path, &result); err != nil {
			return nil, err
		}
		allChats = append(allChats, result.Value...)
		// nextLink is an absolute URL; do() uses it as-is.
		path = result.NextLink
	}

	return allChats, nil
}

func ChatDisplayName(chat Chat) string {
	if chat.Topic != "" {
		return chat.Topic
	}
	var names []string
	for _, m := range chat.Members {
		if m.DisplayName != "" {
			names = append(names, m.DisplayName)
		}
	}
	if len(names) > 0 {
		return strings.Join(names, ", ")
	}
	return "(unnamed)"
}

// maxTopicLen is Graph's limit on a chat topic, in characters.
const maxTopicLen = 250

// ValidateTopic checks a group chat topic against Graph's rules: non-empty,
// at most 250 characters and without ':'.
func ValidateTopic(topic string) error {
	switch {
	case strings.TrimSpace(topic) == "":
		return fmt.Errorf("chat topic cannot be empty")
	case utf8.RuneCountInString(topic) > maxTopicLen:
		return fmt.Errorf("chat topic is longer than %d characters", maxTopicLen)
	case strings.Contains(topic, ":"):
		return fmt.Errorf("chat topic cannot contain ':'")
	}
	return nil
}

// userBind is the OData reference to a user by ID or user principal name.
// It always names the real Graph endpoint, since Graph resolves it itself.
func userBind(user string) string {
	return defaultBaseURL + "/users('" + strings.ReplaceAll(user, "'", "''") + "')"
}

type newMember struct {
	ODataType string   `json:"@odata.type"`
	User      string   `json:"user@odata.bind"`
	Roles     []string `json:"roles"`
	// VisibleHistoryStart is only sent when adding to an existing chat.
	VisibleHistoryStart string `json:"visibleHistoryStartDateTime,omitempty"`
}

func owner(user string) newMember {
	return newMember{
		ODataType: "#microsoft.graph.aadUserConversationMember",
		User:      userBind(user),
		Roles:     []string{"owner"},
	}
}

// CreateGroupChat creates a group chat named topic with the signed-in user
// (meID) and others (user IDs or UPNs in the same tenant), all as owners.
// Requires Chat.Create.
func (c *Client) CreateGroupChat(ctx context.Context, topic, meID string, others []string) (*Chat, error) {
	if err := ValidateTopic(topic); err != nil {
		return nil, err
	}
	if len(others) == 0 {
		return nil, fmt.Errorf("a chat needs at least one other member")
	}

	// The creator must be listed too.
	members := []newMember{owner(meID)}
	for _, u := range others {
		members = append(members, owner(u))
	}
	data, err := json.Marshal(map[string]any{
		"chatType": "group",
		"topic":    topic,
		"members":  members,
	})
	if err != nil {
		return nil, fmt.Errorf("marshalling chat: %w", err)
	}

	// POSTs are never retried on 503/504, so a timed-out create can't make two chats.
	resp, err := c.do(ctx, "POST", "/chats", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	var chat Chat
	if err := decodeJSON(resp, &chat); err != nil {
		return nil, err
	}
	if chat.ID == "" {
		return nil, fmt.Errorf("Graph returned no chat ID")
	}
	return &chat, nil
}

// AddChatMember adds user (a user ID or UPN in the same tenant) to a chat as
// an owner who can see the whole chat history. Requires ChatMember.ReadWrite.
func (c *Client) AddChatMember(ctx context.Context, chatID, user string) error {
	m := owner(user)
	m.VisibleHistoryStart = "0001-01-01T00:00:00Z" // all history
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("marshalling member: %w", err)
	}
	resp, err := c.do(ctx, "POST", "/chats/"+url.PathEscape(chatID)+"/members", bytes.NewReader(data))
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// LeaveChat removes the signed-in user (meID) from a chat. The chat and its
// history remain for the other members; deleting a chat needs a Teams admin.
// Requires ChatMember.ReadWrite.
func (c *Client) LeaveChat(ctx context.Context, chatID, meID string) error {
	members, err := c.ListChatMembers(ctx, chatID)
	if err != nil {
		return err
	}
	for _, m := range members {
		if m.UserID != meID {
			continue
		}
		if m.ID == "" {
			return fmt.Errorf("Graph returned no membership ID for you in this chat")
		}
		path := "/chats/" + url.PathEscape(chatID) + "/members/" + url.PathEscape(m.ID)
		resp, err := c.do(ctx, "DELETE", path, nil)
		if err != nil {
			return err
		}
		resp.Body.Close()
		return nil
	}
	return fmt.Errorf("you are not a member of this chat")
}
