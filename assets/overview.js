/* 主面板 · 今日简报
   - 数据：GET /api/overview?days=7|30|90（本地聚合，无外部图表库/字体）
   - 今日游戏日按 03:00 换日；只展示四项指标、今日日程、萌芽摘要与走势图
   - 完整角色列表在 /accounts，主面板不再渲染角色卡片或分组 */
(function () {
    'use strict';

    const $ = function (sel, root) { return (root || document).querySelector(sel); };
    const $$ = function (sel, root) { return Array.from((root || document).querySelectorAll(sel)); };
    const RANGE_KEY = 'goldManagerOverviewDaysV1';
    const DAY_OPTIONS = [7, 30, 90];
    const WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'];
    const DAILY_SECONDS = 24 * 3600;

    const state = {
        days: readDays(),
        data: null,
        loading: false,
        queued: false,
        queuedChartsOnly: false,
        loaded: false,
        reqSeq: 0,
        lastSync: null,
        lastLoadAt: 0,
        renderedKey: '',
        clock: null,
        clockTimer: null,
        reloadAt: 0,
    };

    function readDays() {
        try {
            const n = Number(localStorage.getItem(RANGE_KEY));
            return DAY_OPTIONS.indexOf(n) >= 0 ? n : 30;
        } catch (_) { return 30; }
    }

    function writeDays() {
        try { localStorage.setItem(RANGE_KEY, String(state.days)); } catch (_) { /* ignore */ }
    }

    function esc(value) { return GB.escapeHtml(value); }

    function hydrateIcons(root) {
        $$('[data-icon]', root || document).forEach(function (el) {
            if (!el.querySelector('svg')) el.innerHTML = GB.icon(el.dataset.icon);
        });
    }

    function signed(value) {
        const n = Number(value) || 0;
        return (n > 0 ? '+' : '') + GB.formatNumber(n);
    }

    function signedExact(value) {
        const n = Number(value) || 0;
        return (n > 0 ? '+' : '') + GB.formatExact(n);
    }

    function compactAxis(value) {
        const n = Number(value) || 0;
        const abs = Math.abs(n);
        if (abs >= 100000000) return (n / 100000000).toFixed(1).replace(/\.0$/, '') + '亿';
        if (abs >= 10000) {
            const wan = n / 10000;
            return (abs >= 1000000 ? wan.toFixed(0) : wan.toFixed(1).replace(/\.0$/, '')) + '万';
        }
        return GB.formatExact(n);
    }

    function weekdayOf(dateStr) {
        const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(dateStr || ''));
        if (!m) return '';
        return WEEKDAYS[new Date(Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]))).getUTCDay()];
    }

    function setDeltaClass(el, value) {
        if (!el) return;
        el.classList.remove('is-up', 'is-down', 'is-positive', 'is-negative', 'is-neutral');
        const n = Number(value) || 0;
        el.classList.add(n > 0 ? 'is-up' : n < 0 ? 'is-down' : 'is-flat');
    }

    function beijingNowParts() {
        const now = new Date();
        try {
            const parts = new Intl.DateTimeFormat('zh-CN', {
                timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
                weekday: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
            }).formatToParts(now);
            const out = {};
            parts.forEach(function (p) { out[p.type] = p.value; });
            return {
                hour: Number(out.hour),
                year: Number(out.year),
                month: Number(out.month),
                day: Number(out.day),
            };
        } catch (_) {
            return { hour: now.getHours(), year: now.getFullYear(), month: now.getMonth() + 1, day: now.getDate() };
        }
    }

    function renderDateChrome() {
        const now = beijingNowParts();
        const dateText = now.year + '年' + now.month + '月' + now.day + '日 ' + WEEKDAYS[new Date(Date.UTC(now.year, now.month - 1, now.day)).getUTCDay()];
        const today = $('#todayLabel');
        if (today) today.textContent = dateText;
        const s = state.data && state.data.schedule;
        const note = $('#gameDayNote');
        if (!note) return;
        if (!s) {
            note.textContent = '';
            return;
        }
        const isSame = s.game_date === (now.year + '-' + String(now.month).padStart(2, '0') + '-' + String(now.day).padStart(2, '0'));
        note.textContent = '游戏日 ' + s.game_date_label + (isSame ? '' : '（03:00 刷新前）');
        note.title = '每日 03:00 换日；每周日 03:00 刷新周本与联盟行动。';
    }

    function setSync(ok, text) {
        const chip = $('#syncChip');
        const label = $('#lastSync');
        if (chip) chip.classList.toggle('is-offline', !ok);
        if (label) {
            label.textContent = text || (ok
                ? '已同步 ' + (state.lastSync || new Date()).toLocaleTimeString('zh-CN', { hour12: false })
                : '同步失败');
        }
    }

    function setLoadingBusy(busy) {
        const btn = $('#refreshBtn');
        if (btn) {
            btn.disabled = !!busy;
            btn.classList.toggle('is-loading', !!busy);
        }
    }

    /* ---------- Summary cards ---------- */
    function renderSummary() {
        const s = state.data && state.data.summary ? state.data.summary : null;
        if (!s) return;
        const gold = $('#kpiGold');
        if (gold) {
            gold.textContent = GB.formatNumber(s.total_gold);
            gold.title = GB.formatExact(s.total_gold) + ' 金条';
        }
        const goldHint = $('#kpiGoldHint');
        if (goldHint) {
            const bits = [s.active_count + ' 个活动角色'];
            if (s.account_count > s.active_count) bits.push('共 ' + s.account_count + ' 个角色');
            goldHint.textContent = bits.join(' · ');
            goldHint.title = '当前 ' + s.active_count + ' 个活动角色，已封禁的账号不计入总金条；共 ' + s.account_count + ' 个角色。';
        }

        const change = $('#kpiChange');
        if (change) {
            const v = Number(s.total_change) || 0;
            change.textContent = signed(v);
            change.classList.remove('is-positive', 'is-negative', 'is-neutral');
            change.classList.add(v > 0 ? 'is-positive' : v < 0 ? 'is-negative' : 'is-neutral');
            change.title = signedExact(v) + ' 金条';
        }
        const changeHint = $('#kpiChangeHint');
        if (changeHint) {
            const points = state.data.gold_trend || [];
            const latest = points.length ? points[points.length - 1] : null;
            changeHint.textContent = '自上次重置变化以来' + (latest && latest.recorded ? ' · 今日 ' + signed(latest.daily_change) : '');
        }

        const banned = $('#kpiBanned');
        if (banned) {
            banned.textContent = String(s.banned_count);
            banned.classList.remove('is-positive', 'is-negative', 'is-neutral');
            banned.classList.add(s.banned_count > 0 ? 'is-negative' : 'is-neutral');
            banned.title = s.banned_count + ' 个账号处于封禁状态（共 ' + s.account_count + ' 个角色）';
        }
        const bannedHint = $('#kpiBannedHint');
        if (bannedHint) bannedHint.textContent = s.banned_count > 0 ? '封禁中 · 到期自动解封' : '当前没有封禁账号';

        const hero = $('#kpiHero');
        if (hero) {
            hero.textContent = String(s.hero_tracking);
            hero.classList.remove('is-positive', 'is-negative', 'is-neutral');
            hero.classList.add('is-neutral');
            hero.title = '卡英雄回归 ' + s.hero_tracking + ' 个：' + (s.hero_counting || 0) + ' 个卡回归中，' + (s.hero_ready || 0) + ' 个可登录激活';
        }
        const heroHint = $('#kpiHeroHint');
        if (heroHint) {
            if (!s.hero_tracking) {
                heroHint.textContent = '当前没有卡回归中的角色';
            } else {
                const parts = [];
                if (s.hero_ready) parts.push(s.hero_ready + ' 个可登录激活');
                if (s.hero_counting) parts.push(s.hero_counting + ' 个卡回归中');
                heroHint.textContent = parts.join(' · ');
            }
        }
    }

    /* ---------- Schedule & countdowns ---------- */
    function pad2(n) { return (n < 10 ? '0' : '') + n; }

    function formatCountdown(totalSeconds, withDays) {
        let sec = Math.max(0, Math.round(Number(totalSeconds) || 0));
        const days = Math.floor(sec / 86400);
        sec -= days * 86400;
        const hours = Math.floor(sec / 3600);
        sec -= hours * 3600;
        const mins = Math.floor(sec / 60);
        const secs = sec - mins * 60;
        if (withDays && days > 0) return days + '天 ' + pad2(hours) + ':' + pad2(mins) + ':' + pad2(secs);
        const totalHours = days * 24 + hours;
        return pad2(totalHours) + ':' + pad2(mins) + ':' + pad2(secs);
    }

    function tickClock() {
        if (!state.clock) return;
        const elapsed = (Date.now() - state.clock.baseAt) / 1000;
        const dailyLeft = Math.max(0, state.clock.dailyIn - elapsed);
        const weeklyLeft = Math.max(0, state.clock.weeklyIn - elapsed);
        const dailyEl = $('#dailyCountdown');
        const bossEl = $('#weeklyBossCountdown');
        const allianceEl = $('#allianceCountdown');
        if (dailyEl) dailyEl.textContent = dailyLeft > 0 ? formatCountdown(dailyLeft, false) : '即将刷新';
        if (bossEl) bossEl.textContent = weeklyLeft > 0 ? formatCountdown(weeklyLeft, true) : '即将刷新';
        if (allianceEl) allianceEl.textContent = weeklyLeft > 0 ? formatCountdown(weeklyLeft, true) : '即将刷新';
        const bar = $('#dailyProgress');
        if (bar) {
            const pct = Math.min(100, Math.max(0, ((DAILY_SECONDS - dailyLeft) / DAILY_SECONDS) * 100));
            bar.style.width = pct.toFixed(2) + '%';
        }
        // One quiet reload shortly after a daily/weekly boundary.
        if (state.loaded && (dailyLeft <= 0 || weeklyLeft <= 0) && Date.now() - state.reloadAt > 5000) {
            state.reloadAt = Date.now();
            load(false);
        }
    }

    function renderSchedule() {
        const s = state.data && state.data.schedule;
        if (!s) return;
        const setText = function (id, text) {
            const el = document.getElementById(id);
            if (el) el.textContent = text;
            return el;
        };
        const daily = s.daily || {};
        setText('dailyGameDate', '游戏日 ' + (s.game_date_label || '—'));
        setText('dailyName', daily.dungeon || '待确认');
        setText('dailyHint', (daily.weekday ? daily.weekday + ' · ' : '') + '每天 03:00 换本');
        setText('dailyNextName', (s.upcoming && s.upcoming[0]) ? s.upcoming[0].dungeon : '—');

        const upcoming = $('#upcomingList');
        if (upcoming) {
            const list = Array.isArray(s.upcoming) ? s.upcoming.slice(0, 7) : [];
            if (!list.length) {
                upcoming.innerHTML = '<div class="ov-upcoming__loading">未来排期暂时没有数据</div>';
            } else {
                upcoming.innerHTML = list.map(function (item) {
                    const md = String(item.date || '').slice(5).replace('-', '/');
                    return '<div class="ov-upcoming__item" title="' + esc(item.date_label + ' ' + item.weekday + ' · ' + item.dungeon) + '">' +
                        '<span class="ov-upcoming__rel">' + esc(item.relative || item.weekday) + '</span>' +
                        '<span class="ov-upcoming__date">' + esc(md + ' ' + item.weekday) + '</span>' +
                        '<strong class="ov-upcoming__dungeon">' + esc(item.dungeon) + '</strong>' +
                        '</div>';
                }).join('');
            }
        }

        const boss = s.weekly_boss || {};
        const bossName = setText('weeklyBossName', boss.name || '待确认');
        if (bossName) {
            bossName.title = boss.next_known && boss.next_name
                ? '下期：' + boss.next_name + '（周日 03:00 刷新后生效）'
                : '下期周本待刷新后确认';
        }
        setText('bossStage', '本周');
        const bossNext = $('#weeklyBossNext');
        if (bossNext) {
            if (boss.next_known && boss.next_name) {
                bossNext.innerHTML = '下期：<b>' + esc(boss.next_name) + '</b> · 周日 03:00 刷新后生效。';
            } else {
                bossNext.textContent = '下期周本待游戏内刷新后确认；每周日 03:00 准时换新。';
            }
        }

        const alliance = s.alliance || {};
        const allianceName = setText('allianceName', alliance.name || '待确认');
        if (allianceName) {
            allianceName.title = alliance.next_known && alliance.next_label
                ? '下期：' + alliance.next_label + '（' + (alliance.next_stage || '下一期') + '）'
                : '下期联盟排期以游戏内为准';
        }
        setText('allianceStage', alliance.stage || '本周');
        const allianceNext = $('#allianceNext');
        if (allianceNext) {
            if (alliance.next_known && alliance.next_label) {
                allianceNext.innerHTML = '下周日 03:00 后：<b>' + esc(alliance.next_label) + '</b>（' + esc(alliance.next_stage || '下一期') + '）。持续 7 天，不累积。';
            } else {
                allianceNext.textContent = '下期联盟排期以游戏内为准；本期持续 7 天，不累积。';
            }
        }

        const rules = $('#scheduleRules');
        if (rules) {
            rules.innerHTML = (s.rules || []).map(function (r) {
                return '<div class="ov-rule-item"><strong>' + esc(r.title) + '</strong><span>' + esc(r.detail) + '</span></div>';
            }).join('');
        }
        const sources = $('#scheduleSources');
        if (sources) {
            const links = (s.sources || []).map(function (src) {
                return '<a href="' + esc(src.url) + '" target="_blank" rel="noopener noreferrer" title="' + esc(src.note || '') + '">' + esc(src.label) + '</a>';
            });
            sources.innerHTML = '规则参考：' + (links.length ? links.join(' · ') : '游戏内公告') + '。实际刷新时间与奖励规则以游戏内为准。';
        }

        state.clock = {
            baseAt: Date.now(),
            dailyIn: Number(s.next_daily_reset_in_seconds) || 0,
            weeklyIn: Number(s.next_weekly_reset_in_seconds) || 0,
        };
        tickClock();
    }

    /* ---------- Sprout summary (compact main-panel view) ---------- */
    function sproutStatusText(sp) {
        if (!sp) return '';
        if (sp.status === 'achieved') return '已达成';
        if (sp.status === 'upcoming') return '还没到起始日';
        if (sp.status === 'invalid') return '起始日期无效';
        return '还剩 ' + (Number(sp.remaining) || 0) + ' 天';
    }

    function renderSprouts() {
        const host = $('#sproutList');
        if (!host) return;
        const list = state.data && Array.isArray(state.data.sprouts) ? state.data.sprouts : [];
        const badge = $('#sproutCount');
        const active = list.filter(function (x) {
            const st = x && x.sprout ? x.sprout.status : '';
            return st === 'near' || st === 'active' || st === 'upcoming';
        }).length;
        if (badge) badge.textContent = list.length ? (active ? active + ' 项进行中' : list.length + ' 项') : '暂无';
        if (!list.length) {
            host.innerHTML = '<div class="ov-sprout-empty"><strong>还没有萌芽计划</strong><span>记录一个起始日，这里会显示最近进度。</span></div>';
            return;
        }
        // Keep the main panel quiet: only the two most urgent sprout plans
        // are listed; /days-tracker remains the place for the full list.
        const shown = list.slice(0, 2);
        let html = shown.map(function (item) {
            const sp = item.sprout || {};
            const pct = Math.max(0, Math.min(100, Number(sp.progress) || 0));
            const status = sp.status || 'invalid';
            let dayHtml;
            if (status === 'achieved') dayHtml = '<b>已达成</b>';
            else if (status === 'upcoming') dayHtml = '未开始';
            else if (status === 'invalid') dayHtml = '日期无效';
            else dayHtml = '第 <b>' + (Number(sp.day) || 0) + '</b> 天';
            const meta = status === 'achieved' ? '14 天目标完成' : sproutStatusText(sp);
            const start = sp.start_date ? '起始 ' + String(sp.start_date).slice(5).replace('-', '/') : '';
            const name = item.account_name || '未命名角色';
            const notes = sp.notes ? ' · ' + sp.notes : '';
            return '<div class="ov-sprout-row is-' + esc(status) + '">' +
                '<div class="ov-sprout-row__top"><span class="ov-sprout-row__name" title="' + esc(name + notes) + '">' + esc(name) + '</span><span class="ov-sprout-row__day">' + dayHtml + '</span></div>' +
                '<div class="ov-sprout-row__bar"><i style="width:' + pct + '%"></i></div>' +
                '<div class="ov-sprout-row__meta"><span>' + esc(meta) + '</span><span>' + esc(start) + '</span></div>' +
                '</div>';
        }).join('');
        if (list.length > shown.length) {
            html += '<div class="ov-sprout-more">另有 ' + (list.length - shown.length) + ' 项在萌芽计划中，点下方查看全部。</div>';
        }
        host.innerHTML = html;
    }

    /* ---------- Chart helpers that are not geometry ---------- */
    function emptyHtml(kind, message, retry) {
        const icon = kind === 'error' ? 'alert' : 'activity';
        return '<div class="ov-empty">' +
            '<span class="ov-empty__icon" aria-hidden="true" data-icon="' + icon + '"></span>' +
            '<strong>' + esc(kind === 'error' ? '概览数据加载失败' : '还没有金条记录') + '</strong>' +
            '<span>' + esc(message || (kind === 'error' ? '请确认本地服务正在运行。' : '聚焦游戏窗口按 F9 识别一次金条，这里就会出现走势。')) + '</span>' +
            (retry ? '<button type="button" class="ov-retry" data-ov-retry="1">' + GB.icon('refresh') + '重新加载</button>' : '') +
            '</div>';
    }

    function tooltipHtml(point, rows) {
        return '<div class="ov-tooltip__date">' + esc(point.date) + ' ' + esc(weekdayOf(point.date)) + '</div>' + rows;
    }


    /* ---------- Chart geometry helpers ---------- */
    function niceDomain(min, max) {
        let lo = Number(min) || 0;
        let hi = Number(max) || 0;
        if (lo > hi) { const t = lo; lo = hi; hi = t; }
        if (hi - lo < 1e-9) {
            const bump = Math.max(Math.abs(hi) * 0.08, 1);
            lo = Math.max(0, hi - bump);
            hi = hi + bump;
        }
        const span = hi - lo;
        const rawStep = span / 4;
        const mag = Math.pow(10, Math.floor(Math.log10(rawStep || 1)));
        const norm = rawStep / mag;
        const step = (norm <= 1 ? 1 : norm <= 2 ? 2 : norm <= 2.5 ? 2.5 : norm <= 5 ? 5 : 10) * mag;
        const low = Math.max(0, Math.floor((lo - span * 0.1) / step) * step);
        const high = Math.ceil((hi + span * 0.08) / step) * step;
        return { lo: low, hi: high > low ? high : low + step, step: step };
    }

    function niceAbs(value) {
        if (!(value > 0)) return 0;
        const mag = Math.pow(10, Math.floor(Math.log10(value)));
        const norm = value / mag;
        const n = norm <= 1 ? 1 : norm <= 2 ? 2 : norm <= 2.5 ? 2.5 : norm <= 5 ? 5 : 10;
        return n * mag;
    }

    function round1(n) { return Math.round(n * 10) / 10; }
    function clamp(n, min, max) { return Math.max(min, Math.min(max, n)); }

    function chartWidth(host, fallback) {
        return Math.max(220, Math.round(host.clientWidth || fallback || 680));
    }

    /* ---------- Gold total line chart ---------- */
    function drawGoldChart(points) {
        const host = $('#goldChart');
        if (!host) return;
        const width = chartWidth(host, 720);
        const compact = width < 560;
        const height = compact ? 230 : 300;
        const pad = { top: 15, right: 14, bottom: 30, left: compact ? 45 : 54 };
        const plotW = width - pad.left - pad.right;
        const plotH = height - pad.top - pad.bottom;
        const values = points.map(function (p) { return Number(p.total_gold) || 0; });
        const domain = niceDomain(Math.min.apply(null, values), Math.max.apply(null, values));
        const spanY = domain.hi - domain.lo || 1;
        const n = points.length;
        const xFor = function (i) {
            return n <= 1 ? pad.left + plotW / 2 : pad.left + (i / (n - 1)) * plotW;
        };
        const yFor = function (v) { return pad.top + ((domain.hi - v) / spanY) * plotH; };

        const ticks = [];
        for (let v = domain.lo; v <= domain.hi + domain.step * 0.001; v += domain.step) ticks.push(v);

        let svg = '<svg class="ov-svg" viewBox="0 0 ' + width + ' ' + height + '" width="' + width + '" height="' + height + '" aria-hidden="true" focusable="false">';
        svg += '<defs><linearGradient id="ovGoldArea" x1="0" y1="0" x2="0" y2="1">' +
            '<stop offset="0%" class="ov-area-stop-top"/><stop offset="100%" class="ov-area-stop-bottom"/></linearGradient></defs>';

        ticks.forEach(function (v) {
            const y = round1(yFor(v));
            svg += '<line class="' + (Math.abs(v) < 1e-9 ? 'ov-svg-zero' : 'ov-svg-grid') + '" x1="' + pad.left + '" y1="' + y + '" x2="' + (width - pad.right) + '" y2="' + y + '"/>';
            svg += '<text class="ov-svg-axis" x="' + (pad.left - 8) + '" y="' + (y + 3.5) + '" text-anchor="end">' + esc(compactAxis(v)) + '</text>';
        });

        const coords = points.map(function (p, i) {
            return { x: round1(xFor(i)), y: round1(yFor(Number(p.total_gold) || 0)) };
        });
        let lineD = '';
        coords.forEach(function (c, i) { lineD += (i ? 'L' : 'M') + c.x + ' ' + c.y; });
        const baseline = pad.top + plotH;
        let areaD = lineD;
        if (n > 1) {
            areaD += ' L' + coords[n - 1].x + ' ' + baseline + ' L' + coords[0].x + ' ' + baseline + ' Z';
            svg += '<path class="ov-svg-area" d="' + areaD + '"/>';
        }
        if (n > 1) {
            svg += '<path class="ov-svg-line ov-svg-line--draw" d="' + lineD + '"/>';
        }

        if (n === 1) {
            svg += '<circle class="ov-svg-dot ov-svg-dot--last" cx="' + coords[0].x + '" cy="' + coords[0].y + '" r="5"/>';
        } else {
            points.forEach(function (p, i) {
                if (i === n - 1) return;
                if (!p.recorded) return;
                svg += '<circle class="ov-svg-dot" cx="' + coords[i].x + '" cy="' + coords[i].y + '" r="3"/>';
            });
            const last = coords[n - 1];
            svg += '<circle class="ov-svg-pulse" cx="' + last.x + '" cy="' + last.y + '" r="5.5"/>';
            svg += '<circle class="ov-svg-dot ov-svg-dot--last" cx="' + last.x + '" cy="' + last.y + '" r="5"/>';
        }

        // X-axis labels: show all seven for the 7-day view; otherwise keep ~5 anchors.
        let labelIdxs;
        if (n <= 7) {
            labelIdxs = points.map(function (_, i) { return i; });
        } else {
            const count = compact ? 3 : 5;
            labelIdxs = [];
            for (let k = 0; k < count; k++) {
                const idx = Math.round((k * (n - 1)) / (count - 1));
                if (labelIdxs.indexOf(idx) < 0) labelIdxs.push(idx);
            }
        }
        labelIdxs.forEach(function (i) {
            svg += '<text class="ov-svg-axis" x="' + round1(xFor(i)) + '" y="' + (height - 8) + '" text-anchor="middle">' + esc(points[i].date.slice(5).replace('-', '/')) + '</text>';
        });

        svg += '<line id="ovLineCross" class="ov-svg-cross" x1="0" y1="' + pad.top + '" x2="0" y2="' + baseline + '"/>';
        svg += '<circle id="ovLineDot" class="ov-svg-hover-dot" cx="0" cy="0" r="4.8"/>';
        svg += '</svg><div class="ov-tooltip" id="ovLineTip"></div>';

        host.innerHTML = svg;
        const svgEl = host.querySelector('svg');
        const cross = host.querySelector('#ovLineCross');
        const dot = host.querySelector('#ovLineDot');
        const tip = host.querySelector('#ovLineTip');
        if (!svgEl || !cross || !dot || !tip) return;

        function hide() {
            cross.style.opacity = '0';
            dot.style.opacity = '0';
            tip.classList.remove('is-visible');
        }

        function move(e) {
            const rect = svgEl.getBoundingClientRect();
            if (!rect.width) return;
            const px = ((e.clientX - rect.left) / rect.width) * width;
            if (px < pad.left - 10 || px > width - pad.right + 10) { hide(); return; }
            let idx = 0;
            if (n > 1) idx = Math.round(((px - pad.left) / plotW) * (n - 1));
            idx = clamp(idx, 0, n - 1);
            const p = points[idx];
            const c = coords[idx];
            cross.setAttribute('x1', c.x);
            cross.setAttribute('x2', c.x);
            cross.style.opacity = '1';
            dot.setAttribute('cx', c.x);
            dot.setAttribute('cy', c.y);
            dot.style.opacity = '1';

            const ch = Number(p.daily_change) || 0;
            tip.innerHTML = tooltipHtml(p,
                '<div class="ov-tooltip__row"><span>总金条</span><strong>' + esc(GB.formatExact(p.total_gold)) + '</strong></div>' +
                '<div class="ov-tooltip__row"><span>当日变化</span><strong class="' + (ch > 0 ? 'is-up' : ch < 0 ? 'is-down' : '') + '">' + esc(signedExact(ch)) + '</strong></div>' +
                '<div class="ov-tooltip__row"><span>记录状态</span><strong>' + (p.recorded ? '有更新' : '无新记录') + '</strong></div>');
            const tipW = 162;
            const left = clamp(px - tipW / 2, 6, width - tipW - 6);
            const top = clamp(c.y - 92, 4, height - 88);
            tip.style.left = left + 'px';
            tip.style.top = top + 'px';
            tip.style.width = tipW + 'px';
            tip.classList.add('is-visible');
        }

        svgEl.addEventListener('pointermove', move);
        svgEl.addEventListener('pointerdown', move);
        svgEl.addEventListener('pointerleave', hide);
        svgEl.addEventListener('pointercancel', hide);
        svgEl.addEventListener('pointerup', function (e) { if (e.pointerType === 'touch') hide(); });
    }

    /* ---------- Daily change bar chart ---------- */
    function drawChangeChart(points) {
        const host = $('#changeChart');
        if (!host) return;
        const width = chartWidth(host, 330);
        const compact = width < 300;
        const height = compact ? 176 : 238;
        const pad = { top: 12, right: 6, bottom: 24, left: compact ? 42 : 46 };
        const plotW = width - pad.left - pad.right;
        const plotH = height - pad.top - pad.bottom;
        const values = points.map(function (p) { return Number(p.daily_change) || 0; });
        const n = points.length;
        let posMax = 0;
        let negMax = 0;
        values.forEach(function (v) { if (v > 0) posMax = Math.max(posMax, v); else if (v < 0) negMax = Math.max(negMax, -v); });
        let topVal = posMax > 0 ? niceAbs(posMax) : 0;
        let bottomVal = negMax > 0 ? -niceAbs(negMax) : 0;
        if (topVal === 0 && bottomVal === 0) { topVal = 1; bottomVal = -1; }
        else if (topVal === 0) topVal = niceAbs(negMax) * 0.18;
        else if (bottomVal === 0) bottomVal = -niceAbs(posMax) * 0.18;
        const span = topVal - bottomVal || 1;
        const yFor = function (v) { return pad.top + ((topVal - v) / span) * plotH; };
        const zeroY = round1(yFor(0));
        const band = plotW / n;
        const barW = Math.max(2, Math.min(16, band * 0.56));

        let svg = '<svg class="ov-svg" viewBox="0 0 ' + width + ' ' + height + '" width="' + width + '" height="' + height + '" aria-hidden="true" focusable="false">';
        const tickVals = [topVal, 0, bottomVal].filter(function (v, i, arr) { return arr.findIndex(function (x) { return Math.abs(x - v) < 1e-9; }) === i; });
        tickVals.forEach(function (v) {
            const y = round1(yFor(v));
            svg += '<line class="' + (Math.abs(v) < 1e-9 ? 'ov-svg-zero' : 'ov-svg-grid') + '" x1="' + pad.left + '" y1="' + y + '" x2="' + (width - pad.right) + '" y2="' + y + '"/>';
            svg += '<text class="ov-svg-axis" x="' + (pad.left - 6) + '" y="' + (y + 3.5) + '" text-anchor="end">' + (Math.abs(v) < 1e-9 ? '0' : esc(compactAxis(v))) + '</text>';
        });

        svg += '<g class="ov-bars-group" id="ovBarsGroup">';
        values.forEach(function (v, i) {
            const x = pad.left + band * (i + 0.5) - barW / 2;
            const yv = yFor(v);
            const top = Math.min(zeroY, yv);
            const h = Math.abs(yv - zeroY);
            if (v === 0) return;
            svg += '<rect class="ov-bar ' + (v > 0 ? 'is-up' : 'is-down') + '" data-bar-idx="' + i + '" x="' + round1(x) + '" y="' + round1(top) + '" width="' + round1(barW) + '" height="' + round1(Math.max(h, 1.5)) + '" rx="' + round1(Math.min(3, barW / 2)) + '"/>';
        });
        svg += '</g>';

        let labelIdxs;
        if (n <= 7) {
            labelIdxs = points.map(function (_, i) { return i; });
        } else {
            const count = compact ? 3 : 5;
            labelIdxs = [];
            for (let k = 0; k < count; k++) {
                const idx = Math.round((k * (n - 1)) / (count - 1));
                if (labelIdxs.indexOf(idx) < 0) labelIdxs.push(idx);
            }
        }
        labelIdxs.forEach(function (i) {
            const x = pad.left + band * (i + 0.5);
            svg += '<text class="ov-svg-axis" x="' + round1(x) + '" y="' + (height - 7) + '" text-anchor="middle">' + esc(points[i].date.slice(5).replace('-', '/')) + '</text>';
        });
        svg += '</svg><div class="ov-tooltip" id="ovBarTip"></div>';
        host.innerHTML = svg;

        const svgEl = host.querySelector('svg');
        const tip = host.querySelector('#ovBarTip');
        const group = host.querySelector('#ovBarsGroup');
        if (!svgEl || !tip || !group) return;
        let activeBar = null;

        function clearActive() {
            if (activeBar) { activeBar.classList.remove('is-hover'); activeBar = null; }
            group.classList.remove('is-dim');
            tip.classList.remove('is-visible');
        }

        function move(e) {
            const rect = svgEl.getBoundingClientRect();
            if (!rect.width) return;
            const px = ((e.clientX - rect.left) / rect.width) * width;
            if (px < pad.left - 2 || px > width - pad.right + 2) { clearActive(); return; }
            const idx = clamp(Math.floor((px - pad.left) / band), 0, n - 1);
            const p = points[idx];
            const v = values[idx];
            const bar = group.querySelector('[data-bar-idx="' + idx + '"]');
            if (activeBar && activeBar !== bar) activeBar.classList.remove('is-hover');
            activeBar = bar;
            group.classList.add('is-dim');
            if (activeBar) activeBar.classList.add('is-hover');

            tip.innerHTML = tooltipHtml(p,
                '<div class="ov-tooltip__row"><span>当日变化</span><strong class="' + (v > 0 ? 'is-up' : v < 0 ? 'is-down' : '') + '">' + esc(signedExact(v)) + '</strong></div>' +
                '<div class="ov-tooltip__row"><span>当天总量</span><strong>' + esc(GB.formatExact(p.total_gold)) + '</strong></div>' +
                '<div class="ov-tooltip__row"><span>记录状态</span><strong>' + (p.recorded ? '有更新' : '无新记录') + '</strong></div>');
            const tipW = 166;
            const left = clamp(px - tipW / 2, 4, width - tipW - 4);
            const barCenterY = round1(yFor(v));
            const top = clamp(barCenterY - 96, 4, height - 88);
            tip.style.left = left + 'px';
            tip.style.top = top + 'px';
            tip.style.width = tipW + 'px';
            tip.classList.add('is-visible');
        }

        svgEl.addEventListener('pointermove', move);
        svgEl.addEventListener('pointerdown', move);
        svgEl.addEventListener('pointerleave', clearActive);
        svgEl.addEventListener('pointercancel', clearActive);
        svgEl.addEventListener('pointerup', function (e) { if (e.pointerType === 'touch') clearActive(); });
    }

    /* ---------- Charts orchestration ---------- */
    function renderCharts() {
        const data = state.data;
        let points = data && Array.isArray(data.gold_trend) ? data.gold_trend.slice() : [];
        const line = $('#goldChart');
        const bars = $('#changeChart');
        const totalEl = $('#chartTotal');
        const deltaEl = $('#chartDelta');
        const hintEl = $('#chartHint');
        const sumEl = $('#dailySum');
        if (!line || !bars) return;

        // Drop leading empty calendar days so the first 7/30/90-day view starts
        // at the first day with data instead of drawing a long zero baseline.
        const firstDataIdx = points.findIndex(function (p) { return !!p.recorded || (Number(p.total_gold) || 0) > 0 || (Number(p.account_count) || 0) > 0; });
        if (firstDataIdx > 0) points = points.slice(firstDataIdx);
        const hasData = firstDataIdx >= 0;
        if (!hasData) {
            line.innerHTML = emptyHtml('empty', '聚焦游戏窗口按 F9 识别一次金条，这里就会出现走势。', false);
            bars.innerHTML = emptyHtml('empty', '识别金条后，每天的变化会显示在这里。', false);
            hydrateIcons(line); hydrateIcons(bars);
            if (totalEl) { totalEl.textContent = '—'; totalEl.title = ''; }
            if (deltaEl) { deltaEl.textContent = ''; deltaEl.className = 'ov-delta'; }
            if (hintEl) hintEl.textContent = '暂无金条记录';
            if (sumEl) { sumEl.textContent = '—'; sumEl.className = 'ov-mini-sum'; }
            return;
        }

        const first = points[0];
        const last = points[points.length - 1];
        const spanDelta = (Number(last.total_gold) || 0) - (Number(first.total_gold) || 0);
        if (totalEl) {
            totalEl.textContent = GB.formatNumber(last.total_gold);
            totalEl.title = GB.formatExact(last.total_gold) + ' 金条';
        }
        if (deltaEl) {
            setDeltaClass(deltaEl, spanDelta);
            const iconName = spanDelta > 0 ? 'trendingUp' : spanDelta < 0 ? 'trendingDown' : 'activity';
            deltaEl.innerHTML = GB.icon(iconName) + '<span>区间 ' + esc(signed(spanDelta)) + '</span>';
            deltaEl.title = '所选 ' + state.days + ' 天区间：' + signedExact(spanDelta) + ' 金条';
        }
        if (hintEl) {
            const recordedDays = points.filter(function (p) { return p.recorded; }).length;
            hintEl.textContent = '最近记录 ' + (data.summary.last_update ? GB.timeAgo(data.summary.last_update) : '—') + ' · 有记录 ' + recordedDays + ' 天';
            hintEl.title = data.summary.last_update ? '最近一条金条记录：' + data.summary.last_update : '';
        }
        drawGoldChart(points);
        drawChangeChart(points);

        const sum = points.reduce(function (acc, p) { return acc + (Number(p.daily_change) || 0); }, 0);
        if (sumEl) {
            sumEl.textContent = '区间 ' + signed(sum);
            sumEl.className = 'ov-mini-sum' + (sum > 0 ? ' is-up' : sum < 0 ? ' is-down' : '');
            sumEl.title = '所选 ' + state.days + ' 天每日变化合计：' + signedExact(sum) + ' 金条';
        }
    }

    function renderFooter() {
        const data = state.data;
        if (!data) return;
        const s = data.summary;
        const meta = $('#ovFootMeta');
        if (meta) {
            meta.textContent = '共 ' + s.account_count + ' 个角色 · ' + s.history_count + ' 条金条记录' +
                (s.last_update ? ' · 最近记录 ' + s.last_update : '');
        }
        const ver = $('#ovVersion');
        if (ver) ver.textContent = '金条管家 v' + (data.version || '1.5');
    }

    function renderRange() {
        $$('#rangeSwitch [data-days]').forEach(function (btn) {
            const on = Number(btn.dataset.days) === state.days;
            btn.classList.toggle('is-active', on);
            btn.setAttribute('aria-pressed', on ? 'true' : 'false');
        });
    }

    // Everything that changes the visible snapshot except the ticking
    // countdown values. Keeping this key means an unchanged 30-second poll or
    // SSE event does not rebuild any DOM at all.
    function viewKey(data) {
        if (!data) return '';
        const s = data.schedule || {};
        const boss = s.weekly_boss || {};
        const alliance = s.alliance || {};
        return JSON.stringify([
            data.days, data.summary, data.gold_trend, data.sprouts,
            s.game_date, s.game_date_label, s.daily, s.upcoming,
            [boss.name, boss.next_name, boss.next_known, boss.reset_at],
            [alliance.name, alliance.stage, alliance.next_name, alliance.next_known, alliance.next_label, alliance.next_stage],
            s.rules, s.sources,
        ]);
    }

    function applyClock() {
        const s = state.data && state.data.schedule;
        if (!s) return;
        state.clock = {
            baseAt: Date.now(),
            dailyIn: Number(s.next_daily_reset_in_seconds) || 0,
            weeklyIn: Number(s.next_weekly_reset_in_seconds) || 0,
        };
        tickClock();
    }

    function renderAll() {
        renderRange();
        renderSummary();
        renderSchedule();
        renderSprouts();
        renderCharts();
        renderFooter();
        renderDateChrome();
    }

    function renderLoadError(err) {
        const msg = (err && err.message) || '无法读取本地概览数据';
        const line = $('#goldChart');
        const bars = $('#changeChart');
        if (line) {
            line.innerHTML = emptyHtml('error', msg, true);
            hydrateIcons(line);
        }
        if (bars) {
            bars.innerHTML = emptyHtml('error', '图表暂时无法加载。', true);
            hydrateIcons(bars);
        }
        ['kpiGold', 'kpiChange', 'kpiBanned', 'kpiHero'].forEach(function (id) {
            const el = document.getElementById(id);
            if (el) el.textContent = '—';
        });
        const gh = $('#kpiGoldHint'); if (gh) gh.textContent = '暂时无法读取角色数据';
        const ch = $('#kpiChangeHint'); if (ch) ch.textContent = '请确认本地服务正在运行';
        const bh = $('#kpiBannedHint'); if (bh) bh.textContent = '请稍后重试';
        const hh = $('#kpiHeroHint'); if (hh) hh.textContent = '请稍后重试';
        const totalEl = $('#chartTotal'); if (totalEl) totalEl.textContent = '—';
        const deltaEl = $('#chartDelta'); if (deltaEl) { deltaEl.textContent = ''; deltaEl.className = 'ov-delta'; }
        const hintEl = $('#chartHint'); if (hintEl) hintEl.textContent = '加载失败';
        const sumEl = $('#dailySum'); if (sumEl) { sumEl.textContent = '—'; sumEl.className = 'ov-mini-sum'; }
        const foot = $('#ovFootMeta'); if (foot) foot.textContent = '概览数据加载失败 · 请确认本地服务正在运行';
        const name = $('#dailyName'); if (name) name.textContent = '暂时无法读取日程';
        const upcoming = $('#upcomingList'); if (upcoming) upcoming.innerHTML = '<div class="ov-upcoming__loading">每日排期暂时无法读取</div>';
        const sproutList = $('#sproutList');
        if (sproutList) sproutList.innerHTML = '<div class="ov-sprout-empty"><strong>萌芽计划暂时无法读取</strong><span>请确认本地服务正在运行后重试。</span></div>';
        const sproutCount = $('#sproutCount'); if (sproutCount) sproutCount.textContent = '—';
        const clockEls = ['dailyCountdown', 'weeklyBossCountdown', 'allianceCountdown'];
        clockEls.forEach(function (id) { const el = document.getElementById(id); if (el) el.textContent = '—'; });
    }

    /* ---------- Loading ---------- */
    async function load(force, options) {
        const chartsOnly = !!(options && options.chartsOnly);
        if (state.loading) {
            state.queued = true;
            state.queuedChartsOnly = state.queuedChartsOnly || chartsOnly;
            return;
        }
        state.loading = true;
        const seq = ++state.reqSeq;
        const days = state.days;
        setLoadingBusy(true);
        setSync(true, '同步中…');
        try {
            const data = await GB.api('/api/overview?days=' + encodeURIComponent(days));
            if (seq !== state.reqSeq || days !== state.days) return;
            const key = viewKey(data);
            const changed = key !== state.renderedKey;
            state.data = data;
            state.loaded = true;
            state.lastSync = new Date();
            state.lastLoadAt = Date.now();
            setSync(true);
            if (chartsOnly) {
                // Range switching must only touch the chart card; KPI cards,
                // schedule and sprout summary are independent of the range.
                if (changed) {
                    state.renderedKey = key;
                    renderAll();
                } else {
                    renderRange();
                    renderCharts();
                    renderFooter();
                    applyClock();
                }
            } else if (changed) {
                state.renderedKey = key;
                renderAll();
            } else if (force) {
                // Manual refresh of unchanged data: redraw charts, keep the
                // rest of the DOM untouched (only the sync label changes).
                renderRange();
                renderCharts();
                renderFooter();
                applyClock();
            } else {
                // Unchanged background poll: only move the countdown clock.
                renderRange();
                renderFooter();
                applyClock();
            }
        } catch (err) {
            if (seq !== state.reqSeq || days !== state.days) return;
            setSync(false, '同步失败');
            console.error('overview load failed', err);
            if (chartsOnly && state.data && state.data.days) {
                // Keep the active range and the chart in sync if the switch
                // request failed; the next manual retry can try again.
                state.days = state.data.days;
                writeDays();
                renderRange();
            }
            if (!state.loaded) renderLoadError(err);
            else if (force) GB.toast((err && err.message) || '刷新概览失败', 'error');
        } finally {
            if (seq === state.reqSeq) {
                state.loading = false;
                setLoadingBusy(false);
                if (state.queued) {
                    state.queued = false;
                    const queuedChartsOnly = state.queuedChartsOnly;
                    state.queuedChartsOnly = false;
                    setTimeout(function () { load(false, { chartsOnly: queuedChartsOnly }); }, 30);
                }
            }
        }
    }

    /* ---------- Events ---------- */
    function bindEvents() {
        const refresh = $('#refreshBtn');
        if (refresh) refresh.addEventListener('click', function () { load(true); });

        const range = $('#rangeSwitch');
        if (range) range.addEventListener('click', function (e) {
            const btn = e.target.closest('[data-days]');
            if (!btn) return;
            const days = Number(btn.dataset.days);
            if (DAY_OPTIONS.indexOf(days) < 0 || days === state.days) return;
            state.days = days;
            writeDays();
            renderRange();
            load(true, { chartsOnly: true });
        });

        document.addEventListener('click', function (e) {
            const retry = e.target.closest('[data-ov-retry]');
            if (retry) load(true);
        });

        // Coalesce bursts of OCR/update events into one reload, and ignore
        // them while hidden or already loading.
        const schedule = GB.debounce(function () {
            if (document.visibilityState !== 'visible' || !state.loaded || state.loading) return;
            load(false);
        }, 250);
        GB.realtime.on('data_updated', schedule);
        GB.realtime.on('update_single_account', schedule);
        // The initial SSE connect fires right after the first fetch; only
        // re-fetch there if the page's snapshot is already a few seconds old.
        GB.realtime.on('connect', function () {
            if (state.loaded && Date.now() - state.lastLoadAt > 5000) schedule();
        });

        document.addEventListener('visibilitychange', function () {
            if (document.visibilityState === 'visible' && state.loaded && Date.now() - state.lastLoadAt > 2000) load(false);
        });
        window.addEventListener('resize', GB.debounce(function () {
            if (state.data) renderCharts();
        }, 120));
        setInterval(function () {
            if (document.visibilityState === 'visible' && state.loaded && !state.loading) load(false);
        }, 30000);
        setInterval(function () { renderDateChrome(); }, 60000);
    }

    function init() {
        hydrateIcons();
        renderDateChrome();
        renderRange();
        bindEvents();
        if (!state.clockTimer) state.clockTimer = setInterval(tickClock, 1000);
        load(true);
    }

    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
    else init();
})();
