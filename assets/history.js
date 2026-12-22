/* 金条管家 · 历史记录页
   - 数据源：GET /api/account-names、GET /api/history-data?page=&per_page=20&account_name=&date=
   - 固定每页 20 条，分页完全以服务端返回的 total / has_next 为准
   - 筛选/翻页立即刷新；SSE 收到新记录后静默刷新（保留分页与筛选），请求序号 seq 丢弃过期响应
   - 相对时间每分钟本地重算，页面重新可见且超过 30 秒未加载时自动对账
   - 所有进入 innerHTML 的用户数据均经过 GB.escapeHtml 转义
*/
(function () {
    'use strict';

    const PER_PAGE = 20;

    const state = {
        page: 1,
        loading: false,
        seq: 0,
        filters: { account_name: '', date: '' },
        total: 0,
        allTotal: null, // 全部记录数（后端 all_total）；用于“总记录数”KPI
        rows: [],
        hasNext: false,
        lastLoadedAt: 0,
        reloadQueued: false,
    };

    const els = {};
    let debouncedApply = null;

    function byId(id) { return document.getElementById(id); }
    function esc(value) { return GB.escapeHtml(value); }

    function hydrateIcons(root) {
        (root || document).querySelectorAll('[data-icon]').forEach(function (node) {
            if (node.querySelector('svg')) return;
            node.innerHTML = GB.icon(node.getAttribute('data-icon'));
        });
    }

    function filtersActive(filters) {
        return !!(filters && (filters.account_name || filters.date));
    }

    function readFilters() {
        return {
            account_name: els.accountFilter ? (els.accountFilter.value || '') : '',
            date: els.dateFilter ? (els.dateFilter.value || '') : '',
        };
    }

    /* ---------- 时间展示 ----------
       服务端时间戳形如 "YYYY-MM-DD HH:mm:ss"，本身就是北京时间。
       展示时直接读取字符串中的年月日时分，避免浏览器所在时区不同导致日期漂移；
       相对时间交给 GB.timeAgo（内部按 +08:00 解析）。原始值保留在 title 中。 */
    function formatRecordTime(raw) {
        const text = raw === null || raw === undefined ? '' : String(raw).trim();
        if (!text) return { main: '—', rel: '', title: '时间未知', iso: '' };
        const m = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2}))?/.exec(text);
        if (!m) return { main: text, rel: '', title: text, iso: '' };
        const sec = m[6] || '00';
        const normalized = m[1] + '-' + m[2] + '-' + m[3] + ' ' + m[4] + ':' + m[5] + ':' + sec;
        let rel = GB.timeAgo(normalized);
        // 超过 30 天时 GB.timeAgo 返回短日期（与主时间重复），省略次要行
        if (/^\d{2}-\d{2} \d{2}:\d{2}$/.test(rel)) rel = '';
        return {
            main: m[1] + '-' + m[2] + '-' + m[3] + ' ' + m[4] + ':' + m[5] + ':' + sec,
            rel: rel,
            title: text,
            iso: m[1] + '-' + m[2] + '-' + m[3] + 'T' + m[4] + ':' + m[5] + ':' + sec + '+08:00',
        };
    }

    /* ---------- 渲染 ---------- */
    function skeletonRows(count) {
        let html = '';
        for (let i = 0; i < count; i++) {
            html += '<tr class="skeleton-row" aria-hidden="true">' +
                '<td class="col-account"><div class="cell-account"><span class="sk-lines"><span class="skeleton sk sk-name"></span><span class="skeleton sk sk-sub"></span></span></div></td>' +
                '<td class="col-qty qty-cell"><span class="skeleton sk sk-qty"></span></td>' +
                '<td class="col-change"><span class="skeleton sk sk-change"></span></td>' +
                '<td class="col-time time-cell"><span class="skeleton sk sk-time"></span><span class="skeleton sk sk-rel"></span></td>' +
                '</tr>';
        }
        return html;
    }

    function renderRow(row) {
        const data = row || {};
        const name = data.account_name === null || data.account_name === undefined || data.account_name === ''
            ? '未知角色' : String(data.account_name);
        const qty = Number(data.quantity);
        const mainQty = GB.formatNumber(data.quantity);
        const exactQty = GB.formatExact(data.quantity);
        const qtyTitle = '精确值：' + exactQty;
        // 大数被格式化为“万”或含小数被四舍五入时，额外展示一行精确值；小数 <10000 保持简洁
        const showExact = isFinite(qty) && (Math.abs(qty) >= 10000 || Math.abs(qty % 1) > 1e-9);
        const time = formatRecordTime(data.timestamp);
        const titleText = time.title === '时间未知' ? time.title : ('原始时间：' + time.title);
        // 变动值是上一版本没有的增量字段：缺省时显示中性 “—”，不臆测涨跌。
        const changeRaw = data.change;
        const hasChange = changeRaw !== null && changeRaw !== undefined && changeRaw !== '';
        const changeNum = Number(changeRaw);
        const showChange = hasChange && isFinite(changeNum);
        const changeCls = showChange ? (changeNum > 0 ? 'is-up' : (changeNum < 0 ? 'is-down' : 'is-flat')) : 'is-flat';
        const changeText = showChange ? ((changeNum > 0 ? '+' : '') + GB.formatExact(changeNum)) : '—';
        const changeTitle = showChange ? ('本条记录相对上一条的变动：' + changeText) : '此记录没有变动值';
        const rowId = data.id !== null && data.id !== undefined && data.id !== '' ? ' data-row-id="' + esc(data.id) + '"' : '';
        return '<tr' + rowId + '>' +
            '<td class="col-account"><div class="cell-account">' +
                '<div class="cell-account__main"><div class="cell-account__name"><span class="name-text" title="' + esc(name) + '">' + esc(name) + '</span></div></div>' +
            '</div></td>' +
            '<td class="col-qty qty-cell">' +
                '<span class="gold-value" title="' + esc(qtyTitle) + '">' + esc(mainQty) + '</span>' +
                (showExact ? '<span class="qty-exact" title="' + esc(qtyTitle) + '">= ' + esc(exactQty) + '</span>' : '') +
            '</td>' +
            '<td class="col-change"><span class="history-change ' + changeCls + '" title="' + esc(changeTitle) + '">' + esc(changeText) + '</span></td>' +
            '<td class="col-time time-cell"><time' + (time.iso ? ' datetime="' + esc(time.iso) + '"' : '') + ' title="' + esc(titleText) + '">' +
                '<span class="dt-main">' + esc(time.main) + '</span>' +
                '<span class="dt-rel" data-ts="' + esc(time.title) + '"' + (time.rel ? '' : ' hidden') + '>' + esc(time.rel) + '</span>' +
            '</time></td>' +
            '</tr>';
    }

    function renderSkeleton() {
        els.listArea.classList.remove('hidden');
        els.statePanel.classList.add('hidden');
        els.statePanel.innerHTML = '';
        els.listCount.textContent = '正在加载…';
        els.pageInfo.textContent = '正在加载…';
        els.pageNow.textContent = '第 — 页';
        els.historyBody.innerHTML = skeletonRows(6);
        els.prevBtn.disabled = true;
        els.nextBtn.disabled = true;
        els.historyCard.setAttribute('aria-busy', 'true');
    }

    function setRefreshLoading(loading) {
        els.refreshBtn.disabled = loading;
        els.refreshBtn.classList.toggle('is-loading', loading);
        els.refreshBtn.setAttribute('aria-busy', loading ? 'true' : 'false');
    }

    function renderKpis() {
        const totalPages = Math.max(1, Math.ceil(state.total / PER_PAGE));
        const hasRows = state.rows.length > 0;
        els.kpiAll.textContent = state.allTotal === null ? '—' : GB.formatExact(state.allTotal);
        els.kpiFiltered.textContent = GB.formatExact(state.total);
        els.kpiFilteredHint.textContent = filtersActive(state.filters) ? '符合当前筛选条件' : '当前未启用筛选';
        els.kpiPage.textContent = hasRows ? String(state.page) : '—';
        els.kpiPageHint.textContent = hasRows
            ? ('第 ' + state.page + ' / ' + totalPages + ' 页 · 本页 ' + state.rows.length + ' 条')
            : ('每页 ' + PER_PAGE + ' 条');
        renderScopeKpi();
    }

    function renderScopeKpi() {
        const f = state.filters;
        const active = (f.account_name ? 1 : 0) + (f.date ? 1 : 0);
        const hint = active
            ? [f.account_name || '全部角色', f.date || '全部日期'].join(' · ')
            : '全部角色 · 全部日期';
        els.kpiFilters.textContent = active + ' 项';
        els.kpiFiltersHint.textContent = hint;
        els.kpiFiltersHint.title = hint;
        els.clearFilters.disabled = active === 0;
    }

    function renderLoaded() {
        const totalPages = Math.max(1, Math.ceil(state.total / PER_PAGE));
        if (!state.rows.length) {
            renderEmptyState();
            renderKpis();
            return;
        }
        els.listArea.classList.remove('hidden');
        els.statePanel.classList.add('hidden');
        els.statePanel.innerHTML = '';
        els.historyBody.innerHTML = state.rows.map(renderRow).join('');
        els.pageInfo.textContent = '共 ' + GB.formatExact(state.total) + ' 条记录 · 第 ' + state.page + ' / ' + totalPages + ' 页';
        els.pageNow.textContent = '第 ' + state.page + ' 页';
        els.prevBtn.disabled = state.page <= 1;
        els.nextBtn.disabled = !state.hasNext;
        const first = (state.page - 1) * PER_PAGE + 1;
        const last = first + state.rows.length - 1;
        els.listCount.textContent = '第 ' + first + '–' + last + ' 条 / 共 ' + GB.formatExact(state.total) + ' 条';
        renderKpis();
    }

    function renderEmptyState() {
        const active = filtersActive(state.filters);
        els.listArea.classList.add('hidden');
        els.statePanel.classList.remove('hidden');
        els.listCount.textContent = '0 条记录';
        if (active) {
            const parts = [];
            if (state.filters.account_name) parts.push('角色「' + esc(state.filters.account_name) + '」');
            if (state.filters.date) parts.push('日期 ' + esc(state.filters.date));
            els.statePanel.innerHTML = '<div class="empty-state">' +
                '<div class="empty-state__icon is-indigo">' + GB.icon('search') + '</div>' +
                '<h3>没有符合条件的记录</h3>' +
                '<p>当前筛选：' + parts.join(' · ') + '。试试调整筛选条件，或清除筛选查看全部记录。</p>' +
                '<div class="empty-actions">' +
                    '<button type="button" class="btn btn-outline btn-sm" data-action="clear-filters">' + GB.icon('x') + '清除筛选</button>' +
                    '<button type="button" class="btn btn-ghost btn-sm" data-action="retry">' + GB.icon('refresh') + '重新加载</button>' +
                '</div>' +
                '</div>';
        } else {
            els.statePanel.innerHTML = '<div class="empty-state">' +
                '<div class="empty-state__icon">' + GB.icon('history') + '</div>' +
                '<h3>还没有历史记录</h3>' +
                '<p>当扫描识别到金条变动后，记录会自动写入这里。也可以点击下方按钮重新检查一次。</p>' +
                '<div class="empty-actions">' +
                    '<button type="button" class="btn btn-outline btn-sm" data-action="retry">' + GB.icon('refresh') + '重新加载</button>' +
                '</div>' +
                '</div>';
        }
    }

    function renderError(err) {
        const message = err && err.message ? err.message : '未知错误';
        els.listArea.classList.add('hidden');
        els.statePanel.classList.remove('hidden');
        els.listCount.textContent = '加载失败';
        els.kpiFiltered.textContent = '—';
        els.kpiFilteredHint.textContent = '加载失败';
        els.kpiPage.textContent = '—';
        els.kpiPageHint.textContent = '加载失败';
        els.statePanel.innerHTML = '<div class="empty-state error-state">' +
            '<div class="empty-state__icon is-error">' + GB.icon('alert') + '</div>' +
            '<h3>历史记录加载失败</h3>' +
            '<p>' + esc(message) + '<br>请确认金条管家本地服务正在运行，然后重试。</p>' +
            '<div class="empty-actions">' +
                '<button type="button" class="btn btn-primary btn-sm" data-action="retry">' + GB.icon('refresh') + '重试</button>' +
            '</div>' +
            '</div>';
    }

    function applyLoadingKpis() {
        els.kpiFiltered.textContent = '…';
        els.kpiFilteredHint.textContent = '正在加载…';
        els.kpiPage.textContent = '…';
        els.kpiPageHint.textContent = '正在加载…';
        if (state.allTotal === null) els.kpiAll.textContent = '…';
        renderScopeKpi();
    }

    /* ---------- 请求 ---------- */
    async function loadHistory(options) {
        const silent = !!(options && options.silent);
        const seq = ++state.seq;
        const page = state.page;
        const filters = readFilters();
        state.filters = filters;
        state.loading = true;

        if (!silent) {
            renderSkeleton();
            applyLoadingKpis();
        }
        setRefreshLoading(true);

        try {
            const params = new URLSearchParams({
                page: String(page),
                per_page: String(PER_PAGE),
                account_name: filters.account_name,
                date: filters.date,
            });
            const result = await GB.api('/api/history-data?' + params.toString());
            if (seq !== state.seq) return; // 已有更新的筛选/翻页请求，丢弃旧响应

            const rows = result && Array.isArray(result.data) ? result.data : [];
            const rawTotal = Number(result && result.total);
            const total = isFinite(rawTotal) && rawTotal > 0 ? rawTotal : 0;
            const totalPages = Math.max(1, Math.ceil(total / PER_PAGE));

            // 数据变少导致当前页越界：回退到最后一页重新请求（仅回退一次，不会死循环）
            if (rows.length === 0 && total > 0 && page > totalPages) {
                state.page = totalPages;
                loadHistory({ silent: silent });
                return;
            }

            state.rows = rows;
            state.total = total;
            state.hasNext = !!(result && result.has_next);
            const responsePage = Number(result && result.page);
            state.page = responsePage > 0 ? responsePage : page;
            // all_total 由同一次响应带回：筛选状态下刷新，“总记录数”也同步更新；
            // 不再额外发基线请求，也没有过期响应覆盖的竞态。
            if (result && result.all_total !== undefined && result.all_total !== null && isFinite(Number(result.all_total))) {
                state.allTotal = Number(result.all_total);
            } else if (!filtersActive(filters)) {
                state.allTotal = total;
            }
            state.lastLoadedAt = Date.now();

            renderLoaded();
        } catch (err) {
            if (seq !== state.seq) return;
            if (silent && state.rows.length) {
                // 静默刷新失败时保留当前列表，不把已加载的内容清成错误页
                GB.toast('历史记录自动刷新失败：' + (err && err.message ? err.message : '未知错误') + '，已保留当前列表', 'error');
            } else {
                state.rows = [];
                state.hasNext = false;
                renderError(err);
                GB.toast('历史记录加载失败：' + (err && err.message ? err.message : '未知错误'), 'error');
            }
        } finally {
            if (seq === state.seq) {
                state.loading = false;
                setRefreshLoading(false);
                els.historyCard.setAttribute('aria-busy', 'false');
                if (state.reloadQueued) {
                    state.reloadQueued = false;
                    setTimeout(function () { scheduleSilentRefresh(); }, 60);
                }
            }
        }
    }

    // 新记录到达 / 页面重新可见时的静默刷新：不换骨架屏、不打断筛选与分页。
    const scheduleSilentRefresh = GB.debounce(function () {
        if (document.visibilityState === 'hidden') return;
        if (state.loading) { state.reloadQueued = true; return; }
        loadHistory({ silent: state.rows.length > 0 });
    }, 400);

    // 相对时间（“刚刚 / 11 小时前”）本地每分钟重算一次，不额外请求接口。
    function refreshRelativeTimes() {
        els.historyBody.querySelectorAll('.dt-rel').forEach(function (el) {
            const rel = formatRecordTime(el.getAttribute('data-ts')).rel;
            if (rel) {
                el.textContent = rel;
                el.hidden = false;
            } else {
                el.hidden = true;
            }
        });
    }

    async function loadAccountNames() {
        try {
            const names = await GB.api('/api/account-names');
            if (!Array.isArray(names)) throw new Error('返回数据格式异常');
    // 后端为去重后的并集（accounts ∪ records）；这里统一按角色名的自然顺序展示（示例2 在 示例10 前）。
            names.sort(GB.naturalCompare);
            const current = els.accountFilter.value || state.filters.account_name || '';
            els.accountFilter.innerHTML = '';
            const all = document.createElement('option');
            all.value = '';
            all.textContent = '全部角色';
            els.accountFilter.appendChild(all);
            const seen = new Set();
            names.forEach(function (item) {
                const text = String(item === null || item === undefined ? '' : item);
                if (!text || seen.has(text)) return;
                seen.add(text);
                const opt = document.createElement('option');
                opt.value = text;
                opt.textContent = text;
                els.accountFilter.appendChild(opt);
            });
            // 若 URL/状态里选中的角色暂时不在列表中，仍保留选项避免选择被静默重置
            if (current && !seen.has(current)) {
                const opt = document.createElement('option');
                opt.value = current;
                opt.textContent = current;
                els.accountFilter.appendChild(opt);
            }
            els.accountFilter.value = current;
        } catch (err) {
            GB.toast('角色列表加载失败：' + (err && err.message ? err.message : '未知错误') + '，仍可按日期筛选', 'error');
        }
    }

    /* ---------- 交互 ---------- */
    function applyFilters() {
        const next = readFilters();
        if (next.account_name === state.filters.account_name && next.date === state.filters.date) return;
        state.filters = next;
        state.page = 1;
        renderScopeKpi();
        loadHistory();
    }

    function clearFilters() {
        els.accountFilter.value = '';
        els.dateFilter.value = '';
        state.filters = { account_name: '', date: '' };
        state.page = 1;
        renderScopeKpi();
        loadHistory();
    }

    function scrollToCard() {
        const top = els.historyCard.getBoundingClientRect().top + window.scrollY - 14;
        if (window.scrollY > top) {
            const reduce = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
            window.scrollTo({ top: top, behavior: reduce ? 'auto' : 'smooth' });
        }
    }

    function changePage(delta) {
        if (state.loading) return;
        const target = state.page + delta;
        if (target < 1) return;
        if (delta > 0 && !state.hasNext) return;
        state.page = target;
        loadHistory();
        scrollToCard();
    }

    function onStateAction(event) {
        const button = event.target.closest('[data-action]');
        if (!button || !els.statePanel.contains(button)) return;
        const action = button.getAttribute('data-action');
        if (action === 'clear-filters') clearFilters();
        else if (action === 'retry') loadHistory();
    }

    function bindEvents() {
        debouncedApply = GB.debounce(applyFilters, 180);
        els.accountFilter.addEventListener('change', applyFilters);
        els.dateFilter.addEventListener('change', applyFilters);
        // 手动输入日期时防抖自动筛选；与 change 重复触发时 applyFilters 会对比去重
        els.dateFilter.addEventListener('input', debouncedApply);
        els.clearFilters.addEventListener('click', clearFilters);
        els.refreshBtn.addEventListener('click', function () {
            if (!state.loading) loadHistory();
        });
        els.prevBtn.addEventListener('click', function () { changePage(-1); });
        els.nextBtn.addEventListener('click', function () { changePage(1); });
        els.statePanel.addEventListener('click', onStateAction);
        // 扫描器/其他页面写入新记录后静默刷新；页面重新可见且超过 30 秒未更新时对账。
        GB.realtime.on('data_updated', scheduleSilentRefresh);
        GB.realtime.on('update_single_account', scheduleSilentRefresh);
        GB.realtime.on('connect', function () {
            if (state.lastLoadedAt && Date.now() - state.lastLoadedAt > 15000) scheduleSilentRefresh();
        });
        document.addEventListener('visibilitychange', function () {
            if (document.visibilityState === 'visible' && state.lastLoadedAt && Date.now() - state.lastLoadedAt > 30000) scheduleSilentRefresh();
        });
        setInterval(refreshRelativeTimes, 60000);
    }

    function init() {
        [
            'accountFilter', 'dateFilter', 'clearFilters', 'refreshBtn',
            'historyCard', 'listArea', 'statePanel', 'historyBody', 'listCount',
            'pageInfo', 'pageNow', 'prevBtn', 'nextBtn',
            'kpiAll', 'kpiFiltered', 'kpiFilteredHint', 'kpiPage', 'kpiPageHint',
            'kpiFilters', 'kpiFiltersHint',
        ].forEach(function (id) { els[id] = byId(id); });

        hydrateIcons(document);
        bindEvents();
        loadAccountNames();
        loadHistory();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
