package main

import (
	"fmt"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// In-game calendar rules
//
// The game day rolls over at 03:00 Beijing time.  The daily bounty rotation is
// taken from the user's December 2026 table and continues as an eight-day loop
// anchored on 2026-12-01 (高地工厂).  Weekly bounty (周本讨伐) and alliance
// action rewards reset every Sunday at 03:00; both last seven days and do not
// accumulate misses.  The alliance map itself is shown in the user's table as
// a weekly rotation, so only the weeks confirmed by that table are treated as
// known; later weeks are deliberately left as "待确认" instead of inventing a
// schedule.
// ---------------------------------------------------------------------------

const (
	gameDayCutoffHour    = 3
	gameDayLayout        = "2006-01-02"
	gameDateTimeLayout   = "2006-01-02 15:04:05"
	scheduleDurationDays = 7
)

var dailyDungeonCycle = []string{
	"高地工厂",
	"迷境诡林",
	"黑珍珠城堡",
	"海岛暗礁",
	"山脚据点",
	"秋日秘径",
	"黄沙戈壁",
	"黑泥沼",
}

// 2026-12-01 is the Tuesday shown as 高地工厂 in the provided schedule image.
var dailyDungeonAnchor = time.Date(2026, 12, 1, 0, 0, 0, 0, beijingZone)

// Each entry is one Sunday–Saturday week.  A label like "一祸起蛛巢" means
// "第 1 周 · 祸起蛛巢"; stage text and map name are split for the UI.
var allianceRotation = []struct {
	WeekStart string
	Label     string
	MapName   string
	Stage     string
}{
	{"2026-11-29", "二遗迹岛屿", "遗迹岛屿", "第 2 周"},
	{"2026-12-06", "三遗迹岛屿", "遗迹岛屿", "第 3 周"},
	{"2026-12-13", "四遗迹岛屿", "遗迹岛屿", "第 4 周"},
	{"2026-12-20", "一祸起蛛巢", "祸起蛛巢", "第 1 周"},
	{"2026-12-27", "二祸起蛛巢", "祸起蛛巢", "第 2 周"},
	{"2027-01-03", "三祸起蛛巢", "祸起蛛巢", "第 3 周"},
	{"2027-01-10", "四祸起蛛巢", "祸起蛛巢", "第 4 周"},
}

// Weekly boss rotations confirmed for a specific week.  The user confirmed
// 2026-12-23 (the week beginning 2026-12-20) is 英雄公园.  Only add weeks that
// were actually observed in game or announced officially; do not extrapolate.
var weeklyBossRotation = []struct {
	WeekStart string
	WeekEnd   string
	Name      string
}{
	{"2026-12-20", "2026-12-27", "英雄公园"},
}

type ScheduleDungeon struct {
	Date      string `json:"date"`
	DateLabel string `json:"date_label"`
	Weekday   string `json:"weekday"`
	Dungeon   string `json:"dungeon"`
	Relative  string `json:"relative,omitempty"`
}

type ScheduleWeeklyBoss struct {
	Name         string `json:"name"`
	NextName     string `json:"next_name"`
	NextKnown    bool   `json:"next_known"`
	WeekStart    string `json:"week_start"`
	WeekEnd      string `json:"week_end"`
	DurationDays int    `json:"duration_days"`
	RefreshRule  string `json:"refresh_rule"`
	ResetAt      string `json:"reset_at"`
	NextResetAt  string `json:"next_reset_at"`
}

type ScheduleAllianceWeek struct {
	WeekStart string `json:"week_start"`
	Label     string `json:"label"`
	Name      string `json:"name"`
	Stage     string `json:"stage"`
	IsNext    bool   `json:"is_next"`
}

type ScheduleAlliance struct {
	Name         string                 `json:"name"`
	Label        string                 `json:"label"`
	Stage        string                 `json:"stage"`
	NextName     string                 `json:"next_name"`
	NextLabel    string                 `json:"next_label"`
	NextStage    string                 `json:"next_stage"`
	NextKnown    bool                   `json:"next_known"`
	WeekStart    string                 `json:"week_start"`
	WeekEnd      string                 `json:"week_end"`
	DurationDays int                    `json:"duration_days"`
	RefreshRule  string                 `json:"refresh_rule"`
	ResetAt      string                 `json:"reset_at"`
	NextResetAt  string                 `json:"next_reset_at"`
	Future       []ScheduleAllianceWeek `json:"future"`
	CycleNote    string                 `json:"cycle_note"`
}

type ScheduleRule struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type ScheduleSource struct {
	Label string `json:"label"`
	URL   string `json:"url"`
	Note  string `json:"note"`
}

type GameSchedule struct {
	Timezone             string             `json:"timezone"`
	Now                  string             `json:"now"`
	GameDate             string             `json:"game_date"`
	GameDateLabel        string             `json:"game_date_label"`
	DailyResetHour       int                `json:"daily_reset_hour"`
	WeeklyResetWeekday   int                `json:"weekly_reset_weekday"`
	WeeklyResetWeekdayCN string             `json:"weekly_reset_weekday_label"`
	WeeklyResetHour      int                `json:"weekly_reset_hour"`
	NextDailyReset       string             `json:"next_daily_reset"`
	NextWeeklyReset      string             `json:"next_weekly_reset"`
	NextDailyResetIn     int64              `json:"next_daily_reset_in_seconds"`
	NextWeeklyResetIn    int64              `json:"next_weekly_reset_in_seconds"`
	Daily                ScheduleDungeon    `json:"daily"`
	Upcoming             []ScheduleDungeon  `json:"upcoming"`
	WeeklyBoss           ScheduleWeeklyBoss `json:"weekly_boss"`
	Alliance             ScheduleAlliance   `json:"alliance"`
	Rules                []ScheduleRule     `json:"rules"`
	Sources              []ScheduleSource   `json:"sources"`
}

var chineseWeekdays = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// gameDayStart returns 00:00 Beijing time for the day currently active in game.
// Before 03:00 the previous calendar day is still the active game day.
func gameDayStart(now time.Time) time.Time {
	t := now.In(beijingZone).Add(-gameDayCutoffHour * time.Hour)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, beijingZone)
}

