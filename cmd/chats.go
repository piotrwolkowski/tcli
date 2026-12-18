package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/piotrwolkowski/tcli/config"
	"github.com/piotrwolkowski/tcli/internal/graph"
	"github.com/spf13/cobra"
)

var chatsJSON bool

var chatsCmd = &cobra.Command{
	Use:   "chats",
	Short: "List your Teams chats; create, add people to and leave project chats",
	Args:  cobra.NoArgs,
	RunE:  runChats,
}

var chatsCreateCmd = &cobra.Command{
	Use:   "create --topic <topic> --member <email> [--member <email>...]",
	Short: "Create a group chat for a project",
	Long: `Create a group chat named --topic with you and the given members (email
addresses or user principal names of people in your tenant). Everyone is an
owner. The chat ID is printed; --alias saves it under a local alias.

--message posts a first message in the new chat. --announce (repeatable) sends
the chat ID to another chat, such as your DM with a person, so their agent can
pick the new chat up:

  tcli chats create --topic "proj-x build" -m anna@example.com \
      --alias proj-x --announce anna-dm

The members see the chat in Teams once a message is posted in it.`,
	Args: cobra.NoArgs,
	RunE: runChatsCreate,
}

var chatsAddCmd = &cobra.Command{
	Use:   "add <chat-id-or-alias> <email>...",
	Short: "Add people to a chat (they see its full history)",
	Args:  cobra.MinimumNArgs(2),
	RunE:  runChatsAdd,
}

var chatsLeaveCmd = &cobra.Command{
	Use:   "leave <chat-id-or-alias>",
	Short: "Leave a chat and remove its local alias",
	Long: `Leave a chat: you are removed from its members and its local alias is
deleted. The chat and its history remain for the other members; only a Teams
administrator can delete a chat.`,
	Args: cobra.ExactArgs(1),
	RunE: runChatsLeave,
}

var (
	createTopic    string
	createMembers  []string
	createAlias    string
	createMessage  string
	createAnnounce []string
	createJSON     bool
)

func init() {
	chatsCmd.Flags().BoolVar(&chatsJSON, "json", false, "output as JSON")
	chatsCreateCmd.Flags().StringVar(&createTopic, "topic", "", "chat name (required; up to 250 characters, no ':')")
	chatsCreateCmd.Flags().StringArrayVarP(&createMembers, "member", "m", nil, "email of a person to add (repeatable, at least one)")
	chatsCreateCmd.Flags().StringVar(&createAlias, "alias", "", "save the new chat under this alias")
	chatsCreateCmd.Flags().StringVar(&createMessage, "message", "", "post this first message in the new chat")
	chatsCreateCmd.Flags().StringArrayVar(&createAnnounce, "announce", nil, "send the new chat's ID to this chat ID or alias (repeatable)")
	chatsCreateCmd.Flags().BoolVar(&createJSON, "json", false, "output the created chat as JSON")
	_ = chatsCreateCmd.MarkFlagRequired("topic")
	_ = chatsCreateCmd.MarkFlagRequired("member")
	chatsCmd.AddCommand(chatsCreateCmd, chatsAddCmd, chatsLeaveCmd)
	rootCmd.AddCommand(chatsCmd)
}

func runChats(cmd *cobra.Command, args []string) error {
	client := graph.NewClient()
	chats, err := client.ListChats(cmd.Context())
	if err != nil {
		return err
	}

	if chatsJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(chats)
	}

	aliases, _ := config.LoadAliases()

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ALIAS\tCHAT ID\tTYPE\tNAME")
	for _, chat := range chats {
		name := graph.ChatDisplayName(chat)
		alias := aliases.AliasFor(chat.ID)
		if alias == "" {
			alias = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", alias, chat.ID, chat.ChatType, name)
	}
	return w.Flush()
}

