/* 英雄回归 · 3+3+6 双倍周积分计划（前端算法与 HTML 片段）
   - 独立模块，避免页面脚本继续膨胀、便于单测与复用
   - 纯计算函数不读取 DOM；依赖 assets/app.js 暴露的 window.GB 做时间/转义/图标
   - 计划规则：日常次数完成 +3 天 03:00 回满、周常每周日 03:00 刷新、
     7 天双倍窗口按激活日 +7 天 03:00 结束；每轮窗口最多 2 组 3+3+6
   - 调用方：assets/hero-return.js（英雄回归页折叠面板）。页面需先加载 app.js 与本文件
*/
(function () {
    'use strict';

    /* ---------- Hero-return double weekly-points planner (3+3+6 / 336) ---------- */
    const COMBO_WAIT_DAYS = 3;
    const COMBO_WINDOW_DAYS = 7;
    const COMBO_MAX_ROUNDS = 2;
    const COMBO_WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'];
    // 「账号」展示字段仍是 accounts.notes（原「备注」列已改名「账号」）；只读展示，不回写数据。
    const ACCOUNT_MISSING_TEXT = '账号未填';
    const ACCOUNT_MISSING_TIP = '该角色还没有填写账号，可在角色列表的「账号」列补充';

    function comboAccountNote(account) {
        const raw = account && account.notes;
        return raw === null || raw === undefined ? '' : String(raw).trim();
    }

    function comboDatePart(value) {
        if (!value) return '';
        const s = GB.beijingDateTime(value);
        return s ? s.slice(0, 10) : '';
    }

    function comboDateParts(dateStr) {
        const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(dateStr || ''));
        if (!m) return null;
        return { y: Number(m[1]), m: Number(m[2]), d: Number(m[3]) };
    }

    function comboAddDays(dateStr, days) {
        const p = comboDateParts(dateStr);
        if (!p) return '';
        const t = new Date(Date.UTC(p.y, p.m - 1, p.d + days));
        const pad = function (n) { return String(n).padStart(2, '0'); };
        return t.getUTCFullYear() + '-' + pad(t.getUTCMonth() + 1) + '-' + pad(t.getUTCDate());
    }

    function comboDateAt(dateStr, hour) {
        const pad = function (n) { return String(n).padStart(2, '0'); };
        return GB.parseBeijing(dateStr + ' ' + pad(hour) + ':00:00');
    }

    function comboWeekday(dateStr) {
        const p = comboDateParts(dateStr);
        if (!p) return -1;
        return new Date(Date.UTC(p.y, p.m - 1, p.d)).getUTCDay();
    }

    function comboWeekdayLabel(dateStr) {
        const w = comboWeekday(dateStr);
        return w >= 0 ? COMBO_WEEKDAYS[w] : '';
    }

    function comboShortTime(value) {
        const s = GB.beijingDateTime(value);
        return s ? s.slice(5, 16) : '';
    }

    function comboShortDay(value) {
        const s = GB.beijingDateTime(value);
        return s ? s.slice(5, 10) : '';
    }

    function comboFullDay(value) {
        const s = GB.beijingDateTime(value);
        return s ? s.slice(5, 10) + ' ' + comboWeekdayLabel(s.slice(0, 10)) : '';
    }

    // 7-day double window: ends at 03:00 on the same weekday next week.
    function comboWindowEnd(started) {
        const d = comboDatePart(started);
        if (!d) return null;
        return comboDateAt(comboAddDays(d, COMBO_WINDOW_DAYS), 3);
    }

    // Daily stock refill: +3 calendar days at 03:00.
    function comboDailyReadyAt(done) {
        const d = comboDatePart(done);
        if (!d) return null;
        return comboDateAt(comboAddDays(d, COMBO_WAIT_DAYS), 3);
    }

    // First Sunday 03:00 strictly after the completion time.
    function comboNextSundayAfter(done) {
        const doneDate = comboDatePart(done);
        const doneTime = GB.parseBeijing(done);
        if (!doneDate || !doneTime) return null;
        const day = comboWeekday(doneDate);
        const delta = (7 - day) % 7;
        let cand = comboDateAt(comboAddDays(doneDate, delta), 3);
        if (cand.getTime() <= doneTime.getTime()) cand = comboDateAt(comboAddDays(doneDate, delta + 7), 3);
        return cand;
    }

    // The next *full* 3+3+6 needs both daily stock (done + 3 days 03:00) and
    // a weekly reset after the completion (next Sunday 03:00).
    function comboNextFullAt(done) {
        const daily = comboDailyReadyAt(done);
        const weekly = comboNextSundayAfter(done);
        if (!daily || !weekly) return null;
        return weekly.getTime() > daily.getTime() ? weekly : daily;
    }

    // If the first 3+3+6 were done right now (within an already-open window),
    // would a second full group still fit before the double window ends?
    function comboFirstNowFit(account, nowMs) {
        const started = account && account.hero_double_started_at;
        if (!started) return null;
        const end = comboWindowEnd(started);
        if (!end) return null;
        const nowText = GB.beijingDateTime(new Date(nowMs)) + ':00';
        const next = comboNextFullAt(nowText);
        if (!next) return null;
        return {
            active: nowMs < end.getTime(),
            expiry: end,
            nextAt: next,
            onlyOnce: next.getTime() >= end.getTime(),
        };
    }

    function comboPlanFor(account, nowMs) {
        const when = typeof nowMs === 'number' ? nowMs : Date.now();
        const rounds = Number(account && account.weekly_combo_rounds) || 0;
        const done = (account && account.weekly_combo_done_at) || '';
        const started = (account && account.hero_double_started_at) || (done ? done : '');
        if (!done && !started && !rounds) return null;
        const end = started ? comboWindowEnd(started) : null;
        if (!end) return null;
        const plan = {
            rounds: rounds,
            startedAt: started,
            doneAt: done,
            expiry: end,
            expiryDate: comboDatePart(end),
            active: when < end.getTime(),
            enrolled: !!(done || rounds > 0),
        };
        if (rounds >= COMBO_MAX_ROUNDS) {
            plan.status = 'done';
            plan.expired = !plan.active;
            return plan;
        }
        if (!plan.enrolled) {
            const first = comboFirstNowFit(account, when);
            plan.status = plan.active ? 'pending' : 'pending-expired';
            plan.expired = !plan.active;
            if (first) {
                plan.firstOnlyOnce = first.onlyOnce;
                plan.firstNextAt = first.nextAt;
            }
            return plan;
        }
        const next = comboNextFullAt(done);
        if (!next) return null;
        plan.nextAt = next;
        plan.nextDate = comboDatePart(next);
        plan.nextIsSunday = comboWeekday(plan.nextDate) === 0;
        const diffDays = Math.round((Date.parse(plan.expiryDate + 'T00:00:00Z') - Date.parse(plan.nextDate + 'T00:00:00Z')) / 86400000);
        plan.daysAfterNext = diffDays;
        plan.mustSunday = plan.nextIsSunday;
        plan.sundayLastDay = plan.nextIsSunday && diffDays === 1;
        plan.lastChance = plan.active && (end.getTime() - when) <= 24 * 3600 * 1000;
        if (!plan.active) {
            plan.status = 'expired';
            return plan;
        }
        if (next.getTime() >= end.getTime()) {
            plan.status = 'only-once';
            return plan;
        }
        plan.status = when >= next.getTime() ? 'due' : 'waiting';
        return plan;
    }

    function comboEntriesAt(accounts, nowMs) {
        const rank = { due: 0, waiting: 1, 'only-once': 3, pending: 4, done: 5, expired: 6, 'pending-expired': 7 };
        return (accounts || []).map(function (account) {
            return { account: account, plan: comboPlanFor(account, nowMs) };
        }).filter(function (x) { return !!x.plan; }).sort(function (a, b) {
            const ra = rank[a.plan.status] === undefined ? 9 : rank[a.plan.status];
            const rb = rank[b.plan.status] === undefined ? 9 : rank[b.plan.status];
            if (ra !== rb) return ra - rb;
            if (a.plan.mustSunday !== b.plan.mustSunday) return a.plan.mustSunday ? -1 : 1;
            const ta = a.plan.nextAt ? a.plan.nextAt.getTime() : (a.plan.expiry ? a.plan.expiry.getTime() : 0);
            const tb = b.plan.nextAt ? b.plan.nextAt.getTime() : (b.plan.expiry ? b.plan.expiry.getTime() : 0);
            return ta - tb || GB.naturalCompare(a.account.account_name, b.account.account_name);
        });
    }

    function comboViewData(accounts, nowMs, heroInfoFor) {
        accounts = accounts || [];
        const now = typeof nowMs === 'number' ? nowMs : Date.now();
        const entries = comboEntriesAt(accounts, now);
        const enrolled = entries.filter(function (x) { return x.plan.enrolled; });
        const pending = entries.filter(function (x) { return !x.plan.enrolled; });
        const todayDate = comboDatePart(new Date(now));
        const todaySunday = comboWeekday(todayDate) === 0;
        // Hero-return trackers with no planner window yet. Only READY (>=15d)
        // trackers are auto-enrolled by 完成周常; counting trackers matter only
        // when their 15-day completion lands on Sunday.
        const timeline = accounts.map(function (account) {
            return { account: account, info: heroInfoFor(account) };
        }).filter(function (x) {
            return x.info.active && !x.account.hero_double_started_at && !x.account.weekly_combo_done_at && !(Number(x.account.weekly_combo_rounds) || 0);
        });
        const readyHeroes = timeline.filter(function (x) { return x.info.phase === 'ready'; });
        const sundayHeroes = timeline.filter(function (x) { return comboWeekday(comboDatePart(x.info.readyAt)) === 0; });
        const pendingSundayReturn = pending.filter(function (x) {
            return x.plan.active && x.plan.firstOnlyOnce && comboWeekday(comboDatePart(x.account.hero_double_started_at)) === 0;
        });
        const sundayReturn = [];
        const seenReturn = {};
        function pushReturn(account, kind, label, note) {
            if (seenReturn[account.account_name]) return;
            seenReturn[account.account_name] = true;
            sundayReturn.push({ account: account, kind: kind, label: label, note: note });
        }
        pendingSundayReturn.forEach(function (x) {
            pushReturn(x.account, 'returned', '周日已回归', '今天先清首组 336，再点完成周常');
        });
        sundayHeroes.forEach(function (x) {
            const readyDate = comboDatePart(x.info.readyAt);
            if (x.info.phase === 'ready') {
                // A READY tracker that is still unactivated only guarantees
                // "the Sunday return has only one 3+3+6" when the player
                // actually returns today (Sunday). After Sunday has passed it
                // may still log in on Monday and get two rounds, so do not
                // keep a misleading Sunday-only warning.
                if (todaySunday) pushReturn(x.account, 'ready', '今天周日卡完回归', '登录后先清 336，再点完成周常');
            } else {
                pushReturn(x.account, 'soon', '预计周日卡完回归', '周日 ' + comboShortDay(x.info.readyAt) + ' 满 15 天');
            }
        });
        if (todaySunday) {
            readyHeroes.forEach(function (x) {
                // Even if the 15-day mark was earlier, activating for the first
                // time today (Sunday) gives only this one Sunday opportunity.
                pushReturn(x.account, 'today-ready', '今天周日 · 可登录激活', '若今天才回归，本轮只有一次 336');
            });
        }
        const data = {
            now: now,
            todaySunday: todaySunday,
            entries: entries,
            due: entries.filter(function (x) { return x.plan.status === 'due'; }),
            waiting: entries.filter(function (x) { return x.plan.status === 'waiting'; }),
            waitingSunday: entries.filter(function (x) { return x.plan.status === 'waiting' && x.plan.mustSunday; }),
            waitingLastSunday: entries.filter(function (x) { return x.plan.status === 'waiting' && x.plan.sundayLastDay; }),
            waitingSundayOther: entries.filter(function (x) { return x.plan.status === 'waiting' && x.plan.mustSunday && !x.plan.sundayLastDay; }),
            waitingOther: entries.filter(function (x) { return x.plan.status === 'waiting' && !x.plan.mustSunday; }),
            onlyOnce: enrolled.filter(function (x) { return x.plan.status === 'only-once'; }),
            done: enrolled.filter(function (x) { return x.plan.status === 'done'; }),
            expired: entries.filter(function (x) { return x.plan.status === 'expired' || x.plan.status === 'pending-expired'; }),
            readyHeroes: readyHeroes,
            sundayHeroes: sundayHeroes,
            sundayReturn: sundayReturn,
            pendingSundayReturn: pendingSundayReturn,
        };
        data.dueKey = data.due.map(function (x) { return x.account.account_name; }).sort(GB.naturalCompare).join('|');
        return data;
    }

    function comboNameChip(account, extra) {
        const note = comboAccountNote(account);
        const noteHtml = note
            ? '<small class="combo-chip__account" title="' + GB.escapeHtml('账号：' + note) + '">账号 <b>' + GB.escapeHtml(note) + '</b></small>'
            : '<small class="combo-chip__account is-empty" title="' + GB.escapeHtml(ACCOUNT_MISSING_TIP) + '">' + ACCOUNT_MISSING_TEXT + '</small>';
        return '<span class="combo-chip"><strong>' + GB.escapeHtml(account.account_name) + '</strong>' +
            noteHtml +
            (extra ? '<span>' + GB.escapeHtml(extra) + '</span>' : '') + '</span>';
    }

    /* 周常完成状态：供计划项里的「完成周常」按钮 / 已完成状态使用。
       /api/accounts 的 tasks map 含动态任务；旧数据只有平铺 weekly_* 字段时退回四项。 */
    const COMBO_TASK_FIELDS = ['weekly_fishing_done', 'weekly_boss_done', 'weekly_alliance_done', 'weekly_points_done'];

    function comboTaskState(account) {
        if (!account) return null;
        const map = account.tasks && typeof account.tasks === 'object' ? account.tasks : null;
        if (map && Object.keys(map).length) {
            const keys = Object.keys(map);
            const done = keys.filter(function (k) { return !!map[k]; }).length;
            return { done: done, total: keys.length, complete: done === keys.length };
        }
        if (COMBO_TASK_FIELDS.some(function (f) { return Object.prototype.hasOwnProperty.call(account, f); })) {
            const done = COMBO_TASK_FIELDS.filter(function (f) { return !!account[f]; }).length;
            return { done: done, total: COMBO_TASK_FIELDS.length, complete: done === COMBO_TASK_FIELDS.length };
        }
        return null;
    }

    function comboItemHtml(entry, nowMs) {
        const a = entry.account;
        const p = entry.plan;
        const name = a.account_name;
        const note = comboAccountNote(a);
        const noteHtml = note
            ? '<span class="combo-item__account" title="' + GB.escapeHtml('账号：' + note) + '"><span class="combo-item__account-label">账号</span> <b>' + GB.escapeHtml(note) + '</b></span>'
            : '<span class="combo-item__account is-empty" title="' + GB.escapeHtml(ACCOUNT_MISSING_TIP) + '">' + ACCOUNT_MISSING_TEXT + '</span>';
        const info = GB.serverInfo(a.server || '未知服务器');
        const serverHtml = GB.escapeHtml(a.server || '未知服务器') + (info.merged ? ' <span class="server-merge-tag">合区 ' + info.count + '</span>' : '');
        let stateHtml = '';
        let meta = '';
        let cls = '';
        if (p.status === 'due') {
            cls = ' is-due';
            const urgency = p.lastChance || p.sundayLastDay;
            const main = urgency ? '今天必须清第二组 3+3+6' : '现在可以打第二组 3+3+6';
            let reason;
            if (urgency) {
                reason = '双倍将在 ' + comboShortTime(p.expiry) + ' 结束' + (p.sundayLastDay ? '（周日是最后一天）' : '') + '，今天必须打掉，不然双倍副本次数和双倍周积分就没了';
            } else if (p.mustSunday) {
                reason = '周常已在周日 03:00 刷新，今天起可打第二组；最晚可在 ' + comboWeekdayLabel(p.expiryDate) + ' ' + comboShortTime(p.expiry) + ' 前打完';
            } else {
                reason = '日常次数已满 + 周常已刷新；最晚可在 ' + comboWeekdayLabel(p.expiryDate) + ' ' + comboShortTime(p.expiry) + ' 前打完';
            }
            stateHtml = '<div class="combo-item__badge is-due">' + GB.icon('bell') + main + '</div>' +
                '<div class="combo-item__count is-due">' + GB.icon('zap') + ' 打完点本页或角色列表的「完成周常」，会自动记为第二组</div>' +
                '<div class="combo-item__reason">' + GB.escapeHtml(reason) + '</div>';
            meta = '上组记录：' + comboShortTime(p.doneAt) + ' · 双倍至 ' + comboShortTime(p.expiry) + ' · 第 ' + p.rounds + '/2 组';
        } else if (p.status === 'waiting') {
            const whenText = comboWeekdayLabel(p.nextDate) + ' ' + comboShortTime(p.nextAt);
            stateHtml = '<div class="combo-item__next">下次可打：<strong>' + GB.escapeHtml(whenText) + '</strong>' +
                (p.mustSunday ? ' <span class="combo-item__tag ' + (p.sundayLastDay ? 'is-last' : 'is-sunday') + '">' + (p.sundayLastDay ? '周日最后一天' : '周日可打') + '</span>' : '') + '</div>' +
                '<div class="combo-item__count" data-combo-countdown data-next-ms="' + p.nextAt.getTime() + '">' + GB.icon('clock') +
                ' 还有 <b>' + GB.escapeHtml(comboWaitText(p.nextAt.getTime() - nowMs)) + '</b></div>' +
                '<div class="combo-item__reason">' + (p.mustSunday
                    ? (p.sundayLastDay
                        ? '周常周日 03:00 才刷新；周日是双倍最后一天，周一 03:00 双倍就结束'
                        : '周常周日 03:00 才刷新；周日可打第二组，最晚可到 ' + comboWeekdayLabel(p.expiryDate) + ' ' + comboShortTime(p.expiry) + '（双倍结束）')
                    : '日常次数已满 + 周常已在周日刷新') + '</div>';
            meta = '上组记录：' + comboShortTime(p.doneAt) + ' · 双倍至 ' + comboShortTime(p.expiry) + ' · 第 ' + p.rounds + '/2 组';
        } else if (p.status === 'only-once') {
            cls = ' is-once';
            stateHtml = '<div class="combo-item__badge is-once">' + GB.icon('info') + '本轮仅一次 3+3+6 · 已完成</div>' +
                '<div class="combo-item__reason">完成时本轮已无下一个完整 3+3+6 机会：双倍 ' + GB.escapeHtml(comboWeekdayLabel(p.expiryDate) + ' ' + comboShortTime(p.expiry)) + ' 结束，不会再提醒第二轮；这一组已记入。</div>';
            meta = '完成时间：' + comboShortTime(p.doneAt) + ' · 双倍至 ' + comboShortTime(p.expiry) + ' · 第 ' + p.rounds + '/2 组';
        } else if (p.status === 'done') {
            cls = ' is-complete';
            stateHtml = '<div class="combo-item__badge is-complete">' + GB.icon('checkCircle') + '本轮 2 组 3+3+6 已完成</div>' +
                '<div class="combo-item__reason">双倍期间的两组 336 都已记录；' + (p.active ? '剩余双倍时间可正常使用，不再提醒。' : '双倍窗口已结束。') + '</div>';
            meta = '首组：' + comboShortTime(p.startedAt) + ' · 第二组：' + comboShortTime(p.doneAt) + ' · 双倍至 ' + comboShortTime(p.expiry);
        } else if (p.status === 'expired') {
            cls = ' is-expired';
            stateHtml = '<div class="combo-item__badge is-expired">' + GB.icon('clock') + '双倍已结束 · 本轮只完成 1 组 336</div>' +
                '<div class="combo-item__reason">窗口在 ' + GB.escapeHtml(comboShortTime(p.expiry)) + ' 结束，第二组未记录；下次卡完英雄回归会重新自动统计。</div>';
            meta = '上组记录：' + comboShortTime(p.doneAt) + ' · 双倍至 ' + comboShortTime(p.expiry);
        } else if (p.status === 'pending') {
            cls = ' is-pending';
            stateHtml = '<div class="combo-item__badge is-pending">' + GB.icon('sparkles') + '已回归 · 待完成周常</div>' +
                '<div class="combo-item__reason">双倍窗口已从 ' + GB.escapeHtml(comboShortTime(p.startedAt)) + ' 开始；完成周常后自动计入首组 3+3+6。' +
                (p.firstOnlyOnce ? ' <strong>本轮仅一次 336：</strong>' + (comboWeekday(comboDatePart(p.startedAt)) === 0 ? '周日回归，本轮只有这一次 336，请尽快清掉首组；' : '窗口内已无下一个完整机会，请尽快清掉首组；') +
                    '双倍 ' + GB.escapeHtml(comboWeekdayLabel(p.expiryDate) + ' ' + comboShortTime(p.expiry)) + ' 结束。' : '') + '</div>';
            meta = '双倍窗口：' + comboShortTime(p.startedAt) + ' → ' + comboShortTime(p.expiry) + ' · 尚未记录 336';
        } else {
            cls = ' is-expired';
            stateHtml = '<div class="combo-item__badge is-expired">' + GB.icon('clock') + '双倍已结束 · 未记录 336</div>' +
                '<div class="combo-item__reason">这个号回归后没有在双倍窗口内完成周常；下次卡完后记得及时点「完成周常」自动计入。</div>';
            meta = '双倍窗口：' + comboShortTime(p.startedAt) + ' → ' + comboShortTime(p.expiry);
        }
        // 「完成周常」按钮（未封禁且周常未全部完成时）/ 已完成 / 封禁中状态。
        // 具体 POST /api/tasks/complete、刷新与 auto_recorded toast 由 hero-return.js 统一处理。
        const ts = comboTaskState(a);
        let taskActionHtml = '';
        if (ts) {
            if (a.banned_until) {
                taskActionHtml = '<span class="combo-task-state is-banned" title="' + GB.escapeHtml('封禁期间完成周常不会自动计入 3+3+6 计划') + '">' +
                    GB.icon('ban') + '封禁中</span>';
            } else if (ts.complete) {
                taskActionHtml = '<span class="combo-task-state is-complete" title="' + GB.escapeHtml('本周周常任务已全部完成（' + ts.done + '/' + ts.total + '）') + '">' +
                    GB.icon('checkCircle') + '周常已完成</span>';
            } else {
                taskActionHtml = '<button type="button" class="btn btn-primary btn-sm combo-item__complete" data-complete-task="' + GB.escapeHtml(name) +
                    '" title="' + GB.escapeHtml('完成周常并自动计入 3+3+6 计划（本周已做 ' + ts.done + '/' + ts.total + ' 项）') + '">' +
                    GB.icon('checkCircle') + '<span>完成周常</span></button>';
            }
        }
        return '<article class="combo-item' + cls + '" data-combo-account="' + GB.escapeHtml(name) + '">' +
            '<div class="combo-item__who"><strong class="combo-item__name">' + GB.escapeHtml(name) + '</strong>' +
                '<div class="combo-item__sub">' + noteHtml +
                    '<span class="combo-item__server">' + GB.icon('server') + serverHtml + '</span></div></div>' +
            '<div class="combo-item__when">' + stateHtml + '<div class="combo-item__meta">' + GB.escapeHtml(meta) + '</div></div>' +
            '<div class="combo-item__actions">' + taskActionHtml +
                '<button type="button" class="btn btn-sm btn-ghost" data-combo-action="clear" data-combo-account="' + GB.escapeHtml(name) + '" title="清除该号的 336 计划记录（不改动周常与卡回归追踪）">' + GB.icon('trash') + '清除记录</button></div>' +
            '</article>';
    }

    function comboWaitText(ms) {
        if (ms <= 0) return '即将可打';
        const mins = Math.ceil(ms / 60000);
        const d = Math.floor(mins / 1440);
        const h = Math.floor((mins % 1440) / 60);
        const m = mins % 60;
        if (d > 0) return d + ' 天 ' + h + ' 小时';
        if (h > 0) return h + ' 小时 ' + m + ' 分钟';
        return m + ' 分钟';
    }

    function comboAlertHtml(entries) {
        const due = entries.due;
        const isLast = function (x) { return x.plan.lastChance || x.plan.sundayLastDay; };
        const last = due.filter(isLast);
        const others = due.filter(function (x) { return !isLast(x); });
        let title, note;
        if (last.length) {
            title = '今天必须清第二组 3+3+6 · ' + last.length + ' 个号';
            const expiries = Array.from(new Set(last.map(function (x) { return comboShortTime(x.plan.expiry); }))).join(' / ');
            note = '带「双倍最后一天」的号：' + expiries + ' 双倍就结束，今天必须打掉，不然双倍副本次数和双倍周积分就没了。';
            if (others.length) {
                const otherExp = Array.from(new Set(others.map(function (x) { return comboWeekdayLabel(x.plan.expiryDate) + ' ' + comboShortTime(x.plan.expiry); }))).join(' / ');
                note += ' 另有 ' + others.length + ' 个号今天/现在也可打（最晚 ' + otherExp + '），建议顺手清掉。';
            }
            note += ' 打完点本页或角色列表的「完成周常」会自动记为第二组。';
        } else {
            title = (entries.todaySunday ? '今天可以打第二组 3+3+6 · ' : '现在可以打第二组 3+3+6 · ') + due.length + ' 个号';
            note = (entries.todaySunday ? '周常已在周日 03:00 刷新，今天就可以打第二组；' : '周常已刷新、日常次数已回满；') +
                '最晚别超过各自的 7 天双倍结束时间。打完点本页或角色列表的「完成周常」会自动记为第二组。';
        }
        const chips = due.map(function (x) {
            const extra = isLast(x)
                ? '双倍最后一天'
                : '最晚 ' + comboWeekdayLabel(x.plan.expiryDate) + ' ' + comboShortTime(x.plan.expiry);
            return comboNameChip(x.account, extra);
        }).join('');
        return '<div class="combo-alert__icon">' + GB.icon('bell') + '</div>' +
            '<div class="combo-alert__body"><strong>' + GB.escapeHtml(title) + '</strong>' +
            '<div class="combo-alert__chips">' + chips + '</div>' +
            '<div class="combo-alert__note">' + GB.escapeHtml(note) + '</div></div>';
    }

    function comboSundayWaitingHtml(entries) {
        let html = '';
        const lastList = entries.waitingLastSunday;
        const otherList = entries.waitingSundayOther;
        if (lastList.length) {
            const firstNext = lastList[0].plan.nextAt;
            const chips = lastList.map(function (x) {
                return comboNameChip(x.account, '周日最后一天');
            }).join('');
            html += '<div class="combo-special__block is-sunday">' +
                '<div class="combo-special__title">' + GB.icon('calendar') + '周日 ' + GB.escapeHtml(comboShortDay(firstNext)) + ' 是双倍最后一天 · 必须清 3+3+6 · <b>' + lastList.length + '</b> 个号</div>' +
                '<div class="combo-special__chips">' + chips + '</div>' +
                '<div class="combo-special__note">周常每周日 03:00 才刷新，提前到周四/周五也打不了第二组，所以不按死板 +3 天提醒，统一留到周日。这些号周日是 7 天双倍的最后一天，周一 03:00 双倍就结束——只能在周日打掉第二组，不然双倍副本次数和双倍周积分就没了。</div>' +
                '</div>';
        }
        if (otherList.length) {
            const firstNext = otherList[0].plan.nextAt;
            const chips = otherList.map(function (x) {
                return comboNameChip(x.account, '最晚 ' + comboWeekdayLabel(x.plan.expiryDate) + ' ' + comboShortTime(x.plan.expiry));
            }).join('');
            html += '<div class="combo-special__block is-sunday">' +
                '<div class="combo-special__title">' + GB.icon('calendar') + '周日 ' + GB.escapeHtml(comboShortTime(firstNext)) + ' 后可打第二组 3+3+6 · <b>' + otherList.length + '</b> 个号</div>' +
                '<div class="combo-special__chips">' + chips + '</div>' +
                '<div class="combo-special__note">周常每周日 03:00 才刷新，提前到周四/周五也打不了第二组，所以不按死板 +3 天提醒。这些号周日 03:00 刷新后就能打第二组；周日没空的话，最晚可在各自双倍结束前打完（建议也周日清掉）。</div>' +
                '</div>';
        }
        return html;
    }

    function comboSundayReturnHtml(entries) {
        const list = entries.sundayReturn;
        if (!list.length) return '';
        const today = entries.todaySunday;
        const chips = list.map(function (x) {
            return comboNameChip(x.account, x.label + (x.note ? ' · ' + x.note : ''));
        }).join('');
        const hasReturned = list.some(function (x) { return x.kind === 'returned' || x.kind === 'ready' || x.kind === 'today-ready'; });
        let tail;
        if (today) {
            tail = '今天周日：回来的号请先清 336 再点「完成周常」；如果还没激活，也可以等到明天（周一）再登录，改成周一+下周日两轮。' +
                (list.some(function (x) { return x.kind === 'returned'; }) ? ' 已回归的号本轮只有这一次 336，今天请先清掉。' : '');
        } else if (hasReturned) {
            tail = '已周日回归但还没清首组的号：本轮只有一次 336，请尽快清掉（今天清也一样只有一次）；下周日 03:00 双倍已结束。';
        } else {
            tail = '这些号将在周日卡完：当天务必先清 336；想打两轮可等到周一再登录（周一+下周日）。';
        }
        return '<div class="combo-special__block is-return">' +
            '<div class="combo-special__title">' + GB.icon('alert') + '周日回归特别注意 · <b>' + list.length + '</b> 个号' +
            (today ? '（今天就是周日）' : '') + '</div>' +
            '<div class="combo-special__chips">' + chips + '</div>' +
            '<div class="combo-special__note">周日卡完回归/激活的号，7 天双倍到下周日 03:00，下周日周常刷新时双倍已结束 → 本轮只能清一次 336。' +
            tail +
            '</div></div>';
    }

    function comboOnlyOnceHtml(entries) {
        const list = entries.onlyOnce;
        if (!list.length) return '';
        const chips = list.map(function (x) { return comboNameChip(x.account, '完成 ' + comboShortDay(x.plan.doneAt)); }).join('');
        return '<div class="combo-special__block is-once">' +
            '<div class="combo-special__title">' + GB.icon('info') + '本轮仅一次 3+3+6（已完成）· <b>' + list.length + '</b> 个号</div>' +
            '<div class="combo-special__chips">' + chips + '</div>' +
            '<div class="combo-special__note">这些号完成首组时，下一个完整 3+3+6 机会已到/超过 7 天双倍结束时间（典型是周日 03:00 刷新后完成）：本轮不会再有第二轮提醒（双倍结束时间见各号卡片）。</div>' +
            '</div>';
    }

    function comboPlanToastText(plan) {
        if (!plan) return '';
        if (plan.status === 'only-once') {
            return '本轮仅一次 336（完成时已无下一个完整 3+3+6 机会；双倍 ' + comboWeekdayLabel(plan.expiryDate) + ' ' + comboShortTime(plan.expiry) + ' 结束），不会再提醒第二轮';
        }
        if (plan.status === 'done') {
            return '第 2 组 336 已记入，本轮双倍 336 全部完成';
        }
        if (plan.status === 'due') {
            return '现在可打第二组 336' + ((plan.lastChance || plan.sundayLastDay) ? '（双倍最后一天，今天必须清）' : '');
        }
        if (plan.status === 'waiting') {
            if (plan.mustSunday && plan.sundayLastDay) {
                return '下一组：周日 ' + comboShortTime(plan.nextAt) + '（周日是双倍最后一天，周一 03:00 双倍结束，必须周日清）';
            }
            if (plan.mustSunday) {
                return '下一组：周日 ' + comboShortTime(plan.nextAt) + '（周常 03:00 才刷新；建议周日清，最晚 ' + comboWeekdayLabel(plan.expiryDate) + ' ' + comboShortTime(plan.expiry) + ' 前）';
            }
            return '下一组：' + comboWeekdayLabel(plan.nextDate) + ' ' + comboShortTime(plan.nextAt) + '（日常次数已满）';
        }
        if (plan.status === 'pending' && plan.firstOnlyOnce) {
            return '本轮仅一次 336，请尽快清掉首组（双倍 ' + comboWeekdayLabel(plan.expiryDate) + ' ' + comboShortTime(plan.expiry) + ' 结束）';
        }
        if (plan.status === 'expired' || plan.status === 'pending-expired') return '双倍窗口已结束';
        return '';
    }



    window.GBHeroCombo = {
        WAIT_DAYS: COMBO_WAIT_DAYS,
        WINDOW_DAYS: COMBO_WINDOW_DAYS,
        MAX_ROUNDS: COMBO_MAX_ROUNDS,
        datePart: comboDatePart,
        dateParts: comboDateParts,
        addDays: comboAddDays,
        dateAt: comboDateAt,
        weekday: comboWeekday,
        weekdayLabel: comboWeekdayLabel,
        shortTime: comboShortTime,
        shortDay: comboShortDay,
        fullDay: comboFullDay,
        windowEnd: comboWindowEnd,
        dailyReadyAt: comboDailyReadyAt,
        nextSundayAfter: comboNextSundayAfter,
        nextFullAt: comboNextFullAt,
        firstNowFit: comboFirstNowFit,
        planFor: comboPlanFor,
        entriesAt: comboEntriesAt,
        viewData: comboViewData,
        waitText: comboWaitText,
        nameChip: comboNameChip,
        accountNote: comboAccountNote,
        itemHtml: comboItemHtml,
        alertHtml: comboAlertHtml,
        sundayWaitingHtml: comboSundayWaitingHtml,
        sundayReturnHtml: comboSundayReturnHtml,
        onlyOnceHtml: comboOnlyOnceHtml,
        planToastText: comboPlanToastText,
    };
})();
