package cmd

import (
	"reflect"
	"strings"
	"testing"

	"github.com/piotrwolkowski/tcli/config"
	"github.com/piotrwolkowski/tcli/internal/graph"
)

func TestInvitees(t *testing.T) {
	me := &graph.Me{ID: "me-id", UserPrincipalName: "Me@Example.com"}
	got := invitees([]string{" anna@example.com", "ANNA@example.com", "", "me@example.com", "me-id", "bob@example.com"}, me)
	want := []string{"anna@example.com", "bob@example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("invitees = %q, want %q", got, want)
	}
	if got := invitees([]string{"me@example.com"}, me); len(got) != 0 {
		t.Errorf("invitees of only yourself = %q, want none", got)
	}
}

func TestAnnouncement(t *testing.T) {
	got := announcement("proj-x", "19:abc@thread.v2", "")
	if !strings.Contains(got, "19:abc@thread.v2") || strings.Contains(got, "alias set") {
		t.Errorf("announcement without alias = %q", got)
	}
	got = announcement("proj-x", "19:abc@thread.v2", "px")
	if !strings.Contains(got, "tcli alias set px 19:abc@thread.v2") {
		t.Errorf("announcement with alias = %q", got)
	}
}

func TestSaveAliasRepointsAndKeepsOneAliasPerChat(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := config.SaveAliases(config.Aliases{"px": "19:old@thread.v2", "other": "19:new@thread.v2"}); err != nil {
		t.Fatal(err)
	}
	if err := saveAlias("px", "19:new@thread.v2"); err != nil {
		t.Fatalf("saveAlias: %v", err)
	}
	got, err := config.LoadAliases()
	if err != nil {
		t.Fatal(err)
	}
	want := config.Aliases{"px": "19:new@thread.v2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("aliases = %v, want %v", got, want)
	}
}

func TestChatsRejectsUnknownSubcommand(t *testing.T) {
	if err := chatsCmd.Args(chatsCmd, []string{"craete"}); err == nil {
		t.Error("tcli chats craete accepted")
	}
}
