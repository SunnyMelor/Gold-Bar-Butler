// 英雄回归 · 3+3+6 双倍周积分计划的纯函数测试
// 用法：node scripts/test-hero-combo.mjs
// 不依赖浏览器或第三方包；GB 的日期/转义函数用最小桩实现（与原口径一致）。
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const source = fs.readFileSync(path.join(here, '..', 'assets', 'hero-combo.js'), 'utf8');

const pad = (n) => String(n).padStart(2, '0');
function beijingParts(value) {
  const ms = value instanceof Date ? value.getTime()
    : (typeof value === 'number' ? value : Date.parse(String(value).replace(' ', 'T') + '+08:00'));
  const shifted = new Date(ms + 8 * 3600 * 1000);
  return {
    date: shifted.getUTCFullYear() + '-' + pad(shifted.getUTCMonth() + 1) + '-' + pad(shifted.getUTCDate()),
    time: pad(shifted.getUTCHours()) + ':' + pad(shifted.getUTCMinutes()),
    ms,
  };
}
const GB = {
  beijingDateTime(value) {
    if (value === null || value === undefined || value === '') return '';
    const ms = value instanceof Date ? value.getTime()
      : (typeof value === 'number' ? value : Date.parse(String(value).trim().replace(' ', 'T') + '+08:00'));
    if (!Number.isFinite(ms)) return '';
    const p = beijingParts(ms);
    return p.date + ' ' + p.time;
  },
  parseBeijing(text) {
    if (!text) return null;
    if (text instanceof Date) return text;
    const d = new Date(String(text).trim().replace(' ', 'T') + '+08:00');
    return Number.isNaN(d.getTime()) ? null : d;
  },
  escapeHtml(value) {
    return String(value === null || value === undefined ? '' : value)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  },
  icon: () => '',
  serverInfo: (server) => ({ merged: false, server: server || '', members: [], count: 0 }),
};

const sandbox = { console };
sandbox.window = sandbox;
sandbox.GB = GB;
vm.createContext(sandbox);
vm.runInContext(source, sandbox, { filename: 'hero-combo.js' });
const C = sandbox.GBHeroCombo;
assert.ok(C, 'GBHeroCombo should be exported on window');

const bj = (s) => GB.parseBeijing(s).getTime();

// --- 窗口/下一组算法（与 Go weeklycombo_test 的向量一致） --------------------
assert.equal(GB.beijingDateTime(C.windowEnd('2026-12-22 23:59:00')), '2026-12-29 03:00');
assert.equal(GB.beijingDateTime(C.windowEnd('2026-12-21 19:58:11')), '2026-12-28 03:00');
assert.equal(GB.beijingDateTime(C.nextSundayAfter('2026-12-21 12:00:00')), '2026-12-27 03:00');
assert.equal(GB.beijingDateTime(C.nextSundayAfter('2026-12-27 03:00:00')), '2027-01-03 03:00');
// 周一完成：日常满(周四)早于周日刷新 → 下一组只能周日
assert.equal(GB.beijingDateTime(C.nextFullAt('2026-12-21 12:00:00')), '2026-12-27 03:00');
// 周五完成：日常 +3 天(周一)晚于周日刷新 → 周一
assert.equal(GB.beijingDateTime(C.nextFullAt('2026-12-25 12:00:00')), '2026-12-28 03:00');

// --- 状态机：周一完成 336 → 周日 03:00 前 waiting, 到点 due -----------------
const acc = {
  account_name: '测试号',
  hero_double_started_at: '2026-12-21 19:58:11',
  weekly_combo_done_at: '2026-12-21 19:58:11',
  weekly_combo_rounds: 1,
};
const waiting = C.planFor(acc, bj('2026-12-22 02:00:00'));
assert.equal(waiting.status, 'waiting');
assert.equal(waiting.mustSunday, true);
assert.equal(waiting.sundayLastDay, true);
assert.equal(GB.beijingDateTime(waiting.nextAt), '2026-12-27 03:00');
const due = C.planFor(acc, bj('2026-12-27 03:00:01'));
assert.equal(due.status, 'due');
assert.equal(due.lastChance, true);
assert.equal(C.planFor(acc, bj('2026-12-28 03:00:01')).status, 'expired');
const done = C.planFor({ ...acc, weekly_combo_rounds: 2, weekly_combo_done_at: '2026-12-27 10:00:00' }, bj('2026-12-27 12:00:00'));
assert.equal(done.status, 'done');

// --- viewData 契约：waiting 等字段必须始终存在（本次真实回归点） ----------------
const heroInfoFor = () => ({ active: false, phase: 'idle' });
const view = C.viewData([acc], bj('2026-12-22 02:00:00'), heroInfoFor);
for (const key of ['entries', 'due', 'waiting', 'waitingSunday', 'waitingLastSunday', 'waitingSundayOther', 'waitingOther', 'onlyOnce', 'done', 'expired', 'readyHeroes', 'sundayHeroes', 'sundayReturn', 'pendingSundayReturn']) {
  assert.ok(Array.isArray(view[key]), 'viewData.' + key + ' should be an array');
}
assert.equal(view.waiting.length, 1);
assert.equal(view.waitingLastSunday.length, 1);
assert.equal(view.entries.length, 1);
const empty = C.viewData([], bj('2026-12-22 02:00:00'), heroInfoFor);
assert.equal(empty.waiting.length, 0);
assert.equal(empty.due.length, 0);
// 渲染片段在三种状态下都不应抛错
assert.doesNotThrow(() => C.itemHtml(view.entries[0], bj('2026-12-22 02:00:00')));
assert.doesNotThrow(() => C.sundayWaitingHtml(view));
assert.doesNotThrow(() => C.alertHtml(view));

// --- 文案：only-once 不再硬编码“周日完成” ------------------------------------
const sundayAcc = {
  account_name: '周日回归号',
  hero_double_started_at: '2026-12-27 10:00:00',
  weekly_combo_done_at: '2027-01-01 20:00:00',
  weekly_combo_rounds: 1,
};
const once = C.planFor(sundayAcc, bj('2027-01-01 21:00:00'));
assert.equal(once.status, 'only-once');
const onceText = C.planToastText(once);
assert.ok(!onceText.includes('周日完成'), 'only-once toast must not claim Sunday completion: ' + onceText);
assert.ok(onceText.includes('周日 01-03 03:00'), 'only-once toast should show the real expiry: ' + onceText);

console.log('hero-combo tests OK: window/nextFull/state machine/viewData/toast text');
