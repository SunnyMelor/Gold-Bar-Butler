/* 角色列表 · v1.5
   - 精简视图默认仅展示角色 / 金条 / 账号；可切换任务明细
   - 按服务器/合区自动折叠文件夹 + 手动文件夹（复用分组数据的 group_name）
   - 一键完成周常（全部活动角色或单个角色）、账号备注自动保存
   - 置顶、封禁/解封、删除、重置变化、导出、自动复位日志
   - SSE 推送 + 15s 低频对账，一处请求拿全量快照
*/
(function () {
    'use strict';

    const $ = function (sel, root) { return (root || document).querySelector(sel); };
    const $$ = function (sel, root) { return Array.from((root || document).querySelectorAll(sel)); };
    const VIEW_KEY = 'goldManagerViewV14';
    const PIN_KEY = 'goldManagerPinnedAccounts';
    const EXPANDED_KEY = 'goldManagerExpandedFoldersV15';

    // 折叠状态默认都为「收起」，并按文件夹 key 记住用户的选择。
    const state = {
        accounts: [],
        groups: [],
        meta: { tasks: [] },
        loaded: false,
        loading: false,
        queued: false,
        sig: '',
        fetchedAt: 0,
        lastSync: null,
        view: localStorage.getItem(VIEW_KEY) === 'full' ? 'full' : 'compact',
        search: '',
        sortKey: 'account_name',
        sortDir: 'asc',
        pinned: readPinned(),
        expandedFolders: readExpandedFolders(),
        taskBusy: false,
        exporting: false,
        pendingRender: false,
        folderTarget: null,
        folderSelection: '',
        folderBusy: false,
    };

    const notesTimers = new Map();
    let notesSaving = 0;
    let refreshTimer = null;
    let autoResetTimer = null;

    function readPinned() {
        try {
            const raw = JSON.parse(localStorage.getItem(PIN_KEY) || '[]');
            return Array.isArray(raw) ? raw.filter(function (x) { return typeof x === 'string'; }) : [];
        } catch (_) { return []; }
    }
    function writePinned() {
        try { localStorage.setItem(PIN_KEY, JSON.stringify(state.pinned)); } catch (_) { /* ignore */ }
    }
    function readExpandedFolders() {
        try {
            const raw = JSON.parse(localStorage.getItem(EXPANDED_KEY) || '[]');
            return new Set(Array.isArray(raw) ? raw.filter(function (x) { return typeof x === 'string'; }) : []);
        } catch (_) { return new Set(); }
    }
    function writeExpandedFolders() {
        try { localStorage.setItem(EXPANDED_KEY, JSON.stringify(Array.from(state.expandedFolders))); } catch (_) { /* ignore */ }
    }

    function hydrateIcons() {
        $$('[data-icon]').forEach(function (el) {
            if (!el.querySelector('svg')) el.innerHTML = GB.icon(el.dataset.icon);
        });
    }

    function tasks() {
        const list = state.meta && Array.isArray(state.meta.tasks) ? state.meta.tasks : [];
        return list.length ? list : [
            { key: 'fishing', field: 'weekly_fishing_done', label: '钓鱼', icon: 'fish', color: '#3d9fd1' },
            { key: 'boss', field: 'weekly_boss_done', label: '周本', icon: 'swords', color: '#7f5af0' },
            { key: 'alliance', field: 'weekly_alliance_done', label: '联盟行动', icon: 'users', color: '#e45858' },
            { key: 'points', field: 'weekly_points_done', label: '周积分', icon: 'star', color: '#2cb67d' },
        ];
    }

    function taskDone(account, task) {
        if (account.tasks && Object.prototype.hasOwnProperty.call(account.tasks, task.key)) return !!account.tasks[task.key];
        return !!account[task.field];
    }

    function pendingTasksFor(account) {
        return tasks().filter(function (task) { return !taskDone(account, task); });
    }

    function serverOf(account) {
        const title = account.window_title || '';
        if (title && title.includes(' - ') && title.includes(' - 明日之后')) {
            const parts = title.split(' - ');
            if (parts.length >= 3) return (parts[parts.length - 2] || '').trim() || '未知服务器';
        }
        return '未知服务器';
    }

    function serverInfoFor(server) {
        return GB.serverInfo(server || '未知服务器');
    }

    function clusterFolderKeyForServer(server) {
        const info = serverInfoFor(server);
        return info.merged ? 'cluster:' + info.cluster.id : 'server:' + info.server;
    }

    // The server text on a row always stays the current server; the small
    // 合区 tag and clickable button reveal the full merged cluster.
    function serverLabelHtml(server) {
        const info = serverInfoFor(server);
        if (!info.server || info.server === '未知服务器') {
            return '<span class="server-name">' + GB.icon('server') + GB.escapeHtml(info.server) + '</span>';
        }
        const title = info.merged
            ? '当前服务器：' + info.server + ' · 已合区（共 ' + info.count + ' 个区）· 点击查看合成大区'
            : '点击查看合区详情';
        return '<button type="button" class="server-name server-name--link' + (info.merged ? ' is-merged' : '') + '" data-server-info="' +
            GB.escapeHtml(info.server) + '" title="' + GB.escapeHtml(title) + '">' + GB.icon('server') + '<span>' + GB.escapeHtml(info.server) + '</span>' +
            (info.merged ? '<span class="server-merge-tag">合区 ' + info.count + '</span>' : '') + '</button>';
    }

    function publishAccountServers() {
        try {
            window.GB_ACCOUNT_SERVERS = Array.from(new Set(state.accounts.map(function (a) { return a.server; }).filter(Boolean)));
            window.GB_ACCOUNT_DATA = state.accounts.map(function (a) {
                return { name: a.account_name, server: a.server, notes: a.notes || '' };
            });
        } catch (_) { /* ignore */ }
    }

    function activeAccounts() {
        return state.accounts.filter(function (a) { return !a.banned_until; });
    }

    function allTasksCompleteFor(account) {
        return pendingTasksFor(account).length === 0;
    }

    function pendingTaskAccounts() {
        return activeAccounts().filter(function (a) { return !allTasksCompleteFor(a); });
    }

    function normalizeState(raw) {
        const list = Array.isArray(raw.accounts) ? raw.accounts : [];
        const dash = new Map((Array.isArray(raw.dashboard) ? raw.dashboard : []).map(function (item) { return [item.account_name, item]; }));
        const taskList = (raw.meta && Array.isArray(raw.meta.tasks) && raw.meta.tasks.length) ? raw.meta.tasks : tasks();
        const accounts = list.map(function (a) {
            const item = dash.get(a.account_name);
            const tasksMap = {};
            taskList.forEach(function (task) {
                tasksMap[task.key] = a.tasks && Object.prototype.hasOwnProperty.call(a.tasks, task.key) ? !!a.tasks[task.key] : !!a[task.field];
            });
            return Object.assign({}, a, {
                change: item ? item.change : 0,
                tasks: tasksMap,
                server: serverOf(a),
            });
        });
        return {
            accounts: accounts,
            groups: (Array.isArray(raw.groups) ? raw.groups : []).filter(function (g) { return g && typeof g.name === 'string' && g.name; }),
            meta: Object.assign({ tasks: taskList }, raw.meta || {}),
        };
    }

    async function fetchGroupsSafe() {
        try {
            const groups = await GB.api('/api/groups');
            return Array.isArray(groups) ? groups : [];
        } catch (_) { return []; }
    }

    async function fetchState() {
        try {
            const results = await Promise.all([GB.api('/api/dashboard-state'), fetchGroupsSafe()]);
            const raw = results[0];
            raw.groups = results[1];
            return raw;
        } catch (firstError) {
            if (firstError.status && firstError.status !== 404 && firstError.status !== 405) throw firstError;
            // Compatibility fallback: lets the new page run against an older backend during preview.
            const results = await Promise.all([GB.api('/api/accounts'), GB.api('/api/dashboard-data'), GB.getMeta(), fetchGroupsSafe()]);
            return { accounts: results[0], dashboard: results[1], meta: results[2], groups: results[3] };
        }
    }

    function stateSignature() {
        const a = state.accounts.map(function (x) {
            return [
                x.account_name, x.gold_quantity, x.change, x.last_update, x.notes, x.banned_until, x.window_title, x.updated_at, x.group_name || '',
                tasks().map(function (t) { return taskDone(x, t) ? '1' : '0'; }).join(''),
            ];
        }).sort(function (x, y) { return GB.naturalCompare(x[0], y[0]); });
        const gs = (state.groups || []).map(function (g) { return g.name; }).sort(GB.naturalCompare);
        return JSON.stringify({
            a: a,
            g: gs,
        });
    }

    function notesEditing() {
        return !!(document.activeElement && document.activeElement.classList && document.activeElement.classList.contains('notes-input'));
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

    async function loadState(force) {
        if (state.loading) { state.queued = true; return; }
        state.loading = true;
        setRefreshBusy(true);
        try {
            const raw = await fetchState();
            const normalized = normalizeState(raw);
            state.accounts = normalized.accounts;
            publishAccountServers();
            state.groups = normalized.groups;
            state.meta = normalized.meta;
            state.fetchedAt = Date.now();
            state.lastSync = new Date();
            state.loaded = true;
            updateSyncLabel(true);
            const sig = stateSignature();
            if (sig !== state.sig) {
                if (notesEditing() || notesSaving > 0) {
                    state.pendingRender = true;
                } else {
                    state.sig = sig;
                    state.pendingRender = false;
                    renderAll();
                }
            }
        } catch (err) {
            updateSyncLabel(false);
            console.error('accounts load failed', err);
            if (!state.loaded) {
                renderLoadError(err.message || '无法加载数据');
                GB.toast(err.message || '无法加载角色列表数据', 'error');
            } else if (force) {
                GB.toast(err.message || '刷新数据失败', 'error');
            }
        } finally {
            state.loading = false;
            setRefreshBusy(false);
            if (state.queued) {
                state.queued = false;
                setTimeout(function () { loadState(false); }, 80);
            }
        }
    }

    function renderLoadError(message) {
        const tbody = $('#tableBody');
        if (!tbody) return;
        const colspan = state.view === 'full' ? 4 + tasks().length : 4;
        tbody.innerHTML = '<tr><td colspan="' + colspan + '"><div class="empty-state"><div class="empty-state__icon">' + GB.icon('alert') + '</div><h3>数据加载失败</h3><p>' +
            GB.escapeHtml(message) + '</p><p style="margin-top:8px"><button type="button" class="btn btn-primary" data-action="retry">' + GB.icon('refresh') + '重新加载</button></p></div></td></tr>';
        const count = $('#tableCount');
        if (count) count.textContent = '加载失败';
    }

    function renderAll() {
        renderPageSubtitle();
        renderTaskStrip();
        renderTable();
        updateAutoResetInfo();
    }

    function renderPageSubtitle() {
        const el = $('#pageSubtitle');
        if (!el) return;
        const total = state.accounts.length;
        const active = activeAccounts().length;
        el.textContent = '共 ' + total + ' 个角色，' + active + ' 个活动 · 按手动或服务器/合区文件夹整理，支持搜索、排序、周常一键完成与导出。';
    }

    function renderTaskStrip() {
        const strip = $('#taskStrip');
        if (!strip) return;
        const list = tasks();
        const active = activeAccounts();
        const total = active.length;
        let allDone = true;
        const html = ['<span class="task-strip__label">' + GB.icon('list') + '本周周常</span>'];
        list.forEach(function (task) {
            const done = active.filter(function (a) { return taskDone(a, task); }).length;
            if (done < total) allDone = false;
            const pct = total ? Math.round(done / total * 100) : 0;
            const complete = total > 0 && done === total;
            const missing = active.filter(function (a) { return !taskDone(a, task); }).map(function (a) { return a.account_name; });
            const color = /^#[0-9a-fA-F]{3,8}$/.test(task.color || '') ? task.color : '#4f46e5';
            html.push('<span class="task-chip' + (complete ? ' is-complete' : '') + '" style="--task-color:' + color + '" title="' +
                (missing.length ? '未完成：' + GB.escapeHtml(missing.join('、')) : '全部活动角色已完成') + '">' +
                '<span class="task-chip__dot"></span>' +
                '<span class="task-chip__name">' + GB.escapeHtml(task.label) + '</span>' +
                '<span class="task-chip__count">' + done + '/' + total + '</span>' +
                '<span class="task-chip__bar"><i style="width:' + pct + '%"></i></span>' +
                '</span>');
        });
        strip.innerHTML = html.join('');

        const label = $('#completeAllLabel');
        if (label) label.textContent = state.taskBusy ? '处理中…' : (total > 0 && allDone ? '本周已全部完成' : '一键完成周常');
        const btn = $('#completeAllBtn');
        if (btn) {
            btn.disabled = state.taskBusy;
            btn.title = total === 0 ? '暂无活动角色' : (allDone ? '所有活动角色的周常任务都已完成' : '为 ' + total + ' 个活动角色一键完成全部周常任务');
        }
    }

    function filteredAccounts() {
        const q = state.search.trim().toLowerCase();
        let list = state.accounts.slice();
        if (q) {
            list = list.filter(function (a) {
                const clusterNames = serverInfoFor(a.server).members.join(' ');
                return [a.account_name, a.server, a.window_title, a.notes, clusterNames].some(function (v) {
                    return String(v || '').toLowerCase().includes(q);
                });
            });
        }
        const pinned = new Map(state.pinned.map(function (name, i) { return [name, i]; }));
        list.sort(function (a, b) {
            const ab = a.banned_until ? 1 : 0;
            const bb = b.banned_until ? 1 : 0;
            if (ab !== bb) return ab - bb;
            const ap = pinned.has(a.account_name);
            const bp = pinned.has(b.account_name);
            if (ap !== bp) return ap ? -1 : 1;
            if (ap && bp) return pinned.get(b.account_name) - pinned.get(a.account_name);
            let cmp;
            if (state.sortKey === 'gold_quantity') {
                cmp = (Number(a.gold_quantity) || 0) - (Number(b.gold_quantity) || 0);
                if (cmp === 0) cmp = GB.naturalCompare(a.account_name, b.account_name);
            } else {
                cmp = GB.naturalCompare(a.account_name, b.account_name);
            }
            return state.sortDir === 'asc' ? cmp : -cmp;
        });
        return list;
    }

    function sortHeader(key, label) {
        const active = state.sortKey === key;
        const arrow = active ? (state.sortDir === 'asc' ? '▲' : '▼') : '';
        return '<th class="sortable" data-sort="' + key + '"' + (active ? ' aria-sort="' + (state.sortDir === 'asc' ? 'ascending' : 'descending') + '"' : '') + '>' +
            '<span class="th-inner">' + label + '<span class="sort-indicator">' + arrow + '</span></span></th>';
    }

    function folderKeyFor(account) {
        const groupName = String(account.group_name || '');
        if (groupName) return 'manual:' + groupName;
        return clusterFolderKeyForServer(account.server);
    }

    function buildFolders(visible) {
        const manualNames = new Set();
        (state.groups || []).forEach(function (g) { if (g && g.name) manualNames.add(g.name); });
        state.accounts.forEach(function (a) { if (a.group_name) manualNames.add(a.group_name); });
        const manualMap = new Map();
        manualNames.forEach(function (name) { manualMap.set(name, []); });
        const autoMap = new Map();
        visible.forEach(function (a) {
            // 手动文件夹优先；未手动归类的角色按服务器/合区自动归类。
            if (a.group_name) {
                if (!manualMap.has(a.group_name)) manualMap.set(a.group_name, []);
                manualMap.get(a.group_name).push(a);
            } else {
                // Unassigned roles are grouped by merged-server cluster, not
                // by raw server name. The cluster folder name only lists the
                // current servers that actually have accounts here.
                const key = clusterFolderKeyForServer(a.server);
                if (!autoMap.has(key)) autoMap.set(key, { key: key, accounts: [], info: serverInfoFor(a.server) });
                autoMap.get(key).accounts.push(a);
            }
        });
        const searching = !!state.search.trim();
        const folders = [];
        Array.from(manualMap.keys()).sort(function (a, b) { return GB.naturalCompare(a, b); }).forEach(function (name) {
            const list = manualMap.get(name);
            if (searching && !list.length) return;
            folders.push({ key: 'manual:' + name, type: 'manual', name: name, accounts: list });
        });
        const autoFolders = Array.from(autoMap.values()).map(function (entry) {
            const info = entry.info;
            const presentSet = new Set(entry.accounts.map(function (a) { return a.server; }));
            let present = info.merged ? info.members.filter(function (m) { return presentSet.has(m); }) : [info.server];
            if (!present.length) present = Array.from(presentSet).sort(function (a, b) { return GB.naturalCompare(a, b); });
            let name;
            if (!info.merged || present.length === 1) name = present[0] || info.server;
            else if (present.length === 2) name = present.join(' / ');
            else name = present.slice(0, 2).join(' / ') + ' 等 ' + present.length + ' 个服';
            return {
                key: entry.key, type: 'server', name: name, accounts: entry.accounts,
                merged: info.merged, cluster: info.cluster, server: info.server,
                presentServers: present,
                title: info.merged ? name + '（合区 ' + info.count + ' 区）' : name,
            };
        }).sort(function (a, b) {
            const an = a.merged ? (a.cluster ? a.cluster.members[0] : a.name) : a.name;
            const bn = b.merged ? (b.cluster ? b.cluster.members[0] : b.name) : b.name;
            return GB.naturalCompare(an, bn);
        });
        autoFolders.forEach(function (folder) { folders.push(folder); });
        return folders;
    }

    function allFolderKeys() {
        const keys = new Set();
        (state.groups || []).forEach(function (g) { if (g && g.name) keys.add('manual:' + g.name); });
        state.accounts.forEach(function (a) {
            // 手动文件夹按 group_name 归组；其余角色归入服务器/合区自动文件夹。
            if (a.group_name) keys.add('manual:' + a.group_name);
            else keys.add(folderKeyFor(a));
        });
        return keys;
    }

    function isFolderExpandedStored(key) {
        return state.expandedFolders.has(key);
    }

    function isFolderExpanded(key) {
        if (state.search.trim()) return true;
        return isFolderExpandedStored(key);
    }

    function renderFolderBar(folders) {
        const bar = $('#folderBar');
        if (!bar) return;
        const show = state.loaded && (state.accounts.length > 0 || (state.groups || []).length > 0);
        bar.classList.toggle('hidden', !show);
        if (!show) return;
        const searching = !!state.search.trim();
        const summary = $('#folderSummary');
        if (summary) {
            if (searching) summary.textContent = '搜索中自动展开匹配的文件夹';
            else {
                const manual = folders.filter(function (f) { return f.type === 'manual'; }).length;
                const server = folders.filter(function (f) { return f.type === 'server'; }).length;
                const allKeys = allFolderKeys();
                let expandedCount = 0;
                allKeys.forEach(function (key) { if (isFolderExpandedStored(key)) expandedCount++; });
                const expansion = expandedCount === 0 ? '全部折叠'
                    : (expandedCount >= allKeys.size ? '全部展开' : '已展开 ' + expandedCount + '/' + allKeys.size);
                summary.textContent = '手动 ' + manual + ' 个 · 服务器/合区 ' + server + ' 个 · ' + expansion;
            }
        }
        ['#expandAllBtn', '#collapseAllBtn'].forEach(function (sel) {
            const b = $(sel);
            if (b) b.disabled = searching;
        });
        const expandAll = $('#expandAllBtn');
        if (expandAll) expandAll.title = searching ? '清空搜索后可使用' : '展开所有文件夹';
        const collapseAll = $('#collapseAllBtn');
        if (collapseAll) collapseAll.title = searching ? '清空搜索后可使用' : '折叠所有文件夹';
    }

    function renderFolderRow(folder, expanded, colspan) {
        const count = folder.accounts.length;
        const total = folder.accounts.reduce(function (sum, a) { return sum + (Number(a.gold_quantity) || 0); }, 0);
        const isManual = folder.type === 'manual';
        const isMerged = !isManual && !!folder.merged;
        const stats = count + ' 个角色' + (count ? ' · 金条 ' + GB.formatNumber(total) : '') +
            (isMerged ? ' · 当前 ' + folder.presentServers.length + ' 个服' : '');
        const kind = isManual ? '手动文件夹' : (isMerged ? '合区 · ' + folder.cluster.members.length + ' 区' : '服务器自动');
        const iconName = isManual ? 'folder' : 'server';
        const folderTitle = folder.title || folder.name;
        return '<tr class="folder-row' + (isManual ? ' is-manual' : (isMerged ? ' is-server is-merged' : ' is-server')) + (expanded ? ' is-open' : '') + '" data-folder="' + GB.escapeHtml(folder.key) + '">' +
            '<td colspan="' + colspan + '"><div class="folder-head">' +
            '<button type="button" class="folder-toggle" data-action="toggle-folder" aria-expanded="' + (expanded ? 'true' : 'false') + '" title="' +
            (state.search.trim() ? '搜索中自动展开；清空搜索后可折叠' : (expanded ? '点击折叠文件夹' : '点击展开文件夹')) + '">' +
            '<span class="folder-chevron" aria-hidden="true">' + GB.icon(expanded ? 'chevronDown' : 'chevronRight') + '</span>' +
            '<span class="folder-icon" aria-hidden="true">' + GB.icon(iconName) + '</span>' +
            '<span class="folder-name" title="' + GB.escapeHtml(folderTitle) + '">' + GB.escapeHtml(folder.name) + '</span>' +
            (kind ? '<span class="folder-kind">' + kind + '</span>' : '') +
            '<span class="folder-stats">' + stats + '</span>' +
            '</button>' +
            (isMerged ? '<button type="button" class="folder-merge-link" data-server-info="' + GB.escapeHtml(folder.presentServers[0] || folder.server) + '" title="查看该合区的全部服务器">合区详情</button>' : '') +
            (isManual ? '<a class="folder-manage" href="/groups" title="在分组管理中重命名、删除或调整成员">管理</a>' : '') +
            '</div></td></tr>';
    }

    function renderFolderEmptyRow(folder, colspan) {
        const isManual = folder.type === 'manual';
        return '<tr class="folder-empty-row"><td colspan="' + colspan + '"><span class="folder-empty">' + GB.icon('folder') +
            (isManual ? '这个文件夹还是空的；点任意角色行右侧的文件夹图标把角色加进来。' : '这组暂时没有角色。') + '</span></td></tr>';
    }

    function renderAccountRow(account, full) {
        const isBanned = !!account.banned_until;
        const isPinned = state.pinned.includes(account.account_name);
        const hasFolder = !!String(account.group_name || '');
        const qty = Number(account.gold_quantity) || 0;
        const delta = Number(account.change) || 0;
        const deltaClass = delta > 0 ? 'is-up' : delta < 0 ? 'is-down' : '';
        const badges = [];
        if (isBanned) badges.push('<span class="badge badge--red">' + GB.icon('lock') + '封禁中</span>');
        if (isPinned) badges.push('<span class="badge badge--gray">' + GB.icon('pin') + '已置顶</span>');
        const taskCells = full ? tasks().map(function (task) {
            const color = /^#[0-9a-fA-F]{3,8}$/.test(task.color || '') ? task.color : '#4f46e5';
            const done = taskDone(account, task);
            return '<td class="task-cell"><input type="checkbox" class="task-check" style="--task-color:' + color + '" data-task-toggle="1" data-task-key="' +
                GB.escapeHtml(task.key) + '" data-field="' + GB.escapeHtml(task.field) + '" ' + (done ? 'checked' : '') +
                (isBanned ? ' disabled' : '') + ' aria-label="' + GB.escapeHtml(account.account_name + ' 的' + task.label) + '"></td>';
        }).join('') : '';
        const quick = !isBanned
            ? (allTasksCompleteFor(account)
                ? '<span class="quick-done is-complete" title="本周周常已全部完成">' + GB.icon('checkCircle') + '<span>已完成</span></span>'
                : '<button type="button" class="btn btn-sm quick-done" data-action="complete-one" title="一键完成该角色的全部周常任务">' + GB.icon('zap') + '<span>完成周常</span></button>')
            : '';
        const folderBtn = '<button type="button" class="icon-btn' + (hasFolder ? ' is-folder' : '') + '" data-action="folder" title="' + (hasFolder ? '已手动归入文件夹「' + GB.escapeHtml(account.group_name) + '」· 点击移动' : '加入或新建文件夹') + '" aria-label="' + GB.escapeHtml(account.account_name) + ' 的文件夹">' + GB.icon('folder') + '</button>';
        return '<tr class="account-row' + (isBanned ? ' is-banned' : '') + '" data-account="' + GB.escapeHtml(account.account_name) + '">' +
            '<td><div class="cell-account"><div class="grow"><div class="cell-account__name"><span class="name-text" title="' + GB.escapeHtml(account.account_name) + '">' + GB.escapeHtml(account.account_name) + '</span></div>' +
                '<div class="cell-account__meta">' + serverLabelHtml(account.server) + '</div>' +
                (badges.length ? '<div class="cell-account__badges">' + badges.join('') + '</div>' : '') +
                '</div></div></td>' +
            taskCells +
            '<td><div class="gold-value" title="' + GB.escapeHtml(GB.formatExact(qty)) + ' 金条">' + GB.formatNumber(qty) + '</div>' +
                '<div class="gold-sub"><span class="delta ' + deltaClass + '" title="自上次重置变化以来 ' + GB.escapeHtml((delta > 0 ? '+' : '') + GB.formatExact(delta)) + ' 金条">' +
                (delta > 0 ? '+' : '') + GB.formatNumber(delta) + '</span><span>·</span><span title="' + GB.escapeHtml(GB.fullDate(account.last_update)) + '">' +
                (account.last_update ? GB.escapeHtml(GB.timeAgo(account.last_update)) : '等待识别') + '</span></div></td>' +
            '<td><input class="notes-input" type="text" maxlength="200" data-field="notes" value="' + GB.escapeHtml(account.notes || '') +
                '" placeholder="添加账号…" aria-label="' + GB.escapeHtml(account.account_name) + ' 的账号" autocomplete="off"></td>' +
            '<td><div class="row-actions">' + quick + folderBtn +
                '<button type="button" class="icon-btn' + (isPinned ? ' is-pinned' : '') + '" data-action="pin" title="' + (isPinned ? '取消置顶' : '置顶角色') + '">' + GB.icon('pin') + '</button>' +
                '<button type="button" class="icon-btn' + (isBanned ? ' is-banned' : '') + '" data-action="ban" title="' + (isBanned ? '解除封禁' : '封禁 3 天') + '">' + GB.icon(isBanned ? 'unlock' : 'lock') + '</button>' +
                '<button type="button" class="icon-btn danger" data-action="delete" title="删除角色及其全部历史记录">' + GB.icon('trash') + '</button>' +
                '</div></td></tr>';
    }

    function renderTable() {
        const table = $('#accountTable');
        const head = $('#tableHead');
        const body = $('#tableBody');
        if (!table || !head || !body) return;
        const list = tasks();
        const full = state.view === 'full';
        const visible = filteredAccounts();
        const colspan = (full ? 4 + list.length : 4);
        const folders = buildFolders(visible);

        if (full) {
            head.innerHTML = '<tr>' + sortHeader('account_name', '角色名称') +
                list.map(function (task) {
                    const color = /^#[0-9a-fA-F]{3,8}$/.test(task.color || '') ? task.color : '#4f46e5';
                    return '<th class="task-th" style="--task-color:' + color + '" title="' + GB.escapeHtml(task.label) + '"><span class="task-th__label"><i></i>' + GB.escapeHtml(task.label) + '</span></th>';
                }).join('') +
                sortHeader('gold_quantity', '金条数') + '<th>账号</th><th style="text-align:right">操作</th></tr>';
        } else {
            head.innerHTML = '<tr>' + sortHeader('account_name', '角色名称') + sortHeader('gold_quantity', '金条数') + '<th>账号</th><th style="text-align:right">操作</th></tr>';
        }

        if (!state.loaded) return;
        renderFolderBar(folders);

        if (!state.accounts.length) {
            body.innerHTML = '<tr><td colspan="' + colspan + '"><div class="empty-state"><div class="empty-state__icon">' + GB.icon('sparkles') + '</div><h3>还没有角色数据</h3><p>聚焦《明日之后》窗口，按 F9 识别一次金条即可开始记录。</p></div></td></tr>';
            const count = $('#tableCount');
            if (count) count.textContent = '共 0 个角色';
            return;
        }
        if (!visible.length) {
            body.innerHTML = '<tr><td colspan="' + colspan + '"><div class="empty-state search-empty"><div class="empty-state__icon">' + GB.icon('search') + '</div><h3>没有匹配的角色</h3><p>换个关键词，或清空搜索框重新查看全部角色。</p><p style="margin-top:8px"><button type="button" class="btn btn-outline" data-action="clear-search">清空搜索</button></p></div></td></tr>';
            const count = $('#tableCount');
            if (count) count.textContent = '共 ' + state.accounts.length + ' 个角色 · 匹配 0 个';
            return;
        }

        let rowsHtml = '';
        folders.forEach(function (folder) {
            const expanded = isFolderExpanded(folder.key);
            rowsHtml += renderFolderRow(folder, expanded, colspan);
            if (!expanded) return;
            if (folder.accounts.length) {
                folder.accounts.forEach(function (account) {
                    rowsHtml += renderAccountRow(account, full);
                });
            } else {
                rowsHtml += renderFolderEmptyRow(folder, colspan);
            }
        });
        body.innerHTML = rowsHtml || '<tr><td colspan="' + colspan + '"><div class="empty-state search-empty"><div class="empty-state__icon">' + GB.icon('folder') + '</div><h3>还没有可显示的角色</h3><p>调整搜索条件，或按 F9 识别金条后再试。</p></div></td></tr>';

        const count = $('#tableCount');
        if (count) {
            const banned = state.accounts.filter(function (a) { return !!a.banned_until; }).length;
            count.textContent = '共 ' + state.accounts.length + ' 个角色' + (banned ? '（封禁 ' + banned + ' 个）' : '') + ' · 当前列表 ' + visible.length + ' 个';
        }
    }

    function updateAutoResetInfo() {
        const label = $('#autoResetInfo');
        if (!label) return;
        const now = new Date();
        const beijing = new Date(now.toLocaleString('en-US', { timeZone: 'Asia/Shanghai' }));
        const next = new Date(beijing.getTime());
        const daysUntil = (7 - beijing.getDay()) % 7;
        next.setDate(beijing.getDate() + daysUntil);
        next.setHours(3, 0, 0, 0);
        if (next.getTime() <= beijing.getTime()) next.setDate(next.getDate() + 7);
        const diff = Math.max(0, next.getTime() - beijing.getTime());
        const days = Math.floor(diff / 86400000);
        const hours = Math.floor((diff % 86400000) / 3600000);
        label.textContent = '每周日 03:00 自动复位 · 还有 ' + days + ' 天 ' + hours + ' 小时';
    }

    function openModal(id) {
        const el = document.getElementById(id);
        if (el) el.classList.add('is-open');
    }
    function closeModal(id) {
        const el = document.getElementById(id);
        if (el) el.classList.remove('is-open');
    }
    function closeAllModals() {
        $$('.modal-backdrop.is-open').forEach(function (el) { el.classList.remove('is-open'); });
    }

    function setExportProgress(percent, message) {
        const p = Math.max(0, Math.min(100, Number(percent) || 0));
        const bar = $('#exportBar');
        if (bar) bar.style.width = p + '%';
        const pct = $('#exportPercent');
        if (pct) pct.textContent = p + '%';
        const msg = $('#exportMsg');
        if (msg && message) msg.textContent = message;
    }

    function waitForRealtime(timeoutMs) {
        if (GB.realtime.connected()) return Promise.resolve(true);
        return new Promise(function (resolve) {
            let settled = false;
            let off = null;
            function done(value) {
                if (settled) return;
                settled = true;
                if (off) { try { off(); } catch (_) { /* ignore */ } }
                resolve(value);
            }
            off = GB.realtime.on('connect', function () { done(true); });
            setTimeout(function () { done(GB.realtime.connected()); }, timeoutMs || 1800);
        });
    }

    async function exportData() {
        if (state.exporting) return;
        state.exporting = true;
        const btn = $('#exportBtn');
        if (btn) btn.disabled = true;
        setExportProgress(0, '正在准备 CSV 文件…');
        openModal('exportModal');
        try {
            // Progress arrives over SSE; wait briefly for the stream so the modal
            // cannot get stranded if the user clicks export immediately on load.
            await waitForRealtime(1800);
            await GB.api('/api/export', { method: 'POST' });
        } catch (err) {
            state.exporting = false;
            if (btn) btn.disabled = false;
            closeModal('exportModal');
            GB.toast(err.message || '导出失败', 'error');
        }
    }

    function finishExport(payload) {
        if (!state.exporting) return;
        state.exporting = false;
        const btn = $('#exportBtn');
        if (btn) btn.disabled = false;
        closeModal('exportModal');
        if (payload && payload.success) {
            GB.toast('文件已保存到 ' + payload.path, 'success', { title: '导出成功', duration: 6500 });
        } else {
            GB.toast((payload && payload.error) || '导出失败，请查看日志', 'error');
        }
    }

    async function completeAll() {
        if (state.taskBusy) return;
        const pending = pendingTaskAccounts();
        if (!activeAccounts().length) { GB.toast('暂无活动角色', 'info'); return; }
        if (!pending.length) { GB.toast('本周所有周常任务都已完成', 'success'); return; }
        state.taskBusy = true;
        renderTaskStrip();
        try {
            const res = await GB.api('/api/tasks/complete', { method: 'POST', body: {} });
            await loadState(true);
            const completed = res && Number.isFinite(Number(res.updated)) ? Number(res.updated) : pending.length;
            GB.toast('已为 ' + completed + ' 个角色完成全部周常任务', 'success');
        } catch (err) {
            GB.toast(err.message || '一键完成失败', 'error');
        } finally {
            state.taskBusy = false;
            renderTaskStrip();
        }
    }

    async function completeOne(accountName) {
        if (state.taskBusy) return;
        const account = state.accounts.find(function (a) { return a.account_name === accountName; });
        if (!account) return;
        if (allTasksCompleteFor(account)) { GB.toast('该角色本周周常已全部完成', 'info'); return; }
        state.taskBusy = true;
        renderTaskStrip();
        try {
            await GB.api('/api/tasks/complete', { method: 'POST', body: { account_names: [accountName] } });
            await loadState(true);
            GB.toast('已完成周常：' + accountName, 'success');
        } catch (err) {
            GB.toast(err.message || '完成周常失败', 'error');
        } finally {
            state.taskBusy = false;
            renderTaskStrip();
        }
    }

    async function toggleTask(checkbox) {
        const row = checkbox.closest('tr');
        if (!row) return;
        const accountName = row.dataset.account;
        const field = checkbox.dataset.field;
        const taskKey = checkbox.dataset.taskKey;
        const checked = checkbox.checked;
        checkbox.disabled = true;
        try {
            const body = { account_name: accountName };
            body[field] = checked;
            await GB.api('/api/accounts', { method: 'POST', body: body });
            const account = state.accounts.find(function (a) { return a.account_name === accountName; });
            if (account) {
                account[field] = checked;
                if (!account.tasks) account.tasks = {};
                account.tasks[taskKey] = checked;
            }
            renderTaskStrip();
            renderTable();
        } catch (err) {
            checkbox.checked = !checked;
            checkbox.disabled = false;
            GB.toast(err.message || '保存任务状态失败', 'error');
        }
    }

    async function saveNotes(accountName, input, immediate) {
        if (!input) return;
        const value = input.value;
        const account = state.accounts.find(function (a) { return a.account_name === accountName; });
        if (!account) return;
        if (immediate && notesTimers.has(accountName)) {
            clearTimeout(notesTimers.get(accountName));
            notesTimers.delete(accountName);
        }
        if (account.notes === value && !input.classList.contains('is-saving')) {
            // The value may have been loaded from server; nothing to persist.
            if (account.notes === value && input.dataset.saved === '1') return;
        }
        input.classList.remove('is-error');
        input.classList.add('is-saving');
        notesSaving++;
        try {
            await GB.api('/api/accounts', { method: 'POST', body: { account_name: accountName, notes: value } });
            account.notes = value;
            input.dataset.saved = '1';
            input.classList.remove('is-saving');
        } catch (err) {
            input.classList.remove('is-saving');
            input.classList.add('is-error');
            GB.toast(err.message || '账号保存失败', 'error');
        } finally {
            notesSaving--;
            if (notesSaving === 0) {
                if (immediate && state.pendingRender) {
                    state.pendingRender = false;
                    loadState(true);
                } else if (immediate && state.loaded) {
                    state.lastSync = new Date();
                    updateSyncLabel(true);
                }
            }
        }
    }

    async function togglePin(accountName) {
        const idx = state.pinned.indexOf(accountName);
        if (idx >= 0) state.pinned.splice(idx, 1);
        else state.pinned.push(accountName);
        writePinned();
        renderTable();
        GB.toast(idx >= 0 ? '已取消置顶：' + accountName : '已置顶：' + accountName, 'info', { duration: 1800 });
    }

    async function toggleBan(accountName, currentlyBanned) {
        if (currentlyBanned) {
            const ok = await GB.confirm({ title: '解封角色', message: '确定解除「' + accountName + '」的封禁吗？', confirmText: '解除封禁' });
            if (!ok) return;
            try {
                await GB.api('/api/unban-account', { method: 'POST', body: { account_name: accountName } });
                GB.toast('已解封：' + accountName, 'success');
                await loadState(true);
            } catch (err) { GB.toast(err.message || '解封失败', 'error'); }
        } else {
            const ok = await GB.confirm({ title: '封禁角色 3 天', message: '「' + accountName + '」将封禁 3 天（至 3 天后的 03:00 自动解封），期间不计入本周周常进度，也无法勾选任务或一键完成周常；解封后恢复正常。', confirmText: '封禁 3 天', danger: true });
            if (!ok) return;
            try {
                await GB.api('/api/ban-account', { method: 'POST', body: { account_name: accountName, ban_days: 3 } });
                GB.toast('已封禁 3 天：' + accountName, 'success');
                await loadState(true);
            } catch (err) { GB.toast(err.message || '封禁失败', 'error'); }
        }
    }

    async function deleteAccount(accountName) {
        const ok = await GB.confirm({
            title: '删除角色及全部历史',
            message: '确定删除「' + accountName + '」吗？该角色的全部金条记录和历史数据都会永久删除，此操作不可撤销。',
            confirmText: '永久删除', danger: true,
        });
        if (!ok) return;
        try {
            const res = await GB.api('/api/accounts/' + encodeURIComponent(accountName), { method: 'DELETE' });
            GB.toast(res.message || ('已删除 ' + accountName), 'success');
            await loadState(true);
        } catch (err) { GB.toast(err.message || '删除失败', 'error'); }
    }

    async function resetChange() {
        const ok = await GB.confirm({
            title: '重置变化统计',
            message: '只会把各角色的「变化」累计归零，从现在重新累计；历史记录和当前金条数不会被删除。',
            confirmText: '重置变化',
        });
        if (!ok) return;
        try {
            const res = await GB.api('/api/reset-change', { method: 'POST', body: {} });
            GB.toast(res.message || '变化已重置', 'success');
            await loadState(true);
        } catch (err) { GB.toast(err.message || '重置失败', 'error'); }
    }

    async function showAutoResetLog() {
        const body = $('#autoResetBody');
        if (!body) return;
        body.innerHTML = '<div class="soft-note">正在读取日志…</div>';
        openModal('autoResetModal');
        try {
            const logs = await GB.api('/api/auto-reset-log');
            if (!Array.isArray(logs) || !logs.length) {
                body.innerHTML = '<div class="empty-state" style="padding:26px 12px"><div class="empty-state__icon">' + GB.icon('clock') + '</div><h3>暂无自动复位记录</h3><p>第一次周日 03:00 复位后，日志会出现在这里。</p></div>';
                return;
            }
            body.innerHTML = '<div class="auto-reset-log-list">' + logs.map(function (log) {
                return '<div class="auto-reset-log-row"><span class="auto-reset-log-row__date">' + GB.escapeHtml(log.reset_date) + ' ' + GB.escapeHtml(log.reset_time || '') + '</span>' +
                    '<span class="auto-reset-log-row__meta">执行于 ' + GB.escapeHtml(log.created_at) + '</span>' +
                    '<span class="auto-reset-log-row__count">复位 ' + GB.escapeHtml(String(log.accounts_count || 0)) + ' 个角色</span></div>';
            }).join('') + '</div>';
        } catch (err) {
            body.innerHTML = '<div class="empty-state" style="padding:26px 12px"><div class="empty-state__icon">' + GB.icon('alert') + '</div><h3>日志读取失败</h3><p>' + GB.escapeHtml(err.message || '请稍后重试') + '</p></div>';
        }
    }

    /* ---------- Folders: server auto-groups + manual groups ---------- */

    function setFolderError(message) {
        const el = $('#folderError');
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
    }

    function setFolderBusy(busy) {
        state.folderBusy = !!busy;
        $$('#folderChoices .folder-choice').forEach(function (btn) { btn.disabled = !!busy; });
        const input = $('#newFolderName');
        if (input) input.disabled = !!busy;
        const createBtn = $('#newFolderCreateBtn');
        if (createBtn) createBtn.disabled = !!busy;
        updateFolderSaveButton();
    }

    function updateFolderSaveButton() {
        const btn = $('#folderSaveBtn');
        if (!btn) return;
        if (!state.folderTarget) {
            btn.classList.add('hidden');
            btn.disabled = true;
            return;
        }
        btn.classList.remove('hidden');
        const acc = state.accounts.find(function (a) { return a.account_name === state.folderTarget; });
        const current = acc ? (acc.group_name || '') : '';
        const same = state.folderSelection === current;
        btn.disabled = state.folderBusy || same;
        if (same) btn.textContent = state.folderSelection ? '已在该文件夹' : '当前按服务器归类';
        else btn.textContent = state.folderSelection ? '移入所选文件夹' : '按服务器自动归类';
    }

    function renderFolderChoices() {
        const box = $('#folderChoices');
        if (!box) return;
        if (!state.folderTarget) { box.innerHTML = ''; return; }
        const counts = new Map();
        state.accounts.forEach(function (a) {
            if (a.group_name) counts.set(a.group_name, (counts.get(a.group_name) || 0) + 1);
        });
        const names = new Set();
        (state.groups || []).forEach(function (g) { if (g && g.name) names.add(g.name); });
        state.accounts.forEach(function (a) { if (a.group_name) names.add(a.group_name); });
        const sorted = Array.from(names).sort(function (a, b) { return GB.naturalCompare(a, b); });
        let html = '<button type="button" class="folder-choice' + (state.folderSelection === '' ? ' is-selected' : '') +
            '" role="radio" aria-checked="' + (state.folderSelection === '' ? 'true' : 'false') + '" data-folder-choice="">' +
            '<span class="folder-choice__icon">' + GB.icon('server') + '</span>' +
            '<span class="folder-choice__main"><strong>按服务器自动归类</strong><small>不加入手动文件夹，归到对应服务器的自动文件夹</small></span>' +
            '<span class="folder-choice__radio" aria-hidden="true"></span></button>';
        sorted.forEach(function (name) {
            const selected = state.folderSelection === name;
            html += '<button type="button" class="folder-choice' + (selected ? ' is-selected' : '') +
                '" role="radio" aria-checked="' + (selected ? 'true' : 'false') + '" data-folder-choice="' + GB.escapeHtml(name) + '">' +
                '<span class="folder-choice__icon">' + GB.icon('folder') + '</span>' +
                '<span class="folder-choice__main"><strong>' + GB.escapeHtml(name) + '</strong><small>' + (counts.get(name) || 0) + ' 个角色</small></span>' +
                '<span class="folder-choice__radio" aria-hidden="true"></span></button>';
        });
        box.innerHTML = html;
        updateFolderSaveButton();
    }

    function selectFolderChoice(value) {
        state.folderSelection = value || '';
        $$('#folderChoices [data-folder-choice]').forEach(function (btn) {
            const on = (btn.dataset.folderChoice || '') === state.folderSelection;
            btn.classList.toggle('is-selected', on);
            btn.setAttribute('aria-checked', on ? 'true' : 'false');
        });
        setFolderError('');
        updateFolderSaveButton();
    }

    function openFolderModal(accountName) {
        const acc = accountName ? state.accounts.find(function (a) { return a.account_name === accountName; }) : null;
        state.folderTarget = acc ? acc.account_name : null;
        state.folderSelection = acc ? (acc.group_name || '') : '';
        state.folderBusy = false;
        setFolderError('');
        const title = $('#folderModalTitle');
        const desc = $('#folderModalDesc');
        const who = $('#folderWho');
        const choicesField = $('#folderChoicesField');
        const input = $('#newFolderName');
        const createBtn = $('#newFolderCreateBtn');
        if (title) title.textContent = acc ? '把角色放进文件夹' : '新建文件夹';
        if (desc) desc.textContent = acc
            ? '选择已有文件夹，或在下面新建一个；移出后会按服务器/合区自动归类。'
            : '新建一个手动文件夹；建好后点角色行右侧的文件夹图标即可把角色加进去。';
        if (who) {
            who.classList.toggle('hidden', !acc);
            who.innerHTML = acc ? '<span class="folder-who__label">当前角色</span><strong>' + GB.escapeHtml(acc.account_name) + '</strong>' +
                '<span class="folder-who__server">' + GB.icon('server') + GB.escapeHtml(acc.server) + '</span>' : '';
        }
        if (choicesField) choicesField.classList.toggle('hidden', !acc);
        if (input) input.value = '';
        if (createBtn) createBtn.textContent = acc ? '新建并加入' : '新建文件夹';
        renderFolderChoices();
        setFolderBusy(false);
        openModal('folderModal');
        setTimeout(function () {
            const focusEl = (acc && $('#folderChoices .folder-choice.is-selected')) || $('#newFolderName');
            if (focusEl) focusEl.focus();
        }, 40);
    }

    async function saveFolderSelection() {
        if (state.folderBusy || !state.folderTarget) return;
        const accountName = state.folderTarget;
        const acc = state.accounts.find(function (a) { return a.account_name === accountName; });
        if (!acc) return;
        const current = acc.group_name || '';
        const target = state.folderSelection || '';
        if (target === current) return;
        setFolderError('');
        setFolderBusy(true);
        try {
            await GB.api('/api/accounts', { method: 'POST', body: { account_name: accountName, group_name: target } });
            acc.group_name = target;
            if (target) state.expandedFolders.add('manual:' + target);
            else state.expandedFolders.add(clusterFolderKeyForServer(acc.server));
            writeExpandedFolders();
            closeModal('folderModal');
            GB.toast(target ? '已加入文件夹「' + target + '」：' + accountName : '已移出文件夹，按服务器/合区归类：' + accountName, 'success');
            await loadState(true);
        } catch (err) {
            setFolderError(err.message || '保存文件夹失败');
            GB.toast(err.message || '保存文件夹失败', 'error');
        } finally {
            setFolderBusy(false);
        }
    }

    async function createNewFolderAndJoin() {
        if (state.folderBusy) return;
        const targetAccountName = state.folderTarget;
        const acc = targetAccountName ? state.accounts.find(function (a) { return a.account_name === targetAccountName; }) : null;
        const input = $('#newFolderName');
        const name = input ? input.value.trim() : '';
        if (!name) {
            setFolderError('请输入文件夹名称');
            if (input) input.focus();
            return;
        }
        if (name.length > 40) {
            setFolderError('文件夹名称不能超过 40 个字符');
            if (input) input.focus();
            return;
        }
        const existing = (state.groups || []).some(function (g) { return g.name === name; }) ||
            state.accounts.some(function (a) { return a.group_name === name; });
        if (!acc && existing) {
            setFolderError('已存在同名文件夹；可直接在角色行点文件夹图标加入，或换个名称');
            if (input) input.focus();
            return;
        }
        setFolderError('');
        setFolderBusy(true);
        let created = false;
        try {
            if (!existing) {
                try {
                    await GB.api('/api/groups', { method: 'POST', body: { name: name, notes: '' } });
                    created = true;
                } catch (err) {
                    if (!err || err.status !== 409) throw err;
                }
            }
            if (acc) {
                if ((acc.group_name || '') !== name) {
                    await GB.api('/api/accounts', { method: 'POST', body: { account_name: acc.account_name, group_name: name } });
                    acc.group_name = name;
                }
                state.expandedFolders.add('manual:' + name);
                writeExpandedFolders();
                closeModal('folderModal');
                GB.toast(created ? '已新建文件夹「' + name + '」并加入：' + acc.account_name : '已加入文件夹「' + name + '」：' + acc.account_name, 'success');
            } else {
                if (!created) {
                    setFolderError('已存在同名文件夹；可直接在角色行点文件夹图标加入，或换个名称');
                    return;
                }
                state.expandedFolders.add('manual:' + name);
                writeExpandedFolders();
                closeModal('folderModal');
                GB.toast('已新建文件夹「' + name + '」；点角色行的文件夹图标即可加入', 'success');
            }
            await loadState(true);
        } catch (err) {
            setFolderError(err.message || '新建文件夹失败');
            GB.toast(err.message || '新建文件夹失败', 'error');
            try { await loadState(true); } catch (_) { /* loadState handles its own errors */ }
        } finally {
            setFolderBusy(false);
        }
    }

    function expandAllFolders() {
        if (state.search.trim()) return;
        allFolderKeys().forEach(function (key) { state.expandedFolders.add(key); });
        writeExpandedFolders();
        renderTable();
    }

    function collapseAllFolders() {
        if (state.search.trim()) return;
        state.expandedFolders.clear();
        writeExpandedFolders();
        renderTable();
    }

    function bindEvents() {
        window.addEventListener('resize', GB.debounce(function () { /* CSS handles layout */ }, 150));
        $('#refreshBtn').addEventListener('click', function () { loadState(true); });
        $('#exportBtn').addEventListener('click', exportData);
        $('#completeAllBtn').addEventListener('click', completeAll);
        $('#resetChangeBtn').addEventListener('click', resetChange);
        $('#autoResetLogBtn').addEventListener('click', showAutoResetLog);
        $('#newFolderBtn').addEventListener('click', function () { openFolderModal(null); });
        $('#expandAllBtn').addEventListener('click', expandAllFolders);
        $('#collapseAllBtn').addEventListener('click', collapseAllFolders);

        $('#searchInput').addEventListener('input', GB.debounce(function (e) {
            state.search = e.target.value || '';
            renderTable();
        }, 140));

        $('#viewToggle').addEventListener('click', function (e) {
            const btn = e.target.closest('[data-view]');
            if (!btn) return;
            state.view = btn.dataset.view === 'full' ? 'full' : 'compact';
            try { localStorage.setItem(VIEW_KEY, state.view); } catch (_) { /* ignore */ }
            $$('#viewToggle [data-view]').forEach(function (el) { el.classList.toggle('is-active', el.dataset.view === state.view); });
            renderTable();
        });

        $('#tableHead').addEventListener('click', function (e) {
            const th = e.target.closest('[data-sort]');
            if (!th) return;
            const key = th.dataset.sort;
            if (state.sortKey === key) state.sortDir = state.sortDir === 'asc' ? 'desc' : 'asc';
            else { state.sortKey = key; state.sortDir = key === 'gold_quantity' ? 'desc' : 'asc'; }
            renderTable();
        });

        $('#tableBody').addEventListener('click', function (e) {
            const actionEl = e.target.closest('[data-action]');
            if (!actionEl) return;
            const action = actionEl.dataset.action;
            if (action === 'retry') { loadState(true); return; }
            if (action === 'clear-search') {
                const input = $('#searchInput');
                if (input) { input.value = ''; input.focus(); }
                state.search = '';
                renderTable();
                return;
            }
            if (action === 'toggle-folder') {
                if (state.search.trim()) return;
                const folderRow = actionEl.closest('tr[data-folder]');
                if (!folderRow) return;
                const key = folderRow.dataset.folder;
                if (state.expandedFolders.has(key)) state.expandedFolders.delete(key);
                else state.expandedFolders.add(key);
                writeExpandedFolders();
                renderTable();
                return;
            }
            const row = actionEl.closest('tr[data-account]');
            if (!row) return;
            const name = row.dataset.account;
            if (action === 'pin') togglePin(name);
            else if (action === 'complete-one') completeOne(name);
            else if (action === 'folder') openFolderModal(name);
            else if (action === 'ban') {
                const account = state.accounts.find(function (a) { return a.account_name === name; });
                toggleBan(name, !!(account && account.banned_until));
            } else if (action === 'delete') deleteAccount(name);
        });

        $('#folderChoices').addEventListener('click', function (e) {
            const choice = e.target.closest('[data-folder-choice]');
            if (!choice || state.folderBusy) return;
            selectFolderChoice(choice.dataset.folderChoice || '');
        });
        $('#folderSaveBtn').addEventListener('click', saveFolderSelection);
        $('#newFolderCreateBtn').addEventListener('click', createNewFolderAndJoin);
        $('#newFolderName').addEventListener('input', function () { setFolderError(''); });
        $('#newFolderName').addEventListener('keydown', function (e) {
            if (e.key === 'Enter') {
                e.preventDefault();
                createNewFolderAndJoin();
            }
        });

        $('#tableBody').addEventListener('change', function (e) {
            const checkbox = e.target.closest('[data-task-toggle]');
            if (checkbox) { toggleTask(checkbox); return; }
        });

        $('#tableBody').addEventListener('input', function (e) {
            const input = e.target.closest('.notes-input');
            if (!input) return;
            const row = input.closest('tr[data-account]');
            if (!row) return;
            const account = state.accounts.find(function (a) { return a.account_name === row.dataset.account; });
            if (account) account.notes = input.value;
            input.dataset.saved = '0';
            const name = row.dataset.account;
            if (notesTimers.has(name)) clearTimeout(notesTimers.get(name));
            notesTimers.set(name, setTimeout(function () {
                notesTimers.delete(name);
                saveNotes(name, input, false);
            }, 800));
        });

        $('#tableBody').addEventListener('focusout', function (e) {
            const input = e.target.closest('.notes-input');
            if (!input) return;
            const row = input.closest('tr[data-account]');
            if (!row) return;
            const name = row.dataset.account;
            if (notesTimers.has(name)) {
                clearTimeout(notesTimers.get(name));
                notesTimers.delete(name);
                saveNotes(name, input, true);
            } else if (input.classList.contains('is-saving')) {
                // Save in progress; mark for post-save reconciliation.
                saveNotes(name, input, true);
            }
        });

        $('#tableBody').addEventListener('keydown', function (e) {
            if (e.key === 'Enter' && e.target.classList.contains('notes-input')) {
                e.preventDefault();
                e.target.blur();
            }
        });

        // modal close buttons and backdrop clicks
        document.addEventListener('click', function (e) {
            const close = e.target.closest('[data-close-modal]');
            if (close) { closeModal(close.dataset.closeModal); return; }
            if (e.target.classList && e.target.classList.contains('modal-backdrop') && e.target.id !== 'exportModal') {
                e.target.classList.remove('is-open');
            }
        });
        document.addEventListener('keydown', function (e) {
            if (e.key === 'Escape') closeAllModals();
        });

        GB.realtime.on('export_progress', function (p) {
            if (state.exporting) setExportProgress(p.percent, p.message);
        });
        GB.realtime.on('export_finished', finishExport);
        var schedule = GB.debounce(function () { loadState(false); }, 160);
        GB.realtime.on('data_updated', schedule);
        GB.realtime.on('update_single_account', schedule);
        GB.realtime.on('connect', function () { if (state.loaded) schedule(); });

        document.addEventListener('visibilitychange', function () {
            if (document.visibilityState === 'visible') loadState(false);
        });
    }

    function startTimers() {
        if (refreshTimer) clearInterval(refreshTimer);
        refreshTimer = setInterval(function () {
            if (document.visibilityState === 'visible') loadState(false);
            else updateAutoResetInfo();
        }, 15000);
        if (autoResetTimer) clearInterval(autoResetTimer);
        autoResetTimer = setInterval(updateAutoResetInfo, 60000);
    }

    function init() {
        hydrateIcons();
        // 主面板角色卡片可带 ?q=角色名 直接定位；只预填搜索框，不改变已有筛选习惯。
        try {
            const q = new URLSearchParams(window.location.search).get('q');
            if (q) {
                state.search = q;
                const input = $('#searchInput');
                if (input) input.value = q;
            }
        } catch (_) { /* ignore invalid URLs */ }
        $$('#viewToggle [data-view]').forEach(function (el) { el.classList.toggle('is-active', el.dataset.view === state.view); });
        bindEvents();
        startTimers();
        updateAutoResetInfo();
        loadState(true);
    }

    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
    else init();
})();
