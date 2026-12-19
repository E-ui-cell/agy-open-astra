package tui

import "strings"

func thoughtPreview(text string) string {
	first := strings.TrimSpace(strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")[0])
	if first == "" {
		first = "Reasoning summary"
	}
	if len([]rune(first)) > 64 {
		first = string([]rune(first)[:61]) + "…"
	}
	return "◇ Thought summary · " + first + "  (/thoughts to expand)"
}

func (u *UI) setThoughtDetails(argument string) {
	argument = strings.ToLower(strings.TrimSpace(argument))
	switch argument {
	case "on", "show", "expand":
		u.showThoughtDetails = true
	case "off", "hide", "collapse":
		u.showThoughtDetails = false
	case "":
		u.showThoughtDetails = !u.showThoughtDetails
	default:
		u.notifyMessage("error", "usage: /thoughts [on|off]")
		return
	}
	state := "collapsed"
	if u.showThoughtDetails {
		state = "expanded"
	}
	if u.lineMode {
		u.notifyMessage("info", "Thought summaries are now "+state+". Existing scrollback cannot be redrawn; new summaries use this setting.")
		return
	}
	u.visualCacheValid = false
	u.render()
}

func (u *UI) transcriptMessageLines(line message, cols int) []string {
	if line.kind == "thought" && !u.showThoughtDetails {
		line.text = thoughtPreview(line.text)
	}
	return renderedMessageLines(line.kind, line.text, cols, u.col)
}
