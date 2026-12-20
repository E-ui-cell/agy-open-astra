package tui

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/AmrUser-48/agy-open/internal/agent"
)

type completionTokenContext struct {
	command     string
	query       string
	start       int
	end         int
	argIndex    int
	previous    []string
	commandOnly bool
	mention     bool
	valid       bool
}

func (u *UI) completionTokenContext() completionTokenContext {
	input := u.input
	cursor := clamp(u.cursor, 0, len(input))
	if len(input) == 0 {
		return completionTokenContext{}
	}
	if input[0] != '/' {
		return mentionTokenContext(input, cursor)
	}

	start := cursor
	for start > 0 && !isCompletionSpace(input[start-1]) {
		start--
	}
	end := cursor
	for end < len(input) && !isCompletionSpace(input[end]) {
		end++
	}
	query := string(input[start:cursor])

	commandEnd := 0
	for commandEnd < len(input) && !isCompletionSpace(input[commandEnd]) {
		commandEnd++
	}
	if start == 0 && end <= commandEnd {
		return completionTokenContext{
			query:       query,
			start:       start,
			end:         end,
			argIndex:    -1,
			commandOnly: true,
			valid:       true,
		}
	}

	if commandEnd == 0 {
		return completionTokenContext{}
	}
	command := string(input[:commandEnd])
	if !strings.HasPrefix(command, "/") {
		return completionTokenContext{}
	}
	previousText := ""
	if start > commandEnd {
		previousText = string(input[commandEnd:start])
	}
	previous := strings.Fields(previousText)
	return completionTokenContext{
		command:  command,
		query:    query,
		start:    start,
		end:      end,
		argIndex: len(previous),
		previous: previous,
		mention:  mentionCommands[command] && strings.HasPrefix(query, "@"),
		valid:    true,
	}
}

func isCompletionSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n'
}

func (u *UI) completionCandidate(ctx completionTokenContext, value string) string {
	if !ctx.valid {
		return ""
	}
	return string(u.input[:ctx.start]) + value + string(u.input[ctx.end:])
}

func (u *UI) completionIsCommandToken() bool {
	ctx := u.completionTokenContext()
	return ctx.valid && ctx.commandOnly
}

// completionIsModelArgument identifies the first /model argument. Enter
// accepts its highlighted catalogue completion before dispatching the command.
func (u *UI) completionIsModelArgument() bool {
	ctx := u.completionTokenContext()
	return ctx.valid && ctx.command == "/model" && ctx.argIndex == 0
}

func prefixOrFuzzyRank(values []string, query string) []int {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		indices := make([]int, len(values))
		for index := range values {
			indices[index] = index
		}
		return indices
	}
	var prefixes []int
	for index, value := range values {
		if strings.HasPrefix(strings.ToLower(value), query) {
			prefixes = append(prefixes, index)
		}
	}
	if len(prefixes) > 0 {
		return prefixes
	}
	return fuzzyRank(values, query)
}

func (u *UI) completionCommandMatches(ctx completionTokenContext) []string {
	names := append([]string(nil), commandNames...)
	sort.Strings(names)
	ranked := prefixOrFuzzyRank(names, ctx.query)
	matches := make([]string, 0, len(ranked))
	for _, index := range ranked {
		if index >= 0 && index < len(names) {
			matches = append(matches, u.completionCandidate(ctx, names[index]))
		}
	}
	return matches
}

func (u *UI) completionArgumentMatches(ctx completionTokenContext, values []string) []string {
	indices := prefixOrFuzzyRank(values, ctx.query)
	matches := make([]string, 0, len(indices))
	seen := make(map[string]bool, len(indices))
	for _, index := range indices {
		if index >= 0 && index < len(values) && !seen[values[index]] {
			seen[values[index]] = true
			matches = append(matches, u.completionCandidate(ctx, values[index]))
		}
	}
	return matches
}

func (u *UI) completionModelMatches(ctx completionTokenContext) []string {
	type option struct {
		id    string
		label string
	}
	options := make([]option, 0, len(u.modelOptions))
	for _, model := range u.modelOptions {
		options = append(options, option{id: model.ID, label: model.Label()})
	}
	indices := make([]int, 0, len(options))
	scores := make([]int, len(options))
	for index, model := range options {
		scores[index] = fuzzyMatchScore(model.id+" "+model.label, ctx.query)
		if scores[index] >= 0 {
			indices = append(indices, index)
		}
	}
	sort.SliceStable(indices, func(i, j int) bool {
		return scores[indices[i]] > scores[indices[j]]
	})
	matches := make([]string, 0, len(indices))
	for _, index := range indices {
		matches = append(matches, u.completionCandidate(ctx, options[index].id))
	}
	return matches
}

