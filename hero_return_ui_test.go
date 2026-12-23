package main

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// heroUIAsset fetches an embedded hero-return resource through the real router,
// so these checks also prove the edited files are actually embedded and served.
func heroUIAsset(t *testing.T, h http.Handler, target string) string {
	t.Helper()
	rec := doJSON(t, h, "GET", target, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", target, rec.Code, rec.Body.String())
	}
	if rec.Body.Len() == 0 {
		t.Fatalf("GET %s returned an empty body", target)
	}
	return rec.Body.String()
}

func heroUIMustContain(t *testing.T, what, body string, needles ...string) {
	t.Helper()
	for _, needle := range needles {
		if !strings.Contains(body, needle) {
			t.Fatalf("%s missing %q", what, needle)
		}
	}
}

// TestHeroReturnUIAccountContract locks in the user-facing contract for showing
// the 「账号」 label (stored in accounts.notes, formerly 「备注」) on /hero-return:
//   - tracking cards show the account prominently (or 「账号未填」 when empty);
//   - the top reminder chips, the 「开始卡回归」 list and the 3+3+6 planner
//     items/chips/pending list all carry the account as well;
//   - search, placeholder and empty state all cover accounts;
//   - stateSignature watches notes so an edit in the role list repaints this page;
//   - styles exist for light/dark themes and small screens.
func TestHeroReturnUIAccountContract(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()

	page := heroUIAsset(t, h, "/hero-return")
	heroUIMustContain(t, "hero-return.html", page,
		`id="startSearch"`,
		`placeholder="搜索角色名 / 账号 / 服务器…"`,
		`aria-label="搜索未追踪的角色、账号或服务器"`,
	)
	if strings.Contains(page, `placeholder="搜索角色名 / 服务器…"`) {
		t.Fatalf("hero-return.html still has the old placeholder that only searches names/servers")
	}

	heroJS := heroUIAsset(t, h, "/assets/hero-return.js")
	heroUIMustContain(t, "assets/hero-return.js", heroJS,
		// Missing accounts must never render as blank.
		"账号未填",
		"该角色还没有填写账号，可在角色列表的「账号」列补充",
		// Tracking cards get a dedicated account row (label + value / empty state).
		"manual-card__account",
		"manual-card__account-value",
		"manual-card__account-empty",
		"data-hero-note",
		// Top reminder chips, untracked list and the planner pending list.
		"hero-name-chip__account",
		"start-item__account",
		"combo-pending__account",
		// Search-empty copy stays in sync with the new placeholder.
		"试试角色名、账号或服务器名",
	)

	// stateSignature must include the raw notes value; otherwise editing only the
	// 「账号」 in the role list would leave this page stale until a reload.
	sigRe := regexp.MustCompile(`(?s)function stateSignature\(\) \{.*?\n    \}`)
	sig := sigRe.FindString(heroJS)
	if sig == "" {
		t.Fatalf("stateSignature() not found in assets/hero-return.js")
	}
	if !strings.Contains(sig, "a.notes") {
		t.Fatalf("stateSignature() must include a.notes so account-label edits refresh /hero-return:\n%s", sig)
	}

	// The untracked search must include accounts.notes (not only name + server).
	panelRe := regexp.MustCompile(`(?s)function renderStartPanel\(\) \{.*?\n    \}`)
	panel := panelRe.FindString(heroJS)
	if panel == "" {
		t.Fatalf("renderStartPanel() not found in assets/hero-return.js")
	}
	if !strings.Contains(panel, "accountNote(a)") {
		t.Fatalf("renderStartPanel() must search untracked roles by accountNote(a) (accounts.notes):\n%s", panel)
	}
	if !strings.Contains(panel, ".toLowerCase()") {
		t.Fatalf("renderStartPanel() account search must stay case-insensitive")
	}

	comboJS := heroUIAsset(t, h, "/assets/hero-combo.js")
	heroUIMustContain(t, "assets/hero-combo.js", comboJS,
		"账号未填",
		"该角色还没有填写账号，可在角色列表的「账号」列补充",
		"comboAccountNote",
		"combo-chip__account",
		"combo-item__account",
	)

	// comboNameChip feeds the due alert, Sunday-only lists and only-once list.
	chipRe := regexp.MustCompile(`(?s)function comboNameChip\(account, extra\) \{.*?\n    \}`)
	chip := chipRe.FindString(comboJS)
	if chip == "" {
		t.Fatalf("comboNameChip() not found in assets/hero-combo.js")
	}
	heroUIMustContain(t, "comboNameChip()", chip, "comboAccountNote", "combo-chip__account")

	// comboItemHtml renders every tracked 3+3+6 planner entry.
	itemRe := regexp.MustCompile(`(?s)function comboItemHtml\(entry, nowMs\) \{.*?\n    \}`)
	item := itemRe.FindString(comboJS)
	if item == "" {
		t.Fatalf("comboItemHtml() not found in assets/hero-combo.js")
	}
	heroUIMustContain(t, "comboItemHtml()", item, "comboAccountNote", "combo-item__account")

	css := heroUIAsset(t, h, "/assets/hero-return.css")
	heroUIMustContain(t, "assets/hero-return.css", css,
		".manual-card__account {",
		".manual-card__account-value {",
		".manual-card__account-empty {",
		".hero-name-chip__account {",
		".start-item__account {",
		".combo-chip__account {",
		".combo-item__account {",
		".combo-pending__account {",
		// Dark-theme overrides exist for every themed surface (theme.css loads after
		// hero-return.css, so these must be explicit html[data-theme="dark"] rules).
		`html[data-theme="dark"] .manual-card__account {`,
		`html[data-theme="dark"] .manual-card.is-ready .manual-card__account {`,
		`html[data-theme="dark"] .hero-name-chip__account {`,
		`html[data-theme="dark"] .start-item__account-label {`,
		`html[data-theme="dark"] .combo-chip__account {`,
		`html[data-theme="dark"] .combo-item__account-label {`,
		`html[data-theme="dark"] .combo-pending__account {`,
		"@media (max-width: 520px)",
	)
}

