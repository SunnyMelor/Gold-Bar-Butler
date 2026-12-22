/* 金条管家 · 分组管理页
   - 数据：GET /api/accounts、GET /api/groups、GB.getMeta()（动态 tasks）
   - 账号任务读取：优先 account.tasks[task.key]，回退旧字段 account[task.field]（再回退 tasks[task.field]）
   - 单账号移动：POST /api/accounts {account_name, group_name}
   - 单任务勾选：POST /api/accounts {account_name, [task.field]: checked}（绝不附带其他字段）
   - 批量移动：POST /api/accounts/bulk-update {account_names, updates:{group_name}}
   - 分组：POST /api/groups、PUT /api/groups/{id}、DELETE /api/groups/{id}
   - 所有本地乐观更新失败都会回滚并 toast；所有用户数据经 GB.escapeHtml 转义
*/
(function () {
    'use strict';

    const FALLBACK_TASKS = [
        { key: 'fishing', field: 'weekly_fishing_done', label: '钓鱼', icon: 'fish', color: '#3d9fd1' },
        { key: 'boss', field: 'weekly_boss_done', label: '周本', icon: 'swords', color: '#7f5af0' },
        { key: 'alliance', field: 'weekly_alliance_done', label: '联盟行动', icon: 'users', color: '#e45858' },
        { key: 'points', field: 'weekly_points_done', label: '周积分', icon: 'star', color: '#2cb67d' },
    ];

    const state = {
        loaded: false,
        loadingData: false,
        loadError: null,
        accounts: [],
        groups: [],
        tasks: FALLBACK_TASKS.map(function (t) { return Object.assign({}, t); }),
        selected: new Set(),   // 已选角色名（跨搜索保留）
        expanded: new Set(),   // 已展开详情的角色名（跨重绘保留）
        pendingTasks: new Set(),
        movingNames: new Set(),
        query: '',
        bulkBusy: false,
        groupBusy: false,
        groupSaving: false,
        editingGroupId: null,
        lastLoadedAt: null,
        writesInFlight: 0,
        writeEpoch: 0,
        reloadQueued: false,
    };

    const els = {};
    let searchDebounced = null;
    let modalLastFocus = null;

    function byId(id) { return document.getElementById(id); }
    function esc(value) { return GB.escapeHtml(value); }

    function hydrateIcons(root) {
        (root || document).querySelectorAll('[data-icon]').forEach(function (node) {
            if (node.querySelector('svg')) return;
            node.innerHTML = GB.icon(node.getAttribute('data-icon'));
        });
    }

    function formatClock(date) {
        try {
            return date.toLocaleTimeString('zh-CN', { hour12: false });
        } catch (_) {
            return '';
        }
    }

    function normalizeTasks(meta) {
        const source = meta && Array.isArray(meta.tasks) ? meta.tasks : [];
        const seen = new Set();
        const list = [];
        source.forEach(function (raw) {
            if (!raw || typeof raw !== 'object') return;
            const field = typeof raw.field === 'string' ? raw.field.trim() : '';
            if (!field) return;
            const key = String(raw.key || field).trim() || field;
            if (seen.has(key)) return;
            seen.add(key);
            const color = typeof raw.color === 'string' && /^#[0-9a-fA-F]{3,8}$/.test(raw.color) ? raw.color : '#4f46e5';
            list.push({
                key: key,
                field: field,
                label: String(raw.label || key),
                icon: typeof raw.icon === 'string' && raw.icon ? raw.icon : 'star',
                color: color,
                description: typeof raw.description === 'string' ? raw.description : '',
            });
        });
        if (list.length) return list;
        return FALLBACK_TASKS.map(function (t) {
            return Object.assign({ description: '' }, t);
        });
    }

    function normalizeAccount(raw) {
        const account = Object.assign({}, raw);
        account.account_name = String(raw.account_name || '');
        account.group_name = raw.group_name ? String(raw.group_name) : '';
        account.gold_quantity = Number(raw.gold_quantity) || 0;
        account.notes = raw.notes === null || raw.notes === undefined ? '' : String(raw.notes);
        account.tasks = raw.tasks && typeof raw.tasks === 'object' && !Array.isArray(raw.tasks)
            ? Object.assign({}, raw.tasks)
            : {};
        return account;
    }

    function normalizeGroup(raw) {
        return {
            id: raw.id,
            name: String(raw.name || ''),
            notes: raw.notes === null || raw.notes === undefined ? '' : String(raw.notes),
        };
    }

    /* 任务状态读取：新结构 account.tasks[task.key] 优先；旧服务回退 account[task.field] */
    function taskValue(account, task) {
        if (!account || !task) return false;
        const map = account.tasks && typeof account.tasks === 'object' ? account.tasks : null;
        if (map && Object.prototype.hasOwnProperty.call(map, task.key)) return !!map[task.key];
        if (task.field && Object.prototype.hasOwnProperty.call(account, task.field)) return !!account[task.field];
        if (map && task.field && Object.prototype.hasOwnProperty.call(map, task.field)) return !!map[task.field];
        return false;
    }

    /* 本地同步新旧两种表示，保证重绘后状态自洽；服务端只收 account_name + [task.field] */
    function setTaskValue(account, task, checked) {
        const value = !!checked;
        if (!account.tasks || typeof account.tasks !== 'object' || Array.isArray(account.tasks)) account.tasks = {};
        account.tasks[task.key] = value;
        if (task.field) {
            account[task.field] = value;
            if (Object.prototype.hasOwnProperty.call(account.tasks, task.field)) account.tasks[task.field] = value;
        }
    }

    function buildModel() {
        const groupByName = new Map();
        state.groups.forEach(function (g) { groupByName.set(g.name, g); });
        const groupsSorted = state.groups.slice().sort(function (a, b) {
            return GB.naturalCompare(a.name, b.name);
        });
        const membersByGroup = new Map();
        groupsSorted.forEach(function (g) { membersByGroup.set(g.name, []); });
        const unassigned = [];
        const accountsSorted = state.accounts.slice().sort(function (a, b) {
            return GB.naturalCompare(a.account_name, b.account_name);
        });
        accountsSorted.forEach(function (acc) {
            if (acc.group_name && groupByName.has(acc.group_name)) {
                membersByGroup.get(acc.group_name).push(acc);
            } else {
                unassigned.push(acc);
            }
        });
        return {
            groupByName: groupByName,
            groupsSorted: groupsSorted,
            membersByGroup: membersByGroup,
            unassigned: unassigned,
            accountsSorted: accountsSorted,
            total: accountsSorted.length,
            groupedCount: accountsSorted.length - unassigned.length,
        };
    }

    function queryLower() { return state.query.trim().toLowerCase(); }

    function matchesQuery(account) {
        const q = queryLower();
        if (!q) return true;
        return String(account.account_name).toLowerCase().indexOf(q) !== -1;
    }

    function taskStatsFor(members) {
        let done = 0;
        // 与主面板/一键完成口径一致：封禁角色不参与周常统计。
        const eligible = members.filter(function (acc) { return !acc.banned_until; });
        eligible.forEach(function (acc) {
            state.tasks.forEach(function (task) { if (taskValue(acc, task)) done += 1; });
        });
        const total = eligible.length * state.tasks.length;
        return {
            done: done,
            total: total,
            pct: total ? Math.round((done / total) * 100) : 0,
            complete: total > 0 && done === total,
        };
    }

    /* ---------- KPI / 任务概览 ---------- */
    function renderKpis(model) {
        const total = model.total;
        const unassigned = model.unassigned.length;
        els.kpiAccounts.textContent = GB.formatExact(total);
        els.kpiAccountsHint.textContent = total ? '已识别到的全部角色' : '暂无角色数据';
        els.kpiGroups.textContent = GB.formatExact(state.groups.length);
        els.kpiGroupsHint.textContent = state.groups.length ? '不含“未分配”' : '还没有创建分组';
        els.kpiGrouped.textContent = GB.formatExact(model.groupedCount);
        els.kpiGroupedHint.textContent = total ? ('占全部角色 ' + Math.round((model.groupedCount / total) * 100) + '%') : '占全部角色 —';
        els.kpiUnassigned.textContent = GB.formatExact(unassigned);
        els.kpiUnassignedHint.textContent = unassigned
            ? '可在下方移动到分组'
            : (total ? '所有角色都已归组' : '暂无角色');
    }

    function renderTaskOverview() {
        if (!state.accounts.length) {
            els.taskOverview.hidden = true;
            els.taskStrip.innerHTML = '';
            return;
        }
        els.taskOverview.hidden = false;
        const eligibleAccounts = state.accounts.filter(function (acc) { return !acc.banned_until; });
        const total = eligibleAccounts.length;
        els.taskStrip.innerHTML = state.tasks.map(function (task) {
            let done = 0;
            eligibleAccounts.forEach(function (acc) { if (taskValue(acc, task)) done += 1; });
            const pct = total ? Math.round((done / total) * 100) : 0;
            const complete = total > 0 && done === total;
            const title = task.label + '：' + done + ' / ' + total + ' 个角色已完成' + (task.description ? '；' + task.description : '');
            return '<div class="task-chip' + (complete ? ' is-complete' : '') + '" style="--task-color:' + esc(task.color) + '" title="' + esc(title) + '">' +
                '<span class="task-chip__dot"></span>' +
                '<span class="task-chip__name">' + esc(task.label) + '</span>' +
                '<span class="task-chip__count">' + done + ' / ' + total + '</span>' +
                '<span class="task-chip__bar"><i style="width:' + pct + '%"></i></span>' +
                '</div>';
        }).join('');
    }

    /* ---------- 群组卡片渲染 ---------- */
    function renderTaskOptions(accountName, currentGroup, model) {
        const others = model.groupsSorted.filter(function (g) { return g.name !== currentGroup; });
        let html = '<option value="__pick__" disabled selected>移动到…</option>';
        if (currentGroup) html += '<option value="">移出分组（未分配）</option>';
        html += others.map(function (g) {
            return '<option value="' + esc(g.name) + '">' + esc(g.name) + '</option>';
        }).join('');
        return html;
    }

    function renderMemberItem(account, model, uidBase) {
        const name = account.account_name;
        const isBanned = !!account.banned_until;
        const selected = state.selected.has(name);
        const expanded = state.expanded.has(name);
        const currentGroup = account.group_name && model.groupByName.has(account.group_name) ? account.group_name : '';
        const done = state.tasks.filter(function (task) { return taskValue(account, task); }).length;
        const allDone = state.tasks.length > 0 && done === state.tasks.length;
        const goldText = GB.formatNumber(account.gold_quantity);
        const goldTitle = '当前金条：' + GB.formatExact(account.gold_quantity);
        const detailId = 'member-detail-' + uidBase;

        const tasksHtml = state.tasks.map(function (task) {
            const checked = taskValue(account, task);
            const pending = state.pendingTasks.has(name + '\u0000' + task.key);
            const title = task.label + (task.description ? '：' + task.description : '');
            return '<label class="task-toggle" style="--task-color:' + esc(task.color) + '" title="' + esc(title) + '">' +
                '<input type="checkbox" class="task-check" data-role="task" data-task-key="' + esc(task.key) + '"' + (checked ? ' checked' : '') + (pending || isBanned ? ' disabled' : '') + (isBanned ? ' title="封禁中的角色不参与周常统计"' : '') + '>' +
                '<span class="task-toggle__icon">' + GB.icon(task.icon) + '</span>' +
                '<span class="task-toggle__label">' + esc(task.label) + '</span>' +
                '</label>';
        }).join('');

        return '<li class="member-item' + (selected ? ' is-selected' : '') + (expanded ? ' is-open' : '') + '" data-account="' + esc(name) + '">' +
            '<div class="member-main">' +
                '<input type="checkbox" class="task-check member-check" data-role="select" data-account="' + esc(name) + '" aria-label="选择角色 ' + esc(name) + '"' + (selected ? ' checked' : '') + '>' +
                '<div class="member-id">' +
                    '<div class="member-name"><span class="member-name__text" title="' + esc(name) + '">' + esc(name) + '</span></div>' +
                    '<div class="member-sub"><span class="member-task-count' + (allDone ? ' is-complete' : '') + '">任务 ' + done + ' / ' + state.tasks.length + '</span>' +
                        (isBanned ? '<span class="badge badge--red member-banned">' + GB.icon('lock') + '封禁中</span>' : '') + '</div>' +
                '</div>' +
                '<span class="member-gold" title="' + esc(goldTitle) + '">' + esc(goldText) + '</span>' +
            '</div>' +
            '<div class="member-controls">' +
                '<select class="select member-move" data-role="move" aria-label="移动角色 ' + esc(name) + ' 到分组" title="移动到其他分组">' +
                    renderTaskOptions(name, currentGroup, model) +
                '</select>' +
                '<button type="button" class="btn btn-ghost btn-sm member-toggle" data-action="toggle-details" aria-expanded="' + (expanded ? 'true' : 'false') + '" aria-controls="' + detailId + '">' +
                    '<span class="member-toggle__chev">' + GB.icon('chevronDown') + '</span>' +
                    '<span class="member-toggle__text">' + (expanded ? '收起' : '详情') + '</span>' +
                '</button>' +
            '</div>' +
            '<div class="member-detail" id="' + detailId + '"' + (expanded ? '' : ' hidden') + '>' +
                '<div class="member-detail__head"><span>本周任务</span><span class="member-detail__hint">勾选即保存</span></div>' +
                '<div class="member-detail__tasks">' + tasksHtml + '</div>' +
            '</div>' +
            '</li>';
    }

    function renderGroupCard(card, toneClass, model) {
        const isUnassigned = card.isUnassigned;
        const group = card.group;
        const allMembers = card.allMembers;
        const shown = card.shownMembers;
        const key = card.key;
        const titleId = 'group-title-' + key;
        const totalGold = allMembers.reduce(function (sum, acc) { return sum + (Number(acc.gold_quantity) || 0); }, 0);
        const stats = taskStatsFor(allMembers);
        const name = isUnassigned ? '未分配角色' : group.name;
        const notes = isUnassigned
            ? '尚未归组的角色，可移动到任意分组'
            : (group.notes || '');
        const actions = isUnassigned ? '' :
            '<div class="group-card__actions">' +
                '<button type="button" class="icon-btn" data-action="edit-group" data-group-id="' + esc(group.id) + '" title="编辑分组" aria-label="编辑分组 ' + esc(name) + '">' + GB.icon('edit') + '</button>' +
                '<button type="button" class="icon-btn danger" data-action="delete-group" data-group-id="' + esc(group.id) + '" title="删除分组" aria-label="删除分组 ' + esc(name) + '">' + GB.icon('trash') + '</button>' +
            '</div>';
        const membersHtml = shown.length
            ? '<ul class="member-list">' + shown.map(function (acc, index) {
                return renderMemberItem(acc, model, key + '-m' + index);
            }).join('') + '</ul>'
            : '<div class="group-empty">' + GB.icon(isUnassigned ? 'checkCircle' : 'users') +
                '<span>' + (isUnassigned
                    ? (state.accounts.length ? '所有角色都已归组' : '暂无角色')
                    : '这个分组还没有成员，可从其他卡片移动角色到这里') + '</span></div>';

        return '<section class="card group-card ' + toneClass + (isUnassigned ? ' group-card--unassigned' : '') + '" data-group-key="' + esc(key) + '" aria-labelledby="' + titleId + '">' +
            '<header class="group-card__head">' +
                '<span class="group-card__icon" aria-hidden="true">' + GB.icon(isUnassigned ? 'users' : 'folder') + '</span>' +
                '<div class="group-card__title">' +
                    '<h2 id="' + titleId + '">' + esc(name) + '</h2>' +
                    '<p class="group-card__notes' + (!notes ? ' is-empty' : '') + '"' + (notes ? ' title="' + esc(notes) + '"' : '') + '>' + esc(notes || '暂无备注') + '</p>' +
                '</div>' +
                actions +
            '</header>' +
            '<div class="group-card__stats">' +
                '<span class="group-stat"><span>成员</span><strong>' + allMembers.length + '</strong></span>' +
                '<span class="group-stat"><span>总金条</span><strong title="' + esc('精确值：' + GB.formatExact(totalGold)) + '">' + esc(GB.formatNumber(totalGold)) + '</strong></span>' +
            '</div>' +
            '<div class="group-progress' + (stats.complete ? ' is-complete' : '') + '" title="' + esc('本周任务完成：' + stats.done + ' / ' + stats.total) + '">' +
                '<span class="group-progress__label">本周任务</span>' +
                '<span class="progress group-progress__bar"><i class="js-group-task-bar" style="width:' + stats.pct + '%"></i></span>' +
                '<span class="group-progress__value js-group-task-count">' + stats.done + ' / ' + stats.total + '</span>' +
            '</div>' +
            membersHtml +
            '</section>';
    }

    function renderGrid() {
        if (!state.loaded) return;
        const model = buildModel();
        const q = queryLower();

        if (model.total === 0 && state.groups.length === 0) {
            showGridState(gridEmptyHtml({
                icon: 'users',
                tone: '',
                title: '还没有角色数据',
                desc: '扫描识别到角色后，它们会自动出现在这里。也可以先创建分组，稍后再把角色移动进来。',
                actions: '<button type="button" class="btn btn-primary btn-sm" data-action="create-group">' + GB.icon('plus') + '创建分组</button>' +
                    '<button type="button" class="btn btn-outline btn-sm" data-action="retry">' + GB.icon('refresh') + '刷新</button>',
            }));
            return;
        }

        let cards = [{
            key: 'unassigned',
            group: null,
            isUnassigned: true,
            allMembers: model.unassigned,
            shownMembers: model.unassigned,
        }];
        model.groupsSorted.forEach(function (group) {
            const members = model.membersByGroup.get(group.name) || [];
            cards.push({
                key: 'g' + group.id,
                group: group,
                isUnassigned: false,
                allMembers: members,
                shownMembers: members,
            });
        });

        if (q) {
            cards = cards.map(function (card) {
                return Object.assign({}, card, {
                    shownMembers: card.allMembers.filter(function (acc) { return matchesQuery(acc); }),
                });
            }).filter(function (card) { return card.shownMembers.length > 0; });
            if (!cards.length) {
                showGridState(gridEmptyHtml({
                    icon: 'search',
                    tone: 'is-indigo',
                    title: '没有找到匹配的角色',
                    desc: '没有名称包含「' + esc(state.query.trim()) + '」的角色。换个关键词试试，或清除搜索查看全部角色。',
                    actions: '<button type="button" class="btn btn-outline btn-sm" data-action="clear-search">' + GB.icon('x') + '清除搜索</button>',
                }));
                return;
            }
        }

        hideGridState();
        els.groupsGrid.classList.remove('hidden');
        let groupTone = 0;
        els.groupsGrid.innerHTML = cards.map(function (card) {
            const tone = card.isUnassigned ? 'tone-unassigned' : 'tone-' + ((groupTone++) % 5);
            return renderGroupCard(card, tone, model);
        }).join('');
        syncMemberSelectionUI();
    }

    function gridEmptyHtml(opts) {
        const isError = opts.tone === 'is-error';
        return '<div class="card"><div class="empty-state' + (isError ? ' error-state' : '') + '">' +
            '<div class="empty-state__icon ' + (opts.tone || '') + '">' + GB.icon(opts.icon) + '</div>' +
            '<h3>' + esc(opts.title) + '</h3>' +
            '<p>' + opts.desc + '</p>' +
            (opts.actions ? '<div class="empty-actions">' + opts.actions + '</div>' : '') +
            '</div></div>';
    }

    function showGridState(html) {
        els.groupsGrid.classList.add('hidden');
        els.groupsGrid.innerHTML = '';
        els.gridState.classList.remove('hidden');
        els.gridState.innerHTML = html;
    }

    function hideGridState() {
        els.gridState.classList.add('hidden');
        els.gridState.innerHTML = '';
        els.groupsGrid.classList.remove('hidden');
    }

    /* ---------- 搜索 / 选择状态 ---------- */
    function syncSearchUI() {
        const hasValue = !!els.groupSearch.value;
        const box = els.groupSearch.closest('.search-box');
        if (box) box.classList.toggle('has-value', hasValue);
        els.searchClear.hidden = !hasValue;
    }

    function updateToolbarMeta() {
        if (!state.loaded) {
            els.groupsToolbarMeta.textContent = state.loadError ? '加载失败，请重试' : '正在加载…';
            return;
        }
        const q = state.query.trim();
        if (q) {
            let matched = 0;
            state.accounts.forEach(function (acc) { if (matchesQuery(acc)) matched += 1; });
            els.groupsToolbarMeta.textContent = '搜索“' + q + '”命中 ' + matched + ' 个角色';
            return;
        }
        let text = '共 ' + state.accounts.length + ' 个角色 · ' + state.groups.length + ' 个分组';
        if (state.lastLoadedAt) text += ' · 更新于 ' + formatClock(state.lastLoadedAt);
        els.groupsToolbarMeta.textContent = text;
    }

    function syncMemberSelectionUI() {
        els.groupsGrid.querySelectorAll('.member-item').forEach(function (li) {
            const name = li.dataset.account;
            const checked = state.selected.has(name);
            const box = li.querySelector('.member-check');
            if (box && box.checked !== checked) box.checked = checked;
            li.classList.toggle('is-selected', checked);
        });
    }

    function syncSelectionBar() {
        const model = buildModel();
        const visibleNames = model.accountsSorted.filter(matchesQuery).map(function (a) { return a.account_name; });
        const selectedVisible = visibleNames.filter(function (n) { return state.selected.has(n); }).length;
        const selectedCount = state.selected.size;
        const selectedGrouped = model.accountsSorted.some(function (a) {
            return state.selected.has(a.account_name) && !!a.group_name && model.groupByName.has(a.group_name);
        });

        els.selectAll.disabled = visibleNames.length === 0 || state.bulkBusy;
        els.selectAll.checked = visibleNames.length > 0 && selectedVisible === visibleNames.length;
        els.selectAll.indeterminate = selectedVisible > 0 && selectedVisible < visibleNames.length;

        els.selectionCount.textContent = '已选 ' + selectedCount + ' 人' +
            (selectedCount > selectedVisible ? '（' + (selectedCount - selectedVisible) + ' 人不在当前结果）' : '');
        els.clearSelection.disabled = selectedCount === 0 || state.bulkBusy;

        const targetValid = !!els.bulkTarget.value && state.groups.some(function (g) { return g.name === els.bulkTarget.value; });
        els.bulkTarget.disabled = selectedCount === 0 || state.bulkBusy || state.groups.length === 0;
        els.bulkMoveBtn.disabled = selectedCount === 0 || state.bulkBusy || !targetValid;
        els.bulkUnassignBtn.disabled = selectedCount === 0 || state.bulkBusy || !selectedGrouped;
        els.selectionBar.classList.toggle('has-selection', selectedCount > 0);
    }

    function syncBulkTargetOptions() {
        const select = els.bulkTarget;
        const previous = select.value;
        select.innerHTML = '';
        const placeholder = document.createElement('option');
        placeholder.value = '';
        placeholder.disabled = true;
        placeholder.selected = true;
        placeholder.textContent = state.groups.length ? '移动到分组…' : '暂无分组，请先创建';
        select.appendChild(placeholder);
        state.groups.slice().sort(function (a, b) { return GB.naturalCompare(a.name, b.name); }).forEach(function (group) {
            const opt = document.createElement('option');
            opt.value = group.name;
            opt.textContent = group.name;
            select.appendChild(opt);
        });
        if (previous && state.groups.some(function (g) { return g.name === previous; })) {
            select.value = previous;
        } else {
            select.value = '';
        }
    }

    function renderAll() {
        if (!state.loaded) return;
        const model = buildModel();
        syncBulkTargetOptions();
        renderKpis(model);
        renderTaskOverview();
        renderGrid();
        els.selectionBar.hidden = state.accounts.length === 0;
        syncSelectionBar();
        updateToolbarMeta();
        syncSearchUI();
    }

    /* ---------- 加载 / 错误态 ---------- */
    function setRefreshLoading(loading) {
        els.refreshBtn.disabled = loading;
        els.refreshBtn.classList.toggle('is-loading', loading);
        els.refreshBtn.setAttribute('aria-busy', loading ? 'true' : 'false');
    }

    function renderLoading() {
        hideBanner();
        els.selectionBar.hidden = true;
        els.taskOverview.hidden = true;
        els.gridState.classList.add('hidden');
        els.gridState.innerHTML = '';
        els.groupsGrid.classList.remove('hidden');
        let html = '';
        for (let i = 0; i < 3; i++) {
            html += '<div class="card group-card group-card--skeleton" aria-hidden="true">' +
                '<div class="skeleton sk sk-title"></div>' +
                '<div class="skeleton sk sk-note"></div>' +
                '<div class="skeleton sk sk-meta"></div>' +
                '<div class="skeleton sk sk-row"></div>' +
                '<div class="skeleton sk sk-row"></div>' +
                '</div>';
        }
        els.groupsGrid.innerHTML = html;
        ['kpiAccounts', 'kpiGroups', 'kpiGrouped', 'kpiUnassigned'].forEach(function (id) {
            els[id].textContent = '…';
        });
        els.kpiAccountsHint.textContent = '正在加载…';
        els.kpiGroupsHint.textContent = '正在加载…';
        els.kpiGroupedHint.textContent = '正在加载…';
        els.kpiUnassignedHint.textContent = '正在加载…';
        els.groupsToolbarMeta.textContent = '正在加载…';
        els.groupSearch.disabled = true;
        els.searchClear.hidden = true;
    }

    function renderLoadError(message) {
        els.selectionBar.hidden = true;
        els.taskOverview.hidden = true;
        els.groupsGrid.classList.add('hidden');
        els.groupsGrid.innerHTML = '';
        els.gridState.classList.remove('hidden');
        els.gridState.innerHTML = gridEmptyHtml({
            icon: 'alert',
            tone: 'is-error',
            title: '分组数据加载失败',
            desc: esc(message) + '<br>请确认金条管家本地服务正在运行，然后重试。',
            actions: '<button type="button" class="btn btn-primary btn-sm" data-action="retry">' + GB.icon('refresh') + '重试</button>',
        });
        ['kpiAccounts', 'kpiGroups', 'kpiGrouped', 'kpiUnassigned'].forEach(function (id) {
            els[id].textContent = '—';
        });
        els.kpiAccountsHint.textContent = '加载失败';
        els.kpiGroupsHint.textContent = '加载失败';
        els.kpiGroupedHint.textContent = '加载失败';
        els.kpiUnassignedHint.textContent = '加载失败';
        els.groupsToolbarMeta.textContent = '加载失败，请重试';
        els.groupSearch.disabled = true;
        els.searchClear.hidden = true;
    }

    function showBanner(message, kind, action) {
        const icon = kind === 'warning' ? 'alert' : 'alert';
        const actionHtml = action === 'retry'
            ? '<button type="button" class="btn btn-outline btn-sm" data-banner-action="retry">' + GB.icon('refresh') + '重试</button>'
            : '';
        els.inlineAlert.className = 'inline-alert' + (kind === 'warning' ? ' inline-alert--warning' : '');
        els.inlineAlert.innerHTML = GB.icon(icon) +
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

    // 写操作计数：写请求在途时不让一次更早发出的读取覆盖乐观状态；等写请求
    // 全部结束（endWrite）后再补一次静默刷新。
    function beginWrite() { state.writeEpoch += 1; state.writesInFlight += 1; }
    function endWrite() {
        state.writesInFlight = Math.max(0, state.writesInFlight - 1);
        if (state.writesInFlight === 0 && state.reloadQueued) {
            state.reloadQueued = false;
            loadAll({ silent: true });
        }
    }

    async function loadAll(options) {
        if (state.loadingData || state.writesInFlight > 0) {
            state.reloadQueued = true;
            return false;
        }
        const opts = options || {};
        const silent = !!opts.silent && state.loaded;
        const epochAtStart = state.writeEpoch;
        state.loadingData = true;
        setRefreshLoading(true);
        if (els.createGroupBtn) els.createGroupBtn.disabled = true;
        if (!silent) renderLoading();

        try {
            const [accountsRaw, groupsRaw, meta] = await Promise.all([
                GB.api('/api/accounts'),
                GB.api('/api/groups'),
                GB.getMeta(),
            ]);
            if (state.writeEpoch !== epochAtStart) {
                // 读取期间有写请求开始：这份快照可能比乐观状态旧，丢弃并稍后重读。
                state.reloadQueued = true;
                return false;
            }
            state.accounts = (Array.isArray(accountsRaw) ? accountsRaw : [])
                .filter(function (a) { return a && typeof a === 'object'; })
                .map(normalizeAccount)
                .filter(function (a) { return !!a.account_name; });
            state.groups = (Array.isArray(groupsRaw) ? groupsRaw : [])
                .filter(function (g) { return g && typeof g === 'object' && g.name; })
                .map(normalizeGroup);
            state.tasks = normalizeTasks(meta);
            state.loaded = true;
            state.loadError = null;
            state.lastLoadedAt = new Date();

            const names = new Set(state.accounts.map(function (a) { return a.account_name; }));
            state.selected.forEach(function (name) { if (!names.has(name)) state.selected.delete(name); });
            state.expanded.forEach(function (name) { if (!names.has(name)) state.expanded.delete(name); });

            hideBanner();
            renderAll();
            return true;
        } catch (err) {
            const message = err && err.message ? err.message : '未知错误';
            state.loadError = message;
            if (state.loaded) {
                showBanner('刷新数据失败：' + message + '。当前显示的可能不是最新数据。', 'danger', 'retry');
                GB.toast('刷新数据失败：' + message, 'error');
            } else {
                renderLoadError(message);
                GB.toast('分组数据加载失败：' + message, 'error');
            }
            return false;
        } finally {
            state.loadingData = false;
            setRefreshLoading(false);
            if (els.createGroupBtn) els.createGroupBtn.disabled = false;
            if (els.groupSearch) els.groupSearch.disabled = !state.loaded;
            if (state.reloadQueued && state.writesInFlight === 0) {
                state.reloadQueued = false;
                setTimeout(function () { loadAll({ silent: true }); }, 60);
            }
        }
    }

    // 主面板/其他页面改了账号或分组后，静默拉取最新快照（不换骨架、不打断输入）。
    const scheduleReload = GB.debounce(function () {
        if (!state.loaded || document.visibilityState === 'hidden') return;
        if (state.loadingData || state.writesInFlight > 0) {
            state.reloadQueued = true;
            return;
        }
        loadAll({ silent: true });
    }, 400);

    /* ---------- 选择 / 搜索交互 ---------- */
    function onMemberCheckChange(input) {
        if (state.bulkBusy) {
            // 批量请求进行中：不接受新增/取消选择，避免“提交时的名单”和界面不一致
            input.checked = !input.checked;
            return;
        }
        const name = input.dataset.account || '';
        if (!name) return;
        if (input.checked) state.selected.add(name);
        else state.selected.delete(name);
        const li = input.closest('.member-item');
        if (li) li.classList.toggle('is-selected', input.checked);
        syncSelectionBar();
    }

    function onSelectAllChange() {
        if (state.bulkBusy) {
            syncSelectionBar();
            return;
        }
        const model = buildModel();
        const visibleNames = model.accountsSorted.filter(matchesQuery).map(function (a) { return a.account_name; });
        if (els.selectAll.checked) visibleNames.forEach(function (n) { state.selected.add(n); });
        else visibleNames.forEach(function (n) { state.selected.delete(n); });
        syncMemberSelectionUI();
        syncSelectionBar();
    }

    function clearSelection() {
        if (state.bulkBusy) return;
        state.selected.clear();
        syncMemberSelectionUI();
        syncSelectionBar();
    }

    function onSearchInput() {
        state.query = els.groupSearch.value.trim();
        syncSearchUI();
        renderGrid();
        syncSelectionBar();
        updateToolbarMeta();
    }

    function clearSearch() {
        els.groupSearch.value = '';
        state.query = '';
        syncSearchUI();
        renderGrid();
        syncSelectionBar();
        updateToolbarMeta();
        els.groupSearch.focus();
    }

    function toggleDetails(button) {
        const li = button.closest('.member-item');
        if (!li) return;
        const name = li.dataset.account;
        const detail = li.querySelector('.member-detail');
        if (!detail) return;
        const open = detail.hidden;
        detail.hidden = !open;
        if (open) state.expanded.add(name);
        else state.expanded.delete(name);
        li.classList.toggle('is-open', open);
        button.setAttribute('aria-expanded', open ? 'true' : 'false');
        const label = button.querySelector('.member-toggle__text');
        if (label) label.textContent = open ? '收起' : '详情';
    }

    /* ---------- 局部刷新（任务勾选不整页重绘，保留焦点） ---------- */
    function refreshGroupCardProgress(cardEl) {
        if (!cardEl) return;
        const key = cardEl.dataset.groupKey || '';
        const model = buildModel();
        let members = [];
        if (key === 'unassigned') {
            members = model.unassigned;
        } else if (key.charAt(0) === 'g') {
            const gid = key.slice(1);
            const group = state.groups.find(function (g) { return String(g.id) === gid; });
            members = group ? (model.membersByGroup.get(group.name) || []) : [];
        }
        const stats = taskStatsFor(members);
        const count = cardEl.querySelector('.js-group-task-count');
        const bar = cardEl.querySelector('.js-group-task-bar');
        const wrap = cardEl.querySelector('.group-progress');
        if (count) count.textContent = stats.done + ' / ' + stats.total;
        if (bar) bar.style.width = stats.pct + '%';
        if (wrap) {
            wrap.classList.toggle('is-complete', stats.complete);
            wrap.title = '本周任务完成：' + stats.done + ' / ' + stats.total;
        }
    }

    function applyAccountTaskVisuals(accountName) {
        const account = state.accounts.find(function (a) { return a.account_name === accountName; });
        if (!account) return;
        const done = state.tasks.filter(function (task) { return taskValue(account, task); }).length;
        const allDone = state.tasks.length > 0 && done === state.tasks.length;
        els.groupsGrid.querySelectorAll('.member-item').forEach(function (li) {
            if (li.dataset.account !== accountName) return;
            const count = li.querySelector('.member-task-count');
            if (count) {
                count.textContent = '任务 ' + done + ' / ' + state.tasks.length;
                count.classList.toggle('is-complete', allDone);
            }
        });
        const model = buildModel();
        const group = account.group_name && model.groupByName.has(account.group_name) ? model.groupByName.get(account.group_name) : null;
        const key = group ? ('g' + group.id) : 'unassigned';
        let cardEl = null;
        els.groupsGrid.querySelectorAll('.group-card').forEach(function (node) {
            if (node.dataset.groupKey === key) cardEl = node;
        });
        refreshGroupCardProgress(cardEl);
    }

    /* ---------- 任务勾选 ---------- */
    async function onTaskToggle(input) {
        const li = input.closest('.member-item');
        if (!li) return;
        const accountName = li.dataset.account || '';
        const key = input.dataset.taskKey || '';
        const task = state.tasks.find(function (t) { return t.key === key; });
        const account = state.accounts.find(function (a) { return a.account_name === accountName; });
        if (!task || !account) {
            input.checked = !input.checked;
            return;
        }
        const next = !!input.checked;
        const previous = taskValue(account, task);
        if (account.banned_until) {
            input.checked = previous;
            GB.toast('封禁中的角色不参与周常统计，解封后可勾选', 'info');
            return;
        }
        if (next === previous) return;

        const pendingKey = accountName + '\u0000' + key;
        if (state.pendingTasks.has(pendingKey)) {
            input.checked = previous;
            return;
        }

        state.pendingTasks.add(pendingKey);
        beginWrite();
        input.disabled = true;

        // 乐观更新：先反映到本地状态与局部 DOM，再等接口确认
        setTaskValue(account, task, next);
        applyAccountTaskVisuals(accountName);
        renderTaskOverview();

        let failMessage = '';
        try {
            const payload = { account_name: accountName };
            payload[task.field] = next;
            await GB.api('/api/accounts', { method: 'POST', body: payload });
        } catch (err) {
            failMessage = err && err.message ? err.message : '未知错误';
            setTaskValue(account, task, previous);
        } finally {
            state.pendingTasks.delete(pendingKey);
            endWrite();
        }

        if (!input.isConnected) {
            // 请求期间列表被重绘（搜索/移动等）：按最新本地状态整体重绘
            if (state.loaded) renderAll();
            if (failMessage) GB.toast('任务状态保存失败，已恢复原状态：' + failMessage, 'error');
            return;
        }

        input.disabled = false;
        if (failMessage) {
            input.checked = previous;
            applyAccountTaskVisuals(accountName);
            renderTaskOverview();
            GB.toast('任务状态保存失败，已恢复原状态：' + failMessage, 'error');
        } else {
            applyAccountTaskVisuals(accountName);
            renderTaskOverview();
        }
    }

    /* ---------- 单账号移动 ---------- */
    async function onMoveChange(select) {
        const li = select.closest('.member-item');
        if (!li) return;
        const accountName = li.dataset.account || '';
        const target = select.value;
        if (target === '__pick__' || target === null) return;
        if (target && !state.groups.some(function (g) { return g.name === target; })) {
            select.value = '__pick__';
            GB.toast('目标分组不存在，请刷新后重试', 'error');
            return;
        }
        if (state.bulkBusy || state.movingNames.has(accountName)) {
            select.value = '__pick__';
            return;
        }
        const account = state.accounts.find(function (a) { return a.account_name === accountName; });
        if (!account) {
            select.value = '__pick__';
            return;
        }

        state.movingNames.add(accountName);
        select.disabled = true;
        beginWrite();
        try {
            await GB.api('/api/accounts', {
                method: 'POST',
                body: { account_name: accountName, group_name: target },
            });
            account.group_name = target;
            renderAll();
            if (target) {
                GB.toast('已将“' + accountName + '”移动到“' + target + '”', 'success', { duration: 2200 });
            } else {
                GB.toast('已将“' + accountName + '”移出分组', 'success', { duration: 2200 });
            }
        } catch (err) {
            select.value = '__pick__';
            select.disabled = false;
            GB.toast('移动失败：' + (err && err.message ? err.message : '未知错误'), 'error');
        } finally {
            state.movingNames.delete(accountName);
            if (select.isConnected) select.disabled = false;
            endWrite();
        }
    }

    /* ---------- 批量移动 ---------- */
    async function bulkMove(targetGroupName) {
        if (state.bulkBusy) return;
        if (state.groupBusy) return;
        const names = Array.from(state.selected);
        if (!names.length) return;
        if (!targetGroupName && !state.accounts.some(function (a) { return state.selected.has(a.account_name) && a.group_name; })) return;
        if (targetGroupName && !state.groups.some(function (g) { return g.name === targetGroupName; })) {
            GB.toast('目标分组不存在，请刷新后重试', 'error');
            return;
        }

        state.bulkBusy = true;
        syncSelectionBar();
        beginWrite();

        try {
            const res = await GB.api('/api/accounts/bulk-update', {
                method: 'POST',
                body: {
                    account_names: names,
                    updates: { group_name: targetGroupName },
                },
            });
            const updatedCount = res && typeof res.updated === 'number' ? res.updated : names.length;
            const nameSet = new Set(names);
            state.accounts.forEach(function (acc) {
                if (nameSet.has(acc.account_name)) acc.group_name = targetGroupName;
            });
            state.selected.clear();
            els.bulkTarget.value = '';
            state.bulkBusy = false;
            renderAll();
            if (targetGroupName) {
                GB.toast('已将 ' + updatedCount + ' 个角色移动到“' + targetGroupName + '”', 'success');
            } else {
                GB.toast('已将 ' + updatedCount + ' 个角色移出分组', 'success');
            }
        } catch (err) {
            state.bulkBusy = false;
            syncSelectionBar();
            GB.toast('批量移动失败：' + (err && err.message ? err.message : '未知错误') + '，已保留当前选择', 'error');
        } finally {
            state.bulkBusy = false;
            syncSelectionBar();
            endWrite();
        }
    }

    function onBulkClick(kind) {
        if (state.bulkBusy) return;
        if (kind === 'unassign') {
            bulkMove('');
            return;
        }
        const target = els.bulkTarget.value;
        if (!target) return;
        bulkMove(target);
    }

    /* ---------- 分组 CRUD ---------- */
    function setModalFieldError(message) {
        els.groupNameError.textContent = message;
        els.groupNameError.hidden = false;
        els.groupName.setAttribute('aria-invalid', 'true');
        els.groupName.focus();
        els.groupName.select();
    }

    function setFormError(message) {
        els.groupFormError.textContent = message;
        els.groupFormError.hidden = false;
    }

    function clearGroupFormErrors() {
        els.groupNameError.hidden = true;
        els.groupNameError.textContent = '';
        els.groupFormError.hidden = true;
        els.groupFormError.textContent = '';
        els.groupName.removeAttribute('aria-invalid');
    }

    function setGroupSaving(saving) {
        els.groupSaveBtn.disabled = saving;
        els.groupCancelBtn.disabled = saving;
        els.groupModalClose.disabled = saving;
        els.groupName.disabled = saving;
        els.groupNotes.disabled = saving;
        els.groupSaveText.textContent = saving
            ? '保存中…'
            : (state.editingGroupId !== null && state.editingGroupId !== undefined ? '保存修改' : '创建分组');
    }

    function openGroupModal(group) {
        state.editingGroupId = group ? group.id : null;
        modalLastFocus = document.activeElement && typeof document.activeElement.focus === 'function' ? document.activeElement : null;
        els.groupForm.reset();
        els.groupName.value = group ? group.name : '';
        els.groupNotes.value = group ? (group.notes || '') : '';
        els.groupNotesCount.textContent = els.groupNotes.value.length + ' / 200';
        els.groupModalTitle.textContent = group ? '编辑分组' : '创建分组';
        els.groupModalDesc.textContent = group
            ? '修改分组名称与备注。重命名后，组内成员会自动跟随迁移到新名称。'
            : '给角色起一个分组名称，便于按队伍查看与批量移动。';
        els.groupModalIcon.classList.toggle('is-gold', !group);
        els.groupModalIcon.innerHTML = GB.icon(group ? 'edit' : 'folder');
        clearGroupFormErrors();
        setGroupSaving(false);
        els.groupModal.hidden = false;
        els.groupModal.classList.add('is-open');
        document.body.classList.add('modal-open');
        // 立即聚焦名称输入框：不要延迟，避免抢走用户已经点到备注框的焦点
        els.groupName.focus();
        if (group) els.groupName.select();
    }

    function closeGroupModal(force) {
        if (state.groupSaving && !force) return;
        els.groupModal.classList.remove('is-open');
        els.groupModal.hidden = true;
        document.body.classList.remove('modal-open');
        state.editingGroupId = null;
        if (modalLastFocus && modalLastFocus.isConnected && typeof modalLastFocus.focus === 'function') {
            try { modalLastFocus.focus(); } catch (_) { /* ignore */ }
        }
        modalLastFocus = null;
    }

    // 后端已确认路由为 PUT /api/groups/{group_id}；这里仅在 405（路由不存在）时兼容无路径参数版本
    async function putGroup(group, payload) {
        try {
            return await GB.api('/api/groups/' + encodeURIComponent(String(group.id)), { method: 'PUT', body: payload });
        } catch (err) {
            if (err && err.status === 405) {
                return GB.api('/api/groups', { method: 'PUT', body: Object.assign({ id: group.id }, payload) });
            }
            throw err;
        }
    }

    async function submitGroupForm(event) {
        if (event) event.preventDefault();
        if (state.groupSaving || state.groupBusy) return;
        clearGroupFormErrors();

        const name = els.groupName.value.trim();
        const notes = els.groupNotes.value.trim();
        if (!name) { setModalFieldError('请输入分组名称'); return; }
        if (name.length > 40) { setModalFieldError('分组名称不能超过 40 个字符'); return; }
        if (notes.length > 200) { setFormError('备注不能超过 200 个字符'); return; }

        const editingId = state.editingGroupId;
        const isEdit = editingId !== null && editingId !== undefined;
        const originalGroup = isEdit ? state.groups.find(function (g) { return String(g.id) === String(editingId); }) : null;
        if (isEdit && !originalGroup) {
            setFormError('要编辑的分组已不存在，请关闭后刷新列表');
            return;
        }
        const duplicate = state.groups.find(function (g) {
            return g.name === name && (!originalGroup || String(g.id) !== String(originalGroup.id));
        });
        if (duplicate) { setModalFieldError('该分组名称已存在，请换一个名称'); return; }

        state.groupSaving = true;
        setGroupSaving(true);
        beginWrite();
        try {
            if (originalGroup) {
                const res = await putGroup(originalGroup, { name: name, notes: notes });
                const renamed = name !== originalGroup.name;
                let migrated = 0;
                let cascadeError = '';
                if (res && typeof res.renamed_accounts === 'number') {
                    // 新后端：分组改名与成员迁移在同一个 SQLite 事务里完成
                    migrated = res.renamed_accounts;
                } else if (renamed) {
                    // 兼容旧后端：重命名不会级联改 accounts.group_name，由前端补齐
                    const affected = state.accounts.filter(function (a) { return a.group_name === originalGroup.name; }).map(function (a) { return a.account_name; });
                    if (affected.length) {
                        try {
                            await GB.api('/api/accounts/bulk-update', {
                                method: 'POST',
                                body: { account_names: affected, updates: { group_name: name } },
                            });
                            migrated = affected.length;
                        } catch (err) {
                            cascadeError = err && err.message ? err.message : '未知错误';
                        }
                    }
                }

                closeGroupModal(true);
                if (cascadeError) {
                    showBanner('分组“' + originalGroup.name + '”已改名为“' + name + '”，但成员自动迁移失败：' + cascadeError + '。请刷新后手动移动成员。', 'warning');
                    GB.toast('分组已改名，但成员自动迁移失败', 'warning');
                } else {
                    GB.toast('分组“' + name + '”已更新' + (renamed && migrated ? '，' + migrated + ' 个成员已跟随迁移' : ''), 'success');
                }
            } else {
                await GB.api('/api/groups', { method: 'POST', body: { name: name, notes: notes } });
                closeGroupModal(true);
                GB.toast('分组“' + name + '”已创建', 'success');
            }
            state.reloadQueued = true;
        } catch (err) {
            const message = err && err.message ? err.message : '未知错误';
            setFormError('保存失败：' + message);
            if (err && err.status === 409) els.groupName.focus();
        } finally {
            state.groupSaving = false;
            setGroupSaving(false);
            endWrite();
        }
    }

    async function deleteGroupById(groupId) {
        if (state.groupBusy || state.groupSaving || state.bulkBusy) return;
        const group = state.groups.find(function (g) { return String(g.id) === String(groupId); });
        if (!group) return;
        const memberCount = state.accounts.filter(function (a) { return a.group_name === group.name; }).length;
        const confirmed = await GB.confirm({
            title: '删除分组',
            message: '确定删除分组“' + group.name + '”吗？' +
                (memberCount
                    ? '组内 ' + memberCount + ' 个角色将变为“未分配”，角色本身不会被删除。'
                    : '该分组当前没有成员。'),
            confirmText: '删除分组',
            cancelText: '取消',
            danger: true,
        });
        if (!confirmed) return;

        state.groupBusy = true;
        beginWrite();
        try {
            await GB.api('/api/groups/' + encodeURIComponent(String(group.id)), { method: 'DELETE' });
            state.groups = state.groups.filter(function (g) { return String(g.id) !== String(group.id); });
            const affected = new Set(state.accounts.filter(function (a) { return a.group_name === group.name; }).map(function (a) { return a.account_name; }));
            state.accounts.forEach(function (a) { if (affected.has(a.account_name)) a.group_name = ''; });
            renderAll();
            GB.toast('分组“' + group.name + '”已删除' + (affected.size ? '，' + affected.size + ' 个角色已变为未分配' : ''), 'success');
        } catch (err) {
            GB.toast('删除分组失败：' + (err && err.message ? err.message : '未知错误'), 'error');
        } finally {
            state.groupBusy = false;
            endWrite();
        }
    }

    /* ---------- 事件委托 ---------- */
    function onGridClick(event) {
        const button = event.target.closest('[data-action]');
        if (!button || !els.groupsGrid.contains(button)) return;
        const action = button.getAttribute('data-action');
        if (action === 'toggle-details') {
            toggleDetails(button);
        } else if (action === 'edit-group') {
            if (state.groupBusy || state.groupSaving || state.bulkBusy) return;
            const id = button.getAttribute('data-group-id');
            const group = state.groups.find(function (g) { return String(g.id) === String(id); });
            if (group) openGroupModal(group);
        } else if (action === 'delete-group') {
            deleteGroupById(button.getAttribute('data-group-id'));
        }
    }

    function onGridChange(event) {
        const target = event.target;
        if (target.matches('.member-check')) {
            onMemberCheckChange(target);
        } else if (target.matches('select.member-move')) {
            onMoveChange(target);
        } else if (target.matches('input[data-role="task"]')) {
            onTaskToggle(target);
        }
    }

    function onGridStateClick(event) {
        const button = event.target.closest('[data-action]');
        if (!button || !els.gridState.contains(button)) return;
        const action = button.getAttribute('data-action');
        if (action === 'retry') {
            loadAll({ silent: state.loaded });
        } else if (action === 'clear-search') {
            clearSearch();
        } else if (action === 'create-group') {
            openGroupModal(null);
        }
    }

    function onBannerClick(event) {
        const button = event.target.closest('[data-banner-action]');
        if (!button) return;
        const action = button.getAttribute('data-banner-action');
        if (action === 'retry') {
            hideBanner();
            loadAll({ silent: state.loaded });
        } else if (action === 'dismiss') {
            hideBanner();
        }
    }

    function onDocumentKeydown(event) {
        if (els.groupModal.hidden) return;
        if (event.key === 'Escape') {
            if (state.groupSaving) return;
            event.preventDefault();
            closeGroupModal();
            return;
        }
        if (event.key !== 'Tab') return;
        const focusables = Array.from(els.groupModal.querySelectorAll(
            'button:not([disabled]), input:not([disabled]), textarea:not([disabled]), select:not([disabled]), a[href]'
        )).filter(function (node) { return node.offsetParent !== null; });
        if (!focusables.length) return;
        const first = focusables[0];
        const last = focusables[focusables.length - 1];
        if (event.shiftKey && document.activeElement === first) {
            event.preventDefault();
            last.focus();
        } else if (!event.shiftKey && document.activeElement === last) {
            event.preventDefault();
            first.focus();
        }
    }

    function bindEvents() {
        els.refreshBtn.addEventListener('click', function () {
            if (state.loadingData) return;
            loadAll({ silent: state.loaded });
        });
        els.createGroupBtn.addEventListener('click', function () { openGroupModal(null); });

        searchDebounced = GB.debounce(onSearchInput, 140);
        els.groupSearch.addEventListener('input', function () {
            syncSearchUI();
            searchDebounced();
        });
        els.groupSearch.addEventListener('keydown', function (event) {
            if (event.key === 'Escape' && els.groupSearch.value) {
                event.preventDefault();
                clearSearch();
            } else if (event.key === 'Enter') {
                if (searchDebounced && searchDebounced.cancel) searchDebounced.cancel();
                onSearchInput();
            }
        });
        els.searchClear.addEventListener('click', clearSearch);

        els.selectAll.addEventListener('change', onSelectAllChange);
        els.clearSelection.addEventListener('click', clearSelection);
        els.bulkTarget.addEventListener('change', syncSelectionBar);
        els.bulkMoveBtn.addEventListener('click', function () { onBulkClick('move'); });
        els.bulkUnassignBtn.addEventListener('click', function () { onBulkClick('unassign'); });

        els.groupsGrid.addEventListener('click', onGridClick);
        els.groupsGrid.addEventListener('change', onGridChange);
        els.gridState.addEventListener('click', onGridStateClick);
        els.inlineAlert.addEventListener('click', onBannerClick);

        els.groupForm.addEventListener('submit', submitGroupForm);
        els.groupName.addEventListener('input', function () {
            if (!els.groupNameError.hidden || !els.groupFormError.hidden) clearGroupFormErrors();
        });
        els.groupNotes.addEventListener('input', function () {
            els.groupNotesCount.textContent = els.groupNotes.value.length + ' / 200';
            if (!els.groupFormError.hidden) {
                els.groupFormError.hidden = true;
                els.groupFormError.textContent = '';
            }
        });
        els.groupCancelBtn.addEventListener('click', function () { closeGroupModal(); });
        els.groupModalClose.addEventListener('click', function () { closeGroupModal(); });
        els.groupModal.addEventListener('click', function (event) {
            if (event.target === els.groupModal) closeGroupModal();
        });
        document.addEventListener('keydown', onDocumentKeydown);

        // 与主面板/历史页共用实时桥：别处改了账号、分组或任务后自动同步，
        // 页面重新可见或兜底轮询时也会静默对账（写请求期间由 endWrite 延后）。
        GB.realtime.on('data_updated', scheduleReload);
        GB.realtime.on('update_single_account', scheduleReload);
        GB.realtime.on('connect', function () {
            if (state.lastLoadedAt && Date.now() - state.lastLoadedAt.getTime() > 15000) scheduleReload();
        });
        document.addEventListener('visibilitychange', function () {
            if (document.visibilityState === 'visible' && state.lastLoadedAt && Date.now() - state.lastLoadedAt.getTime() > 30000) scheduleReload();
        });
        setInterval(function () {
            if (!state.loaded || document.visibilityState !== 'visible' || !state.lastLoadedAt) return;
            if (Date.now() - state.lastLoadedAt.getTime() > 20000) scheduleReload();
        }, 20000);
    }

    function init() {
        [
            'refreshBtn', 'createGroupBtn', 'taskOverview', 'taskStrip', 'inlineAlert',
            'groupSearch', 'searchClear', 'groupsToolbarMeta',
            'selectionBar', 'selectAll', 'selectionCount', 'clearSelection',
            'bulkTarget', 'bulkMoveBtn', 'bulkUnassignBtn',
            'groupsGrid', 'gridState',
            'kpiAccounts', 'kpiAccountsHint', 'kpiGroups', 'kpiGroupsHint',
            'kpiGrouped', 'kpiGroupedHint', 'kpiUnassigned', 'kpiUnassignedHint',
            'groupModal', 'groupForm', 'groupModalIcon', 'groupModalTitle', 'groupModalDesc',
            'groupModalClose', 'groupName', 'groupNameError', 'groupNotes', 'groupNotesCount',
            'groupFormError', 'groupCancelBtn', 'groupSaveBtn', 'groupSaveText',
        ].forEach(function (id) { els[id] = byId(id); });

        hydrateIcons(document);
        bindEvents();
        loadAll();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
