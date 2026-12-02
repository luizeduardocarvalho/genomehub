import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const MAIN_JS = fs.readFileSync(path.join(__dirname, 'main.js'), 'utf8');

/**
 * Minimal DOM implementation sufficient to exercise web/main.js without
 * external npm dependencies.
 */
class MockElement {
  constructor(tagName) {
    this.tagName = tagName.toLowerCase();
    this.attrs = new Map();
    this.children = [];
    this.listeners = new Map();
    this.style = {};
    this.value = '';
    this.onclick = null;
    this._textContent = '';
  }

  get className() {
    return this.attrs.get('class') || '';
  }
  set className(v) {
    this.attrs.set('class', String(v));
  }

  get id() {
    return this.attrs.get('id') || '';
  }
  set id(v) {
    this.attrs.set('id', String(v));
  }

  get textContent() {
    if (this.children.length === 0) return this._textContent;
    return this.children.map(c => c.textContent).join('');
  }
  set textContent(v) {
    this.children = [];
    this._textContent = String(v);
  }

  get innerHTML() {
    return this._rawHTML ?? this.textContent;
  }
  set innerHTML(html) {
    this._rawHTML = String(html);
    this._textContent = '';
    this.children = parseMiniHTML(String(html));
  }

  setAttribute(k, v) {
    this.attrs.set(k, String(v));
  }
  getAttribute(k) {
    return this.attrs.has(k) ? this.attrs.get(k) : null;
  }

  appendChild(child) {
    this.children.push(child);
    return child;
  }

  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }

  dispatch(type) {
    if (type === 'click' && typeof this.onclick === 'function') this.onclick();
    for (const fn of this.listeners.get(type) || []) fn({ target: this });
  }

  matchesSelector(sel) {
    // Supports simple tag, .class, [attr], or space-separated descendant selectors.
    const parts = sel.trim().split(/\s+/);
    const leaf = parts[parts.length - 1];
    if (leaf.startsWith('.')) {
      const cls = leaf.slice(1);
      return this.className.split(/\s+/).includes(cls);
    }
    if (leaf.startsWith('[') && leaf.endsWith(']')) {
      return this.attrs.has(leaf.slice(1, -1));
    }
    return this.tagName === leaf.toLowerCase();
  }

  querySelectorAll(sel) {
    const parts = sel.trim().split(/\s+/);
    if (parts.length === 2) {
      const out = [];
      for (const parent of this.querySelectorAll(parts[0])) {
        out.push(...parent.querySelectorAll(parts[1]));
      }
      return out;
    }
    const out = [];
    const walk = node => {
      for (const child of node.children) {
        if (child.matchesSelector(sel)) out.push(child);
        walk(child);
      }
    };
    walk(this);
    return out;
  }

  querySelector(sel) {
    return this.querySelectorAll(sel)[0] || null;
  }
}

function parseMiniHTML(html) {
  const root = new MockElement('root');
  const stack = [root];
  const tokenRe = /<\/([a-zA-Z0-9]+)>|<([a-zA-Z0-9]+)([^>]*)>|([^<]+)/g;
  let m;
  while ((m = tokenRe.exec(html)) !== null) {
    if (m[1]) {
      if (stack.length > 1) stack.pop();
    } else if (m[2]) {
      const el = new MockElement(m[2]);
      const attrStr = m[3] || '';
      const attrRe = /([a-zA-Z0-9_-]+)="([^"]*)"/g;
      let am;
      while ((am = attrRe.exec(attrStr)) !== null) {
        el.setAttribute(am[1], am[2]);
      }
      stack[stack.length - 1].appendChild(el);
      if (!attrStr.trim().endsWith('/')) stack.push(el);
    } else if (m[4]) {
      const txt = m[4].trim();
      if (txt) stack[stack.length - 1]._textContent += txt;
    }
  }
  return root.children;
}

