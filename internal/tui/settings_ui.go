package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/AmrUser-48/agy-open/internal/config"
)

func (u *UI) buildSettingsOverlay() *overlay {
	categories := config.SettingCategories()
	items := make([]string, 0, len(categories))
	values := make([]string, 0, len(categories))
	for _, category := range categories {
		hasSettings := false
		for _, field := range config.Settings() {
			if field.Category == category.ID {
				hasSettings = true
				break
			}
		}
		if !hasSettings {
			continue
		}
		items = append(items, category.Title)
		values = append(values, category.ID)
	}
	return &overlay{
		title:  "Configuration",
		items:  items,
		values: values,
		kind:   "settings",
		footer: " / search · j/k or ↑/↓ move · Enter open · Esc close",
	}
}

func (u *UI) buildSettingsCategoryOverlay(id string) *overlay {
	category, ok := config.SettingCategoryByID(id)
	if !ok {
		return &overlay{title: "Configuration", items: []string{"(unknown settings section)"}, kind: "info", footer: "Esc back"}
	}
	fields := config.Settings()
	items := make([]string, 0, len(fields))
	keys := make([]string, 0, len(fields))
	for _, field := range fields {
		if field.Category != id {
			continue
		}
		value, err := config.SettingValue(u.cfg, field.Key)
		if err != nil {
			value = "unavailable"
		}
		items = append(items, fmt.Sprintf("%-30s %s", field.Label, settingValueLabel(field, value)))
		keys = append(keys, field.Key)
	}
	return &overlay{
		title:      "Configuration › " + category.Title,
		items:      items,
		keys:       keys,
		settingKey: id,
		kind:       "settings-category",
		footer:     category.Description + " · / search · Enter edit · Esc back",
	}
}

func (u *UI) openSettingsGroup(id string) {
	u.pushOverlay(u.buildSettingsCategoryOverlay(id))
}

func (u *UI) selectSettingsOverlay(index int, ctx context.Context) {
	o := u.overlay
	if o == nil || index < 0 || index >= len(o.items) {
		return
	}
	switch o.kind {
	case "settings":
		if index < len(o.values) {
			u.openSettingsGroup(o.values[index])
		}
	case "settings-category":
		if len(o.values) > 0 {
			if index < len(o.values) {
				u.openSettingsGroup(o.values[index])
			}
		} else {
			u.changeSetting(index, ctx)
		}
	}
}

func settingValueLabel(field config.Setting, value string) string {
	switch field.Kind {
	case "bool":
		return onOff(value == "true")
	case "text-multiline":
		value = strings.ReplaceAll(value, "\n", " ↵ ")
		if value == "" {
			return "(empty)"
		}
	case "approval-rules":
		var rules []config.ApprovalRule
		if json.Unmarshal([]byte(value), &rules) == nil {
			if len(rules) == 0 {
				return "(none)"
			}
			return fmt.Sprintf("%d command prefixes", len(rules))
		}
	}
	if len([]rune(value)) > 52 {
		return string([]rune(value)[:49]) + "…"
	}
	return value
}
