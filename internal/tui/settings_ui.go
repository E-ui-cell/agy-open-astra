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
	items := []string{"All settings"}
	values := []string{"all"}
	searchTerms := []string{"all settings configuration every setting key label description category"}
	for _, category := range categories {
		hasSettings := category.ID == "tools"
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
		searchTerms = append(searchTerms, strings.Join([]string{
			category.ID, category.Title, category.Description,
		}, " "))
	}
	return &overlay{
		title:       "Configuration",
		items:       items,
		values:      values,
		searchTerms: searchTerms,
		kind:        "settings",
		footer:      "/ search · Enter open · All settings searches keys, labels, descriptions and categories · Esc close",
	}
}

func (u *UI) buildAllSettingsOverlay() *overlay {
	fields := config.Settings()
	categories := make(map[string]config.SettingCategory, len(config.SettingCategories()))
	for _, category := range config.SettingCategories() {
		categories[category.ID] = category
	}
	items := make([]string, 0, len(fields))
	keys := make([]string, 0, len(fields))
	searchTerms := make([]string, 0, len(fields))
	for _, field := range fields {
		value, err := config.SettingValue(u.cfg, field.Key)
		if err != nil {
			value = "unavailable"
		}
		category := categories[field.Category]
		items = append(items, fmt.Sprintf("%-30s %s", field.Label, settingValueLabel(field, value)))
		keys = append(keys, field.Key)
		searchTerms = append(searchTerms, strings.Join([]string{
			field.Key, field.Label, field.Description, field.Category, category.Title, category.Description,
		}, " "))
	}
	return &overlay{
		title:       "Configuration › All settings",
		items:       items,
		keys:        keys,
		searchTerms: searchTerms,
		kind:        "settings-category",
		footer:      "/ search · matches keys, labels, descriptions and categories · Enter edit · Esc back",
	}
}

func (u *UI) buildSettingsCategoryOverlay(id string) *overlay {
	category, ok := config.SettingCategoryByID(id)
	if !ok {
		return &overlay{title: "Configuration", items: []string{"(unknown settings section)"}, kind: "info", footer: "Esc back"}
	}
	if id == "tools" {
		return u.buildToolSettingsOverlay()
	}
	fields := config.Settings()
	items := make([]string, 0, len(fields))
	keys := make([]string, 0, len(fields))
	searchTerms := make([]string, 0, len(fields))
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
		searchTerms = append(searchTerms, strings.Join([]string{
			field.Key, field.Label, field.Description, field.Category, category.Title, category.Description,
		}, " "))
	}
	return &overlay{
		title:       "Configuration › " + category.Title,
		items:       items,
		keys:        keys,
		searchTerms: searchTerms,
		settingKey:  id,
		kind:        "settings-category",
		footer:      category.Description + " · / search · Enter edit · Esc back",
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
			switch o.values[index] {
			case "all":
				u.pushOverlay(u.buildAllSettingsOverlay())
			case "tools":
				u.pushOverlay(u.buildToolSettingsOverlay())
			default:
				u.openSettingsGroup(o.values[index])
			}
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
	label := value
	switch field.Kind {
	case "bool":
		label = onOff(value == "true")
	case "text-multiline":
		label = strings.ReplaceAll(value, "\n", " ↵ ")
		if label == "" {
			label = "(empty)"
		}
	case "approval-rules":
		var rules []config.ApprovalRule
		if json.Unmarshal([]byte(value), &rules) == nil {
			if len(rules) == 0 {
				label = "(none)"
			} else {
				label = fmt.Sprintf("%d command prefixes", len(rules))
			}
		}
	}
	if len([]rune(label)) > 44 {
		label = string([]rune(label)[:41]) + "…"
	}
	switch {
	case value == "":
		label += " · unset"
	case field.Default != "" && value == field.Default:
		label += " · default"
	}
	if field.RequiresRestart {
		label += " · restart"
	}
	return label
}