function createHarness({ fetchImpl, clipboardImpl } = {}) {
  const root = new MockElement('body');
  const byId = new Map();

  const makeEl = (tag, id, bind) => {
    const el = new MockElement(tag);
    if (id) {
      el.id = id;
      byId.set(id, el);
    }
    if (bind) el.setAttribute('data-bind', bind);
    root.appendChild(el);
    return el;
  };

  makeEl('div', 'hero-seq');
  makeEl('div', 'genomes-list');
  makeEl('div', 'genomes-more');
  makeEl('span', 'genomes-count');
  makeEl('input', 'genomes-search');
  makeEl('div', 'ticker');
  makeEl('div', 'network-graph');

  const bindEls = {};
  for (const name of [
    'clock', 'prevSec', 'prev2Sec',
    'assemblyCount', 'dataAvail', 'netStatus',
    'nodeCount', 'swOnline', 'swOffline', 'swFull',
  ]) {
    bindEls[name] = makeEl('span', null, name);
  }

  const document = {
    getElementById: id => byId.get(id) || null,
    querySelectorAll: sel => root.querySelectorAll(sel),
    createElement: tag => new MockElement(tag),
    createElementNS: (_ns, tag) => new MockElement(tag),
  };

  const intervals = [];
  const timeouts = [];
  let nextId = 1;

  const ctx = {
    document,
    navigator: { clipboard: clipboardImpl },
    fetch: fetchImpl,
    AbortController,
    Date,
    Math,
    Number,
    String,
    Array,
    JSON,
    Error,
    setInterval(fn, ms) {
      const id = nextId++;
      intervals.push({ id, fn, ms });
      return id;
    },
    clearInterval() {},
    setTimeout(fn, ms) {
      const id = nextId++;
      timeouts.push({ id, fn, ms });
      return id;
    },
    clearTimeout() {},
  };

  vm.runInNewContext(MAIN_JS, ctx, { filename: 'web/main.js' });

  const flush = () => new Promise(resolve => setImmediate(resolve));
  return { document, byId, bindEls, intervals, timeouts, flush };
}

function jsonResponse(body, status = 200) {
  const text = typeof body === 'string' ? body : JSON.stringify(body);
  return Promise.resolve({
    ok: status >= 200 && status < 300,
    status,
    text: () => Promise.resolve(text),
    json: () => Promise.resolve(JSON.parse(text)),
  });
}

test('loads registry, sorts by organism, renders stats, and escapes shell/XSS safely', async () => {
  const maliciousAssembly = "bad'$(whoami)<img src=x onerror=1>";
  const registry = [
    { assembly: 'ZEBRA', organism: 'Zebra sp.', version: 2, segments: 50, bases: 2048, kind: 'delta' },
    { assembly: maliciousAssembly, organism: 'Alpha <script>alert(1)</script>', version: 1, segments: 12, bases: 1024, kind: 'manifest' },
  ];

  const h = createHarness({
    fetchImpl: url => {
      if (url === '/r2/registry.json') return jsonResponse(registry);
      return jsonResponse([{ online: true }]);
    },
  });
  await h.flush();

  assert.equal(h.bindEls.netStatus.textContent, 'online');
  assert.equal(h.bindEls.assemblyCount.textContent, '2');
  assert.equal(h.bindEls.dataAvail.textContent, '3.0 KB');

  const cards = h.byId.get('genomes-list').children;
  assert.equal(cards.length, 2);

  // Sorted alphabetically by organism: Alpha first, Zebra second.
  assert.equal(cards[0].querySelector('.gc-asm').textContent, maliciousAssembly);
  assert.equal(cards[0].querySelector('.gc-org').textContent, 'Alpha <script>alert(1)</script>');
  assert.equal(cards[0].querySelector('script'), null, 'organism must not inject script elements');
  assert.equal(cards[0].querySelector('img'), null, 'assembly must not inject img elements');

  // Shell-quoted download command safely quotes single quotes and special chars.
  const cmd = cards[0].querySelector('.gc-cmd code').textContent;
  assert.ok(
    cmd.includes("--assembly 'bad'\\''$(whoami)<img src=x onerror=1>'"),
    `expected shell-quoted assembly in command, got: ${cmd}`,
  );
  assert.ok(cmd.includes('--verify-key '));

  // Ticker renders two identical spans for seamless scrolling.
  const tickerSpans = h.byId.get('ticker').children;
  assert.equal(tickerSpans.length, 2);
  assert.equal(tickerSpans[0].textContent, tickerSpans[1].textContent);
});

