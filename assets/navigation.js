/* 金条管家 · 页面预加载 / 预渲染（六个独立 HTML 仍是普通 MPA）
   ---------------------------------------------------------------------------
   1. Speculation Rules：立即 prefetch 除当前页外的 5 个路由；悬停约 200ms
      或按下时由 Chrome 以 moderate eagerness 预渲染（旧的预渲染会被取消，
      同一时间最多一个活跃预渲染）。
   2. 用 <link rel="prefetch" as="style|script"> 预取各页专用 CSS/JS。
   3. 预渲染文档在激活（prerenderingchange）前不启动导航预取，也不插入
      资源预取，避免“预渲染页再预取全站”放大成倍的请求与连接占用。
   4. 不支持 Speculation Rules 的浏览器退回 <link rel="prefetch"> 预取路由；
      View Transitions 的降级由 transitions.css 负责。
   预渲染期间禁止打开 SSE 的逻辑在 assets/app.js 的 connectRealtime。 */
(function () {
    'use strict';

    // 六个路由及其专用静态资源（均位于 /assets/ 下，纯本地、无外链）。
    // 当前页已加载的资源不会重复预取；server-merges.js 被两个页面共用，会去重。
    var PAGES = [
        { path: '/', assets: ['overview.css', 'overview.js'] },
        { path: '/accounts', assets: ['accounts.css', 'accounts.js', 'server-merges.js'] },
        { path: '/hero-return', assets: ['hero-return.css', 'hero-combo.js', 'hero-return.js', 'server-merges.js'] },
        { path: '/history', assets: ['history.css', 'history.js'] },
        { path: '/groups', assets: ['groups.css', 'groups.js'] },
        { path: '/days-tracker', assets: ['days-tracker.css', 'days-tracker.js'] }
    ];

    function normalizePath(pathname) {
        var p = String(pathname || '/');
        if (p.length > 1 && p.charAt(p.length - 1) === '/') p = p.slice(0, -1);
        return p === '/index.html' ? '/' : p;
    }

    function supportsSpeculationRules() {
        return !!(window.HTMLScriptElement && HTMLScriptElement.supports &&
            HTMLScriptElement.supports('speculationrules'));
    }

    function otherPages() {
        var here = normalizePath(location.pathname);
        return PAGES.filter(function (page) { return page.path !== here; });
    }

    // 路由预取：Speculation Rules（Chromium）。urls 用同源绝对地址，
    // 不包含当前页（已经在屏幕上，无需再取）。
    function addSpeculationRules() {
        if (!supportsSpeculationRules()) return false;
        if (document.querySelector('script[type="speculationrules"][data-gb-routes]')) return true;
        var urls = otherPages().map(function (page) {
            return new URL(page.path, location.href).href;
        });
        if (!urls.length) return false;
        var rules = {
            prefetch: [{ source: 'list', urls: urls, eagerness: 'immediate' }],
            prerender: [{ source: 'list', urls: urls, eagerness: 'moderate' }]
        };
        var script = document.createElement('script');
        script.type = 'speculationrules';
        script.setAttribute('data-gb-routes', '');
        script.textContent = JSON.stringify(rules);
        (document.head || document.documentElement).appendChild(script);
        return true;
    }

    // 无 Speculation Rules 的浏览器（Firefox/Safari 等）：仍用 link prefetch
    // 预取其他路由，保证“仍有 prefetch”，只是没有 Chromium 的 prerender。
    function addRouteLinkPrefetchFallback() {
        if (supportsSpeculationRules()) return;
        if (document.querySelector('link[data-gb-route-prefetch]')) return;
        var head = document.head || document.documentElement;
        otherPages().forEach(function (page) {
            var link = document.createElement('link');
            link.rel = 'prefetch';
            link.as = 'document';
            link.href = page.path;
            link.setAttribute('data-gb-route-prefetch', '');
            head.appendChild(link);
        });
    }

    // 当前文档里已经声明的样式表/脚本（当前页专用资源）不再重复预取。
    function loadedAssetSet() {
        var set = {};
        var nodes = document.querySelectorAll('link[rel="stylesheet"][href], script[src]');
        Array.prototype.forEach.call(nodes, function (node) {
            var raw = node.getAttribute('href') || node.getAttribute('src') || '';
            if (!raw) return;
            try { set[new URL(raw, location.href).pathname] = true; } catch (err) { /* ignore */ }
        });
        return set;
    }

    // 各页专用 CSS/JS：低优先级 link prefetch。as 与真实用途一致，
    // 使用时可命中同一缓存条目；不支持的浏览器会忽略未知 as/rel。
    function addAssetPrefetch() {
        if (!document.head) return 0;
        if (document.querySelector('link[data-gb-asset]')) return 0;
        var loaded = loadedAssetSet();
        var seen = {};
        var added = 0;
        otherPages().forEach(function (page) {
            page.assets.forEach(function (name) {
                var pathname = '/assets/' + name;
                if (loaded[pathname] || seen[pathname]) return;
                seen[pathname] = true;
                var link = document.createElement('link');
                link.rel = 'prefetch';
                link.as = /\.css$/.test(name) ? 'style' : 'script';
                link.href = pathname;
                link.setAttribute('data-gb-asset', '');
                document.head.appendChild(link);
                added++;
            });
        });
        return added;
    }

    /* ---------- 首帧侧栏：在 app.js 之前先把导航画出来 ---------- */
    // 新文档的 View Transition 快照在首次绘制时拍摄，而 app.js 位于 <body>
    // 末尾；首次绘制可能早于它执行。若等 app.js 请求完 /api/meta 再画导航，
    // 快照里的侧栏会缺掉导航链接（切换瞬间侧栏变空，随后才“跳”出来）。
    // 这里在 <nav id="app-nav"> 被解析出来时，立刻用内置兜底数据画出与
    // app.js 相同的结构；app.js 拿到 /api/meta 后若内容一致会跳过重绘
    // （通过 nav.__gbHtml 比对），不一致才替换。
    var NAV_ITEMS = [
        { key: 'dashboard', href: '/', label: '主面板', icon: 'dashboard' },
        { key: 'accounts', href: '/accounts', label: '角色列表', icon: 'users' },
        { key: 'hero-return', href: '/hero-return', label: '英雄回归', icon: 'heart' },
        { key: 'history', href: '/history', label: '历史记录', icon: 'history' },
        { key: 'groups', href: '/groups', label: '分组管理', icon: 'folder' },
        { key: 'days-tracker', href: '/days-tracker', label: '萌芽计划', icon: 'sprout' }
    ];
    // 与 assets/app.js 的 ICONS 中 6 个导航图标保持一致（navigation_test.go 校验）。
    var NAV_ICONS = {
        dashboard: '<rect x="3.4" y="3.4" width="7.4" height="7.4" rx="2.1"/><rect x="13.2" y="3.4" width="7.4" height="7.4" rx="2.1" fill="currentColor" fill-opacity=".16"/><rect x="3.4" y="13.2" width="7.4" height="7.4" rx="2.1"/><rect x="13.2" y="13.2" width="7.4" height="7.4" rx="2.1"/><circle cx="16.9" cy="7.1" r="1.05" fill="currentColor" stroke="none"/>',
        users: '<circle cx="9.2" cy="8.1" r="3.4" fill="currentColor" fill-opacity=".14"/><path d="M2.8 19.8c0-3.1 2.7-5.2 6.4-5.2s6.4 2.1 6.4 5.2z" fill="currentColor" fill-opacity=".14"/><path d="M16 5.3a3.4 3.4 0 0 1 0 6.1"/><path d="M18.2 14.5c2.2.6 3.4 2.2 3.4 4.6v.7h-2.8"/>',
        heart: '<path d="M12 20.6 5.2 13.9C3.7 12.4 2.8 10.7 2.8 8.7a4.9 4.9 0 0 1 4.9-4.9c1.5 0 2.7.5 4.3 2 1.6-1.5 2.8-2 4.3-2a4.9 4.9 0 0 1 4.9 4.9c0 2-.9 3.7-2.4 5.2z" fill="currentColor" fill-opacity=".14"/><path d="M6.8 8.1c.3-1.1 1.2-1.9 2.4-2.1"/>',
        history: '<path d="M3.5 12a8.5 8.5 0 1 0 2.6-6.2L3.5 8.1"/><path d="M3.5 3.9v4.3h4.3"/><path d="M12 7.4V12l3.1 1.9"/><circle cx="12" cy="12" r=".95" fill="currentColor" stroke="none"/>',
        folder: '<path d="M3.1 7.5a2.9 2.9 0 0 1 2.9-2.9h3.1c.8 0 1.5.3 2 .9l1.5 1.6h5.5a2.9 2.9 0 0 1 2.9 2.9v7.3a2.9 2.9 0 0 1-2.9 2.9H6a2.9 2.9 0 0 1-2.9-2.9z" fill="currentColor" fill-opacity=".12"/><path d="M6.4 8.2h3.2" opacity=".85"/>',
        sprout: '<path d="M12 21v-8.2"/><path d="M12 13c0-3.3 2.2-5.6 5.8-5.6 0 3.4-2.3 5.6-5.8 5.6Z" fill="currentColor" fill-opacity=".16"/><path d="M12 15.8c0-2.6-1.7-4.3-4.6-4.3 0 2.6 1.7 4.3 4.6 4.3Z" fill="currentColor" fill-opacity=".16"/><path d="M6.4 21h11.2"/>'
    };

    function renderEarlyNav() {
        var nav = document.getElementById('app-nav');
        if (!nav || nav.firstElementChild) return false;
        var here = normalizePath(location.pathname);
        var html = '<div class="side-label">工作台</div>' + NAV_ITEMS.map(function (item) {
            var active = here === item.href;
            var badge = item.key === 'hero-return'
                ? '<span class="side-link__badge hidden" data-hero-badge>0</span>'
                : '';
            return '<a class="side-link' + (active ? ' is-active' : '') + '" href="' + item.href + '"' + (active ? ' aria-current="page"' : '') + '>' +
                '<svg class="" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' +
                (NAV_ICONS[item.icon] || '') + '</svg><span>' + item.label + '</span>' + badge + '</a>';
        }).join('');
        nav.innerHTML = html;
        nav.__gbHtml = html;
        return true;
    }

    function watchEarlyNav() {
        if (renderEarlyNav()) return;
        if (!window.MutationObserver || !document.documentElement) return;
        // #app-nav 解析出来时（微任务，早于首次绘制）立即填充。
        var observer = new MutationObserver(function () {
            if (renderEarlyNav()) observer.disconnect();
        });
        observer.observe(document.documentElement, { childList: true, subtree: true });
        // 兜底：解析完成时若还没画出来，直接补画。
        document.addEventListener('DOMContentLoaded', function () {
            observer.disconnect();
            renderEarlyNav();
        });
    }

    function boot() {
        if (document.prerendering) {
            // 悬停触发的预渲染：激活前只加载这个页面自己的资源，不启动
            // 任何导航预取或资源预取。prerenderingchange 后再一次性启动。
            document.addEventListener('prerenderingchange', boot, { once: true });
            return;
        }
        addSpeculationRules();
        addRouteLinkPrefetchFallback();
        addAssetPrefetch();
    }

    watchEarlyNav();
    boot();
})();