// TestHeroReturnAPIExposesAccountNotes verifies the data behind the 「账号」 UI
// label: GET /api/accounts exposes accounts.notes as-is (including an empty
// string for unfilled accounts, which the page renders as 「账号未填」), and
// editing that label neither needs nor disturbs the hero-return tracker state.
func TestHeroReturnAPIExposesAccountNotes(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()

	const noted = "微信主号 A&B <测试>"
	for _, body := range []string{
		`{"account_name":"有账号的角色","notes":"微信主号 A&B <测试>"}`,
		`{"account_name":"没账号的角色"}`,
	} {
		rec := doJSON(t, h, "POST", "/api/accounts", body)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/accounts %s = %d: %s", body, rec.Code, rec.Body.String())
		}
	}

	// Start a tracker so we can prove a later account-label edit keeps it intact.
	rec := doJSON(t, h, "POST", "/api/hero-return/manual", `{"account_name":"有账号的角色","action":"start"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("start hero return = %d: %s", rec.Code, rec.Body.String())
	}

	accountsByNotes := func() (map[string]string, map[string]any) {
		t.Helper()
		rec := doJSON(t, h, "GET", "/api/accounts", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/accounts = %d: %s", rec.Code, rec.Body.String())
		}
		notes := map[string]string{}
		raw := map[string]any{}
		for _, row := range mustArray(t, decodeJSONAny(t, rec), "accounts") {
			m := mustObject(t, row, "account")
			name := mustStr(t, m, "account_name")
			notes[name] = mustStr(t, m, "notes")
			raw[name] = m
		}
		return notes, raw
	}

	notes, raw := accountsByNotes()
	if got := notes["有账号的角色"]; got != noted {
		t.Fatalf("notes for 有账号的角色 = %q, want %q", got, noted)
	}
	if got, ok := notes["没账号的角色"]; !ok || got != "" {
		t.Fatalf("notes for 没账号的角色 = %q (present=%v), want an empty string so the UI shows 账号未填", got, ok)
	}
	startedBefore := mustStr(t, mustObject(t, raw["有账号的角色"], "有账号的角色"), "hero_return_started_at")
	if startedBefore == "" {
		t.Fatalf("manual start did not record hero_return_started_at")
	}

	// Editing the account label from the role list persists to notes...
	rec = doJSON(t, h, "POST", "/api/accounts", `{"account_name":"有账号的角色","notes":"改名后的账号"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("update notes = %d: %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, h, "POST", "/api/accounts", `{"account_name":"没账号的角色","notes":"刚补的账号"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("fill notes = %d: %s", rec.Code, rec.Body.String())
	}

	notes, raw = accountsByNotes()
	if got := notes["有账号的角色"]; got != "改名后的账号" {
		t.Fatalf("notes after edit = %q, want 改名后的账号", got)
	}
	if got := notes["没账号的角色"]; got != "刚补的账号" {
		t.Fatalf("filled notes = %q, want 刚补的账号", got)
	}
	// ...and must not reset the hero-return countdown the card is tracking.
	startedAfter := mustStr(t, mustObject(t, raw["有账号的角色"], "有账号的角色"), "hero_return_started_at")
	if startedAfter != startedBefore {
		t.Fatalf("editing notes changed hero_return_started_at from %q to %q", startedBefore, startedAfter)
	}
}

// TestHeroReturnTrackingCardsStayCompact guards the follow-up simplification of
// the tracking cards: no long repeated rule paragraph and no wrapping timestamp
// block per card. The essentials stay: account row, status badge, elapsed /
// remaining numbers, progress bar, one compact meta line and all three actions.
// Rules remain in the sidebar, and the key hint + full timestamps stay reachable
// through the badge / meta title tooltips.
func TestHeroReturnTrackingCardsStayCompact(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.routes()

	heroJS := heroUIAsset(t, h, "/assets/hero-return.js")
	css := heroUIAsset(t, h, "/assets/hero-return.css")

	cardRe := regexp.MustCompile(`(?s)function cardHtml\(entry\) \{.*?\n    \}`)
	card := cardRe.FindString(heroJS)
	if card == "" {
		t.Fatalf("cardHtml() not found in assets/hero-return.js")
	}

	// The long per-card hint block is gone from both markup and stylesheet.
	if strings.Contains(heroJS, "manual-card__hint") {
		t.Fatalf("assets/hero-return.js still renders the per-card hint block (manual-card__hint)")
	}
	if strings.Contains(css, ".manual-card__hint") {
		t.Fatalf("assets/hero-return.css still carries the dead .manual-card__hint styles")
	}

	// The hint is not lost: the badge title/tooltip carries the rule summary and
	// the dynamic "if activated today" expiry for ready cards.
	heroUIMustContain(t, "cardHtml()", card,
		"badgeTitle",
		`title="' + esc(badgeTitle) + '"`,
		"若今天激活，约有效至 ",
		"未满 ' + info.offlineDays + ' 天完成周常不会自动计入 3+3+6",
	)

	// Core numbers stay: elapsed days + remaining days / 15-day threshold.
	heroUIMustContain(t, "cardHtml()", card,
		`已卡 <strong>' + info.elapsedDays + '</strong> 天 · 已满 ' + info.offlineDays + ' 天`,
		`已卡 <strong>' + info.elapsedDays + '</strong> 天 · 还剩 <strong>' + info.remainingDays + '</strong> 天`,
		"manual-card__numbers",
		`role="progressbar"`,
		"manual-card__account",
	)

	// All three actions remain: 完成周常 / 复制角色名 / 结束卡回归.
	heroUIMustContain(t, "cardHtml()", card, "data-complete-task", "data-copy-name", "data-end-hero")

	// Timestamps collapse to one compact line (MM-DD HH:mm) whose title keeps the
	// full YYYY-MM-DD HH:mm values.
	heroUIMustContain(t, "cardHtml()", card,
		"startedShort",
		"readyShort",
		"const timingTitle = '手动开始：' + started",
		`class="manual-card__meta" title="' + esc(timingTitle) + '"`,
		`开始 <strong>' + esc(startedShort) + '</strong> · 满 ' + info.offlineDays + ' 天 <strong>' + esc(readyShort) + '</strong>`,
	)

	metaRe := regexp.MustCompile(`(?s)\.manual-card__meta \{[^}]*\}`)
	metaRule := metaRe.FindString(css)
	if metaRule == "" {
		t.Fatalf("assets/hero-return.css missing .manual-card__meta rule")
	}
	for _, needle := range []string{"white-space: nowrap", "overflow: hidden", "text-overflow: ellipsis"} {
		if !strings.Contains(metaRule, needle) {
			t.Fatalf(".manual-card__meta must stay on one line with ellipsis; missing %q in:\n%s", needle, metaRule)
		}
	}
}