func nextDailyResetAfter(now time.Time) time.Time {
	d := gameDayStart(now)
	return time.Date(d.Year(), d.Month(), d.Day()+1, gameDayCutoffHour, 0, 0, 0, beijingZone)
}

func scheduleDateLabel(d time.Time) string {
	return fmt.Sprintf("%d月%d日", int(d.Month()), d.Day())
}

func dailyDungeonOn(gameDay time.Time) string {
	day := time.Date(gameDay.Year(), gameDay.Month(), gameDay.Day(), 0, 0, 0, 0, beijingZone)
	delta := int(day.Sub(dailyDungeonAnchor).Hours() / 24)
	idx := delta % len(dailyDungeonCycle)
	if idx < 0 {
		idx += len(dailyDungeonCycle)
	}
	return dailyDungeonCycle[idx]
}

func scheduleDungeonFor(day time.Time, relative string) ScheduleDungeon {
	return ScheduleDungeon{
		Date:      day.Format(gameDayLayout),
		DateLabel: scheduleDateLabel(day),
		Weekday:   chineseWeekdays[int(day.Weekday())],
		Dungeon:   dailyDungeonOn(day),
		Relative:  relative,
	}
}

func allianceWeekFor(weekStart time.Time) (label, name, stage string, ok bool) {
	key := weekStart.In(beijingZone).Format(gameDayLayout)
	for _, row := range allianceRotation {
		if row.WeekStart == key {
			return row.Label, row.MapName, row.Stage, true
		}
	}
	return "", "", "", false
}

func weeklyBossFor(weekStart time.Time) (name string, ok bool) {
	key := weekStart.In(beijingZone).Format(gameDayLayout)
	for _, row := range weeklyBossRotation {
		if row.WeekStart == key {
			return row.Name, true
		}
	}
	return "", false
}

func weekEndFor(weekStart time.Time) time.Time {
	return weekStart.In(beijingZone).AddDate(0, 0, scheduleDurationDays)
}

