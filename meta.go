package main

import "net/http"

// NavItem is one entry of the shared navigation rendered by the dashboard and
// the secondary pages.
type NavItem struct {
	Key   string `json:"key"`
	Href  string `json:"href"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
}

// MetaResponse is what GET /api/meta returns and what /api/dashboard-state
// embeds under "meta".  The frontend uses it to render the task registry and
// navigation without any hard-coded lists.
type MetaResponse struct {
	Version        string           `json:"version"`
	Tasks          []TaskDefinition `json:"tasks"`
	HeroReturnDays int              `json:"hero_return_days"`
	Nav            []NavItem        `json:"nav"`
}

func metaResponse() MetaResponse {
	return MetaResponse{
		Version:        appVersion,
		Tasks:          taskSnapshot(),
		HeroReturnDays: HeroReturnDays,
		Nav: []NavItem{
			{Key: "dashboard", Href: "/", Label: "主面板", Icon: "dashboard"},
			{Key: "accounts", Href: "/accounts", Label: "角色列表", Icon: "users"},
			{Key: "hero-return", Href: "/hero-return", Label: "英雄回归", Icon: "heart"},
			{Key: "history", Href: "/history", Label: "历史记录", Icon: "history"},
			{Key: "groups", Href: "/groups", Label: "分组管理", Icon: "folder"},
			{Key: "days-tracker", Href: "/days-tracker", Label: "萌芽计划", Icon: "sprout"},
		},
	}
}

func (a *App) handleMeta(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, metaResponse())
}
