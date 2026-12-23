/* 英雄回归 · 唯一入口
   ----------------------------------------------------------------------------
   - 开始卡回归：搜索未追踪角色 → POST /api/hero-return/manual {action:'start'}
   - 追踪卡片：卡回归中 / 已满 15 天可登录；结束卡回归（满 15 天会记录 7 天双倍窗口）
   - 卡点提醒：按合区分组，名单默认收起，点服务器名查看合区详情
   - 完成周常：POST /api/tasks/complete {account_names:[name]} → auto_recorded 提示
   - 3+3+6 双倍周积分计划：window.GBHeroCombo 的折叠面板 / 摘要 / 倒计时 / 清除记录
   - 数据：GET /api/accounts；SSE 推送 + 20s 对账 + 30s 计划倒计时刷新
   - 不依赖 dashboard.js / accounts.js；hero-combo.js 提供计划算法与 HTML 片段
*/
(function () {
    'use strict';

    const $ = function (sel, root) { return (root || document).querySelector(sel); };
    const $$ = function (sel, root) { return Array.from((root || document).querySelectorAll(sel)); };
    const OFFLINE_DAYS = 15;
    const ACTIVE_DAYS = 7;
    // 与旧主面板共用同一个折叠偏好 key：用户已有的展开/收起选择可以延续。
    const COMBO_COLLAPSED_KEY = 'goldManagerComboCollapsedV17';
    // 3+3+6 计划算法/渲染在独立文件 assets/hero-combo.js（window.GBHeroCombo）
    const combo = window.GBHeroCombo;
    // 兜底任务表：/api/accounts 的 tasks map 正常会带动态任务；旧数据只有平铺字段时用它。
    const TASK_FALLBACK = [
        { key: 'fishing', field: 'weekly_fishing_done' },
        { key: 'boss', field: 'weekly_boss_done' },
        { key: 'alliance', field: 'weekly_alliance_done' },
        { key: 'points', field: 'weekly_points_done' },
    ];
    // 「账号」列的数据字段仍是 accounts.notes（原「备注」列已改名「账号」）。
    // 账号只作为展示标识：这里只读取、去首尾空白并转义，绝不回写账号数据。
    const ACCOUNT_MISSING_TEXT = '账号未填';
    const ACCOUNT_MISSING_TIP = '该角色还没有填写账号，可在角色列表的「账号」列补充';

    const state = {
        accounts: [],
        loaded: false,
        loading: false,
        sig: '',
        lastSync: null,
        ending: new Set(),
        starting: new Set(),
        taskBusy: new Set(),
        clearing: new Set(),
        heroAlertExpanded: false,
        comboCollapsed: readComboCollapsed(),
        comboDueNames: new Set(),
        startQuery: '',
    };

    let refreshTimer = null;
    let comboTimer = null;
    let loadChain = Promise.resolve();
    let activeLoads = 0;

    /* ------------------------------------------------------------------ *
     * 小工具
     * ------------------------------------------------------------------ */
    function esc(value) { return GB.escapeHtml(value); }

    function setText(id, text) {
        const el = document.getElementById(id);
        if (el) el.textContent = text;
    }

    function setHidden(id, hidden) {
        const el = document.getElementById(id);
        if (el) el.classList.toggle('hidden', !!hidden);
    }

    function prefersReducedMotion() {
        return !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
    }

    function scrollToEl(el, block) {
        if (!el || !el.scrollIntoView) return;
        el.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: block || 'start' });
    }

    function readComboCollapsed() {
        try { return localStorage.getItem(COMBO_COLLAPSED_KEY) !== '0'; } catch (_) { return true; }
    }

    function writeComboCollapsed() {
        try { localStorage.setItem(COMBO_COLLAPSED_KEY, state.comboCollapsed ? '1' : '0'); } catch (_) { /* ignore */ }
    }

    function hydrateIcons() {
        $$('[data-icon]').forEach(function (el) {
            if (!el.querySelector('svg')) el.innerHTML = GB.icon(el.dataset.icon);
        });
    }

    /* ------------------------------------------------------------------ *
     * 账号归一化 / 任务 / 进度
     * ------------------------------------------------------------------ */
    function serverOf(account) {
        const title = account.window_title || '';
        if (title && title.includes(' - ') && title.includes(' - 明日之后')) {
            const parts = title.split(' - ');
            if (parts.length >= 3) return (parts[parts.length - 2] || '').trim() || '未知服务器';
        }
        return '未知服务器';
    }

    function accountNote(account) {
        const raw = account && account.notes;
        return raw === null || raw === undefined ? '' : String(raw).trim();
    }

    function normalizeAccount(raw) {
        const a = Object.assign({}, raw);
        // /api/accounts 不直接带 server；从窗口标题解析，供卡片、提醒分组与计划面板使用。
        a.server = serverOf(a);
        // notes 统一成字符串，展示层可安全调用 trim；同时让 stateSignature 能感知账号变化。
        a.notes = a.notes === null || a.notes === undefined ? '' : String(a.notes);
        if (!a.tasks || typeof a.tasks !== 'object') {
            a.tasks = {};
            TASK_FALLBACK.forEach(function (t) { a.tasks[t.key] = !!a[t.field]; });
        }
        return a;
    }

    function heroInfo(account) { return GB.heroReturnInfo(account, OFFLINE_DAYS, ACTIVE_DAYS); }

    function trackedAccounts() {
        return state.accounts.map(function (a) {
            return { account: a, info: heroInfo(a) };
        }).filter(function (x) { return x.info.active; });
    }

    // 动态任务表以账号的 tasks map 为准；没有 map 时退回 4 个传统周常字段。
    function tasksStateFor(account) {
        const map = account && account.tasks && typeof account.tasks === 'object' ? account.tasks : null;
        if (map && Object.keys(map).length) {
            const keys = Object.keys(map);
            const done = keys.filter(function (k) { return !!map[k]; }).length;
            return { done: done, total: keys.length, complete: done === keys.length };
        }
        if (account) {
            const done = TASK_FALLBACK.filter(function (t) { return !!account[t.field]; }).length;
            return { done: done, total: TASK_FALLBACK.length, complete: done === TASK_FALLBACK.length };
        }
        return { done: 0, total: 0, complete: false };
    }

    function allTasksCompleteFor(account) { return tasksStateFor(account).complete; }

    function taskSignature(account) {
        const map = account && account.tasks && typeof account.tasks === 'object' ? account.tasks : null;
        if (map && Object.keys(map).length) {
            return Object.keys(map).sort().map(function (k) { return k + ':' + (map[k] ? '1' : '0'); }).join(',');
        }
        return TASK_FALLBACK.map(function (t) { return t.key + ':' + (account && account[t.field] ? '1' : '0'); }).join(',');
    }

    function stateSignature() {
        return JSON.stringify(state.accounts.map(function (a) {
            const info = heroInfo(a);
            return [
                a.account_name,
                a.notes || '', // 账号（accounts.notes）在角色列表更新后也要触发本页重绘
                a.window_title || '',
                a.banned_until || '',
                taskSignature(a),
                a.hero_return_started_at || '',
                a.hero_double_started_at || '',
                a.weekly_combo_done_at || '',
                Number(a.weekly_combo_rounds) || 0,
                // 让跨天 / 满 15 天切换也能触发重绘（阶段、已卡天数、剩余天数由当前时间计算）。
                info.active ? info.phase + ':' + info.elapsedDays + ':' + info.remainingDays : '',
            ];
        }).sort(function (x, y) { return GB.naturalCompare(x[0], y[0]); }));
    }

    function updateSyncLabel(ok) {
        const chip = $('#syncChip');
        const label = $('#lastSync');
        if (!label) return;
        if (ok) {
            if (chip) chip.classList.remove('is-offline');
            label.textContent = '已同步 ' + (state.lastSync || new Date()).toLocaleTimeString('zh-CN', { hour12: false });
        } else {
            if (chip) chip.classList.add('is-offline');
            label.textContent = '同步失败';
        }
    }

    function setRefreshBusy(busy) {
        const btn = $('#refreshBtn');
        if (!btn) return;
        btn.disabled = busy;
        btn.innerHTML = GB.icon('refresh') + '<span>' + (busy ? '刷新中…' : '刷新') + '</span>';
    }

    function showLoadError(message) {
        const err = $('#heroError');
        const content = $('#heroContent');
        if (err) {
            err.classList.remove('hidden');
            const msg = $('#heroErrorMsg');
            if (msg) msg.textContent = message || '请确认本地服务正在运行。';
        }
        if (content) content.classList.add('hidden');
    }

    /* ------------------------------------------------------------------ *
     * 数据加载：串行化请求；mutation 之后的 await load(true) 一定拿到新快照
     * ------------------------------------------------------------------ */
    async function doLoad(force) {
        activeLoads++;
        state.loading = true;
        setRefreshBusy(true);
        try {
            const list = await GB.api('/api/accounts');
            const accounts = (Array.isArray(list) ? list : []).map(normalizeAccount);
            state.accounts = accounts;
            try {
                window.GB_ACCOUNT_SERVERS = Array.from(new Set(accounts.map(function (a) { return a.server; }).filter(Boolean)));
                window.GB_ACCOUNT_DATA = accounts.map(function (a) {
                    return { name: a.account_name, server: a.server, notes: a.notes || '' };
                });
            } catch (_) { /* ignore */ }
            state.loaded = true;
            state.lastSync = new Date();
            updateSyncLabel(true);
            const tracked = trackedAccounts();
            GB.setHeroBadge(tracked.length);
            const sig = stateSignature();
            if (sig !== state.sig) {
                state.sig = sig;
                renderAll();
            } else {
                setHidden('heroError', true);
                setHidden('heroContent', false);
            }
            return true;
        } catch (err) {
            updateSyncLabel(false);
            console.error('hero-return load failed', err);
            if (!state.loaded) showLoadError((err && err.message) || '无法加载英雄回归数据');
            else if (force) GB.toast((err && err.message) || '刷新英雄回归数据失败', 'error');
            return false;
        } finally {
            activeLoads = Math.max(0, activeLoads - 1);
            state.loading = activeLoads > 0;
            setRefreshBusy(activeLoads > 0);
        }
    }

    function load(force) {
        const run = function () { return doLoad(force); };
        const p = loadChain.then(run, run);
        loadChain = p.then(function () {}, function () {});
        return p;
    }

    /* ------------------------------------------------------------------ *
     * 卡点提醒（原 dashboard heroAlert）：按合区分组，默认收起名单
     * ------------------------------------------------------------------ */
    function applyHeroAlertExpanded() {
        const list = $('#heroAlertList');
        if (list) list.classList.toggle('hidden', !state.heroAlertExpanded);
        const btn = $('#heroAlertToggle');
        if (btn) {
            btn.textContent = state.heroAlertExpanded ? '收起名单' : '查看名单';
            btn.setAttribute('aria-expanded', state.heroAlertExpanded ? 'true' : 'false');
        }
    }

    function renderHeroAlert(tracked, counting, ready) {
        const alert = $('#heroAlert');
        if (!alert) return;
        if (!tracked.length) {
            alert.classList.add('hidden');
            state.heroAlertExpanded = false;
            applyHeroAlertExpanded();
            return;
        }
        alert.classList.remove('hidden');
        if (counting.length && ready.length) {
            setText('heroAlertTitle', '英雄回归提醒 · ' + counting.length + ' 个角色卡回归中（请勿登录），' + ready.length + ' 个已满 15 天可激活');
        } else if (ready.length) {
            setText('heroAlertTitle', '英雄回归提醒 · ' + ready.length + ' 个角色已满 15 天，可登录激活（持续 7 天）');
        } else {
            setText('heroAlertTitle', '英雄回归卡点提醒 · ' + counting.length + ' 个角色卡回归中，请勿登录');
        }
        // 同一合成大区（如 学神附体 / 明日返校）合并为一组标题；组内只展示实际有追踪角色的服务器。
        const groups = new Map();
        tracked.forEach(function (x) {
            const info = GB.serverInfo(x.account.server);
            const key = info.merged ? 'cluster:' + info.cluster.id : 'server:' + info.server;
            if (!groups.has(key)) groups.set(key, { info: info, list: [], servers: new Set() });
            groups.get(key).list.push(x);
            groups.get(key).servers.add(x.account.server);
        });
        const groupLabel = function (g) {
            return g.info.merged ? g.info.members.filter(function (m) { return g.servers.has(m); }).join(' / ') : g.info.server;
        };
        const orderedKeys = Array.from(groups.keys()).sort(function (ka, kb) {
            return GB.naturalCompare(groupLabel(groups.get(ka)), groupLabel(groups.get(kb)));
        });
        setText('heroAlertSummary', orderedKeys.map(function (key) {
            const g = groups.get(key);
            return groupLabel(g) + ' ' + g.list.length;
        }).join(' · '));
        const listEl = $('#heroAlertList');
        if (listEl) {
            listEl.innerHTML = orderedKeys.map(function (key) {
                const g = groups.get(key);
                const info = g.info;
                const label = groupLabel(g);
                const serverInfoArg = label.split(' / ')[0] || info.server;
                const nameHtml = '<button type="button" class="hero-alert__server-name' + (info.merged ? ' is-merged' : '') +
                    '" data-server-info="' + esc(serverInfoArg) + '" title="' +
                    esc(info.merged ? '查看合成大区（共 ' + info.count + ' 区）' : '查看合区详情') + '">' + esc(label) +
                    (info.merged ? '<span class="server-merge-tag">合区 ' + info.count + '</span>' : '') + '</button>';
                const chips = g.list.map(function (x) {
                    const hi = x.info;
                    const isReady = hi.phase === 'ready';
                    const stateText = isReady ? '可登录激活' : '已卡 ' + hi.elapsedDays + ' 天';
                    const chipTitle = isReady
                        ? '已满 ' + OFFLINE_DAYS + ' 天：可登录激活，英雄回归持续 ' + ACTIVE_DAYS + ' 天'
                        : '已卡 ' + hi.elapsedDays + ' 天 · 还剩 ' + hi.remainingDays + ' 天卡完回归 · 请勿登录';
                    const note = accountNote(x.account);
                    const noteHtml = note
                        ? '<span class="hero-name-chip__account" title="' + esc('账号：' + note) + '">账号 <b>' + esc(note) + '</b></span>'
                        : '<span class="hero-name-chip__account is-empty" title="' + esc(ACCOUNT_MISSING_TIP) + '">' + ACCOUNT_MISSING_TEXT + '</span>';
                    return '<span class="hero-name-chip' + (isReady ? ' is-ready' : '') + '" title="' + esc(chipTitle) + '">' +
                        esc(x.account.account_name) + noteHtml + '<span class="hero-name-chip__state">' + esc(stateText) + '</span></span>';
                }).join('');
                return '<span class="hero-alert__server">' + nameHtml + chips + '</span>';
            }).join('<span class="hero-alert__server-sep">·</span>');
        }
        applyHeroAlertExpanded();
    }

    /* ------------------------------------------------------------------ *
     * 开始卡回归：未追踪角色列表（搜索 / 封禁 / 计划提示 / 空态）
     * ------------------------------------------------------------------ */
    function startSort(a, b) {
        const ia = GB.serverInfo(a.account.server);
        const ib = GB.serverInfo(b.account.server);
        // 同一合成大区的服务器排在一起，便于按合区连续操作。
        const ka = (ia.cluster ? '0|' + ia.cluster.id : '1|') + '|' + a.account.server;
        const kb = (ib.cluster ? '0|' + ib.cluster.id : '1|') + '|' + b.account.server;
        return GB.naturalCompare(ka, kb) || GB.naturalCompare(a.account.account_name, b.account.account_name);
    }

    function startItemHtml(entry) {
        const a = entry.account;
        const name = a.account_name;
        const server = a.server || '未知服务器';
        const info = GB.serverInfo(server);
        const serverTitle = info.merged
            ? '当前服务器：' + server + ' · 已合区（共 ' + info.count + ' 个区）· 点击查看合成大区'
            : '点击查看合区详情';
        const serverHtml = '<button type="button" class="start-item__server server-name--link' + (info.merged ? ' is-merged' : '') +
            '" data-server-info="' + esc(server) + '" title="' + esc(serverTitle) + '">' + GB.icon('server') +
            '<span>' + esc(server) + '</span>' +
            (info.merged ? '<span class="server-merge-tag">合区 ' + info.count + '</span>' : '') + '</button>';
        const banned = !!a.banned_until;
        const note = accountNote(a);
        const noteHtml = note
            ? '<span class="start-item__account" title="' + esc('账号：' + note) + '"><span class="start-item__account-label">账号</span> <b>' + esc(note) + '</b></span>'
            : '<span class="start-item__account is-empty" title="' + esc(ACCOUNT_MISSING_TIP) + '">' + ACCOUNT_MISSING_TEXT + '</span>';
        const plan = combo.planFor(a, Date.now());
        const tags = [];
        if (banned) {
            tags.push('<span class="start-tag is-banned" title="' + esc('封禁至 ' + GB.beijingDateTime(a.banned_until) +
                ' · 封禁期间完成周常不会自动计入 3+3+6；卡回归计时仍会保留') + '">' + GB.icon('ban') + '封禁中</span>');
        }
        if (plan) {
            tags.push('<span class="start-tag is-plan" title="' + esc('已有 3+3+6 计划记录（' + planBrief(plan) +
                '）；开始新一轮卡回归会清空当前的双倍窗口和 336 组数记录，不会撤销周常完成标记') + '">' + GB.icon('zap') + '336 计划中</span>');
        }
        let btnTitle = '开始 15 天卡回归计时（开始后请勿登录该角色）';
        if (plan) btnTitle = '开始新一轮：会清空当前 336 计划记录（会先确认）';
        else if (banned) btnTitle = '开始 15 天卡回归计时（封禁期间计时保留，但完成周常不会自动计入）';
        return '<div class="start-item' + (banned ? ' is-banned' : '') + '" role="listitem" data-start-row="' + esc(name) + '" data-banned="' + (banned ? '1' : '0') + '">' +
            '<div class="start-item__main">' +
                '<div class="start-item__name"><strong title="' + esc(name) + '">' + esc(name) + '</strong>' + tags.join('') + '</div>' +
                '<div class="start-item__sub">' + noteHtml + serverHtml + '</div>' +
            '</div>' +
            '<button type="button" class="btn btn-outline btn-sm start-item__btn" data-start-hero="' + esc(name) + '" title="' + esc(btnTitle) + '">' +
                GB.icon('plus') + '<span>开始卡回归</span></button>' +
            '</div>';
    }

    function renderStartPanel() {
        const listEl = $('#startList');
        if (!listEl) return;
        const all = state.accounts.map(function (a) { return { account: a, info: heroInfo(a) }; });
        const trackedCount = all.filter(function (x) { return x.info.active; }).length;
        const untracked = all.filter(function (x) { return !x.info.active; });
        const totalUntracked = untracked.length;
        const rawQuery = state.startQuery || '';
        const query = rawQuery.trim();
        let matched = untracked;
        if (query) {
            const needle = query.toLowerCase();
            matched = untracked.filter(function (x) {
                const a = x.account;
                // 按角色名 / 账号（notes） / 当前服务器过滤（不区分大小写）。
                const hay = (a.account_name + ' ' + accountNote(a) + ' ' + a.server).toLowerCase();
                return hay.indexOf(needle) !== -1;
            });
        }
        matched = matched.slice().sort(startSort);

        setText('startCountBadge', query ? '匹配 ' + matched.length : '可开始 ' + totalUntracked);
        const metaEl = $('#startMeta');
        if (metaEl) {
            if (query) metaEl.textContent = '匹配 ' + matched.length + ' 个 · 未追踪 ' + totalUntracked + ' 个 · 追踪中 ' + trackedCount + ' 个';
            else metaEl.textContent = '未追踪 ' + totalUntracked + ' 个 · 追踪中 ' + trackedCount + ' 个 · 共 ' + all.length + ' 个角色';
        }
        const clearBtn = $('#startSearchClear');
        if (clearBtn) clearBtn.classList.toggle('hidden', !rawQuery);

        let html;
        if (!all.length) {
            html = '<div class="start-empty">' + GB.icon('users') +
                '<div><strong>还没有角色</strong><span>先识别金条或到<a href="/accounts">角色列表</a>确认已有角色，再回来开始卡回归。</span></div></div>';
        } else if (!totalUntracked) {
            html = '<div class="start-empty">' + GB.icon('checkCircle') +
                '<div><strong>全部 ' + all.length + ' 个角色都在追踪中</strong><span>没有可开始的新角色。想重新开始某个角色，先在追踪卡片点「结束卡回归」。</span></div></div>';
        } else if (!matched.length) {
            html = '<div class="start-empty">' + GB.icon('search') +
                '<div><strong>没有匹配「' + esc(query) + '」的未追踪角色</strong><span>试试角色名、账号或服务器名。<button type="button" class="link-btn" data-clear-start-search>清空搜索</button></span></div></div>';
        } else {
            html = matched.map(startItemHtml).join('');
        }
        listEl.innerHTML = html;
        updateBusyUi();
    }

    function resetStartSearch() {
        const input = $('#startSearch');
        if (input) {
            input.value = '';
            try { input.focus({ preventScroll: true }); } catch (_) { input.focus(); }
        }
        state.startQuery = '';
        renderStartPanel();
    }

    /* ------------------------------------------------------------------ *
     * 追踪卡片（计数 / 进度条 / 时间 / 复制 / 结束 / 完成周常）
     * ------------------------------------------------------------------ */
    function cardHtml(entry) {
        const a = entry.account;
        const info = entry.info;
        const ready = info.phase === 'ready';
        const server = a.server || '未知服务器';
        const started = GB.beijingDateTime(info.startDate);
        const readyAt = GB.beijingDateTime(info.readyAt);
        const name = a.account_name;
        const note = accountNote(a);
        // 账号是卡回归时最关键的对照信息：单独一行放在角色名下方，缺失时也明确显示「账号未填」。
        const accountHtml = '<div class="manual-card__account' + (note ? '' : ' is-empty') + '" data-hero-note="' + esc(note) + '">' +
            (note
                ? '<span class="manual-card__account-label">' + GB.icon('users') + '<span>账号</span></span> ' +
                    '<strong class="manual-card__account-value" title="' + esc(note) + '">' + esc(note) + '</strong>'
                : '<span class="manual-card__account-empty" title="' + esc(ACCOUNT_MISSING_TIP) + '">' + GB.icon('users') + '<span>' + ACCOUNT_MISSING_TEXT + '</span></span>') +
            '</div>';
        // 每张卡不再重复展示整段规则说明：规则侧栏已有完整版，这里只把关键提示放进状态徽标的 title。
        let badgeTitle;
        if (ready) {
            // 与双倍窗口口径一致：激活当天算第 1 天，第 7 天 03:00 结束。
            const until = GB.beijingDateTime(GBHeroCombo.windowEnd(new Date()));
            badgeTitle = '已满 ' + info.offlineDays + ' 天，登录即可激活 · 激活后持续 ' + info.activeDays + ' 天（若今天激活，约有效至 ' + until + '）';
        } else {
            badgeTitle = '卡回归中，满 ' + info.offlineDays + ' 天前请勿登录该账号 · 满 ' + info.offlineDays + ' 天后可登录激活，回归持续 ' + info.activeDays + ' 天 · 未满 ' + info.offlineDays + ' 天完成周常不会自动计入 3+3+6';
        }
        const badge = ready
            ? '<span class="badge badge--green" title="' + esc(badgeTitle) + '">' + GB.icon('checkCircle') + '可登录激活</span>'
            : '<span class="badge badge--amber" title="' + esc(badgeTitle) + '">' + GB.icon('heart') + '卡回归中</span>';
        const serverInfo = GB.serverInfo(server);
        const serverTitle = serverInfo.merged
            ? '当前服务器：' + server + ' · 已合区（共 ' + serverInfo.count + ' 个区）· 点击查看合成大区'
            : '点击查看合区详情';
        const serverHtml = '<button type="button" class="manual-card__server server-name--link' + (serverInfo.merged ? ' is-merged' : '') +
            '" data-server-info="' + esc(server) + '" title="' + esc(serverTitle) + '">' +
            GB.icon('server') + '<span>' + esc(server) + '</span>' +
            (serverInfo.merged ? '<span class="server-merge-tag">合区 ' + serverInfo.count + '</span>' : '') + '</button>';
        // 核心数值只保留：已卡天数 / 剩余天数（可登录时显示已卡天数与 15 天门槛）。
        const counts = ready
            ? '已卡 <strong>' + info.elapsedDays + '</strong> 天 · 已满 ' + info.offlineDays + ' 天'
            : '已卡 <strong>' + info.elapsedDays + '</strong> 天 · 还剩 <strong>' + info.remainingDays + '</strong> 天';
        const startedShort = String(started || '').slice(5, 16);
        const readyShort = String(readyAt || '').slice(5, 16);
        const timingTitle = '手动开始：' + started + ' · 满 ' + info.offlineDays + ' 天：' + readyAt;

        // 完成周常：未封禁且尚有未完成任务时是按钮；全部完成 / 封禁时给出禁用状态。
        const ts = tasksStateFor(a);
        let taskAction;
        if (a.banned_until) {
            taskAction = '<button type="button" class="btn btn-ghost btn-sm is-muted" disabled title="' +
                esc('封禁至 ' + GB.beijingDateTime(a.banned_until) + '：封禁期间完成周常不会自动计入 3+3+6 计划') + '">' +
                GB.icon('ban') + '封禁中</button>';
        } else if (ts.complete) {
            taskAction = '<button type="button" class="btn btn-ghost btn-sm is-complete" disabled title="' +
                esc('本周周常已全部完成（' + ts.done + '/' + ts.total + '）') + '">' +
                GB.icon('checkCircle') + '本周周常已完成</button>';
        } else {
            const completeTitle = ready
                ? '完成周常并自动计入 3+3+6 计划（本周已做 ' + ts.done + '/' + ts.total + ' 项）'
                : '未满 15 天：现在完成周常不会自动计入 3+3+6（本周已做 ' + ts.done + '/' + ts.total + ' 项）';
            taskAction = '<button type="button" class="btn ' + (ready ? 'btn-primary' : 'btn-outline') + ' btn-sm manual-card__complete" data-complete-task="' +
                esc(name) + '" title="' + esc(completeTitle) + '">' + GB.icon('checkCircle') + '<span>完成周常</span></button>';
        }

        return '<article class="card manual-card is-' + info.phase + '" data-hero-account="' + esc(name) + '">' +
            '<div class="manual-card__head">' +
                '<div class="manual-card__title"><strong title="' + esc(name) + '">' + esc(name) + '</strong>' + serverHtml + '</div>' +
                badge +
            '</div>' +
            accountHtml +
            '<div class="manual-card__numbers">' + counts + '</div>' +
            '<div class="hero-return-progress manual-card__bar" role="progressbar" aria-label="' + esc(name) + ' 的卡英雄回归进度" aria-valuemin="0" aria-valuemax="100" aria-valuenow="' + Math.round(info.progress) + '"><i style="width:' + info.progress.toFixed(1) + '%"></i></div>' +
            '<div class="manual-card__meta" title="' + esc(timingTitle) + '">开始 <strong>' + esc(startedShort) + '</strong> · 满 ' + info.offlineDays + ' 天 <strong>' + esc(readyShort) + '</strong></div>' +
            '<div class="manual-card__actions">' + taskAction +
                '<button type="button" class="btn btn-outline btn-sm" data-copy-name="' + esc(name) + '">' + GB.icon('copy') + '复制角色名</button>' +
                '<button type="button" class="btn btn-ghost btn-sm manual-card__end" data-end-hero="' + esc(name) + '">' + GB.icon('x') + '结束卡回归</button>' +
            '</div>' +
            '</article>';
    }

    /* ------------------------------------------------------------------ *
     * 3+3+6 双倍周积分计划（原 dashboard comboPanel）
     * ------------------------------------------------------------------ */
    function isLastDue(entry) { return !!(entry.plan && (entry.plan.lastChance || entry.plan.sundayLastDay)); }

    function comboSummary(data) {
        const parts = [];
        const lastDue = data.due.filter(isLastDue).length;
        if (data.due.length) {
            parts.push('现在可打第二组 ' + data.due.length + ' 个' + (lastDue ? ' · 其中 ' + lastDue + ' 个今天必须清' : ''));
        } else if (data.waiting.length) {
            let next = null;
            data.waiting.forEach(function (x) {
                if (x.plan.nextAt && (!next || x.plan.nextAt.getTime() < next.getTime())) next = x.plan.nextAt;
            });
            if (next) parts.push('下次可打 ' + combo.weekdayLabel(combo.datePart(next)) + ' ' + combo.shortTime(next));
            if (data.waitingLastSunday.length) parts.push(data.waitingLastSunday.length + ' 个周日最后一天');
        }
        if (data.entries.length) parts.push(data.entries.length + ' 个号在计划中');
        if (data.readyHeroes.length) parts.push(data.readyHeroes.length + ' 个已满 15 天待完成周常');
        if (!parts.length) parts.push('暂无自动计入的号');
        return parts.join(' · ');
    }

    function applyComboCollapsed() {
        const panel = $('#comboPanel');
        if (panel) panel.classList.toggle('is-collapsed', state.comboCollapsed);
        const toggle = $('#comboToggle');
        if (toggle) {
            toggle.setAttribute('aria-expanded', state.comboCollapsed ? 'false' : 'true');
            toggle.title = state.comboCollapsed ? '点击展开英雄回归 · 双倍周积分计划' : '点击收起双倍周积分计划';
        }
        const chevron = $('#comboChevron');
        if (chevron) chevron.innerHTML = GB.icon(state.comboCollapsed ? 'chevronRight' : 'chevronDown');
        const body = $('#comboBody');
        if (body) body.hidden = state.comboCollapsed;
    }

    function renderComboHeader(data) {
        const summaryEl = $('#comboSummary');
        if (!summaryEl) return;
        const lastDue = data.due.filter(isLastDue).length;
        summaryEl.textContent = comboSummary(data);
        summaryEl.classList.toggle('is-urgent', lastDue > 0);
        summaryEl.classList.toggle('is-due', data.due.length > 0 && lastDue === 0);
    }

    function renderComboPlanner() {
        const panel = $('#comboPanel');
        if (!panel) return null;
        const now = Date.now();
        const data = combo.viewData(state.accounts, now, heroInfo);
        renderComboHeader(data);
        applyComboCollapsed();
        // 折叠时整块明细不渲染（省掉每 30 秒对多张卡片的无谓 innerHTML 重绘）；展开后按当前快照渲染。
        if (!state.comboCollapsed) {
            const alertEl = $('#comboAlert');
            if (alertEl) {
                alertEl.classList.toggle('hidden', data.due.length === 0);
                if (data.due.length) alertEl.innerHTML = combo.alertHtml(data);
            }
            const specialEl = $('#comboSpecial');
            if (specialEl) {
                const html = combo.sundayWaitingHtml(data) + combo.sundayReturnHtml(data) + combo.onlyOnceHtml(data);
                specialEl.innerHTML = html;
                specialEl.classList.toggle('hidden', !html);
            }
            const listEl = $('#comboList');
            if (listEl) {
                listEl.innerHTML = data.entries.length
                    ? data.entries.map(function (x) { return combo.itemHtml(x, now); }).join('')
                    : '<div class="combo-empty">' + GB.icon('sparkles') +
                        '<div><strong>还没有自动计入的号</strong><span>英雄回归期间，在本页追踪卡片或角色列表点「完成周常」，就会自动进入 3+3+6 计划并开始倒计时——不用再手动记录 336。需满 15 天（可登录激活）或在 7 天双倍窗口内；未满 15 天的「卡回归中」完成周常不会自动计入。</span></div></div>';
            }
            const pendingEl = $('#comboPending');
            if (pendingEl) {
                const parts = [];
                if (data.readyHeroes.length) {
                    parts.push('<div class="combo-pending__line"><span class="combo-pending__label">' + GB.icon('sparkles') + '已满 15 天 · 完成周常自动计入：</span>' +
                        data.readyHeroes.map(function (x) {
                            const note = accountNote(x.account);
                            const noteHtml = note
                                ? '<span class="combo-pending__account" title="' + esc('账号：' + note) + '">账号 ' + GB.escapeHtml(note) + '</span>'
                                : '<span class="combo-pending__account is-empty" title="' + esc(ACCOUNT_MISSING_TIP) + '">' + ACCOUNT_MISSING_TEXT + '</span>';
                            return '<span class="combo-pending__name">' + GB.escapeHtml(x.account.account_name) + noteHtml + '</span>';
                        }).join('') + '</div>');
                }
                const counting = state.accounts.filter(function (a) {
                    const h = heroInfo(a);
                    return h.active && h.phase === 'counting' && !a.hero_double_started_at;
                }).length;
                if (counting) parts.push('<span class="combo-pending__hint">另有 ' + counting + ' 个号还在卡回归中（未满 15 天），此时完成周常不会自动计入。</span>');
                parts.push('<span class="combo-pending__hint">自动计入由本页追踪卡片 / 计划项的「完成周常」，或角色列表的「完成周常」触发；在角色列表逐项勾选任务不会触发。结束卡回归（已满 15 天）会记下双倍窗口起点，之后完成周常同样会自动计入。</span>');
                pendingEl.innerHTML = parts.join('');
            }
        }
        // due toast：只提醒「新出现」的 due 号（首次加载时已有 due 也算新出现）。
        // 名单缩小（例如刚完成/清掉一个 due 号）不再重复弹；30 秒重绘也不会重复弹。
        const dueNames = data.due.map(function (x) { return x.account.account_name; });
        const prevDue = state.comboDueNames;
        const newDue = dueNames.filter(function (n) { return !prevDue.has(n); });
        state.comboDueNames = new Set(dueNames);
        if (newDue.length && dueNames.length) {
            const names = data.due.map(function (x) { return x.account.account_name; }).join('、');
            const last = data.due.filter(isLastDue);
            const others = data.due.length - last.length;
            let suffix;
            if (last.length) suffix = '（' + last.length + ' 个号双倍最后一天，今天必须清' + (others ? '；其余可一起清' : '') + '）';
            else suffix = data.todaySunday ? '（周常已刷新，今天可以打）' : '（周常+日常已刷新）';
            GB.toast('双倍周积分提醒：' + names + ' 现在可以打第二组 3+3+6 了' + suffix, 'warning', { duration: 10000 });
        }
        return data;
    }

    function refreshComboTimers() {
        if (!state.loaded) return;
        // 每 30s 重算计划：倒计时、周日 03:00 / 双倍到期的状态切换，以及新出现 due 时的一次性 toast。
        const data = renderComboPlanner();
        updateComboKpi(data);
        updateBusyUi();
    }

    function updateComboKpi(data) {
        if (!data) return;
        setText('kpiCombo', String(data.entries.length));
        const lastDue = data.due.filter(isLastDue).length;
        let hint;
        if (data.due.length) {
            hint = '现在可打第二组 ' + data.due.length + ' 个' + (lastDue ? ' · ' + lastDue + ' 个今天必须清' : '');
        } else if (data.waiting.length) {
            let next = null;
            data.waiting.forEach(function (x) { if (x.plan.nextAt && (!next || x.plan.nextAt.getTime() < next.getTime())) next = x.plan.nextAt; });
            hint = '等待下一组' + (next ? ' ' + combo.weekdayLabel(combo.datePart(next)) + ' ' + combo.shortTime(next) : '') + (data.waiting.length > 1 ? ' · ' + data.waiting.length + ' 个号' : '');
        } else if (data.pending.length) {
            hint = data.pending.length + ' 个已回归 · 待完成周常自动计入';
        } else if (data.readyHeroes.length) {
            hint = data.readyHeroes.length + ' 个已满 15 天 · 完成周常自动计入';
        } else if (data.entries.length) {
            hint = '本轮已记录 ' + data.entries.length + ' 个号 · 点击查看';
        } else {
            hint = '暂无计划 · 完成周常后自动计入';
        }
        setText('kpiComboHint', hint);
        const link = $('#kpiComboLink');
        if (link) {
            link.classList.toggle('has-due', data.due.length > 0);
            link.setAttribute('aria-label', '3+3+6 计划：' + hint + '。点击展开并查看双倍周积分计划');
        }
    }

    function planBrief(plan) {
        if (!plan) return '';
        const text = combo.planToastText(plan);
        if (text) return text;
        if (plan.status === 'pending') return '已回归 · 待完成周常，双倍窗口至 ' + combo.shortTime(plan.expiry);
        return '';
    }

    function autoRecordedToast(autoRecorded, updatedTotal) {
        if (!autoRecorded || !autoRecorded.length) return false;
        const details = autoRecorded.map(function (rec) {
            const acc = state.accounts.find(function (a) { return a.account_name === rec.account_name; });
            const plan = acc ? combo.planFor(acc, Date.now()) : null;
            let text = combo.planToastText(plan);
            if (!text) {
                // 刷新失败或刚写入时用接口返回的组数兜底，保证提示不为空。
                if (Number(rec.weekly_combo_rounds) === 1) {
                    text = rec.started_new_window ? '已完成首组 3+3+6，7 天双倍窗口开始计时' : '已记入第 1 组 3+3+6';
                } else if (Number(rec.weekly_combo_rounds) === 2) {
                    text = '第 2 组 336 已记入，本轮双倍 336 全部完成';
                } else {
                    text = '已自动计入 3+3+6 计划';
                }
            }
            return { name: rec.account_name, round: rec.weekly_combo_rounds, text: text, plan: plan };
        });
        let body = details.map(function (d) { return d.name + '：' + d.text; }).join('；');
        if (details.length > 2) body = details.slice(0, 2).map(function (d) { return d.name + '：' + d.text; }).join('；') + ' 等 ' + details.length + ' 个号';
        const warn = details.some(function (d) { return d.plan && (d.plan.status === 'only-once' || d.plan.sundayLastDay || d.plan.mustSunday); });
        GB.toast(body, warn ? 'warning' : 'success', {
            title: '周常完成 · 已自动计入 3+3+6 计划' + (updatedTotal > autoRecorded.length ? '（共完成 ' + updatedTotal + ' 个号）' : ''),
            duration: 12000,
        });
        return true;
    }

    /* ------------------------------------------------------------------ *
     * 交互：开始 / 结束 / 完成周常 / 复制 / 清除 336 记录
     * ------------------------------------------------------------------ */
    function updateBusyUi() {
        $$('[data-start-hero]').forEach(function (btn) {
            const name = btn.dataset.startHero;
            const busy = state.starting.has(name);
            btn.disabled = busy;
            btn.setAttribute('aria-busy', busy ? 'true' : 'false');
            btn.classList.toggle('is-busy', busy);
            btn.innerHTML = busy ? GB.icon('clock') + '<span>开始中…</span>' : GB.icon('plus') + '<span>开始卡回归</span>';
        });
        $$('[data-complete-task]').forEach(function (btn) {
            const name = btn.dataset.completeTask;
            const busy = state.taskBusy.has(name);
            btn.disabled = busy;
            btn.setAttribute('aria-busy', busy ? 'true' : 'false');
            btn.classList.toggle('is-busy', busy);
            btn.innerHTML = busy ? GB.icon('clock') + '<span>完成中…</span>' : GB.icon('checkCircle') + '<span>完成周常</span>';
        });
        $$('[data-end-hero]').forEach(function (btn) {
            const name = btn.dataset.endHero;
            const busy = state.ending.has(name);
            btn.disabled = busy;
            btn.setAttribute('aria-busy', busy ? 'true' : 'false');
            btn.classList.toggle('is-busy', busy);
            btn.innerHTML = busy ? GB.icon('clock') + '结束中…' : GB.icon('x') + '结束卡回归';
        });
        $$('[data-combo-action="clear"]').forEach(function (btn) {
            const name = btn.dataset.comboAccount;
            const busy = state.clearing.has(name);
            btn.disabled = busy;
            btn.setAttribute('aria-busy', busy ? 'true' : 'false');
            btn.classList.toggle('is-busy', busy);
            btn.innerHTML = busy ? GB.icon('clock') + '清除中…' : GB.icon('trash') + '清除记录';
        });
    }

    function flashTrackedCard(name) {
        const card = Array.from(document.querySelectorAll('[data-hero-account]')).find(function (el) {
            return el.dataset.heroAccount === name;
        });
        if (!card) return;
        scrollToEl(card, 'center');
        card.classList.add('is-flash');
        setTimeout(function () { card.classList.remove('is-flash'); }, 2600);
    }

    async function startHeroReturn(accountName) {
        if (!accountName || state.starting.has(accountName)) return;
        const account = state.accounts.find(function (a) { return a.account_name === accountName; });
        if (!account) return;
        if (heroInfo(account).active) {
            GB.toast('「' + accountName + '」已经在卡英雄回归中', 'info', { duration: 2200 });
            return;
        }
        // 后端 start 会清空该号上一轮的双倍窗口 / 336 记录：已有计划时先确认，避免误清。
        const oldPlan = combo.planFor(account, Date.now());
        if (oldPlan) {
            const ok = await GB.confirm({
                title: '开始新一轮卡英雄回归',
                message: '「' + accountName + '」还有一条 3+3+6 计划记录（' + planBrief(oldPlan) +
                    '）。开始新一轮卡回归会清空当前的双倍窗口和 336 组数记录（不会撤销周常完成标记）；确定开始吗？',
                confirmText: '开始新一轮',
            });
            if (!ok) return;
            if (state.starting.has(accountName)) return;
        }
        state.starting.add(accountName);
        updateBusyUi();
        try {
            const res = await GB.api('/api/hero-return/manual', { method: 'POST', body: { account_name: accountName, action: 'start' } });
            const already = res && res.message && /已经在卡英雄回归中/.test(res.message);
            GB.toast(already
                ? '「' + accountName + '」已经在卡英雄回归中'
                : '已开始卡英雄回归：' + accountName + '（请勿登录该账号；满 15 天后可登录激活，回归持续 7 天）',
                'success', { duration: already ? 2600 : 6000 });
            state.starting.delete(accountName);
            await load(true);
            flashTrackedCard(accountName);
        } catch (err) {
            GB.toast((err && err.message) || '开始卡英雄回归失败', 'error');
        } finally {
            state.starting.delete(accountName);
            updateBusyUi();
        }
    }

    async function endHeroReturn(accountName) {
        if (!accountName || state.ending.has(accountName)) return;
        const account = state.accounts.find(function (a) { return a.account_name === accountName; });
        if (!account) return;
        const info = heroInfo(account);
        const isReady = info.phase === 'ready';
        const ok = await GB.confirm({
            title: '结束卡英雄回归',
            message: isReady
                ? '「' + accountName + '」已卡满 15 天。结束卡回归 = 已登录回归：会从现在起记录 7 天双倍窗口起点（按日期 +7 天 03:00 结束）；之后在本页或角色列表点「完成周常」会自动计入 3+3+6，不需要手动记录。这一步不会自动记 336。'
                : '确定结束「' + accountName + '」的卡英雄回归吗？这只取消 15 天倒计时、进度和顶部提醒，不会开启双倍窗口；再次开始会重新从 0 天计时。',
            confirmText: '结束卡回归',
            danger: true,
        });
        if (!ok) return;
        state.ending.add(accountName);
        updateBusyUi();
        try {
            const res = await GB.api('/api/hero-return/manual', { method: 'POST', body: { account_name: accountName, action: 'stop' } });
            await load(true);
            if (isReady && res && res.double_window_started && res.double_started_at) {
                const end = combo.windowEnd(res.double_started_at);
                GB.toast('已结束卡回归 · 已登录回归：7 天双倍窗口开始（至 ' + (end ? combo.shortTime(end) : '') + '）；完成周常会自动计入 3+3+6', 'success', { title: '已记录回归窗口', duration: 9500 });
            } else if (isReady) {
                GB.toast('已结束卡回归：已有的双倍窗口 / 336 计划保留；完成周常会自动计入', 'success', { duration: 6000 });
            } else {
                GB.toast('已结束卡英雄回归：' + accountName, 'success');
            }
        } catch (err) {
            GB.toast((err && err.message) || '结束卡英雄回归失败', 'error');
        } finally {
            state.ending.delete(accountName);
            updateBusyUi();
        }
    }

    async function completeWeekly(accountName) {
        if (!accountName || state.taskBusy.has(accountName)) return;
        const account = state.accounts.find(function (a) { return a.account_name === accountName; });
        if (!account) return;
        if (account.banned_until) {
            GB.toast('「' + accountName + '」封禁中：完成周常不会自动计入 3+3+6 计划', 'info', { duration: 3000 });
            return;
        }
        if (allTasksCompleteFor(account)) {
            GB.toast('「' + accountName + '」本周周常已全部完成', 'info', { duration: 2000 });
            return;
        }
        const beforeInfo = heroInfo(account);
        state.taskBusy.add(accountName);
        updateBusyUi();
        let res;
        try {
            res = await GB.api('/api/tasks/complete', { method: 'POST', body: { account_names: [accountName] } });
        } catch (err) {
            state.taskBusy.delete(accountName);
            updateBusyUi();
            GB.toast((err && err.message) || '完成周常失败', 'error');
            return;
        }
        try {
            await load(true);
        } catch (_) { /* doLoad 已处理错误提示；下面仍用接口返回的 auto_recorded 兜底 */ }
        state.taskBusy.delete(accountName);
        // 同步刷新所有按钮/状态（即使签名没变，也要清掉 busy 文案）。
        renderAll();
        const auto = res && Array.isArray(res.auto_recorded) ? res.auto_recorded : [];
        if (!autoRecordedToast(auto, 1)) {
            if (beforeInfo.active && beforeInfo.phase === 'counting') {
                GB.toast('已完成周常：' + accountName + '（未满 15 天，暂未计入 3+3+6；满 15 天后下一轮完成周常才会自动计入）', 'success', { duration: 6500 });
            } else {
                GB.toast('已完成周常：' + accountName, 'success');
            }
        }
    }

    async function copyName(name) {
        if (!name) return;
        const ok = await GB.copyText(name);
        if (ok) GB.toast('已复制角色名：' + name, 'success', { duration: 1800 });
        else GB.toast('复制失败，请手动选择角色名', 'error');
    }

    async function clearComboRecord(accountName) {
        if (!accountName || state.clearing.has(accountName)) return;
        const ok = await GB.confirm({
            title: '清除 336 计划记录',
            message: '确认清除「' + accountName + '」的 336 计划记录？会清掉双倍窗口起点、组数和提醒；不会改动周常完成标记或「卡英雄回归」追踪，也不会撤销已完成的周常。',
            confirmText: '清除记录',
            danger: true,
        });
        if (!ok) return;
        state.clearing.add(accountName);
        updateBusyUi();
        try {
            await GB.api('/api/weekly-combo', { method: 'POST', body: { action: 'clear', accounts: [accountName] } });
            GB.toast('已清除 ' + accountName + ' 的 336 计划记录', 'success');
            await load(true);
        } catch (err) {
            GB.toast((err && err.message) || '清除失败', 'error');
        } finally {
            state.clearing.delete(accountName);
            updateBusyUi();
        }
    }

    /* ------------------------------------------------------------------ *
     * 渲染
     * ------------------------------------------------------------------ */
    function renderAll() {
        setHidden('heroError', true);
        setHidden('heroContent', false);

        const tracked = trackedAccounts();
        const counting = tracked.filter(function (x) { return x.info.phase === 'counting'; })
            .sort(function (a, b) { return a.info.remainingDays - b.info.remainingDays || GB.naturalCompare(a.account.account_name, b.account.account_name); });
        const ready = tracked.filter(function (x) { return x.info.phase === 'ready'; })
            .sort(function (a, b) { return b.info.elapsedDays - a.info.elapsedDays || GB.naturalCompare(a.account.account_name, b.account.account_name); });

        setText('kpiCounting', String(counting.length));
        setText('kpiReady', String(ready.length));
        setText('kpiTotal', String(tracked.length));
        setText('kpiCountingHint', counting.length ? '请勿登录这些角色 · 满 15 天前保持离线' : '当前没有正在卡回归的角色');
        setText('kpiReadyHint', ready.length ? '可登录激活 · 激活后持续 ' + ACTIVE_DAYS + ' 天' : '满 15 天后会出现在这里');
        setText('countingBadge', counting.length + ' 人');
        setText('readyBadge', ready.length + ' 人');

        setHidden('countingSection', counting.length === 0);
        setHidden('readySection', ready.length === 0);
        setHidden('heroEmpty', tracked.length > 0);
        const countingGrid = $('#countingGrid');
        if (countingGrid) countingGrid.innerHTML = counting.map(cardHtml).join('');
        const readyGrid = $('#readyGrid');
        if (readyGrid) readyGrid.innerHTML = ready.map(cardHtml).join('');

        renderHeroAlert(tracked, counting, ready);
        renderStartPanel();
        const data = renderComboPlanner();
        updateComboKpi(data);
        updateBusyUi();
    }

    /* ------------------------------------------------------------------ *
     * 导航与事件
     * ------------------------------------------------------------------ */
    function focusStartPanel() {
        const sec = $('#startHeroSection');
        if (sec) scrollToEl(sec, 'start');
        const input = $('#startSearch');
        // 桌面端聚焦搜索框；手机端不主动弹键盘，避免遮住列表 / 改变滚动位置。
        if (input && window.matchMedia && window.matchMedia('(min-width: 761px)').matches) {
            setTimeout(function () {
                try { input.focus({ preventScroll: true }); } catch (_) { input.focus(); }
            }, prefersReducedMotion() ? 0 : 340);
        }
    }

    function openComboPanel(scroll) {
        if (state.comboCollapsed) {
            state.comboCollapsed = false;
            writeComboCollapsed();
            const data = renderComboPlanner();
            updateComboKpi(data);
        }
        if (scroll) {
            const panel = $('#comboPanel');
            if (panel) scrollToEl(panel, 'start');
        }
    }

    function bindEvents() {
        const refresh = $('#refreshBtn');
        if (refresh) refresh.addEventListener('click', function () { load(true); });
        const retry = $('#retryBtn');
        if (retry) retry.addEventListener('click', function () { load(true); });

        // 页内跳转：开始卡回归 / 双倍周积分计划
        document.addEventListener('click', function (e) {
            if (!e.target || !e.target.closest) return;
            if (e.target.closest('[data-jump-start]')) { e.preventDefault(); focusStartPanel(); return; }
            if (e.target.closest('[data-jump-combo]')) { e.preventDefault(); openComboPanel(true); return; }
            if (e.target.closest('[data-clear-start-search]')) { resetStartSearch(); }
        });

        // 卡片 / 名单 / 计划面板内的按钮统一委托
        const content = $('#heroContent');
        if (content) {
            content.addEventListener('click', function (e) {
                if (!e.target || !e.target.closest) return;
                const startBtn = e.target.closest('[data-start-hero]');
                if (startBtn) { startHeroReturn(startBtn.dataset.startHero); return; }
                const completeBtn = e.target.closest('[data-complete-task]');
                if (completeBtn) { completeWeekly(completeBtn.dataset.completeTask); return; }
                const copy = e.target.closest('[data-copy-name]');
                if (copy) { copyName(copy.dataset.copyName); return; }
                const end = e.target.closest('[data-end-hero]');
                if (end) { endHeroReturn(end.dataset.endHero); return; }
                const comboBtn = e.target.closest('[data-combo-action]');
                if (comboBtn) {
                    const name = comboBtn.dataset.comboAccount;
                    if (name && comboBtn.dataset.comboAction === 'clear') clearComboRecord(name);
                }
            });
        }

        const heroAlertToggle = $('#heroAlertToggle');
        if (heroAlertToggle) {
            heroAlertToggle.addEventListener('click', function () {
                state.heroAlertExpanded = !state.heroAlertExpanded;
                applyHeroAlertExpanded();
            });
        }

        const comboToggle = $('#comboToggle');
        if (comboToggle) {
            comboToggle.addEventListener('click', function () {
                state.comboCollapsed = !state.comboCollapsed;
                writeComboCollapsed();
                const data = renderComboPlanner();
                updateComboKpi(data);
                updateBusyUi();
            });
        }

        const kpiComboLink = $('#kpiComboLink');
        if (kpiComboLink) {
            kpiComboLink.addEventListener('click', function (e) {
                e.preventDefault();
                openComboPanel(true);
            });
        }

        const startSearch = $('#startSearch');
        if (startSearch) {
            startSearch.addEventListener('input', function () {
                state.startQuery = startSearch.value || '';
                renderStartPanel();
            });
            // 原生 search 清除（Esc / 清除按钮）也要同步列表
            startSearch.addEventListener('search', function () {
                state.startQuery = startSearch.value || '';
                renderStartPanel();
            });
            startSearch.addEventListener('keydown', function (e) {
                if (e.key === 'Escape' && startSearch.value) {
                    e.preventDefault();
                    resetStartSearch();
                }
            });
        }
        const startSearchClear = $('#startSearchClear');
        if (startSearchClear) startSearchClear.addEventListener('click', resetStartSearch);

        const scheduleRefresh = GB.debounce(function () { load(false); }, 180);
        GB.realtime.on('data_updated', scheduleRefresh);
        GB.realtime.on('update_single_account', scheduleRefresh);
        GB.realtime.on('connect', function () { if (state.loaded) scheduleRefresh(); });
        document.addEventListener('visibilitychange', function () {
            if (document.visibilityState === 'visible') load(false);
        });
    }

    function startTimers() {
        if (refreshTimer) clearInterval(refreshTimer);
        refreshTimer = setInterval(function () {
            if (document.visibilityState === 'visible') load(false);
        }, 20000);
        if (comboTimer) clearInterval(comboTimer);
        comboTimer = setInterval(refreshComboTimers, 30000);
    }

    function init() {
        hydrateIcons();
        bindEvents();
        startTimers();
        load(true);
    }

    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
    else init();
})();