// buildGameSchedule is pure with respect to time and filesystem so it can be
// covered by deterministic tests around the 03:00 boundaries.
func buildGameSchedule(now time.Time) GameSchedule {
	now = now.In(beijingZone).Truncate(time.Second)
	day := gameDayStart(now)
	nextDaily := nextDailyResetAfter(now)
	nextWeekly := nextSundayResetAfter(now)
	weekStart := lastSundayResetPoint(now)

	daily := scheduleDungeonFor(day, "今天")
	upcoming := make([]ScheduleDungeon, 0, scheduleDurationDays)
	for i := 1; i <= scheduleDurationDays; i++ {
		d := day.AddDate(0, 0, i)
		upcoming = append(upcoming, scheduleDungeonFor(d, relativeDayLabel(i)))
	}

	bossName, bossKnown := weeklyBossFor(weekStart)
	nextBossName, nextBossKnown := weeklyBossFor(weekStart.AddDate(0, 0, scheduleDurationDays))
	if !bossKnown {
		bossName = "待确认"
	}
	weeklyBoss := ScheduleWeeklyBoss{
		Name:         bossName,
		NextName:     nextBossName,
		NextKnown:    nextBossKnown,
		WeekStart:    weekStart.Format(gameDateTimeLayout),
		WeekEnd:      weekEndFor(weekStart).Format(gameDateTimeLayout),
		DurationDays: scheduleDurationDays,
		RefreshRule:  "每周日 03:00 刷新，持续 7 天，奖励次数不累积",
		ResetAt:      weekStart.Format(gameDateTimeLayout),
		NextResetAt:  nextWeekly.Format(gameDateTimeLayout),
	}
	if !bossKnown {
		weeklyBoss.RefreshRule = "每周日 03:00 刷新；本周周本待游戏内确认"
	}

	alliance := buildAllianceSchedule(weekStart, nextWeekly)

	gameDateLabel := fmt.Sprintf("%s %s", scheduleDateLabel(day), chineseWeekdays[int(day.Weekday())])
	return GameSchedule{
		Timezone:             "Asia/Shanghai",
		Now:                  now.Format(gameDateTimeLayout),
		GameDate:             day.Format(gameDayLayout),
		GameDateLabel:        gameDateLabel,
		DailyResetHour:       gameDayCutoffHour,
		WeeklyResetWeekday:   int(time.Sunday),
		WeeklyResetWeekdayCN: chineseWeekdays[int(time.Sunday)],
		WeeklyResetHour:      weeklyResetHour,
		NextDailyReset:       nextDaily.Format(gameDateTimeLayout),
		NextWeeklyReset:      nextWeekly.Format(gameDateTimeLayout),
		NextDailyResetIn:     int64(nextDaily.Sub(now).Seconds()),
		NextWeeklyResetIn:    int64(nextWeekly.Sub(now).Seconds()),
		Daily:                daily,
		Upcoming:             upcoming,
		WeeklyBoss:           weeklyBoss,
		Alliance:             alliance,
		Rules: []ScheduleRule{
			{Key: "daily", Title: "每日行动 · 讨伐", Detail: "每天 03:00 轮换副本；凌晨 03:00 前仍算前一天的游戏日。"},
			{Key: "weekly_boss", Title: "每周行动 · 讨伐", Detail: "每周日 03:00 刷新，持续 7 天，奖励次数不累积。"},
			{Key: "alliance", Title: "联盟行动", Detail: "每周日 03:00 重置奖励次数，持续 7 天，不累积；地图按周轮换。"},
		},
		Sources: []ScheduleSource{
			{Label: "925g · 明日之后萌新玩家如何选择副本", URL: "https://www.925g.com/gonglue/296375.html", Note: "周本无法存储，每周日三点刷新；联盟行动同周本。"},
			{Label: "九游 · 明日之后联盟行动玩法介绍", URL: "https://www.9game.cn/dhsurvive/6951623.html", Note: "联盟行动奖励次数于每周日凌晨 3 点重置。"},
			{Label: "880soft · 明日之后每周行动在哪里", URL: "https://www.880soft.com/news/2042.html", Note: "每周行动奖励次数统一在每周日凌晨 3 点重置。"},
			{Label: "九游 · 明日之后联盟行动开启", URL: "https://www.9game.cn/dhsurvive/7461064.html", Note: "官方公告口径：刷新时间为 3 点。"},
		},
	}
}

func relativeDayLabel(days int) string {
	switch days {
	case 1:
		return "明天"
	case 2:
		return "后天"
	default:
		return fmt.Sprintf("%d 天后", days)
	}
}

func buildAllianceSchedule(weekStart, nextWeekly time.Time) ScheduleAlliance {
	label, name, stage, known := allianceWeekFor(weekStart)
	nextStart := weekStart.AddDate(0, 0, scheduleDurationDays)
	nextLabel, nextName, nextStage, nextKnown := allianceWeekFor(nextStart)
	if !known {
		name = "待确认"
		label = "以游戏内为准"
		stage = ""
	}
	future := make([]ScheduleAllianceWeek, 0, 3)
	for i := 1; i <= 3; i++ {
		ws := weekStart.AddDate(0, 0, scheduleDurationDays*i)
		l, n, s, ok := allianceWeekFor(ws)
		if !ok {
			break
		}
		future = append(future, ScheduleAllianceWeek{
			WeekStart: ws.Format(gameDateTimeLayout),
			Label:     l,
			Name:      n,
			Stage:     s,
			IsNext:    i == 1,
		})
	}
	return ScheduleAlliance{
		Name:         name,
		Label:        label,
		Stage:        stage,
		NextName:     nextName,
		NextLabel:    nextLabel,
		NextStage:    nextStage,
		NextKnown:    nextKnown,
		WeekStart:    weekStart.Format(gameDateTimeLayout),
		WeekEnd:      weekEndFor(weekStart).Format(gameDateTimeLayout),
		DurationDays: scheduleDurationDays,
		RefreshRule:  "每周日 03:00 重置奖励次数，持续 7 天，不累积；地图按周轮换",
		ResetAt:      weekStart.Format(gameDateTimeLayout),
		NextResetAt:  nextWeekly.Format(gameDateTimeLayout),
		Future:       future,
		CycleNote:    "联盟行动地图按周轮换；每张地图的周次按用户提供的十二月排期表推算，未列出的周次以游戏内为准。",
	}
}

func scheduleWeekdayCN(t time.Time) string {
	return chineseWeekdays[int(t.In(beijingZone).Weekday())]
}

// scheduleSummaryForLog is a compact description used by API tests and docs.
func scheduleSummaryForLog(s GameSchedule) string {
	var b strings.Builder
	fmt.Fprintf(&b, "游戏日 %s；今日讨伐 %s；周本 %s；联盟 %s", s.GameDate, s.Daily.Dungeon, s.WeeklyBoss.Name, s.Alliance.Label)
	return b.String()
}
