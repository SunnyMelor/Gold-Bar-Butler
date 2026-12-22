/* 金条管家 · shared shell, icons, API helpers, dialogs and toasts. */
(function () {
    'use strict';

    const ICONS = {
        dashboard: '<rect x="3" y="3" width="7" height="7" rx="1.6"/><rect x="14" y="3" width="7" height="7" rx="1.6"/><rect x="3" y="14" width="7" height="7" rx="1.6"/><rect x="14" y="14" width="7" height="7" rx="1.6"/>',
        heart: '<path d="M20.8 4.6a5.5 5.5 0 0 0-7.8 0L12 5.7l-1-1.1a5.5 5.5 0 0 0-7.8 7.8l1 1.1L12 21l7.8-7.5 1-1.1a5.5 5.5 0 0 0 0-7.8z"/>',
        history: '<path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l3 2"/>',
        folder: '<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
        sprout: '<path d="M12 21v-8"/><path d="M12 13c0-3 2-5 5-5 0 3-2 5-5 5Z"/><path d="M12 15c0-2.2-1.5-3.8-4-3.8 0 2.2 1.5 3.8 4 3.8Z"/><path d="M7 21h10"/>',
        refresh: '<path d="M20 11a8 8 0 0 0-14.7-4L3 9"/><path d="M3 4v5h5"/><path d="M4 13a8 8 0 0 0 14.7 4L21 15"/><path d="M21 20v-5h-5"/>',
        download: '<path d="M12 3v12"/><path d="m7 10 5 5 5-5"/><path d="M5 21h14"/>',
        check: '<path d="m5 12 4.5 4.5L19 7"/>',
        checkCircle: '<circle cx="12" cy="12" r="9"/><path d="m8 12 2.7 2.7L16 9"/>',
        zap: '<path d="M13 2 4 14h7l-1 8 9-12h-7z"/>',
        pin: '<path d="M12 17v5"/><path d="M7 3h10l-1.5 6.5 3 3V17h-13v-4.5l3-3z"/>',
        trash: '<path d="M4 7h16"/><path d="M9 7V4h6v3"/><path d="M6 7l1 13h10l1-13"/><path d="M10 11v5M14 11v5"/>',
        lock: '<rect x="4" y="10" width="16" height="11" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3"/>',
        unlock: '<rect x="4" y="10" width="16" height="11" rx="2"/><path d="M8 10V7a4 4 0 0 1 7.5-2"/>',
        search: '<circle cx="11" cy="11" r="7"/><path d="m20 20-3.2-3.2"/>',
        list: '<path d="M8 6h13M8 12h13M8 18h13"/><circle cx="4" cy="6" r="1"/><circle cx="4" cy="12" r="1"/><circle cx="4" cy="18" r="1"/>',
        users: '<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/><path d="M16 3.13a4 4 0 0 1 0 7.75"/>',
        star: '<path d="m12 3 2.7 5.5 6.1.9-4.4 4.3 1 6-5.4-2.9-5.4 2.9 1-6L3.2 9.4l6.1-.9z"/>',
        clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
        alert: '<path d="M10.3 3.7 2.8 17a2 2 0 0 0 1.7 3h15a2 2 0 0 0 1.7-3L13.7 3.7a2 2 0 0 0-3.4 0Z"/><path d="M12 9v4"/><path d="M12 17h.01"/>',
        calendar: '<rect x="3" y="5" width="18" height="16" rx="2"/><path d="M16 3v4M8 3v4M3 10h18"/>',
        arrowRight: '<path d="M5 12h14"/><path d="m13 6 6 6-6 6"/>',
        copy: '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>',
        plus: '<path d="M12 5v14M5 12h14"/>',
        x: '<path d="m6 6 12 12M18 6 6 18"/>',
        info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/>',
        sparkles: '<path d="m12 3 1.4 4.1L17.5 8.5l-4.1 1.4L12 14l-1.4-4.1L6.5 8.5l4.1-1.4z"/><path d="m19 14 .8 2.2 2.2.8-2.2.8L19 20l-.8-2.2-2.2-.8 2.2-.8z"/>',
        server: '<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.5h.01M7 16.5h.01"/>',
        chevronDown: '<path d="m6 9 6 6 6-6"/>',
        chevronRight: '<path d="m9 6 6 6-6 6"/>',
        fish: '<path d="M3 12c2.4-3.4 5.2-5 8.4-5 3.2 0 5.7 1.7 7.6 5-1.9 3.3-4.4 5-7.6 5-3.2 0-6-1.6-8.4-5Z"/><circle cx="8.6" cy="11" r=".7" fill="currentColor" stroke="none"/><path d="M19 12c1.2 0 2.2-.6 3-1.7M19 12c1.2 0 2.2.6 3 1.7"/>',
        swords: '<path d="M14.5 4H20v5.5L9.5 20 4 14.5z"/><path d="m3 21 3-3"/><path d="M9.5 4H4v5.5L14.5 20l5.5-5.5z"/><path d="m21 21-3-3"/>',
        shield: '<path d="M12 3 4 6v6c0 5 3.4 7.8 8 9 4.6-1.2 8-4 8-9V6z"/>',
        edit: '<path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z"/>',
        crown: '<path d="m3 7 4.5 3L12 4l4.5 6L21 7l-2 11H5z"/><path d="M5 21h14"/>',
        gift: '<rect x="3" y="8" width="18" height="4" rx="1"/><path d="M12 8v13"/><path d="M5 12v8h14v-8"/><path d="M12 8c-3.5 0-5-1-5-2.5S8.7 3 10 4c1 1 2 4 2 4Zm0 0c3.5 0 5-1 5-2.5S15.3 3 14 4c-1 1-2 4-2 4Z"/>',
        eye: '<path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12Z"/><circle cx="12" cy="12" r="3"/>',
        ban: '<circle cx="12" cy="12" r="9"/><path d="m5.7 5.7 12.6 12.6"/>',
        clockFast: '<path d="M13 2 4 14h7l-1 8 9-12h-7z"/>',
        bell: '<path d="M18 8a6 6 0 0 0-12 0c0 7-3 7-3 9h18c0-2-3-2-3-9"/><path d="M10 21h4"/>',
        moon: '<path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z"/>',
        sun: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.42 1.42M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/>',
        github: '<path fill="currentColor" stroke="none" d="M12 .5C5.65.5.5 5.65.5 12c0 5.08 3.29 9.39 7.86 10.91.58.11.79-.25.79-.56 0-.28-.01-1.02-.02-2-3.2.7-3.88-1.54-3.88-1.54-.52-1.33-1.28-1.68-1.28-1.68-1.05-.72.08-.7.08-.7 1.16.08 1.77 1.19 1.77 1.19 1.03 1.77 2.7 1.26 3.36.96.1-.75.4-1.26.73-1.55-2.55-.29-5.23-1.28-5.23-5.7 0-1.26.45-2.29 1.19-3.1-.12-.29-.52-1.46.11-3.05 0 0 .97-.31 3.18 1.18a11.1 11.1 0 0 1 5.8 0c2.2-1.49 3.17-1.18 3.17-1.18.63 1.59.23 2.76.11 3.05.74.81 1.19 1.84 1.19 3.1 0 4.43-2.69 5.41-5.25 5.69.41.35.77 1.05.77 2.12 0 1.53-.01 2.76-.01 3.14 0 .31.21.67.8.56A11.5 11.5 0 0 0 23.5 12C23.5 5.65 18.35.5 12 .5Z"/>',
        trendingUp: '<path d="m3 17 6-6 4 4 8-8"/><path d="M15 7h6v6"/>',
        trendingDown: '<path d="m3 7 6 6 4-4 8 8"/><path d="M15 17h6v-6"/>',
        external: '<path d="M14 4h6v6"/><path d="M20 4 10 14"/><path d="M20 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1h5"/>',
        activity: '<path d="M3 12h4l2.5-7 4.8 14 2.7-7H21"/>',
        shieldCheck: '<path d="M12 3 4 6v6c0 5 3.4 7.8 8 9 4.6-1.2 8-4 8-9V6z"/><path d="m9 12 2 2 4-4"/>',
    };

    function icon(name, className) {
        const body = ICONS[name] || ICONS.info;
        return '<svg class="' + (className || '') + '" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + body + '</svg>';
    }

    function escapeHtml(value) {
        return String(value === null || value === undefined ? '' : value)
            .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
    }

    const FALLBACK_META = {
        version: '1.4.0-go',
        hero_return_days: 15,
        tasks: [
            { key: 'fishing', field: 'weekly_fishing_done', label: '钓鱼', icon: 'fish', color: '#3d9fd1' },
            { key: 'boss', field: 'weekly_boss_done', label: '周本', icon: 'swords', color: '#7f5af0' },
            { key: 'alliance', field: 'weekly_alliance_done', label: '联盟行动', icon: 'users', color: '#e45858' },
            { key: 'points', field: 'weekly_points_done', label: '周积分', icon: 'star', color: '#2cb67d' },
        ],
        nav: [
            { key: 'dashboard', href: '/', label: '主面板', icon: 'dashboard' },
            { key: 'accounts', href: '/accounts', label: '角色列表', icon: 'users' },
            { key: 'hero-return', href: '/hero-return', label: '英雄回归', icon: 'heart' },
            { key: 'history', href: '/history', label: '历史记录', icon: 'history' },
            { key: 'groups', href: '/groups', label: '分组管理', icon: 'folder' },
            { key: 'days-tracker', href: '/days-tracker', label: '萌芽计划', icon: 'sprout' },
        ],
    };

    async function api(path, options) {
        const opts = Object.assign({ cache: 'no-store' }, options || {});
        const init = Object.assign({}, opts);
        if (init.body && typeof init.body !== 'string') {
            init.headers = Object.assign({ 'Content-Type': 'application/json' }, init.headers || {});
            init.body = JSON.stringify(init.body);
        }
        delete init.cache;
        let response;
        try {
            response = await fetch(path, Object.assign({ cache: 'no-store' }, init));
        } catch (err) {
            throw new Error('无法连接到本地服务，请确认金条管家正在运行');
        }
        let payload = null;
        try { payload = await response.json(); } catch (_) { payload = null; }
        if (!response.ok) {
            const msg = payload && payload.error ? payload.error : ('请求失败（HTTP ' + response.status + '）');
            const error = new Error(msg);
            error.status = response.status;
            throw error;
        }
        return payload;
    }

    let metaPromise = null;
    function getMeta() {
        if (!metaPromise) {
            metaPromise = api('/api/meta').catch(function () { return FALLBACK_META; });
        }
        return metaPromise;
    }

    function formatNumber(value) {
        if (value === null || value === undefined || value === '') return '0';
        const num = Number(value);
        if (!isFinite(num)) return '0';
        if (Math.abs(num) >= 10000) {
            const wan = num / 10000;
            return (Number.isInteger(wan) ? String(wan) : wan.toFixed(2)) + '万';
        }
        return String(Math.round(num * 100) / 100).replace(/\.0+$/, '');
    }

    function formatExact(value) {
        const num = Number(value || 0);
        if (!isFinite(num)) return '0';
        return num.toLocaleString('zh-CN', { maximumFractionDigits: 2 });
    }

    function naturalCompare(a, b) {
        const ax = String(a || '').match(/(\d+)|(\D+)/g) || [];
        const bx = String(b || '').match(/(\d+)|(\D+)/g) || [];
        const len = Math.max(ax.length, bx.length);
        for (let i = 0; i < len; i++) {
            const x = ax[i] || '';
            const y = bx[i] || '';
            if (x === y) continue;
            const xn = /^\d+$/.test(x);
            const yn = /^\d+$/.test(y);
            if (xn && yn) {
                const diff = parseInt(x, 10) - parseInt(y, 10);
                if (diff !== 0) return diff;
            }
            const cmp = x.localeCompare(y, 'zh-CN', { numeric: false });
            if (cmp !== 0) return cmp;
        }
        return 0;
    }

    function parseBeijing(text) {
        if (!text) return null;
        if (text instanceof Date) return text;
        const raw = String(text).trim();
        if (/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(raw)) {
            return new Date(raw.replace(' ', 'T') + '+08:00');
        }
        const d = new Date(raw);
        return isNaN(d.getTime()) ? null : d;
    }

    function timeAgo(text) {
        const d = parseBeijing(text);
        if (!d) return '';
        const diff = Date.now() - d.getTime();
        if (diff < 0) return '刚刚';
        const mins = Math.floor(diff / 60000);
        if (mins < 1) return '刚刚';
        if (mins < 60) return mins + ' 分钟前';
        const hours = Math.floor(mins / 60);
        if (hours < 24) return hours + ' 小时前';
        const days = Math.floor(hours / 24);
        if (days < 30) return days + ' 天前';
        return shortDate(text);
    }

    function shortDate(text) {
        if (!text) return '';
        const s = String(text);
        return s.length >= 16 ? s.slice(5, 16) : s;
    }

    function fullDate(text) {
        if (!text) return '—';
        return String(text);
    }

    function formatCountdown(seconds) {
        let s = Math.max(0, Math.floor(Number(seconds) || 0));
        const days = Math.floor(s / 86400);
        s -= days * 86400;
        const hours = Math.floor(s / 3600);
        s -= hours * 3600;
        const mins = Math.floor(s / 60);
        if (days > 0) return days + ' 天 ' + hours + ' 小时';
        if (hours > 0) return hours + ' 小时 ' + mins + ' 分';
        if (mins > 0) return mins + ' 分 ' + (s % 60) + ' 秒';
        return (s % 60) + ' 秒';
    }

    function formatCountdownShort(seconds) {
        let s = Math.max(0, Math.floor(Number(seconds) || 0));
        const days = Math.floor(s / 86400);
        s -= days * 86400;
        const hours = Math.floor(s / 3600);
        const mins = Math.floor((s - hours * 3600) / 60);
        if (days > 0) return days + '天' + hours + '小时';
        if (hours > 0) return hours + '小时' + mins + '分';
        return Math.max(1, mins) + '分钟';
    }

    /* ---------- Manual hero-return progress ---------- */
    // startedAt is the manual "卡英雄回归" start timestamp. Elapsed/remaining
    // day counts are derived in Beijing time from the real elapsed duration:
    //  - 15 days offline → ready to log in (卡完回归)
    //  - hero-return activation then lasts 7 days
    function heroReturnInfo(account, offlineDays, activeDays) {
        const offline = Math.max(1, Number(offlineDays) || 15);
        const active = Math.max(1, Number(activeDays) || 7);
        const raw = account && account.hero_return_started_at;
        const start = raw ? parseBeijing(raw) : null;
        if (!start) {
            return {
                active: false, phase: 'idle', startedAt: '', startDate: null, readyAt: null,
                offlineDays: offline, activeDays: active, elapsedDays: 0, remainingDays: offline,
                progress: 0, remainingMs: offline * 86400000, elapsedMs: 0, ready: false,
            };
        }
        const dayMs = 86400000;
        const nowMs = Date.now();
        const elapsedMs = Math.max(0, nowMs - start.getTime());
        const elapsedDays = Math.floor(elapsedMs / dayMs);
        const remainingMs = Math.max(0, offline * dayMs - elapsedMs);
        const remainingDays = Math.ceil(remainingMs / dayMs);
        const ready = remainingMs <= 0;
        const progress = Math.max(0, Math.min(100, elapsedMs / (offline * dayMs) * 100));
        return {
            active: true,
            phase: ready ? 'ready' : 'counting',
            startedAt: String(raw),
            startDate: start,
            readyAt: new Date(start.getTime() + offline * dayMs),
            offlineDays: offline,
            activeDays: active,
            elapsedDays: elapsedDays,
            remainingDays: remainingDays,
            progress: progress,
            remainingMs: remainingMs,
            elapsedMs: elapsedMs,
            ready: ready,
        };
    }

    // Format a Date/timestamp in Beijing wall clock as "YYYY-MM-DD HH:mm".
    function beijingDateTime(value) {
        const d = parseBeijing(value);
        if (!d) return '';
        try {
            const parts = new Intl.DateTimeFormat('zh-CN', {
                timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
                hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
            }).formatToParts(d);
            const map = {};
            parts.forEach(function (p) { map[p.type] = p.value; });
            return map.year + '-' + map.month + '-' + map.day + ' ' + map.hour + ':' + map.minute;
        } catch (_) {
            const pad = function (n) { return String(n).padStart(2, '0'); };
            return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + ' ' + pad(d.getHours()) + ':' + pad(d.getMinutes());
        }
    }

    function debounce(fn, wait) {
        let timer = null;
        function wrapped() {
            const args = arguments;
            clearTimeout(timer);
            timer = setTimeout(function () { fn.apply(null, args); }, wait);
        }
        wrapped.cancel = function () { clearTimeout(timer); };
        return wrapped;
    }

    /* ---------- Toasts ---------- */
    function toastRoot() {
        let root = document.getElementById('toast-root');
        if (!root) {
            root = document.createElement('div');
            root.id = 'toast-root';
            root.className = 'toast-wrap';
            document.body.appendChild(root);
        }
        return root;
    }

    function toast(message, type, options) {
        const opts = options || {};
        const kind = type || 'info';
        const node = document.createElement('div');
        node.className = 'toast toast--' + kind;
        node.setAttribute('role', 'status');
        const iconName = kind === 'success' ? 'checkCircle' : kind === 'error' ? 'alert' : kind === 'warning' ? 'alert' : 'info';
        node.innerHTML = icon(iconName) + '<div class="toast__body"></div>';
        const body = node.querySelector('.toast__body');
        if (opts.title) {
            const strong = document.createElement('strong');
            strong.textContent = opts.title;
            body.appendChild(strong);
            body.appendChild(document.createElement('br'));
        }
        body.appendChild(document.createTextNode(String(message)));
        toastRoot().appendChild(node);
        const duration = opts.duration || (kind === 'error' ? 5200 : 3200);
        setTimeout(function () {
            node.classList.add('is-leaving');
            setTimeout(function () { node.remove(); }, 220);
        }, duration);
        return node;
    }

    /* ---------- Confirm dialog ---------- */
    function confirmDialog(options) {
        const opts = options || {};
        return new Promise(function (resolve) {
            let overlay = document.getElementById('gb-confirm');
            if (overlay) overlay.remove();
            overlay = document.createElement('div');
            overlay.id = 'gb-confirm';
            overlay.className = 'modal-backdrop is-open';
            const danger = !!opts.danger;
            overlay.innerHTML =
                '<div class="modal" role="dialog" aria-modal="true" aria-labelledby="gb-confirm-title">' +
                    '<div class="modal__head">' +
                        '<div class="modal__icon ' + (danger ? 'is-danger' : '') + '">' + icon(danger ? 'alert' : 'info') + '</div>' +
                        '<div><h3 class="modal__title" id="gb-confirm-title"></h3><p class="modal__desc"></p></div>' +
                    '</div>' +
                    '<div class="modal__foot">' +
                        '<button type="button" class="btn btn-outline" data-action="cancel">' + escapeHtml(opts.cancelText || '取消') + '</button>' +
                        '<button type="button" class="btn ' + (danger ? 'btn-danger' : 'btn-primary') + '" data-action="confirm">' + escapeHtml(opts.confirmText || '确定') + '</button>' +
                    '</div>' +
                '</div>';
            overlay.querySelector('.modal__title').textContent = opts.title || '请确认';
            overlay.querySelector('.modal__desc').textContent = opts.message || '';
            let done = false;
            function finish(value) {
                if (done) return;
                done = true;
                document.removeEventListener('keydown', onKey);
                overlay.remove();
                resolve(value);
            }
            function onKey(e) { if (e.key === 'Escape') finish(false); }
            overlay.addEventListener('click', function (e) {
                if (e.target === overlay || e.target.closest('[data-action="cancel"]')) finish(false);
                if (e.target.closest('[data-action="confirm"]')) finish(true);
            });
            document.addEventListener('keydown', onKey);
            document.body.appendChild(overlay);
            const confirmBtn = overlay.querySelector('[data-action="confirm"]');
            if (confirmBtn) confirmBtn.focus();
        });
    }

    async function copyText(text) {
        try {
            if (navigator.clipboard && window.isSecureContext) {
                await navigator.clipboard.writeText(text);
                return true;
            }
        } catch (_) { /* fall through */ }
        try {
            const ta = document.createElement('textarea');
            ta.value = text;
            ta.style.position = 'fixed';
            ta.style.opacity = '0';
            document.body.appendChild(ta);
            ta.select();
            const ok = document.execCommand('copy');
            ta.remove();
            return ok;
        } catch (_) { return false; }
    }

    /* ---------- Merged servers (合区) registry & details ---------- */
    function serverInfo(server) {
        const name = String(server == null ? '' : server).trim() || '未知服务器';
        const reg = window.GB_SERVER_MERGES;
        let cluster = null;
        if (reg && reg.index && reg.index[name] && Array.isArray(reg.clusters)) {
            cluster = reg.clusters.find(function (c) { return c && c.id === reg.index[name]; }) || null;
        }
        const members = cluster && Array.isArray(cluster.members) ? cluster.members : [name];
        return { server: name, cluster: cluster, merged: members.length > 1, members: members, count: members.length };
    }

    function presentServersNow() {
        return Array.isArray(window.GB_ACCOUNT_SERVERS)
            ? window.GB_ACCOUNT_SERVERS.filter(function (s) { return !!s; })
            : [];
    }

    let serverModalState = { mode: 'directory', server: '', query: '', present: [] };

    function serverChipHtml(name, opts) {
        opts = opts || {};
        return '<button type="button" class="server-chip' + (opts.current ? ' is-current' : '') + (opts.mine ? ' is-mine' : '') +
            '" data-server-info="' + escapeHtml(name) + '" title="查看 ' + escapeHtml(name) + ' 的合区详情">' +
            '<span>' + escapeHtml(name) + '</span>' +
            (opts.current ? '<span class="server-chip__tag">当前</span>' : '') +
            (opts.mine && !opts.current ? '<span class="server-chip__tag is-mine">我的</span>' : '') +
            '</button>';
    }

    function serverDirCardHtml(c, presentSet, query) {
        const mineMembers = c.members.filter(function (m) { return presentSet.has(m); });
        const isMine = mineMembers.length > 0;
        const title = isMine ? mineMembers.join(' / ') : (c.title || c.members[0]);
        const open = query ? ' open' : (isMine ? ' open' : '');
        const dates = (c.dates || [c.date]).join(' / ');
        return '<details class="server-cluster' + (isMine ? ' is-mine' : '') + '" data-cluster-id="' + escapeHtml(c.id) + '"' + open + '>' +
            '<summary class="server-cluster__summary">' +
                '<span class="server-cluster__chev" aria-hidden="true">' + icon('chevronRight') + '</span>' +
                '<span class="server-cluster__title">' + escapeHtml(title) + '</span>' +
                (isMine ? '<span class="badge badge--green server-cluster__mine">我的账号</span>' : '') +
                '<span class="badge badge--gold">合区 ' + c.members.length + ' 区</span>' +
                '<span class="server-cluster__date">' + escapeHtml(c.date) + '</span>' +
                '<span class="server-cluster__count">' + c.members.length + ' 个服务器</span>' +
            '</summary>' +
            '<div class="server-cluster__body">' +
                '<div class="server-cluster__facts"><span>最近互通 <strong>' + escapeHtml(c.date) + '</strong></span>' +
                    '<span>历次公告 ' + escapeHtml(dates) + '</span><span>' + escapeHtml(c.mode || '经典服') + '</span></div>' +
                '<div class="server-chip-grid">' + c.members.map(function (m) {
                    return serverChipHtml(m, { mine: presentSet.has(m) });
                }).join('') + '</div>' +
            '</div>' +
        '</details>';
    }

    function renderServerDirectoryList() {
        const reg = window.GB_SERVER_MERGES || { clusters: [], clusterCount: 0, serverCount: 0 };
        const listEl = document.getElementById('serverDirList');
        const metaEl = document.getElementById('serverDirMeta');
        if (!listEl) return;
        const q = String(serverModalState.query || '').trim();
        const presentSet = new Set(serverModalState.present || []);
        let list = (reg.clusters || []).slice();
        if (q) {
            list = list.filter(function (c) {
                return c.members.some(function (m) { return m.indexOf(q) !== -1; }) || (c.title && c.title.indexOf(q) !== -1);
            });
        }
        const hasMine = function (c) { return c.members.some(function (m) { return presentSet.has(m); }); };
        const mineCount = list.filter(hasMine).length;
        list.sort(function (a, b) { return (hasMine(b) ? 1 : 0) - (hasMine(a) ? 1 : 0); });
        if (metaEl) {
            if (q) {
                const servers = list.reduce(function (n, c) { return n + c.members.length; }, 0);
                metaEl.textContent = '搜索「' + q + '」：找到 ' + list.length + ' 组合区' + (list.length ? ' · ' + servers + ' 个服务器' : '');
            } else {
                metaEl.textContent = '共 ' + (reg.clusterCount || list.length) + ' 组合区 · ' + (reg.serverCount || 0) + ' 个服务器' +
                    (mineCount ? ' · 你的账号在 ' + mineCount + ' 组合区' : '');
            }
        }
        if (!list.length) {
            listEl.innerHTML = '<div class="server-dir__empty">' + icon('search') +
                '<strong>没有找到包含「' + escapeHtml(q) + '」的合区</strong>' +
                '<span>可能尚未合区，或属于未收录的公告轮次/简单生存专服。可清空搜索后浏览全部名单。</span></div>';
            return;
        }
        listEl.innerHTML = list.map(function (c) { return serverDirCardHtml(c, presentSet, q); }).join('');
    }

    function serverDirectoryHtml() {
        const reg = window.GB_SERVER_MERGES || { clusterCount: 0, serverCount: 0 };
        return '<div class="modal__head">' +
                '<div class="modal__icon is-gold">' + icon('server') + '</div>' +
                '<div class="grow"><h3 class="modal__title" id="gb-server-modal-title">明日之后 · 合区名单</h3>' +
                '<p class="modal__desc">按已收录的经典服互通公告整理：' + (reg.clusterCount || 0) + ' 组合区、' + (reg.serverCount || 0) + ' 个服务器。点击任意区服可查看它所在的合成大区。</p></div>' +
                '<button type="button" class="icon-btn" data-server-close aria-label="关闭" title="关闭">' + icon('x') + '</button>' +
            '</div>' +
            '<div class="server-modal__body">' +
                '<div class="server-dir">' +
                    '<div class="server-search"><span class="server-search__icon">' + icon('search') + '</span>' +
                        '<input class="input server-search__input" id="serverDirSearch" type="search" autocomplete="off" spellcheck="false" placeholder="搜索服务器名，例如：学神附体、明月之后、焕新启程" aria-label="搜索合区服务器" value="' + escapeHtml(serverModalState.query || '') + '">' +
                    '</div>' +
                    '<div class="server-dir__meta" id="serverDirMeta"></div>' +
                    '<div class="server-dir__list" id="serverDirList"></div>' +
                '</div>' +
            '</div>' +
            '<div class="modal__foot server-modal__foot">' +
                '<span class="server-modal__source">来源：' + escapeHtml((window.GB_SERVER_MERGES && window.GB_SERVER_MERGES.coverage) || '经典服互通公告') + '（截图人工核对）· 更早轮次及简单生存专服未完全收录</span>' +
                '<button type="button" class="btn btn-primary" data-server-close>关闭</button>' +
            '</div>';
    }

    function serverDetailHtml(server) {
        const info = serverInfo(server);
        const presentSet = new Set(serverModalState.present || []);
        let body;
        if (!info.cluster) {
            body = '<div class="server-detail">' +
                '<div class="server-detail__hero">' +
                    '<div class="server-detail__kicker">' + icon('server') + '当前服务器</div>' +
                    '<div class="server-detail__name-row"><strong>' + escapeHtml(info.server) + '</strong>' +
                        '<span class="badge badge--gray">未收录合区</span></div>' +
                    '<p>在已收录的经典服互通公告里，没有找到这个服务器的合区记录。</p>' +
                '</div>' +
                '<div class="server-detail__unknown">' + icon('info') +
                    '<div><strong>可能的原因</strong><span>该服尚未合区；属于简单生存专服；或者属于更早年份、未出现在已收录公告中的合区。建议在游戏登录界面「找回」或官方合区查询中核对。</span></div>' +
                '</div>' +
                serverDetailNoteHtml() +
            '</div>';
        } else {
            const c = info.cluster;
            const mine = c.members.filter(function (m) { return presentSet.has(m); });
            body = '<div class="server-detail">' +
                '<div class="server-detail__hero">' +
                    '<div class="server-detail__kicker">' + icon('server') + '当前服务器</div>' +
                    '<div class="server-detail__name-row"><strong>' + escapeHtml(info.server) + '</strong>' +
                        '<span class="badge badge--green">已合区 · ' + c.members.length + ' 区</span></div>' +
                    '<p>该服务器属于同一个合成大区。互通后角色不变，仍从原来的服务器入口登录；下面 <strong>' + c.members.length + '</strong> 个服务器已数据互通。</p>' +
                '</div>' +
                '<div class="server-detail__facts">' +
                    '<span><b>最近互通</b>' + escapeHtml(c.date) + '</span>' +
                    '<span><b>历次公告</b>' + escapeHtml((c.dates || [c.date]).join(' / ')) + '</span>' +
                    '<span><b>分区</b>' + escapeHtml(c.mode || '经典服') + '</span>' +
                '</div>' +
                (mine.length ? '<div class="server-detail__mine">' + icon('checkCircle') +
                    '<span>你的账号位于同合区的 <strong>' + mine.length + '</strong> 个服务器：' + escapeHtml(mine.join('、')) +
                    '（已合并显示在同一个文件夹）</span></div>' : '') +
                '<div class="server-detail__section"><h4>合成大区 <span>' + c.members.length + ' 个服务器</span></h4>' +
                    '<div class="server-chip-grid">' + c.members.map(function (m) {
                        return serverChipHtml(m, { current: m === info.server, mine: presentSet.has(m) });
                    }).join('') + '</div>' +
                '</div>' +
                serverDetailNoteHtml() +
            '</div>';
        }
        return '<div class="modal__head">' +
                '<div class="modal__icon is-gold">' + icon('server') + '</div>' +
                '<div class="grow"><h3 class="modal__title" id="gb-server-modal-title">合区详情</h3>' +
                '<p class="modal__desc">当前服务器：<strong>' + escapeHtml(info.server) + '</strong> · 点击下方任一区服可切换查看。</p></div>' +
                '<button type="button" class="icon-btn" data-server-close aria-label="关闭" title="关闭">' + icon('x') + '</button>' +
            '</div>' +
            '<div class="server-modal__body">' + body + '</div>' +
            '<div class="modal__foot server-modal__foot">' +
                '<button type="button" class="btn btn-outline" data-server-view-all>' + icon('list') + '查看全部合区名单</button>' +
                '<button type="button" class="btn btn-primary" data-server-close>关闭</button>' +
            '</div>';
    }

    function serverDetailNoteHtml() {
        return '<p class="server-detail__note">' + icon('info') +
            '<span>合区名单按 ' + escapeHtml((window.GB_SERVER_MERGES && window.GB_SERVER_MERGES.coverage) || '经典服互通公告') + ' 整理。更早年份且未在这些公告出现的合区、简单生存专服未完全纳入；最终归属以游戏内登录界面「找回」/官方查询为准。</span></p>';
    }

    /* ---------- 查询区服：角色 + 服务器 → 全部合成大区 ---------- */
    function lookupAccountList() {
        return Array.isArray(window.GB_ACCOUNT_DATA)
            ? window.GB_ACCOUNT_DATA.filter(function (a) { return a && a.name; })
            : [];
    }

    function lookupServerNames() {
        const reg = window.GB_SERVER_MERGES;
        const set = new Set();
        if (reg && Array.isArray(reg.clusters)) {
            reg.clusters.forEach(function (c) { (c.members || []).forEach(function (m) { set.add(m); }); });
        }
        lookupAccountList().forEach(function (a) { if (a.server) set.add(a.server); });
        return Array.from(set);
    }

    function serverLookupHtml() {
        const accounts = lookupAccountList().slice().sort(function (a, b) { return naturalCompare(a.name, b.name); });
        const servers = lookupServerNames();
        return '<div class="modal__head">' +
                '<div class="modal__icon is-gold">' + icon('search') + '</div>' +
                '<div class="grow"><h3 class="modal__title" id="gb-server-modal-title">查询区服</h3>' +
                '<p class="modal__desc">输入角色和服务器，查询它所属的<strong>全部合成大区</strong>。角色名可用本机账号自动带出当前服务器；只填服务器也可以查询。</p></div>' +
                '<button type="button" class="icon-btn" data-server-close aria-label="关闭" title="关闭">' + icon('x') + '</button>' +
            '</div>' +
            '<div class="server-modal__body">' +
                '<div class="server-lookup">' +
                    '<div class="server-lookup__intro">' + icon('info') +
                        '<span>当前服务器保持原样显示；这里查出的是互通后同属一个大区的所有服务器。</span></div>' +
                    '<div class="server-lookup__form">' +
                        '<label class="server-lookup__field"><span>角色名</span>' +
                            '<input class="input" id="lookupChar" list="lookupCharList" autocomplete="off" spellcheck="false" placeholder="输入角色名（可用本机账号）" aria-label="角色名"></label>' +
                        '<label class="server-lookup__field"><span>服务器</span>' +
                            '<input class="input" id="lookupServer" list="lookupServerList" autocomplete="off" spellcheck="false" placeholder="如：学神附体、棕榈海滩" aria-label="服务器"></label>' +
                        '<button type="button" class="btn btn-primary server-lookup__submit" data-server-lookup-submit>' + icon('search') + '查询合成大区</button>' +
                    '</div>' +
                    '<datalist id="lookupCharList">' + accounts.map(function (a) { return '<option value="' + escapeHtml(a.name) + '"></option>'; }).join('') + '</datalist>' +
                    '<datalist id="lookupServerList">' + servers.map(function (s) { return '<option value="' + escapeHtml(s) + '"></option>'; }).join('') + '</datalist>' +
                    '<div id="serverLookupResult" class="server-lookup__result">' +
                        '<div class="server-lookup__hint">' + icon('search') +
                            '<span>输入角色和/或服务器后点「查询合成大区」。例如：选择一个本机角色，会自动带出它当前的服务器并列出同属 8 区合区的全部服务器；只输入「棕榈海滩」→ 莫托里区 / 棕榈海滩 / 安布里城。</span></div>' +
                    '</div>' +
                '</div>' +
            '</div>' +
            '<div class="modal__foot server-modal__foot">' +
                '<button type="button" class="btn btn-outline" data-server-view-all>' + icon('list') + '查看全部合区名单</button>' +
                '<button type="button" class="btn btn-primary" data-server-close>关闭</button>' +
            '</div>';
    }

    function submitServerLookup() {
        const charEl = document.getElementById('lookupChar');
        const serverEl = document.getElementById('lookupServer');
        const resEl = document.getElementById('serverLookupResult');
        if (!resEl) return;
        const char = charEl ? String(charEl.value || '').trim() : '';
        const typedServer = serverEl ? String(serverEl.value || '').trim() : '';
        const accounts = lookupAccountList();
        let matched = null;
        if (char) {
            matched = accounts.find(function (a) { return a.name === char; }) || null;
            if (!matched) {
                const partial = accounts.filter(function (a) { return a.name.indexOf(char) !== -1; });
                if (partial.length === 1) matched = partial[0];
            }
        }
        if (!char && !typedServer) {
            resEl.innerHTML = '<div class="server-lookup__error">' + icon('alert') + '<span>请先输入角色名和服务器（至少填服务器）。</span></div>';
            if (charEl) charEl.focus();
            return;
        }
        let server = matched ? matched.server : typedServer;
        if (!server) {
            resEl.innerHTML = '<div class="server-lookup__error">' + icon('alert') + '<span>本机账号里没有找到角色「' + escapeHtml(char) + '」，请填写服务器后再查询（或检查角色名拼写）。</span></div>';
            if (serverEl) serverEl.focus();
            return;
        }
        if (matched && serverEl && !typedServer) { serverEl.value = matched.server; serverEl.dataset.auto = '1'; }
        const info = serverInfo(server);
        const notes = [];
        if (char && !matched) notes.push('本机账号中未找到角色「' + char + '」，已按服务器「' + server + '」查询。');
        if (matched && char && matched.name !== char) notes.push('按角色名匹配到本机角色「' + matched.name + '」。');
        if (matched && typedServer && typedServer !== matched.server) notes.push('角色「' + matched.name + '」在本机记录中的当前服务器是「' + matched.server + '」，已按角色记录查询；如果想查「' + typedServer + '」，请清空角色名后只填服务器再查。');
        const noteHtml = notes.length ? '<div class="server-lookup__note">' + icon('info') + '<div>' + notes.map(function (n) { return '<span>' + escapeHtml(n) + '</span>'; }).join('') + '</div></div>' : '';
        const presentSet = new Set(presentServersNow());
        if (!info.cluster) {
            resEl.innerHTML = noteHtml + '<div class="server-detail">' +
                '<div class="server-detail__hero"><div class="server-detail__kicker">' + icon('server') + '查询结果</div>' +
                    '<div class="server-detail__name-row"><strong>' + escapeHtml(server) + '</strong><span class="badge badge--gray">未收录合区</span></div>' +
                    '<p>' + (matched ? '角色 <strong>' + escapeHtml(matched.name) + '</strong> · ' : '') + '当前服务器 <strong>' + escapeHtml(server) + '</strong>：在已收录的合区名单中没有找到其合区记录。</p></div>' +
                '<div class="server-detail__unknown">' + icon('info') + '<div><strong>可能的原因</strong><span>该服尚未合区；属于简单生存专服；或者属于更早年份/本轮尚未录完的公告轮次。可以到「合区名单」查看已收录范围。</span></div></div>' +
                serverDetailNoteHtml() + '</div>';
            return;
        }
        const c = info.cluster;
        resEl.innerHTML = noteHtml + '<div class="server-detail">' +
            '<div class="server-detail__hero"><div class="server-detail__kicker">' + icon('server') + '查询结果</div>' +
                '<div class="server-detail__name-row"><strong>' + escapeHtml(server) + '</strong><span class="badge badge--green">已合区 · ' + info.count + ' 区</span></div>' +
                '<p>' + (matched ? '角色 <strong>' + escapeHtml(matched.name) + '</strong> · ' : '') + '当前服务器 <strong>' + escapeHtml(server) + '</strong> 所属的合成大区共 <strong>' + info.count + '</strong> 个服务器：</p></div>' +
            '<div class="server-detail__facts"><span><b>最近互通</b>' + escapeHtml(c.date) + '</span><span><b>历次公告</b>' + escapeHtml((c.dates || [c.date]).join(' / ')) + '</span><span><b>分区</b>' + escapeHtml(c.mode || '经典服') + '</span></div>' +
            '<div class="server-detail__section"><h4>全部合成大区 <span>' + info.count + ' 个服务器</span></h4>' +
                '<div class="server-chip-grid">' + c.members.map(function (m) {
                    return serverChipHtml(m, { current: m === server, mine: presentSet.has(m) });
                }).join('') + '</div></div>' +
            serverDetailNoteHtml() + '</div>';
    }

    function openServerLookup() {
        serverModalState = { mode: 'lookup', server: '', query: '', present: presentServersNow() };
        const overlay = ensureServerModal();
        const content = document.getElementById('gb-server-modal-content');
        content.innerHTML = serverLookupHtml();
        overlay.classList.add('is-open');
        document.body.classList.add('modal-open');
        setTimeout(function () {
            const input = document.getElementById('lookupChar');
            if (input) input.focus();
        }, 40);
    }

    function ensureServerModal() {
        let overlay = document.getElementById('gb-server-modal');
        if (overlay) return overlay;
        overlay = document.createElement('div');
        overlay.id = 'gb-server-modal';
        overlay.className = 'modal-backdrop';
        overlay.innerHTML = '<div class="modal modal-server" role="dialog" aria-modal="true" aria-labelledby="gb-server-modal-title"><div id="gb-server-modal-content"></div></div>';
        document.body.appendChild(overlay);
        overlay.addEventListener('click', function (e) {
            if (e.target === overlay || (e.target.closest && e.target.closest('[data-server-close]'))) { closeServerModal(); return; }
            if (e.target.closest && e.target.closest('[data-server-lookup-submit]')) { submitServerLookup(); return; }
            if (e.target.closest && e.target.closest('[data-server-view-all]')) {
                openServerDirectory({ presentServers: serverModalState.present });
            }
        });
        overlay.addEventListener('input', function (e) {
            if (e.target && e.target.id === 'serverDirSearch') {
                serverModalState.query = e.target.value || '';
                renderServerDirectoryList();
                return;
            }
            if (e.target && e.target.id === 'lookupChar') {
                const name = String(e.target.value || '').trim();
                const acc = lookupAccountList().find(function (a) { return a.name === name; });
                const serverEl = document.getElementById('lookupServer');
                if (acc && serverEl && (!serverEl.value || serverEl.dataset.auto === '1')) {
                    serverEl.value = acc.server || '';
                    serverEl.dataset.auto = '1';
                }
            }
            if (e.target && e.target.id === 'lookupServer') {
                e.target.dataset.auto = String(e.target.value || '').trim() ? '0' : '1';
            }
        });
        overlay.addEventListener('keydown', function (e) {
            if (e.key === 'Enter' && e.target && (e.target.id === 'lookupChar' || e.target.id === 'lookupServer')) {
                e.preventDefault();
                submitServerLookup();
            }
        });
        return overlay;
    }

    function openServerInfo(server) {
        const name = String(server || '').trim();
        if (!name) return;
        serverModalState = { mode: 'detail', server: name, query: '', present: presentServersNow() };
        const overlay = ensureServerModal();
        const content = document.getElementById('gb-server-modal-content');
        content.innerHTML = serverDetailHtml(name);
        overlay.classList.add('is-open');
        document.body.classList.add('modal-open');
        const closeBtn = overlay.querySelector('[data-server-close]');
        if (closeBtn) setTimeout(function () { closeBtn.focus(); }, 30);
    }

    function openServerDirectory(opts) {
        opts = opts || {};
        const present = Array.isArray(opts.presentServers) ? opts.presentServers : presentServersNow();
        serverModalState = { mode: 'directory', server: '', query: '', present: present };
        const overlay = ensureServerModal();
        const content = document.getElementById('gb-server-modal-content');
        content.innerHTML = serverDirectoryHtml();
        overlay.classList.add('is-open');
        document.body.classList.add('modal-open');
        renderServerDirectoryList();
        setTimeout(function () {
            const input = document.getElementById('serverDirSearch');
            if (input) input.focus();
        }, 40);
    }

    function closeServerModal() {
        const overlay = document.getElementById('gb-server-modal');
        if (overlay) overlay.classList.remove('is-open');
        document.body.classList.remove('modal-open');
    }

    function bindServerUi() {
        if (window.__gbServerUiBound) return;
        window.__gbServerUiBound = true;
        document.addEventListener('click', function (e) {
            if (!e.target || !e.target.closest) return;
            const infoEl = e.target.closest('[data-server-info]');
            if (infoEl) {
                e.preventDefault();
                openServerInfo(infoEl.getAttribute('data-server-info'));
                return;
            }
            const dirEl = e.target.closest('[data-server-directory]');
            if (dirEl) {
                e.preventDefault();
                openServerDirectory({});
                return;
            }
            const lookupEl = e.target.closest('[data-server-lookup]');
            if (lookupEl) {
                e.preventDefault();
                openServerLookup();
            }
        });
        document.addEventListener('keydown', function (e) {
            if (e.key === 'Escape') {
                const overlay = document.getElementById('gb-server-modal');
                if (overlay && overlay.classList.contains('is-open')) closeServerModal();
            }
        });
    }

    /* ---------- Sidebar / service status ---------- */
    let currentMeta = FALLBACK_META;
    let heroBadge = 0;

    /* ---------- Theme (dark by default; remembered in localStorage) ---------- */
    function currentTheme() {
        return document.documentElement.getAttribute('data-theme') === 'light' ? 'light' : 'dark';
    }

    function syncThemeSwitch() {
        const btn = document.getElementById('themeSwitch');
        if (!btn) return;
        const dark = currentTheme() === 'dark';
        btn.setAttribute('aria-checked', dark ? 'true' : 'false');
        btn.setAttribute('aria-label', dark ? '当前为黑夜模式，点击切换为浅色模式' : '当前为浅色模式，点击切换为黑夜模式');
        btn.title = dark ? '当前：黑夜模式 · 点击切换为浅色' : '当前：浅色模式 · 点击切换为黑夜';
        const iconEl = btn.querySelector('.theme-switch__icon');
        if (iconEl) iconEl.innerHTML = icon(dark ? 'moon' : 'sun');
        const stateEl = btn.querySelector('.theme-switch__state');
        if (stateEl) stateEl.textContent = dark ? '已开启' : '已关闭';
    }

    function setTheme(theme, persist) {
        const next = theme === 'light' ? 'light' : 'dark';
        document.documentElement.setAttribute('data-theme', next);
        if (persist !== false) {
            try { localStorage.setItem('gb_theme', next); } catch (_) { /* ignore */ }
        }
        syncThemeSwitch();
        return next;
    }

    function setupThemeSwitch() {
        const foot = document.querySelector('.sidebar__foot');
        if (!foot) return;
        let btn = document.getElementById('themeSwitch');
        if (!btn) {
            btn = document.createElement('button');
            btn.type = 'button';
            btn.id = 'themeSwitch';
            btn.className = 'theme-switch';
            btn.setAttribute('role', 'switch');
            btn.innerHTML = '<span class="theme-switch__icon" aria-hidden="true"></span>' +
                '<span class="theme-switch__label">黑夜模式</span>' +
                '<span class="theme-switch__state" aria-hidden="true"></span>' +
                '<span class="theme-switch__track" aria-hidden="true"></span>';
            btn.addEventListener('click', function () {
                setTheme(currentTheme() === 'dark' ? 'light' : 'dark', true);
            });
            foot.insertBefore(btn, foot.firstChild);
        }
        syncThemeSwitch();
    }

    function normalizePath(p) {
        let path = p || '/';
        if (path.length > 1 && path.endsWith('/')) path = path.slice(0, -1);
        return path === '/index.html' ? '/' : path;
    }

    function renderNav(items) {
        const nav = document.getElementById('app-nav');
        if (!nav) return;
        const here = normalizePath(location.pathname);
        const list = (items && items.length ? items : FALLBACK_META.nav);
        nav.innerHTML = '<div class="side-label">工作台</div>' + list.map(function (item) {
            const active = here === normalizePath(item.href);
            const badge = item.key === 'hero-return'
                ? '<span class="side-link__badge' + (heroBadge > 0 ? '' : ' hidden') + '" data-hero-badge>' + heroBadge + '</span>'
                : '';
            return '<a class="side-link' + (active ? ' is-active' : '') + '" href="' + escapeHtml(item.href) + '"' + (active ? ' aria-current="page"' : '') + '>' +
                icon(item.icon || 'info') + '<span>' + escapeHtml(item.label) + '</span>' + badge + '</a>';
        }).join('');
    }

    function setHeroBadge(count, options) {
        heroBadge = Math.max(0, Number(count) || 0);
        const badge = document.querySelector('[data-hero-badge]');
        if (!badge) return;
        if (heroBadge > 0) {
            badge.textContent = String(heroBadge);
            badge.classList.remove('hidden');
                badge.title = heroBadge + ' 个角色正在卡英雄回归';
        } else {
            badge.classList.add('hidden');
        }
    }

    async function checkService() {
        const pill = document.getElementById('servicePill');
        const text = document.getElementById('serviceText');
        if (!pill) return;
        try {
            const res = await fetch('/api/status', { cache: 'no-store' });
            if (!res.ok) throw new Error('bad status');
            pill.classList.remove('is-offline');
            if (text) text.textContent = '本地服务运行中';
        } catch (_) {
            pill.classList.add('is-offline');
            if (text) text.textContent = '本地服务未连接';
        }
    }

    async function initShell() {
        bindServerUi();
        document.querySelectorAll('[data-icon]').forEach(function (el) {
            if (!el.querySelector('svg')) el.innerHTML = icon(el.dataset.icon);
        });
        setupThemeSwitch();
        const meta = await getMeta();
        if (meta) currentMeta = meta;
        renderNav(currentMeta.nav);
        checkService();
        setInterval(checkService, 30000);
        // Manual hero-return badge is useful on every page; keep it out of the
        // critical path. Only the manual start/stop field counts now.
        api('/api/accounts').then(function (list) {
            const n = Array.isArray(list) ? list.filter(function (a) { return !!(a && a.hero_return_started_at); }).length : 0;
            setHeroBadge(n);
        }).catch(function () { /* non-critical */ });
    }

    /* ---------- Realtime bridge (local Socket.IO shim over SSE) ---------- */
    const realtimeHandlers = {};
    let realtimeSocket = null;
    const REALTIME_EVENTS = ['initial_data', 'data_updated', 'update_single_account', 'export_progress', 'export_finished', 'initialization_progress', 'initialization_finished', 'initialization_failed', 'connect', 'disconnect'];

    function realtimeOn(event, handler) {
        if (!realtimeHandlers[event]) realtimeHandlers[event] = [];
        realtimeHandlers[event].push(handler);
        connectRealtime();
        return function () {
            const arr = realtimeHandlers[event] || [];
            const idx = arr.indexOf(handler);
            if (idx >= 0) arr.splice(idx, 1);
        };
    }

    function dispatchRealtime(event, payload) {
        const arr = (realtimeHandlers[event] || []).slice();
        arr.forEach(function (fn) {
            try { fn(payload); } catch (err) { console.error('realtime handler error', event, err); }
        });
    }

    function connectRealtime() {
        if (realtimeSocket || typeof window.io === 'undefined') return realtimeSocket;
        try {
            realtimeSocket = window.io();
            REALTIME_EVENTS.forEach(function (event) {
                realtimeSocket.on(event, function (payload) { dispatchRealtime(event, payload); });
            });
        } catch (err) {
            console.warn('realtime unavailable, polling fallback remains active', err);
        }
        return realtimeSocket;
    }

    function realtimeConnected() {
        return !!(realtimeSocket && realtimeSocket.connected);
    }

    window.GB = {
        icon: icon,
        escapeHtml: escapeHtml,
        api: api,
        getMeta: getMeta,
        toast: toast,
        confirm: confirmDialog,
        copyText: copyText,
        formatNumber: formatNumber,
        formatExact: formatExact,
        naturalCompare: naturalCompare,
        parseBeijing: parseBeijing,
        timeAgo: timeAgo,
        shortDate: shortDate,
        fullDate: fullDate,
        formatCountdown: formatCountdown,
        formatCountdownShort: formatCountdownShort,
        heroReturnInfo: heroReturnInfo,
        beijingDateTime: beijingDateTime,
        serverInfo: serverInfo,
        openServerInfo: openServerInfo,
        openServerDirectory: openServerDirectory,
        openServerLookup: openServerLookup,
        debounce: debounce,
        setHeroBadge: setHeroBadge,
        getTheme: currentTheme,
        setTheme: setTheme,
        realtime: { on: realtimeOn, connect: connectRealtime, connected: realtimeConnected },
        get meta() { return currentMeta; },
    };

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', initShell);
    } else {
        initShell();
    }
})();
