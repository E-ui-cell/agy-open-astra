package session

import (
	"path/filepath"
	"strings"
)

// RecentPrompts returns recent user prompts in chronological order.
func RecentPrompts(limit int) ([]string, error) {
	entries, err := Recent(0)
	if err != nil {
		return nil, err
	}

	var sessions []Entry
	if limit > 0 && len(entries) > limit {
		sessions = entries[:limit]
	} else {
		sessions = entries
	}

	var prompts []string
	for i := len(sessions) - 1; i >= 0; i-- {
		// Session files are gzip or zstd compressed by default. Reading them
		// with a plain scanner returned no prompts at all, so cross-restart
		// history was empty for every default session.
		records, err := readSessionRecords(filepath.Clean(sessions[i].Path))
		if err != nil {
			continue
		}
		for _, m := range records {
			if m.Role != "user" {
				continue
			}
			prompt := strings.TrimSpace(m.Content)
			if prompt != "" && (len(prompts) == 0 || prompts[len(prompts)-1] != prompt) {
				prompts = append(prompts, prompt)
			}
		}
	}

	if limit > 0 && len(prompts) > limit {
		prompts = prompts[len(prompts)-limit:]
	}
	return prompts, nil
}