test('supports search filtering, pagination (Show more), and clipboard copy', async () => {
  const registry = Array.from({ length: 12 }, (_, i) => ({
    assembly: `ASM${String(i + 1).padStart(2, '0')}`,
    organism: i === 11 ? 'Special plant' : `Org ${String(i + 1).padStart(2, '0')}`,
    version: 1,
    segments: 10,
    bases: 500,
    kind: 'manifest',
  }));

  let copiedText = '';
  const h = createHarness({
    fetchImpl: url => url === '/r2/registry.json' ? jsonResponse(registry) : jsonResponse([]),
    clipboardImpl: {
      writeText: text => {
        copiedText = text;
        return Promise.resolve();
      },
    },
  });
  await h.flush();

  // First page shows 9 cards and a Show more button.
  assert.equal(h.byId.get('genomes-list').children.length, 9);
  assert.equal(h.byId.get('genomes-count').textContent, '12 genomes');
  const moreBtn = h.byId.get('genomes-more').querySelector('button');
  assert.ok(moreBtn, 'expected Show more button');

  // Clicking Show more reveals all 12 cards and hides the button.
  moreBtn.dispatch('click');
  assert.equal(h.byId.get('genomes-list').children.length, 12);
  assert.equal(h.byId.get('genomes-more').querySelector('button'), null);

  // Clicking copy writes the command and updates button label.
  const firstBtn = h.byId.get('genomes-list').children[0].querySelector('.gc-copy');
  firstBtn.dispatch('click');
  await h.flush();
  assert.ok(copiedText.includes('--assembly ASM01'));
  assert.equal(firstBtn.textContent, 'copied');

  // Filtering by search input narrows results.
  const search = h.byId.get('genomes-search');
  search.value = 'special';
  search.dispatch('input');
  assert.equal(h.byId.get('genomes-list').children.length, 1);
  assert.equal(h.byId.get('genomes-count').textContent, '1 of 12');

  // Non-matching search shows No matches.
  search.value = 'does-not-exist';
  search.dispatch('input');
  assert.equal(h.byId.get('genomes-list').children[0].textContent, 'No matches.');
});

test('renders and searches biological metadata (accession and source) safely', async () => {
  const registry = [
    {
      assembly: 'TAIR10',
      organism: 'Arabidopsis thaliana',
      accession: 'GCF_000001735.4',
      source: 'NCBI RefSeq',
      version: 1,
      segments: 100,
      bases: 119000000,
      kind: 'manifest',
    },
    {
      assembly: 'ECOLI',
      organism: 'Escherichia coli',
      accession: '<b>GCA_000005845.2</b>',
      source: '<script>x</script>',
      version: 1,
      segments: 12,
      bases: 4600000,
      kind: 'manifest',
    },
  ];
  const h = createHarness({
    fetchImpl: url => url === '/r2/registry.json' ? jsonResponse(registry) : jsonResponse([]),
  });
  await h.flush();

  const cards = h.byId.get('genomes-list').children;
  assert.equal(cards[0].querySelector('.gc-acc').textContent, 'GCF_000001735.4');
  assert.equal(cards[0].querySelector('.gc-src').textContent, 'NCBI RefSeq');
  assert.equal(cards[1].querySelector('.gc-acc').textContent, '<b>GCA_000005845.2</b>');
  assert.equal(cards[1].querySelector('b'), null, 'accession must not inject HTML');
  assert.equal(cards[1].querySelector('script'), null, 'source must not inject HTML');

  // Searching by NCBI accession filters to TAIR10.
  const search = h.byId.get('genomes-search');
  search.value = 'gcf_000001735';
  search.dispatch('input');
  assert.equal(h.byId.get('genomes-list').children.length, 1);
  assert.equal(h.byId.get('genomes-list').children[0].querySelector('.gc-asm').textContent, 'TAIR10');
});

