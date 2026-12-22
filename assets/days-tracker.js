/* 金条管家 · 萌芽计划（days tracker）
   - 数据：GET/POST /api/days-tracker-entries、DELETE /api/days-tracker-entries/{account_name}
   - 第 0 天起算，第 14 天达成目标；去掉旧版的 localStorage 静默兜底，失败时清晰报错，避免数据分叉
   - 本页所有日期运算均以“北京时间 03:00 分日”为口径，详见下方日期工具函数注释
*/
(function () {
    'use strict';

    const DAY_TARGET = 14;                 // 第 14 天达成目标
    const BJ_OFFSET_MS = 8 * 3600 * 1000;  // 北京时间 = UTC+8
    const DAY_CUTOFF_MS = 3 * 3600 * 1000; // 每日 03:00 分日
    const MS_PER_DAY = 24 * 3600 * 1000;

    const state = {
        entries: [],
        loaded: false,
        loading: false,
        loadError: null,
        sort: 'daysLeft_asc',
        editing: null,           // 正在编辑的 account_name；null 表示新增
        submitting: false,
        busyAccounts: new Set(), // 行内操作（设为今日 / 删除）进行中的角色
        defaultStartDate: '',    // 新增表单自动填入的默认起始日（用于跨 03:00 后判断是否仍未被用户改动）
        lastLoadedAt: 0,
        lastRenderedDay: '',
    };

    const els = {};
    let rolloverTimer = null;

    function byId(id) { return document.getElementById(id); }
    function esc(value) { return GB.escapeHtml(value); }

    function hydrateIcons(root) {
        (root || document).querySelectorAll('[data-icon]').forEach(function (node) {
            if (node.querySelector('svg')) return;
            node.innerHTML = GB.icon(node.getAttribute('data-icon'));
        });
    }

    function prefersReducedMotion() {
        return !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
    }

    function formatClock(date) {
        try {
            return date.toLocaleTimeString('zh-CN', { hour12: false });
        } catch (_) {
            return '';
        }
    }

    /* =========================================================================
       日期 / 天数口径（与旧版 getDaysDiff 保持一致）
       -------------------------------------------------------------------------
       旧版逻辑：
         1) 取当前北京时间（UTC+8）；
         2) 若北京时间小时数 < 3，则把“今天”视为前一天（03:00 分日）；
         3) 把生效日的 00:00 与起始日 00:00 相减，向下取整得到天数；
         4) 起始日当天 = 第 0 天，第 14 天达成目标。

       旧实现把本机时区、new Date('YYYY-MM-DD') 的 UTC 解析和 setHours 混在一起，
       在非 UTC+8 的环境里会漂移。这里改为纯日历日序号运算：
         - 将时间戳 +8h 得到北京时间“墙上时钟”，再 -3h，其 UTC 年月日即“生效日”；
         - 起始日 'YYYY-MM-DD' 只解析成 UTC 日历日序号，不做本地时区换算；
         - 两者相减 / 86400000 即天数，不受浏览器所在时区与夏令时影响。

       已验证边界：北京时间 02:59:59 仍按前一天计算；03:00:00 起按当天计算；
       起始日为今天 → 0；昨天 → 1；14 天前 → 14（已达成）；15 天前 → 15（已超过目标）。
       ========================================================================= */
    function pad2(n) { return n < 10 ? '0' + n : String(n); }

    function parseYMD(value) {
        const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(value === null || value === undefined ? '' : value).trim());
        if (!m) return null;
        const y = Number(m[1]);
        const mo = Number(m[2]);
        const d = Number(m[3]);
        const stamp = Date.UTC(y, mo - 1, d);
        const check = new Date(stamp);
        if (check.getUTCFullYear() !== y || check.getUTCMonth() !== mo - 1 || check.getUTCDate() !== d) return null;
        return stamp;
    }

    // 把“当前时刻”按北京时间 03:00 分日折算成生效日的 UTC 日期（仅用于取年月日）
    function effectiveDayShifted(now) {
        const base = now instanceof Date ? now.getTime() : (typeof now === 'number' ? now : Date.now());
        return new Date(base + BJ_OFFSET_MS - DAY_CUTOFF_MS);
    }

    // 生效日（与 getDaysDiff 的“今天”完全一致）；用于默认起始日与“设为今日”
    function effectiveTodayYMD(now) {
        const s = effectiveDayShifted(now);
        return String(s.getUTCFullYear()) + '-' + pad2(s.getUTCMonth() + 1) + '-' + pad2(s.getUTCDate());
    }

    function effectiveDayStamp(now) {
        const s = effectiveDayShifted(now);
        return Date.UTC(s.getUTCFullYear(), s.getUTCMonth(), s.getUTCDate());
    }

    // 返回距起始日的天数：起始日当天为 0；起始日在未来时为负数；日期非法返回 null
    function getDaysDiff(startDateStr, now) {
        const startStamp = parseYMD(startDateStr);
        if (startStamp === null) return null;
        return Math.round((effectiveDayStamp(now) - startStamp) / MS_PER_DAY);
    }

    function formatDateLabel(value) {
        const stamp = parseYMD(value);
        if (stamp === null) return value ? String(value) : '—';
        const d = new Date(stamp);
        const week = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'][d.getUTCDay()];
        return d.getUTCFullYear() + '-' + pad2(d.getUTCMonth() + 1) + '-' + pad2(d.getUTCDate()) + ' ' + week;
    }

    /* 根据起始日得到展示与统计所需的全部状态：
       未开始（<0） / 进行中（0–10） / 即将到期（11–13） / 已达成（>=14） */
    function describeEntry(startDate, now) {
        const days = getDaysDiff(startDate, now);
        if (days === null) {
            return {
                days: null, status: 'invalid', statusText: '日期无效', badge: 'badge--gray', icon: 'alert',
                remaining: null, progress: 0, dayText: '—', remainingText: '起始日期无效',
                note: '起始日期格式无效，请编辑记录重新选择日期。',
            };
        }
        if (days < 0) {
            return {
                days: days, status: 'upcoming', statusText: '未开始', badge: 'badge--gray', icon: 'calendar',
                remaining: null, progress: 0, dayText: '未开始', remainingText: '距开始还有 ' + (-days) + ' 天',
                note: '起始日期晚于当前生效日，尚未开始计算。',
            };
        }
        const remaining = Math.max(0, DAY_TARGET - days);
        const progress = Math.min(100, Math.max(0, Math.round((days / DAY_TARGET) * 100)));
        if (days >= DAY_TARGET) {
            const over = days - DAY_TARGET;
            return {
                days: days, status: 'achieved', statusText: '已达成', badge: 'badge--green', icon: 'checkCircle',
                remaining: 0, progress: 100, dayText: '第 ' + days + ' 天',
                remainingText: over === 0 ? '今天是第 14 天，目标已达成' : '已超过 14 天目标 ' + over + ' 天',
                note: over === 0 ? '今天是第 14 天，目标已达成。' : '已超过 14 天目标 ' + over + ' 天，继续保持。',
            };
        }
        if (remaining <= 3) {
            return {
                days: days, status: 'near', statusText: '即将到期', badge: 'badge--amber', icon: 'clock',
                remaining: remaining, progress: progress, dayText: '第 ' + days + ' 天',
                remainingText: '距第 14 天还有 ' + remaining + ' 天',
                note: '距第 14 天还有 ' + remaining + ' 天，即将到期。',
            };
        }
        return {
            days: days, status: 'active', statusText: '进行中', badge: 'badge--indigo', icon: 'zap',
            remaining: remaining, progress: progress, dayText: '第 ' + days + ' 天',
            remainingText: '距第 14 天还有 ' + remaining + ' 天',
            note: '起始日为第 0 天，第 14 天达成目标。',
        };
    }

    function normalizeEntry(raw) {
        return {
            account_name: String(raw.account_name || ''),
            notes: raw.notes === null || raw.notes === undefined ? '' : String(raw.notes),
            start_date: raw.start_date === null || raw.start_date === undefined ? '' : String(raw.start_date),
            created_at: raw.created_at || '',
            updated_at: raw.updated_at || '',
        };
    }

    /* ---------- 排序 ---------- */
    function sortEntries(entries, now) {
        const parts = String(state.sort || 'daysLeft_asc').split('_');
        const field = parts[0];
        const dir = parts[1] === 'desc' ? -1 : 1;
        return entries.slice().sort(function (a, b) {
            if (field === 'name') return GB.naturalCompare(a.account_name, b.account_name);
            const ia = describeEntry(a.start_date, now);
            const ib = describeEntry(b.start_date, now);
            // 未开始/日期无效的条目在升降序下都放在已开始条目之后：
            // “剩余天数从少到多”不应把 30 天后才开始的号排到最前面。
            const rank = function (info) { return info.status === 'invalid' ? 2 : (info.status === 'upcoming' ? 1 : 0); };
            if (rank(ia) !== rank(ib)) return rank(ia) - rank(ib);
            if (ia.status === 'invalid') return GB.naturalCompare(a.account_name, b.account_name);
            const va = field === 'currentDay' ? ia.days : Math.max(0, DAY_TARGET - ia.days);
            const vb = field === 'currentDay' ? ib.days : Math.max(0, DAY_TARGET - ib.days);
            if (va !== vb) return (va - vb) * dir;
            return GB.naturalCompare(a.account_name, b.account_name);
        });
    }

    /* ---------- KPI ---------- */
    function updateKpis(now) {
        let near = 0;
        let achieved = 0;
        let active = 0;
        let upcoming = 0;
        let invalid = 0;
        state.entries.forEach(function (entry) {
            const info = describeEntry(entry.start_date, now);
            if (info.status === 'near') near += 1;
            else if (info.status === 'achieved') achieved += 1;
            else if (info.status === 'active') active += 1;
            else if (info.status === 'upcoming') upcoming += 1;
            else invalid += 1;
        });
        els.kpiTotal.textContent = GB.formatExact(state.entries.length);
        els.kpiNear.textContent = GB.formatExact(near);
        els.kpiDone.textContent = GB.formatExact(achieved);
        els.kpiActive.textContent = GB.formatExact(active);
        els.kpiTotalHint.textContent = state.entries.length ? '按北京时间 03:00 分日' : '添加第一条记录开始追踪';
        els.kpiNearHint.textContent = '距第 14 天剩 1–3 天';
        els.kpiDoneHint.textContent = '第 14 天及以上达成';
        if (upcoming) els.kpiActiveHint.textContent = '第 0–10 天 · 另有 ' + upcoming + ' 条未开始';
        else if (invalid) els.kpiActiveHint.textContent = '第 0–10 天 · 其中 ' + invalid + ' 条日期无效';
        else els.kpiActiveHint.textContent = '第 0–10 天 · 距目标 4 天以上';
    }

    /* ---------- 列表渲染 ---------- */
    function renderEntryRow(entry, now) {
        const name = entry.account_name;
        const info = describeEntry(entry.start_date, now);
        const busy = state.busyAccounts.has(name);
        const isEditing = state.editing === name;
        const today = effectiveTodayYMD(now);
        const isToday = entry.start_date === today;
        const notes = entry.notes || '';
        const remainingClass = info.status;

        let todayTitle;
        if (busy) todayTitle = '正在处理，请稍候';
        else if (isToday) todayTitle = '起始日期已是今日';
        else todayTitle = '将“' + name + '”的起始日设为今日（第 0 天）';

        return '<article class="card tracker-row is-' + info.status + (isEditing ? ' is-editing' : '') + '" data-account="' + esc(name) + '">' +
            '<div class="tracker-main">' +
                '<div class="tracker-id">' +
                    '<div class="tracker-name-row">' +
                        '<h3 class="tracker-name" title="' + esc(name) + '">' + esc(name) + '</h3>' +
                        '<span class="badge ' + info.badge + '">' + GB.icon(info.icon) + esc(info.statusText) + '</span>' +
                        (isEditing ? '<span class="badge badge--indigo">' + GB.icon('edit') + '编辑中</span>' : '') +
                    '</div>' +
                    '<p class="tracker-notes' + (notes ? '' : ' is-empty') + '"' + (notes ? ' title="' + esc(notes) + '"' : '') + '>' + esc(notes || '暂无备注') + '</p>' +
                    '<div class="tracker-meta"><span class="tracker-meta__item">' + GB.icon('calendar') + '起始 ' + esc(formatDateLabel(entry.start_date)) + '</span></div>' +
                '</div>' +
            '</div>' +
            '<div class="tracker-progress">' +
                '<div class="tracker-daynum"><span class="tracker-daynum__label">当前天数</span><strong>' + esc(info.dayText) + '</strong></div>' +
                '<div class="tracker-bar-wrap">' +
                    '<div class="progress tracker-bar progress--' + remainingClass + '" role="progressbar" aria-label="' + esc(name + ' 的第 14 天目标进度') + '" aria-valuemin="0" aria-valuemax="100" aria-valuenow="' + info.progress + '" aria-valuetext="' + esc(info.dayText + '，' + info.progress + '%') + '"><i style="width:' + info.progress + '%"></i></div>' +
                    '<div class="tracker-progress__meta"><span class="tracker-remaining">' + esc(info.remainingText) + '</span><span class="tracker-pct">' + info.progress + '%</span></div>' +
                '</div>' +
            '</div>' +
            '<div class="tracker-actions">' +
                '<button type="button" class="btn btn-outline btn-sm btn-today-row" data-action="today"' + (busy || isToday ? ' disabled' : '') + ' title="' + esc(todayTitle) + '" aria-label="' + esc(todayTitle) + '">' + GB.icon('calendar') + '设为今日</button>' +
                '<button type="button" class="btn btn-ghost btn-sm" data-action="edit"' + (busy ? ' disabled' : '') + ' aria-label="' + esc('编辑 ' + name + ' 的追踪记录') + '">' + GB.icon('edit') + '编辑</button>' +
                '<button type="button" class="icon-btn danger" data-action="delete"' + (busy ? ' disabled' : '') + ' aria-label="' + esc('删除 ' + name + ' 的追踪记录') + '" title="删除记录">' + GB.icon('trash') + '</button>' +
            '</div>' +
            '</article>';
    }

    function emptyStateHtml() {
        return '<div class="card"><div class="empty-state">' +
            '<div class="empty-state__icon">' + GB.icon('sprout') + '</div>' +
            '<h3>还没有追踪记录</h3>' +
            '<p>在「添加追踪」中填写角色名称与起始日期，即可开始第 0 天到第 14 天的萌芽计划。</p>' +
            '<div class="empty-actions">' +
                '<button type="button" class="btn btn-primary btn-sm" data-action="focus-form">' + GB.icon('plus') + '添加第一条记录</button>' +
            '</div>' +
            '</div></div>';
    }

    function renderList() {
        if (!state.loaded) return;
        // 一次渲染只取一个“现在”，确保 KPI / 排序 / 行内天数在同一时刻计算。
        const now = Date.now();
        state.lastRenderedDay = effectiveTodayYMD(now);
        updateKpis(now);
        els.listCount.textContent = '共 ' + state.entries.length + ' 条';
        if (!state.entries.length) {
            els.listArea.innerHTML = emptyStateHtml();
            return;
        }
        const sorted = sortEntries(state.entries, now);
        els.listArea.innerHTML = sorted.map(function (entry) { return renderEntryRow(entry, now); }).join('');
    }

    function renderLoading() {
        hideBanner();
        els.listCount.textContent = '正在加载…';
        let html = '';
        for (let i = 0; i < 3; i++) {
            html += '<div class="card tracker-row tracker-row--skeleton" aria-hidden="true">' +
                '<div class="tracker-main"><div class="sk-lines"><span class="skeleton sk sk-name"></span><span class="skeleton sk sk-sub"></span></div></div>' +
                '<div class="tracker-progress"><div class="tracker-daynum"><span class="skeleton sk sk-day"></span></div><div class="tracker-bar-wrap"><span class="skeleton sk sk-bar"></span></div></div>' +
                '<div class="tracker-actions"><span class="skeleton sk sk-btn"></span><span class="skeleton sk sk-btn"></span></div>' +
                '</div>';
        }
        els.listArea.innerHTML = html;
        ['kpiTotal', 'kpiNear', 'kpiDone', 'kpiActive'].forEach(function (id) { els[id].textContent = '…'; });
        els.kpiTotalHint.textContent = '正在加载…';
        els.kpiNearHint.textContent = '正在加载…';
        els.kpiDoneHint.textContent = '正在加载…';
        els.kpiActiveHint.textContent = '正在加载…';
        els.submitEntryBtn.disabled = true;
    }

    function renderLoadError(message) {
        hideBanner();
        els.listCount.textContent = '加载失败';
        els.listArea.innerHTML = '<div class="card"><div class="empty-state error-state">' +
            '<div class="empty-state__icon is-error">' + GB.icon('alert') + '</div>' +
            '<h3>追踪记录加载失败</h3>' +
            '<p>' + esc(message) + '<br>请确认金条管家本地服务正在运行，然后重试。</p>' +
            '<div class="empty-actions">' +
                '<button type="button" class="btn btn-primary btn-sm" data-action="retry">' + GB.icon('refresh') + '重试</button>' +
            '</div>' +
            '</div></div>';
        ['kpiTotal', 'kpiNear', 'kpiDone', 'kpiActive'].forEach(function (id) { els[id].textContent = '—'; });
        els.kpiTotalHint.textContent = '加载失败';
        els.kpiNearHint.textContent = '加载失败';
        els.kpiDoneHint.textContent = '加载失败';
        els.kpiActiveHint.textContent = '加载失败';
        els.submitEntryBtn.disabled = true;
    }

    function setRefreshLoading(loading) {
        els.refreshBtn.disabled = loading;
        els.refreshBtn.classList.toggle('is-loading', loading);
        els.refreshBtn.setAttribute('aria-busy', loading ? 'true' : 'false');
    }

    /* ---------- Banners ---------- */
    function showBanner(message, kind, action) {
        const actionHtml = action === 'retry'
            ? '<button type="button" class="btn btn-outline btn-sm" data-banner-action="retry">' + GB.icon('refresh') + '重试</button>'
            : '';
        els.inlineAlert.className = 'inline-alert' + (kind === 'warning' ? ' inline-alert--warning' : '');
        els.inlineAlert.innerHTML = GB.icon('alert') +
            '<span class="inline-alert__text">' + esc(message) + '</span>' +
            actionHtml +
            '<button type="button" class="icon-btn" data-banner-action="dismiss" aria-label="关闭提示">' + GB.icon('x') + '</button>';
        els.inlineAlert.hidden = false;
    }

    function hideBanner() {
        els.inlineAlert.hidden = true;
        els.inlineAlert.innerHTML = '';
        els.inlineAlert.className = 'inline-alert';
    }

    /* ---------- 加载 ---------- */
    async function loadEntries(options) {
        if (state.loading || state.submitting) return false;
        const opts = options || {};
        const silent = !!opts.silent && state.loaded;
        state.loading = true;
        setRefreshLoading(true);
        if (!silent) renderLoading();

        try {
            const data = await GB.api('/api/days-tracker-entries');
            const list = Array.isArray(data) ? data : [];
            state.entries = list
                .filter(function (e) { return e && typeof e === 'object' && e.account_name; })
                .map(normalizeEntry);
            state.loaded = true;
            state.loadError = null;
            state.lastLoadedAt = Date.now();

            // 正在编辑的条目如果已不存在（被删除/改名），退出编辑态回到新增表单
            if (state.editing && !state.entries.some(function (e) { return e.account_name === state.editing; })) {
                resetAddForm();
            }
            hideBanner();
            renderList();
            return true;
        } catch (err) {
            const message = err && err.message ? err.message : '未知错误';
            state.loadError = message;
            if (state.loaded) {
                showBanner('刷新数据失败：' + message + '。当前显示的可能不是最新数据。', 'danger', 'retry');
                GB.toast('刷新追踪列表失败：' + message, 'error');
            } else {
                renderLoadError(message);
                GB.toast('追踪列表加载失败：' + message, 'error');
            }
            return false;
        } finally {
            state.loading = false;
            setRefreshLoading(false);
            // 刷新提交按钮可用性（未加载成功时不可提交，避免与列表状态分叉）
            setSubmitting(state.submitting);
        }
    }

    // 距下一个北京时间 03:00 分日点的毫秒数。
    function msUntilNextCutoff(nowMs) {
        const now = typeof nowMs === 'number' ? nowMs : Date.now();
        const bj = new Date(now + BJ_OFFSET_MS);
        let next = Date.UTC(bj.getUTCFullYear(), bj.getUTCMonth(), bj.getUTCDate(), 3, 0, 0) - BJ_OFFSET_MS;
        if (next <= now) next += MS_PER_DAY;
        return next - now;
    }

    // 页面跨过北京时间 03:00 后自动重算天数/KPI/排序；新增表单若还保留着
    // 自动填入的默认起始日（用户没改过），也一起刷新成新的“今日”。
    function scheduleRollover() {
        if (rolloverTimer) clearTimeout(rolloverTimer);
        rolloverTimer = setTimeout(function () {
            if (document.visibilityState === 'visible' && state.loaded) {
                if (!state.editing && state.defaultStartDate && els.startDate.value === state.defaultStartDate) {
                    state.defaultStartDate = effectiveTodayYMD();
                    els.startDate.value = state.defaultStartDate;
                }
                renderList();
                updatePreview();
            }
            scheduleRollover();
        }, Math.max(1000, msUntilNextCutoff() + 500));
    }

    // 其他页面写入了萌芽记录 / 页面重新可见时，静默对账。
    const scheduleSilentReload = GB.debounce(function () {
        if (!state.loaded || state.loading || state.submitting) return;
        if (document.visibilityState === 'hidden') return;
        loadEntries({ silent: true });
    }, 400);

    /* ---------- 预览 / 表单错误 ---------- */
    function updatePreview() {
        const value = els.startDate.value;
        const info = value ? describeEntry(value) : null;
        if (!info || info.status === 'invalid') {
            els.previewDay.textContent = '—';
            els.previewLeft.textContent = '—';
            els.previewStatus.textContent = '选择日期';
            els.previewStatus.className = 'badge badge--gray day-preview__badge';
            els.previewNote.textContent = '选择起始日期后即可预览当前天数和剩余天数。';
            return;
        }
        els.previewDay.textContent = info.dayText;
        els.previewLeft.textContent = info.status === 'achieved' ? '已达成' : (info.status === 'upcoming' ? '—' : info.remaining + ' 天');
        els.previewStatus.textContent = info.statusText;
        els.previewStatus.className = 'badge ' + info.badge + ' day-preview__badge';
        els.previewNote.textContent = info.note;
    }

    function clearFieldError(field) {
        if (field === 'accountName') {
            els.accountNameError.hidden = true;
            els.accountNameError.textContent = '';
            els.accountName.removeAttribute('aria-invalid');
        } else if (field === 'startDate') {
            els.startDateError.hidden = true;
            els.startDateError.textContent = '';
            els.startDate.removeAttribute('aria-invalid');
        }
    }

    function clearFormErrors() {
        clearFieldError('accountName');
        clearFieldError('startDate');
    }

    function showFieldError(field, message) {
        if (field === 'accountName') {
            els.accountNameError.textContent = message;
            els.accountNameError.hidden = false;
            els.accountName.setAttribute('aria-invalid', 'true');
            els.accountName.focus();
        } else if (field === 'startDate') {
            els.startDateError.textContent = message;
            els.startDateError.hidden = false;
            els.startDate.setAttribute('aria-invalid', 'true');
            els.startDate.focus();
        }
    }

    function setSubmitting(submitting) {
        state.submitting = !!submitting;
        els.submitEntryBtn.disabled = state.submitting || !state.loaded;
        els.submitEntryText.textContent = state.submitting ? '保存中…' : (state.editing ? '保存修改' : '添加追踪');
        els.cancelEditBtn.disabled = state.submitting;
        els.setTodayBtn.disabled = state.submitting;
        els.accountName.disabled = state.submitting;
        els.startDate.disabled = state.submitting;
        els.notes.disabled = state.submitting;
    }

    function scrollToForm() {
        if (els.entryFormCard && typeof els.entryFormCard.scrollIntoView === 'function') {
            els.entryFormCard.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'start' });
        }
    }

    function focusName() {
        try { els.accountName.focus({ preventScroll: true }); } catch (_) { els.accountName.focus(); }
        scrollToForm();
    }

    /* 新增模式表单（也用于编辑取消 / 保存成功后复位） */
    function resetAddForm() {
        state.editing = null;
        els.entryForm.reset();
        els.accountName.readOnly = false;
        els.accountName.value = '';
        els.notes.value = '';
        state.defaultStartDate = effectiveTodayYMD();
        els.startDate.value = state.defaultStartDate;
        els.notesCount.textContent = '0 / 200';
        els.accountNameHint.classList.add('hidden');
        els.editingChip.classList.add('hidden');
        els.editingName.textContent = '';
        els.formModeEyebrow.textContent = 'NEW TRACK';
        els.entryFormTitle.textContent = '添加追踪';
        els.entryFormSub.textContent = '记录角色与起始日，系统会自动计算当前天数和距离第 14 天的进度。';
        clearFormErrors();
        setSubmitting(state.submitting);
        updatePreview();
    }

    function enterEditMode(accountName) {
        if (state.submitting || state.loading) return;
        if (state.busyAccounts.has(accountName)) return;
        const entry = state.entries.find(function (e) { return e.account_name === accountName; });
        if (!entry) {
            GB.toast('这条追踪记录已不存在，请刷新列表', 'warning');
            return;
        }
        state.editing = accountName;
        clearFormErrors();
        els.entryForm.reset();
        els.accountName.value = entry.account_name;
        els.accountName.readOnly = true;
        els.startDate.value = entry.start_date || '';
        els.notes.value = entry.notes || '';
        els.notesCount.textContent = els.notes.value.length + ' / 200';
        els.accountNameHint.classList.remove('hidden');
        els.editingChip.classList.remove('hidden');
        els.editingName.textContent = entry.account_name;
        els.formModeEyebrow.textContent = 'EDIT TRACK';
        els.entryFormTitle.textContent = '编辑追踪';
        els.entryFormSub.textContent = '修改起始日期或备注；角色名称保持不变，保存后立即重新计算天数。';
        setSubmitting(false);
        updatePreview();
        renderList(); // 在列表行上标出“编辑中”
        scrollToForm();
        // 立即聚焦备注（不延迟，避免抢走用户已点选的起始日期焦点）
        try { els.notes.focus({ preventScroll: true }); } catch (_) { els.notes.focus(); }
    }

    function exitEditMode(focusBack) {
        if (state.submitting) return;
        resetAddForm();
        if (state.loaded) renderList();
        if (focusBack) focusName();
    }

    function upsertLocalEntry(payload) {
        const existing = state.entries.find(function (e) { return e.account_name === payload.account_name; });
        if (existing) {
            existing.notes = payload.notes;
            existing.start_date = payload.start_date;
        } else {
            state.entries.push({
                account_name: payload.account_name,
                notes: payload.notes,
                start_date: payload.start_date,
                created_at: '',
                updated_at: '',
            });
        }
    }

    /* ---------- 新增 / 保存修改（POST upsert） ---------- */
    async function submitEntry(event) {
        if (event) event.preventDefault();
        if (state.submitting) return;
        if (!state.loaded) {
            GB.toast('追踪列表尚未加载成功，请先点击重试', 'warning');
            return;
        }
        if (state.loading) {
            GB.toast('数据正在加载，请稍候再试', 'info', { duration: 1800 });
            return;
        }
        clearFormErrors();

        const editingName = state.editing;
        const accountName = editingName || els.accountName.value.trim();
        const startDate = els.startDate.value || '';
        const notes = els.notes.value.trim();

        let invalid = false;
        if (!editingName && !accountName) {
            showFieldError('accountName', '请输入角色名称');
            invalid = true;
        } else if (!editingName && accountName.length > 60) {
            showFieldError('accountName', '角色名称不能超过 60 个字符');
            invalid = true;
        }
        if (!startDate || parseYMD(startDate) === null) {
            showFieldError('startDate', '请选择有效的起始日期');
            invalid = true;
        }
        if (invalid) return;

        const existing = state.entries.find(function (e) { return e.account_name === accountName; });

        // 添加时若角色已存在：明确询问是否覆盖更新（接口本身是 upsert）
        if (!editingName && existing) {
            const confirmed = await GB.confirm({
                title: '更新已有追踪记录',
                message: '角色“' + accountName + '”已经在追踪列表中。是否用本次填写的起始日期与备注更新它？',
                confirmText: '更新记录',
                cancelText: '取消',
            });
            if (!confirmed) return;
        }

        setSubmitting(true);
        const payload = { account_name: accountName, notes: notes, start_date: startDate };
        try {
            await GB.api('/api/days-tracker-entries', { method: 'POST', body: payload });
            upsertLocalEntry(payload);
            const wasEdit = !!editingName;
            state.editing = null;
            resetAddForm();
            renderList();
            GB.toast(
                wasEdit
                    ? ('已保存“' + accountName + '”的修改')
                    : (existing ? ('已更新“' + accountName + '”的追踪记录') : ('已添加“' + accountName + '”的追踪记录')),
                'success'
            );
            if (!wasEdit) {
                // 连续录入：复位后把焦点放回角色名称
                window.setTimeout(function () {
                    if (!state.submitting && state.loaded) {
                        try { els.accountName.focus({ preventScroll: true }); } catch (_) { /* ignore */ }
                    }
                }, 40);
            }
        } catch (err) {
            // 保留表单内容，方便用户直接重试
            GB.toast('保存失败：' + (err && err.message ? err.message : '未知错误') + '，已保留填写内容', 'error');
        } finally {
            setSubmitting(false);
        }
    }

    /* ---------- 行内操作：设为今日 / 删除 ---------- */
    async function setEntryToday(accountName) {
        if (state.submitting || state.busyAccounts.has(accountName)) return;
        const entry = state.entries.find(function (e) { return e.account_name === accountName; });
        if (!entry) return;
        const today = effectiveTodayYMD();
        if (entry.start_date === today) {
            GB.toast('起始日期已经是今日（第 0 天）', 'info', { duration: 1800 });
            return;
        }
        state.busyAccounts.add(accountName);
        renderList();
        try {
            // 只改 start_date：不会把旧备注写回去覆盖另一个标签页刚保存的备注
            await GB.api('/api/days-tracker-entries/' + encodeURIComponent(accountName), {
                method: 'PATCH',
                body: { start_date: today },
            });
            entry.start_date = today;
            state.busyAccounts.delete(accountName);
            if (state.editing === accountName) {
                els.startDate.value = today;
                clearFieldError('startDate');
                updatePreview();
            }
            renderList();
            GB.toast('已将“' + accountName + '”的起始日设为今日（第 0 天）', 'success', { duration: 2400 });
        } catch (err) {
            state.busyAccounts.delete(accountName);
            renderList();
            GB.toast('设为今日失败：' + (err && err.message ? err.message : '未知错误'), 'error');
        }
    }

    async function deleteEntry(accountName) {
        if (state.submitting || state.busyAccounts.has(accountName)) return;
        const entry = state.entries.find(function (e) { return e.account_name === accountName; });
        if (!entry) return;
        const confirmed = await GB.confirm({
            title: '删除追踪记录',
            message: '确定删除角色“' + accountName + '”的追踪记录吗？删除后会从列表移除，且无法恢复。',
            confirmText: '删除记录',
            cancelText: '取消',
            danger: true,
        });
        if (!confirmed) return;

        state.busyAccounts.add(accountName);
        renderList();
        try {
            await GB.api('/api/days-tracker-entries/' + encodeURIComponent(accountName), { method: 'DELETE' });
            state.entries = state.entries.filter(function (e) { return e.account_name !== accountName; });
            state.busyAccounts.delete(accountName);
            if (state.editing === accountName) resetAddForm();
            renderList();
            GB.toast('已删除“' + accountName + '”的追踪记录', 'success');
        } catch (err) {
            state.busyAccounts.delete(accountName);
            renderList();
            GB.toast('删除失败：' + (err && err.message ? err.message : '未知错误'), 'error');
            if (err && err.status === 404) {
                // 服务端已没有该记录：静默同步一次列表，避免界面残留
                loadEntries({ silent: true });
            }
        }
    }

    /* ---------- 事件 ---------- */
    function onListClick(event) {
        const button = event.target.closest('[data-action]');
        if (!button || !els.listArea.contains(button)) return;
        const action = button.getAttribute('data-action');
        if (action === 'retry') {
            if (!state.loading) loadEntries({ silent: state.loaded });
            return;
        }
        if (action === 'focus-form') {
            focusName();
            return;
        }
        const row = button.closest('.tracker-row');
        if (!row) return;
        const accountName = row.dataset.account || '';
        if (!accountName) return;
        if (action === 'edit') enterEditMode(accountName);
        else if (action === 'delete') deleteEntry(accountName);
        else if (action === 'today') setEntryToday(accountName);
    }

    function onBannerClick(event) {
        const button = event.target.closest('[data-banner-action]');
        if (!button) return;
        const action = button.getAttribute('data-banner-action');
        if (action === 'retry') {
            hideBanner();
            if (!state.loading) loadEntries({ silent: state.loaded });
        } else if (action === 'dismiss') {
            hideBanner();
        }
    }

    function bindEvents() {
        els.refreshBtn.addEventListener('click', function () {
            if (state.loading || state.submitting) return;
            loadEntries({ silent: state.loaded });
        });

        els.entryForm.addEventListener('submit', submitEntry);
        els.accountName.addEventListener('input', function () {
            clearFieldError('accountName');
        });
        els.startDate.addEventListener('input', function () {
            clearFieldError('startDate');
            updatePreview();
        });
        els.startDate.addEventListener('change', function () {
            clearFieldError('startDate');
            updatePreview();
        });
        els.notes.addEventListener('input', function () {
            els.notesCount.textContent = els.notes.value.length + ' / 200';
        });
        els.setTodayBtn.addEventListener('click', function () {
            if (state.submitting) return;
            els.startDate.value = effectiveTodayYMD();
            clearFieldError('startDate');
            updatePreview();
        });
        els.cancelEditBtn.addEventListener('click', function () {
            exitEditMode(true);
        });

        els.sortSelect.addEventListener('change', function () {
            state.sort = els.sortSelect.value || 'daysLeft_asc';
            if (state.loaded) renderList();
        });

        els.listArea.addEventListener('click', onListClick);
        els.inlineAlert.addEventListener('click', onBannerClick);

        GB.realtime.on('data_updated', scheduleSilentReload);
        document.addEventListener('visibilitychange', function () {
            if (document.visibilityState !== 'visible' || !state.loaded) return;
            // 页面放着跨了 03:00：切回来先重算天数与默认起始日。
            if (effectiveTodayYMD() !== state.lastRenderedDay) {
                if (!state.editing && state.defaultStartDate && els.startDate.value === state.defaultStartDate) {
                    state.defaultStartDate = effectiveTodayYMD();
                    els.startDate.value = state.defaultStartDate;
                }
                renderList();
                updatePreview();
            }
            if (state.lastLoadedAt && Date.now() - state.lastLoadedAt > 30000) scheduleSilentReload();
        });
    }

    function init() {
        [
            'refreshBtn', 'kpiTotal', 'kpiTotalHint', 'kpiNear', 'kpiNearHint',
            'kpiDone', 'kpiDoneHint', 'kpiActive', 'kpiActiveHint',
            'entryFormCard', 'entryForm', 'formModeEyebrow', 'entryFormTitle', 'entryFormSub',
            'editingChip', 'editingName', 'cancelEditBtn',
            'accountName', 'accountNameHint', 'accountNameError',
            'startDate', 'startDateError', 'setTodayBtn',
            'previewDay', 'previewLeft', 'previewStatus', 'previewNote',
            'notes', 'notesCount', 'submitEntryBtn', 'submitEntryText',
            'sortSelect', 'listCount', 'listArea', 'inlineAlert',
        ].forEach(function (id) { els[id] = byId(id); });

        hydrateIcons(document);
        bindEvents();
        state.sort = els.sortSelect.value || 'daysLeft_asc';
        resetAddForm();
        loadEntries();
        scheduleRollover();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
