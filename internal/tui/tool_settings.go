package tui

import (
	"fmt"
	"strings"

	"github.com/AmrUser-48/agy-open/internal/config"
)

type toolSwitchOption struct {
	name  string
	group string
	label string
	desc  string
}

var builtInToolSwitches = []toolSwitchOption{
	{name: "list_files", group: "files", label: "List files", desc: "List workspace directory entries."},
	{name: "find_files", group: "files", label: "Find files", desc: "Find files recursively with glob filters and pagination."},
	{name: "read_file", group: "files", label: "Read file", desc: "Read a bounded UTF-8 text range."},
	{name: "write_file", group: "files", label: "Write file", desc: "Create or replace a UTF-8 text file."},
	{name: "edit_file", group: "files", label: "Edit file", desc: "Replace exact text in a file."},
	{name: "search", group: "search", label: "Search files", desc: "Search workspace text using a regular expression."},
	{name: "shell", group: "shell", label: "Shell command", desc: "Run a command using the configured shell backend."},
	{name: "web_search", group: "web", label: "Web search", desc: "Search public web pages."},
	{name: "web_fetch", group: "web", label: "Web fetch", desc: "Fetch public HTTPS pages."},
	{name: "research", group: "web", label: "Grounded research", desc: "Delegate to the configured grounded research provider."},
	{name: "mcp_search_tools", group: "mcp", label: "MCP tool discovery", desc: "Discover and activate configured remote MCP tools."},
	{name: "read_tool_output", group: "artifacts", label: "Read tool output", desc: "Read a previously captured large tool result."},
	{name: "search_tool_output", group: "artifacts", label: "Search tool output", desc: "Search previously captured tool output."},
}

var toolGroupLabels = map[string]string{
	"files": "File operations",
	"search": "Search",
	"shell": "Shell",
	"web": "Web and research",
	"mcp": "MCP integrations",
	"artifacts": "Tool output artifacts",
}

func (u *UI) buildToolSettingsOverlay() *overlay {
	cfg := u.agent.Config()
	var items, values []string
	for _, group := range config.KnownToolGroups() {
		groupDisabled := false
		for _, disabled := range cfg.DisabledToolGroups {
			if strings.EqualFold(strings.TrimSpace(disabled), group) {
				groupDisabled = true
				break
			}
		}
	state := "enabled"
		if groupDisabled {
			state = "disabled"
		} else if group == "mcp" && !cfg.MCPEnabled {
			state = "MCP master off"
		}
		items = append(items, fmt.Sprintf("%-28s %s", toolGroupLabels[group], state))
		values = append(values, "group:"+group)
		for _, option := range builtInToolSwitches {
			if option.group != group {
				continue
			}
			toolState := "enabled"
			if groupDisabled {
				toolState = "group disabled"
			} else if group == "mcp" && !cfg.MCPEnabled {
				toolState = "MCP master off"
			} else if cfg.ToolDisabled(option.name) {
				toolState = "disabled"
			}
			items = append(items, fmt.Sprintf("  %-26s %s", option.label, toolState))
			values = append(values, "tool:"+option.name)
		}
	}
	return &overlay{
		title:  "Tools",
		items:  items,
		values: values,
		kind:   "tools",
		footer: "/ search · Enter toggle · group switches override individual switches · Esc close",
	}
}

func (u *UI) openToolSettings() {
	u.overlay = u.buildToolSettingsOverlay()
}

func (u *UI) toggleToolSetting(index int) {
	o := u.overlay
	if o == nil || index < 0 || index >= len(o.values) {
		return
	}
	action := o.values[index]
	var err error
	if strings.HasPrefix(action, "group:") {
		group := strings.TrimPrefix(action, "group:")
		disabled := false
		for _, current := range u.cfg.DisabledToolGroups {
			if strings.EqualFold(strings.TrimSpace(current), group) {
				disabled = true
				break
			}
		}
		err = u.agent.SetToolGroupEnabled(group, disabled)
	} else if strings.HasPrefix(action, "tool:") {
		name := strings.TrimPrefix(action, "tool:")
		group := config.ToolGroupForName(name)
		for _, current := range u.cfg.DisabledToolGroups {
			if strings.EqualFold(strings.TrimSpace(current), group) {
				u.notifyMessage("warning", "Enable the "+toolGroupLabels[group]+" group before enabling an individual tool.")
				return
			}
		}
		err = u.agent.SetToolEnabled(name, u.cfg.ToolDisabled(name))
	}
	if err != nil {
		u.notifyMessage("error", "Could not update tool switch: "+err.Error())
		return
	}
	u.cfg = u.agent.Config()
	u.overlay = u.buildToolSettingsOverlay()
	u.overlay.index = clamp(index, 0, len(u.overlay.items)-1)
}