test('polling preserves DOM nodes when registry payload is unchanged', async () => {
  let payload = [{ assembly: 'TAIR10', organism: 'Arabidopsis', version: 1, segments: 5, bases: 100 }];
  const h = createHarness({
    fetchImpl: url => url === '/r2/registry.json' ? jsonResponse(payload) : jsonResponse([]),
  });
  await h.flush();

  const firstCardBefore = h.byId.get('genomes-list').children[0];
  const pollInterval = h.intervals.find(iv => iv.ms === 30000);
  assert.ok(pollInterval, 'expected 30s polling interval');

  // Poll with identical payload -> exact same card object retained.
  pollInterval.fn();
  await h.flush();
  assert.strictEqual(h.byId.get('genomes-list').children[0], firstCardBefore);

  // Poll with updated payload -> DOM re-renders with new assembly.
  payload = [...payload, { assembly: 'Ler0', organism: 'Arabidopsis', version: 1, segments: 3, bases: 50 }];
  pollInterval.fn();
  await h.flush();
  assert.equal(h.byId.get('genomes-list').children.length, 2);
});

test('handles registry offline state gracefully', async () => {
  const h = createHarness({
    fetchImpl: url => {
      if (url === '/r2/registry.json') return jsonResponse('unavailable', 503);
      return Promise.reject(new Error('tracker unreachable'));
    },
  });
  await h.flush();

  assert.equal(h.bindEls.netStatus.textContent, 'offline');
  assert.ok(h.byId.get('genomes-list').textContent.includes("Couldn't reach the registry"));
  assert.equal(h.bindEls.nodeCount.textContent, '0');
});

test('buildNetwork renders accurate SVG topology for 0, 1, and 3 online peers', async () => {
  const runWithNodes = async nodes => {
    const h = createHarness({
      fetchImpl: url => url === '/r2/registry.json' ? jsonResponse([]) : jsonResponse(nodes),
    });
    await h.flush();
    const svg = h.byId.get('network-graph').children[0];
    const circles = svg.querySelectorAll('circle');
    const lines = svg.querySelectorAll('line');
    const label = svg.querySelector('text').textContent;
    const peerDots = circles.filter(c => c.getAttribute('fill') === '#1ed183');
    const originDots = circles.filter(c => c.getAttribute('fill') === '#3fc7e0');
    return { h, peerDots, originDots, lines, label };
  };

  // 0 online peers -> origin dot only, 0 peer dots, 0 edges.
  const r0 = await runWithNodes([{ online: false }]);
  assert.equal(r0.originDots.length, 1);
  assert.equal(r0.peerDots.length, 0);
  assert.equal(r0.lines.length, 0);
  assert.equal(r0.label, '0 online');
  assert.equal(r0.h.bindEls.swOffline.textContent, '1');

  // 1 online peer -> 1 peer dot, 1 spoke edge (no degenerate self-loop ring).
  const r1 = await runWithNodes([{ online: true }]);
  assert.equal(r1.peerDots.length, 1);
  assert.equal(r1.lines.length, 1);
  assert.equal(r1.label, '1 online');

  // 3 online peers (+ 1 offline ignored) -> 3 peer dots, 3 spokes + 3 ring edges = 6 lines.
  const r3 = await runWithNodes([
    { online: true },
    { online: true },
    { online: true },
    { online: false },
  ]);
  assert.equal(r3.peerDots.length, 3);
  assert.equal(r3.lines.length, 6);
  assert.equal(r3.label, '3 online');
  assert.equal(r3.h.bindEls.swOnline.textContent, '3');
  assert.equal(r3.h.bindEls.swOffline.textContent, '1');
});
