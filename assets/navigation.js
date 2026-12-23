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

    boot();
})();