func (u *UI) completionSessionMatches(ctx completionTokenContext) []string {
	if u.completionSessionCommand != ctx.command || !u.completionSessionLoaded {
		u.completionSessionCommand = ctx.command
		u.completionSessionEntries = nil
		if u.agent != nil {
			entries, err := u.agent.SessionList(24)
			if err == nil {
				u.completionSessionEntries = entries
			}
		}
		u.completionSessionLoaded = true
	}
	values := make([]string, 0, len(u.completionSessionEntries))
	for _, entry := range u.completionSessionEntries {
		id := strings.TrimSpace(entry.ID)
		if id != "" {
			values = append(values, id)
		}
	}
	return u.completionArgumentMatches(ctx, values)
}

func (u *UI) completionPluginValues() []string {
	if u.agent == nil {
		return nil
	}
	root := filepath.Join(u.agent.WorkspaceRoot(), ".agents", "plugins")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	values := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if name != "" && name[0] != '.' {
			values = append(values, name)
		}
	}
	return values
}

func (u *UI) completionRecoveryValues() []string {
	if u.agent == nil {
		return nil
	}
	recoveries, err := u.agent.TeamworkRecoveries()
	if err != nil {
		return nil
	}
	values := make([]string, 0, len(recoveries))
	for _, recovery := range recoveries {
		if strings.TrimSpace(recovery.ID) != "" {
			values = append(values, recovery.ID)
		}
	}
	return values
}

func (u *UI) completionPathValues(ctx completionTokenContext, directoriesOnly bool) []string {
	if u.agent == nil {
		return nil
	}
	return completePathEntries(u.agent.WorkspaceRoot(), ctx.query, directoriesOnly)
}
func (u *UI) dynamicArgumentCompletions(ctx completionTokenContext) []string {
	if ctx.mention {
		return u.completionMentionMatches(ctx)
	}
	switch ctx.command {
	case "/resume", "/conversation", "/switch":
		if ctx.argIndex == 0 {
			return u.completionSessionMatches(ctx)
		}
	case "/mcp":
		subcommands := []string{"add", "connect", "disable", "enable", "help", "list", "off", "on", "remove", "status", "tools"}
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, subcommands)
		}
		if ctx.argIndex == 1 && len(ctx.previous) > 0 {
			switch ctx.previous[0] {
			case "remove", "enable", "disable", "tools":
				if u.agent != nil {
					var names []string
					for _, status := range u.agent.MCPStatuses() {
						if name := strings.TrimSpace(status.Name); name != "" {
							names = append(names, name)
						}
					}
					return u.completionArgumentMatches(ctx, names)
				}
			case "add":
				return nil // The server name is user-defined.
			}
		}
		if ctx.argIndex == 2 && len(ctx.previous) > 1 && ctx.previous[0] == "add" {
			return u.completionArgumentMatches(ctx, u.completionPathValues(ctx, false))
		}
	case "/agent":
		if ctx.argIndex == 0 {
			if u.agent == nil {
				return nil
			}
			values := []string{"create"}
			for _, role := range u.agent.Roles() {
				values = append(values, role.Name)
			}
			return u.completionArgumentMatches(ctx, values)
		}
	case "/system-prompt":
		if ctx.argIndex == 0 {
			profiles, err := agent.ListSystemPromptProfiles()
			if err == nil {
				return u.completionArgumentMatches(ctx, profiles)
			}
		}
	case "/model":
		if ctx.argIndex == 0 {
			return u.completionModelMatches(ctx)
		}
	case "/effort":
		if ctx.argIndex == 0 {
			values := []string{"default", "none", "minimal", "low", "medium", "high", "xhigh", "max"}
			supported := make([]string, 0, len(values))
			for _, value := range values {
				if u.agent == nil || u.supportsEffort(value) {
					supported = append(supported, value)
				}
			}
			return u.completionArgumentMatches(ctx, supported)
		}
	case "/temperature":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, []string{"0", "0.2", "0.5", "0.7", "1", "1.5", "2", "default"})
		}
	case "/verbose":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, []string{"tools", "nvidia", "gemini", "status"})
		}
		if ctx.argIndex == 1 && len(ctx.previous) > 0 {
			switch ctx.previous[0] {
			case "tools", "nvidia", "gemini":
				return u.completionArgumentMatches(ctx, []string{"on", "off"})
			}
		}
	case "/max-turns":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, []string{"0", "5", "10", "20", "25", "50", "100", "200", "500"})
		}
	case "/permissions":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, permissionModeNames)
		}
	case "/statusline":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, []string{"toggle", "on", "enable", "off", "disable", "help"})
		}
	case "/shell":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, []string{"auto", "cmd", "powershell", "pwsh", "bash"})
		}

	case "/title":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, []string{"on", "off"})
		}
	case "/theme":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, tuiColorSchemes)
		}
	case "/sandbox":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, []string{"status", "on", "off"})
		}

	case "/teamwork-recover":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, u.completionRecoveryValues())
		}
	case "/open":
		if ctx.argIndex == 0 {
			return u.completionArgumentMatches(ctx, u.completionPathValues(ctx, false))
		}

	}
	return nil
}
