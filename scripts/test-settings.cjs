// Browser regression checks for the settings pop-up, against a real instance
// with a throwaway database. No Go test loads app.js or htmx, so the dialog's
// lifecycle — and what htmx's history cache does around it — is only
// exercised here.
//
// Install Playwright separately, then run:
// NODE_PATH=/path/to/node_modules node scripts/test-settings.cjs
// The instance is built with `go build` unless IDLERTHING_BIN names a binary.
const {chromium} = require('playwright');
const assert = require('node:assert/strict');
const {execFileSync, spawn} = require('node:child_process');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');

const repo = path.join(__dirname, '..');
const password = 'settings-test-password';

function freePort() {
  return new Promise((resolve, reject) => {
    const probe = net.createServer();
    probe.once('error', reject);
    probe.listen(0, '127.0.0.1', () => {
      const {port} = probe.address();
      probe.close(() => resolve(port));
    });
  });
}

async function waitUntilUp(base) {
  for (let attempt = 0; attempt < 100; attempt++) {
    try {
      if ((await fetch(base + '/login')).ok) return;
    } catch (_) { /* not listening yet */ }
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  throw new Error('the instance did not come up');
}

(async () => {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'idlerthing-settings-'));
  let binary = process.env.IDLERTHING_BIN;
  if (!binary) {
    binary = path.join(work, 'idlerthing');
    execFileSync('go', ['build', '-o', binary, '.'], {cwd: repo, stdio: 'inherit'});
  }
  const port = await freePort();
  const base = `http://127.0.0.1:${port}`;
  const instance = spawn(binary, [], {
    env: {...process.env, IDLER_DB: path.join(work, 'test.db'), IDLER_ADMIN_PASSWORD: password, IDLER_ADDR: `127.0.0.1:${port}`},
    stdio: 'ignore',
  });
  let browser;
  try {
    await waitUntilUp(base);
    browser = await chromium.launch({headless: true});
    const page = await browser.newPage({viewport: {width: 1280, height: 900}});
    const errors = [];
    page.on('pageerror', error => errors.push(error.message));

    await page.goto(base + '/login');
    await page.fill('input[name=email]', 'admin@localhost');
    await page.fill('input[name=password]', password);
    await page.click('button[type=submit]');
    await page.waitForURL(base + '/');

    // Two servers, so the list has a table whose headers sort with hx-push-url.
    for (const hostname of ['alpha.example.invalid', 'bravo.example.invalid']) {
      assert.equal(await page.evaluate(async hostname => {
        const body = new URLSearchParams({
          csrf_token: document.querySelector('input[name=csrf_token]').value,
          hostname, server_type: '1', active: 'on', price: '10', currency: 'USD', term: '1',
        });
        return (await fetch('/servers', {method: 'POST', body})).status;
      }, hostname), 200);
    }
    await page.goto(base + '/servers');

    const dialog = await page.$('#settings-dialog');
    const isOpen = () => dialog.evaluate(element => element.open);
    const open = async () => {
      await page.locator('[data-settings-open]').click();
      await page.waitForSelector('#settings-dialog[open] .settings-panel');
    };
    // Closed means closed AND emptied: nothing of the panel stays in the page.
    const closed = () => page.waitForFunction(() =>
      !document.getElementById('settings-dialog').open && !document.getElementById('settings-root').childElementCount);
    const sorted = () => new URL(page.url()).searchParams.get('dir');
    const sort = async click => {
      const before = page.url();
      await click();
      await page.waitForFunction(before => location.href !== before, before);
    };
    const historyCache = () => page.evaluate(() => sessionStorage.getItem('htmx-history-cache') || '');
    const intact = async where => {
      assert(await dialog.evaluate(element => element.isConnected), where + ': the dialog element must survive');
      assert.equal(await page.locator('.sidebar').count(), 1, where + ': the page shell must be whole');
      assert.equal(await page.locator('#server-table-wrap table').count(), 1, where + ': the list must be back');
    };

    // Opens over the page it was asked from; Esc closes it and empties it.
    await open();
    assert.equal(page.url(), base + '/servers', 'opening settings must not navigate');
    await page.keyboard.press('Escape');
    await closed();

    // A sort pushes a URL, which makes htmx snapshot the page. The snapshot
    // must be of the shell only.
    await sort(() => page.locator('#server-table-wrap th a[hx-push-url]').first().click());
    const firstDir = sorted();
    assert(firstDir, 'the sort must be in the URL');
    assert((await historyCache()).includes('server-table-wrap'), 'htmx must have snapshotted the list');
    assert(!(await historyCache()).includes('settings-dialog'), 'the dialog must be outside the history snapshot');
    await open();
    await page.locator('[data-settings-close]').click();
    await closed();

    // Back restores the snapshot. The dialog must still be the live one:
    // opening, and every way of closing, keeps working.
    await page.goBack();
    await page.waitForFunction(() => !location.search);
    await intact('after Back');
    await open();
    await page.mouse.click(5, 5); // the backdrop
    await closed();
    await page.goForward();
    await page.waitForFunction(() => location.search.includes('sort='));
    await intact('after Forward');
    await open();
    await page.keyboard.press('Escape');
    await closed();

    // A freshly revealed API token must never reach htmx's history cache,
    // even if a snapshot is taken while it is on screen (a list request that
    // was already under way when the dialog opened; the page under a modal
    // dialog is inert, so the test fires the sort link from script).
    await open();
    await page.fill('#settings-token input[name=current_password]', password);
    await page.click('#settings-token button[type=submit]');
    const token = (await page.locator('#settings-token .token-reveal').textContent()).trim();
    assert(token.length >= 32, 'a token must be revealed in the dialog');
    await sort(() => page.evaluate(() => document.querySelector('#server-table-wrap th a[hx-push-url]').click()));
    assert.notEqual(sorted(), firstDir, 'the scripted sort must have gone through');
    assert(!(await historyCache()).includes(token), 'the token must not be in the history cache');
    assert(await isOpen(), 'a list update underneath must not close the dialog');
    assert.equal((await page.locator('#settings-token .token-reveal').textContent()).trim(), token, 'nor take the token off screen');
    await page.keyboard.press('Escape');
    await closed();
    const leaked = () => page.evaluate(token =>
      document.documentElement.outerHTML.includes(token) ||
      [sessionStorage, localStorage].some(store => Object.keys(store).some(key => store.getItem(key).includes(token))), token);
    assert(!(await leaked()), 'closing the dialog must leave no trace of the token');
    await page.goBack();
    await page.waitForFunction(dir => new URLSearchParams(location.search).get('dir') === dir, firstDir);
    await intact('after Back past the token');
    assert(!(await leaked()), 'Back must not restore the token');
    await page.goForward();
    await page.waitForFunction(dir => new URLSearchParams(location.search).get('dir') !== dir, firstDir);
    await intact('after Forward past the token');
    assert(!(await leaked()), 'Forward must not restore the token');

    // A rejected save keeps the dialog open with the edit and the error.
    await open();
    await page.locator('input[name=due_soon_amount]').evaluate(input => input.removeAttribute('max'));
    await page.fill('input[name=due_soon_amount]', '999');
    await page.locator('.settings-save button').click();
    await page.waitForSelector('#settings-dialog[open] .settings-notice-err');
    assert.equal(await page.inputValue('input[name=due_soon_amount]'), '999');
    await page.keyboard.press('Escape');
    await closed();

    // A history entry htmx has no snapshot for must come back as a whole
    // page (a reload), not as the list partial swapped in as the page.
    const whole = async where => {
      await page.waitForSelector('#server-table-wrap table');
      assert.equal(await page.locator('.shell').count(), 1, where + ': exactly one page shell');
      assert.equal(await page.locator('.sidebar').count(), 1, where + ': exactly one sidebar');
      assert.equal(await page.locator('#settings-dialog').count(), 1, where + ': exactly one dialog');
    };
    await page.goto(base + '/servers');
    await sort(() => page.locator('#server-table-wrap th a[hx-push-url]').first().click());
    await page.evaluate(() => sessionStorage.removeItem('htmx-history-cache'));
    await page.goBack();
    await page.waitForFunction(() => !location.search);
    await whole('after a history miss');

    // A tab that was open across the upgrade holds snapshots of the old
    // shape: the whole <body>, shell wrapper and all. After the reload that
    // brings in this app.js, Back must not restore one into the shell.
    await sort(() => page.locator('#server-table-wrap th a[hx-push-url]').first().click());
    await page.evaluate(() => {
      const stale = '<div class="shell"><aside class="sidebar">stale snapshot</aside><main class="main">stale snapshot</main></div>';
      const cache = JSON.parse(sessionStorage.getItem('htmx-history-cache'));
      for (const entry of cache) entry.content = stale;
      sessionStorage.setItem('htmx-history-cache', JSON.stringify(cache));
      sessionStorage.removeItem('idlerthing.history-shape');
    });
    await page.reload();
    assert.equal(await historyCache(), '', 'snapshots of the old shape must be dropped on load');
    await page.goBack();
    await page.waitForFunction(() => !location.search);
    await whole('after Back to an old-shape snapshot');
    assert(!(await page.content()).includes('stale snapshot'), 'the old-shape snapshot must not be restored');
    // Snapshots of the current shape are kept across a reload.
    await sort(() => page.locator('#server-table-wrap th a[hx-push-url]').first().click());
    await page.reload();
    assert((await historyCache()).includes('server-table-wrap'), 'current-shape snapshots survive a reload');
    await page.goBack();
    await page.waitForFunction(() => !location.search);
    await whole('after Back to a current-shape snapshot');

    // The standalone page has no dialog: the same rejected save must not
    // grow a close button there.
    await page.goto(base + '/settings');
    assert.equal(await page.locator('#settings-dialog').count(), 0);
    await page.locator('input[name=due_soon_amount]').evaluate(input => input.removeAttribute('max'));
    await page.fill('input[name=due_soon_amount]', '999');
    await page.locator('.settings-save button').click();
    await page.waitForSelector('.settings-notice-err');
    assert.equal(await page.locator('[data-settings-close]').count(), 0, 'no close button on the standalone page');
    assert.equal(await page.locator('h1.settings-title').count(), 1);

    assert.deepEqual(errors, []);
    console.log('PASS: settings dialog open/close, history snapshot scope, Back/Forward, token never cached, history miss, old-shape snapshots, rejected save, standalone page');
  } finally {
    if (browser) await browser.close();
    instance.kill();
    fs.rmSync(work, {recursive: true, force: true});
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