func runChatsCreate(cmd *cobra.Command, args []string) error {
	// Check everything that can be checked offline before creating anything.
	if err := graph.ValidateTopic(createTopic); err != nil {
		return err
	}
	if createAlias != "" && looksLikeChatID(createAlias) {
		return fmt.Errorf("alias %q looks like a chat ID — pick a short name", createAlias)
	}
	announceIDs := make([]string, len(createAnnounce))
	for i, a := range createAnnounce {
		id, err := resolveChat(a)
		if err != nil {
			return fmt.Errorf("--announce: %w", err)
		}
		announceIDs[i] = id
	}

	ctx := cmd.Context()
	client := graph.NewClient()
	me, err := client.Me(ctx)
	if err != nil {
		return fmt.Errorf("fetching current user: %w", err)
	}
	others := invitees(createMembers, me)
	if len(others) == 0 {
		return fmt.Errorf("give at least one --member other than yourself")
	}

	chat, err := client.CreateGroupChat(ctx, createTopic, me.ID, others)
	if err != nil {
		return err
	}
	if !createJSON {
		fmt.Printf("Created chat %q: %s\n", createTopic, chat.ID)
	}

	// The chat exists from here on: failures name it so it isn't lost.
	created := func(err error) error {
		return fmt.Errorf("chat %s was created, but %w", chat.ID, err)
	}
	if createAlias != "" {
		if err := saveAlias(createAlias, chat.ID); err != nil {
			return created(err)
		}
		if !createJSON {
			fmt.Printf("Alias %q → %s\n", createAlias, chat.ID)
		}
	}
	if createMessage != "" {
		if _, err := client.SendMessage(ctx, chat.ID, createMessage, false); err != nil {
			return created(fmt.Errorf("posting the first message failed: %w", err))
		}
	}
	note := announcement(createTopic, chat.ID, createAlias)
	for i, id := range announceIDs {
		if _, err := client.SendMessage(ctx, id, note, false); err != nil {
			return created(fmt.Errorf("announcing it to %s failed: %w", createAnnounce[i], err))
		}
		if !createJSON {
			fmt.Printf("Announced to %s\n", createAnnounce[i])
		}
	}

	if createJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(chat)
	}
	return nil
}

// invitees returns the --member values without blanks, duplicates
// (case-insensitively) and the signed-in user, who is always added.
func invitees(members []string, me *graph.Me) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range members {
		m = strings.TrimSpace(m)
		key := strings.ToLower(m)
		if m == "" || seen[key] || strings.EqualFold(m, me.UserPrincipalName) || strings.EqualFold(m, me.ID) {
			continue
		}
		seen[key] = true
		out = append(out, m)
	}
	return out
}

// announcement is the message --announce sends: it carries the chat ID and,
// with an alias, the command that saves it on the other side.
func announcement(topic, chatID, alias string) string {
	s := fmt.Sprintf("Project chat %q created. Chat ID: %s", topic, chatID)
	if alias != "" {
		s += fmt.Sprintf(" — save it with: tcli alias set %s %s", alias, chatID)
	}
	return s
}

func saveAlias(name, chatID string) error {
	aliases, err := config.LoadAliases()
	if err != nil {
		return err
	}
	if prev, ok := aliases[name]; ok && prev != chatID {
		fmt.Fprintf(os.Stderr, "Alias %q pointed at %s; it now points at the new chat.\n", name, prev)
	}
	aliases.SetAlias(name, chatID)
	return config.SaveAliases(aliases)
}

func runChatsAdd(cmd *cobra.Command, args []string) error {
	chatID, err := resolveChat(args[0])
	if err != nil {
		return err
	}
	client := graph.NewClient()
	var errs []error
	for _, user := range args[1:] {
		if err := client.AddChatMember(cmd.Context(), chatID, user); err != nil {
			errs = append(errs, fmt.Errorf("adding %s: %w", user, err))
			continue
		}
		fmt.Printf("Added %s\n", user)
	}
	return errors.Join(errs...)
}

func runChatsLeave(cmd *cobra.Command, args []string) error {
	chatID, err := resolveChat(args[0])
	if err != nil {
		return err
	}
	client := graph.NewClient()
	me, err := client.Me(cmd.Context())
	if err != nil {
		return fmt.Errorf("fetching current user: %w", err)
	}
	if err := client.LeaveChat(cmd.Context(), chatID, me.ID); err != nil {
		return err
	}
	fmt.Printf("Left chat %s\n", chatID)

	aliases, err := config.LoadAliases()
	if err != nil {
		return err
	}
	if name := aliases.AliasFor(chatID); name != "" {
		delete(aliases, name)
		if err := config.SaveAliases(aliases); err != nil {
			return err
		}
		fmt.Printf("Removed alias %q\n", name)
	}
	return nil
}
