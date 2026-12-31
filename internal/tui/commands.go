package tui

import "sort"

// SlashCommand describes a top-level command for command pickers in other
// interfaces. The terminal dispatcher remains the source of truth for names
// and user-facing descriptions.
type SlashCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SlashCommandCatalog returns a sorted copy of the terminal command catalog.
func SlashCommandCatalog() []SlashCommand {
	names := append([]string(nil), commandNames...)
	sort.Strings(names)
	commands := make([]SlashCommand, 0, len(names))
	for _, name := range names {
		commands = append(commands, SlashCommand{Name: name, Description: commandDescription[name]})
	}
	return commands
}
