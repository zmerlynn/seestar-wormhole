// The shell's tabs, against the app served without a window: its
// Default profile is the app's state folder, opened first.
const fs = require('node:fs');
const path = require('node:path');
const { test, expect, lan } = require('./app');

// addGarden makes a named profile beside the app's Default: a private
// folder of its own, as New profile makes it.
function addGarden(app) {
  for (const dir of [path.join(app.state, 'profiles'), path.join(app.state, 'profiles', 'Garden')]) {
    fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
    fs.chmodSync(dir, 0o700);
  }
}
const menu = (page) => page.locator('#a-dialog');
const row = (page, name) => page.locator('#a-list button', { hasText: name });
const ptab = (page, name) => page.locator('#profile-tabs').getByRole('tab', { name });
const frameOf = (page, n) => page.frameLocator('#pframe-' + n);
// tabsAsk matches the shell's asks for the tabs, each with its query.
const tabsAsk = /\/api\/tabs(\?|$)/;

// openShell loads the shell and waits for Default's page in its tab.
async function openShell(page, app) {
  await page.goto(app.shell);
  await expect(frameOf(page, 1).locator('#quit')).toBeEnabled();
}

test('Default alone has the tab bar and +', async ({ page, startApp }) => {
  const app = await startApp();
  await openShell(page, app);
  await expect(page).toHaveTitle('seestar-wormhole');
  await expect(page.getByRole('tablist', { name: 'Profiles' }).getByRole('tab')).toHaveCount(1);
  await expect(ptab(page, 'Default')).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('button', { name: 'Open a profile' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Close Default' })).toBeVisible();
});

test('a second tab opens from +, and switching keeps each page as it was', async ({ page, startApp }) => {
  const app = await startApp();
  addGarden(app);
  await openShell(page, app);
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await expect(menu(page)).toBeVisible();
  await expect(page.locator('#a-list button')).toHaveText(['Garden', 'New profile…']);
  await expect(row(page, 'Garden')).toBeFocused();
  await row(page, 'Garden').click();
  await expect(menu(page)).toBeHidden();
  await expect(ptab(page, 'Garden')).toHaveAttribute('aria-selected', 'true');
  await expect(frameOf(page, 2).locator('#quit')).toBeEnabled();
  expect(fs.existsSync(path.join(app.state, 'profiles', 'Garden', 'ui-runtime.json'))).toBe(true);

  // An unsaved edit in Default survives switching away and back, by
  // click and by Ctrl+Tab from inside a page.
  await ptab(page, 'Default').click();
  const email = frameOf(page, 1).locator('#email');
  await email.fill('garden-edit@example.invalid');
  await email.press('Control+Tab');
  await expect(ptab(page, 'Garden')).toHaveAttribute('aria-selected', 'true');
  await expect(page.locator('#pframe-1')).toBeHidden();
  await page.keyboard.press('Control+Shift+Tab');
  await expect(ptab(page, 'Default')).toHaveAttribute('aria-selected', 'true');
  await expect(email).toHaveValue('garden-edit@example.invalid');

  // Escape closes the menu, and focus goes back to +.
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await expect(page.locator('#a-list button')).toHaveText(['New profile…']);
  await page.keyboard.press('Escape');
  await expect(menu(page)).toBeHidden();
  await expect(page.getByRole('button', { name: 'Open a profile' })).toBeFocused();
});

test('Ctrl+Tab switches tabs from inside Browse, both ways', async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan() });
  addGarden(app);
  await openShell(page, app);
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await row(page, 'Garden').click();
  await expect(frameOf(page, 2).locator('#quit')).toBeEnabled();
  await ptab(page, 'Default').click();
  await frameOf(page, 1).getByRole('tab', { name: 'Browse', exact: true }).click();
  const crumb = frameOf(page, 1).frameLocator('#b-frame').locator('#crumbs a').first();
  await crumb.focus();
  await crumb.press('Control+Tab');
  await expect(ptab(page, 'Garden')).toHaveAttribute('aria-selected', 'true');
  await ptab(page, 'Default').click();
  await crumb.focus();
  await crumb.press('Control+Shift+Tab');
  await expect(ptab(page, 'Garden')).toHaveAttribute('aria-selected', 'true');
});

// The selected tab's page takes focus as it loads and as tabs switch from
// a page, unless something in the shell has focus.
test('the selected page takes focus, unless the shell has it', async ({ page, startApp }) => {
  const app = await startApp();
  addGarden(app);
  await openShell(page, app);
  await expect(frameOf(page, 1).locator('#start')).toBeFocused();
  // A profile opened from + leaves focus on its tab while its page loads.
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await row(page, 'Garden').click();
  await expect(frameOf(page, 2).locator('#quit')).toBeEnabled();
  await expect(ptab(page, 'Garden')).toBeFocused();
  // Ctrl+Tab from the shell stays in the shell, on the tab.
  await page.keyboard.press('Control+Tab');
  await expect(ptab(page, 'Default')).toBeFocused();
  // From a page, it lands in the next one, whose Start takes focus as
  // its page first does, and back.
  await frameOf(page, 1).locator('#start').focus();
  await page.keyboard.press('Control+Tab');
  await expect(ptab(page, 'Garden')).toHaveAttribute('aria-selected', 'true');
  await expect(frameOf(page, 2).locator('#start')).toBeFocused();
  await page.keyboard.press('Control+Tab');
  await expect(ptab(page, 'Default')).toHaveAttribute('aria-selected', 'true');
  await expect(page.locator('#pframe-1')).toBeFocused();
});

// The native window's shell can finish loading before its first tab's page
// does, as on Linux; the page still reads its status and takes focus.
test('a page that loads after the shell still takes focus', async ({ page, startApp }) => {
  const app = await startApp();
  let release;
  const held = new Promise((r) => { release = r; });
  await page.route('**/p/1/', async (route) => { await held; await route.continue(); });
  await page.goto(app.shell);
  await expect(page.locator('#pframe-1')).toBeAttached();
  release();
  await expect(frameOf(page, 1).locator('#status')).toHaveText('Not connected');
  await expect(frameOf(page, 1).locator('#start')).toBeFocused();
});

// A native window not yet focused as its first tab's page loads, as
// WKWebView's can be at launch, gives neither the shell nor the page a
// focus event; Connect takes focus anyway, ready for when the window
// gets it.
test('a page that loads in an unfocused window still takes focus', async ({ page, startApp }) => {
  const app = await startApp();
  await page.addInitScript(() => {
    Document.prototype.hasFocus = () => false;
    window.addEventListener('focus', (event) => event.stopImmediatePropagation(), true);
  });
  await page.goto(app.shell);
  await expect(frameOf(page, 1).locator('#status')).toHaveText('Not connected');
  await expect(frameOf(page, 1).locator('#start')).toBeFocused();
});

// WKWebView focuses the shell's first tab itself as its window first takes
// focus, which is no user's choice: the page takes focus anyway.
test('a page takes focus from the tab the web view focused at launch', async ({ page, startApp }) => {
  const app = await startApp();
  let release;
  const held = new Promise((r) => { release = r; });
  await page.route('**/p/1/', async (route) => { await held; await route.continue(); });
  await page.goto(app.shell);
  await expect(page.locator('#pframe-1')).toBeAttached();
  await page.evaluate(() => document.getElementById('ptab-1').focus());
  release();
  await expect(frameOf(page, 1).locator('#status')).toHaveText('Not connected');
  await expect(frameOf(page, 1).locator('#start')).toBeFocused();
});

// Once the page has had focus, a tab focused without a key or click, as
// a screen reader focuses it, keeps focus through polls.
test('a tab focused after launch keeps focus', async ({ page, startApp }) => {
  const app = await startApp();
  await openShell(page, app);
  await expect(frameOf(page, 1).locator('#start')).toBeFocused();
  await page.evaluate(() => document.getElementById('ptab-1').focus());
  await page.waitForTimeout(1200);
  await expect(ptab(page, 'Default')).toBeFocused();
});

// The window's close while a saved copy runs asks before any key or
// click in the window, and its dialog keeps focus through polls.
test('the quit dialog keeps focus before the user acts', async ({ page, startApp }) => {
  const app = await startApp();
  await openShell(page, app);
  await expect(frameOf(page, 1).locator('#start')).toBeFocused();
  // Default answers as copying, without a telescope to copy from.
  await page.route(tabsAsk, async (route) => {
    const response = await route.fetch();
    const v = await response.json();
    v.tabs[0].copying = true;
    await route.fulfill({ response, json: v });
  });
  await page.evaluate(() => window.confirmQuit());
  await expect(page.locator('#k-confirm')).toBeVisible();
  await page.waitForTimeout(1200);
  expect(await page.evaluate(() => document.getElementById('k-confirm').contains(document.activeElement))).toBe(true);
});

test('New profile shows a refused name under the field and opens what it creates', async ({ page, startApp }) => {
  const app = await startApp();
  addGarden(app);
  await openShell(page, app);
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await row(page, 'New profile…').click();
  const name = page.getByLabel('Name', { exact: true });
  await expect(name).toBeFocused();
  await name.fill('garden ');
  await page.locator('#a-create').click();
  await expect(page.locator('#a-name-err')).toHaveText("There's already a profile named Garden.");
  await expect(name).toHaveAttribute('aria-invalid', 'true');
  await name.fill('  Backyard S30 ');
  await expect(page.locator('#a-name-err')).toBeHidden();
  await page.keyboard.press('Enter');
  await expect(menu(page)).toBeHidden();
  await expect(ptab(page, 'Backyard S30')).toHaveAttribute('aria-selected', 'true');
  expect(fs.statSync(path.join(app.state, 'profiles', 'Backyard S30')).isDirectory()).toBe(true);
});

test('closing a tab releases its profile, and closing the last quits the app', async ({ page, startApp }) => {
  const app = await startApp();
  addGarden(app);
  await openShell(page, app);
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await row(page, 'Garden').click();
  await expect(frameOf(page, 2).locator('#quit')).toBeEnabled();

  // Neither is connected, so neither asks.
  await page.getByRole('button', { name: 'Close Garden' }).click();
  await expect(page.locator('#profile-tabs').getByRole('tab')).toHaveCount(1);
  await expect(ptab(page, 'Default')).toHaveAttribute('aria-selected', 'true');
  await expect.poll(() => fs.existsSync(path.join(app.state, 'profiles', 'Garden', 'ui-runtime.json'))).toBe(false);
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await expect(page.locator('#a-list button')).toHaveText(['Garden', 'New profile…']);
  await page.keyboard.press('Escape');

  await page.getByRole('button', { name: 'Close Default' }).click();
  await expect(page.locator('#ended')).toHaveText('seestar-wormhole has quit. You can close this browser tab.');
  await expect(page.locator('#tabbar')).toBeHidden();
  expect(await app.exited).toBe(0);
});

test('closing an unselected tab by its button leaves focus on the selected tab', async ({ page, startApp }) => {
  const app = await startApp();
  addGarden(app);
  await openShell(page, app);
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await row(page, 'Garden').click();
  await expect(frameOf(page, 2).locator('#quit')).toBeEnabled();
  await page.getByRole('button', { name: 'Close Default' }).click();
  await expect(page.locator('#profile-tabs').getByRole('tab')).toHaveCount(1);
  await expect(ptab(page, 'Garden')).toBeFocused();
});

test('a profile opened while the last close asks keeps the app and shows it', async ({ page, startApp }) => {
  const app = await startApp();
  await openShell(page, app);
  // Default answers as connected, without a telescope to connect to.
  await page.route(tabsAsk, async (route) => {
    const response = await route.fetch();
    const v = await response.json();
    for (const t of v.tabs) t.active = true;
    await route.fulfill({ response, json: v });
  });
  await page.getByRole('button', { name: 'Close Default' }).click();
  await expect(page.locator('#k-confirm')).toBeVisible();
  await page.unroute(tabsAsk);
  await expect(page.locator('#k-cgo')).toHaveText('Close and quit');

  // A launch of Garden asks the app to open it meanwhile.
  addGarden(app);
  const status = await page.evaluate(async () => (await fetch('api/activate', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Seestar-Token': sessionStorage.getItem('seestar-control-token') },
    body: JSON.stringify({ profile: 'Garden' }),
  })).status);
  expect(status).toBe(200);
  await page.locator('#k-cgo').click();
  await expect(page.locator('#profile-tabs').getByRole('tab')).toHaveCount(1);
  await expect(ptab(page, 'Garden')).toHaveAttribute('aria-selected', 'true');
  await expect(page.locator('#ended')).toBeHidden();
  await expect(frameOf(page, 2).locator('#quit')).toBeEnabled();
});

test('Quit and closing a tab ask first while its page has unsaved changes', async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan() });
  addGarden(app);
  await openShell(page, app);
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await row(page, 'Garden').click();
  await expect(frameOf(page, 2).locator('#quit')).toBeEnabled();
  await ptab(page, 'Default').click();
  const address = frameOf(page, 1).locator('#lan-address');
  await address.fill('127.0.0.1:1');
  await expect(frameOf(page, 1).locator('#lan-cancel')).toBeVisible();

  const dialog = page.locator('#k-confirm');
  await page.evaluate(() => window.confirmQuit());
  await expect(dialog).toBeVisible();
  await expect(page.locator('#k-cbody')).toHaveText('The telescope address in Default has unsaved changes. Quitting discards them.');
  await page.locator('#k-ccancel').click();
  await expect(dialog).toBeHidden();

  await page.getByRole('button', { name: 'Close Default' }).click();
  await expect(dialog).toBeVisible();
  await expect(page.locator('#k-cbody')).toHaveText('The telescope address has unsaved changes. Closing its tab discards them.');
  await expect(page.locator('#k-cgo')).toHaveText('Close tab');
  await page.locator('#k-ccancel').click();
  await expect(page.locator('#profile-tabs').getByRole('tab')).toHaveCount(2);

  // Back to the saved address, nothing asks.
  await frameOf(page, 1).locator('#lan-cancel').click();
  await page.getByRole('button', { name: 'Close Default' }).click();
  await expect(page.locator('#profile-tabs').getByRole('tab')).toHaveCount(1);
  expect(app.child.exitCode).toBe(null);
});

// asked is what a poll for the tabs said of the window's ask to quit.
const asked = (request) => [...new URL(request.url()).searchParams.keys()].join('&');

test("the window's ask to quit is judged as the page is, an edit just made included, and its Cancel is heard though no word of it showing is", async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan() });
  await openShell(page, app);
  // Every word that the confirmation shows is lost; Cancel still gets
  // through, and keeps saying so.
  let aborted = 0, openWhenSaid = true;
  const canceled = [];
  await page.route(tabsAsk, async (route) => {
    const q = new URL(route.request().url()).searchParams;
    if (q.get('shown') === '1') {
      openWhenSaid &&= await page.locator('#k-confirm').evaluate((e) => e.open);
      aborted++;
      return route.abort();
    }
    if (q.get('canceled') === '1') canceled.push(q.toString());
    return route.continue();
  });
  await frameOf(page, 1).locator('#lan-address').fill('127.0.0.1:1');
  await page.evaluate(() => window.confirmQuit(1));
  await expect(page.locator('#k-confirm')).toBeVisible();
  await expect(page.locator('#k-cbody')).toHaveText('The telescope address has unsaved changes. Quitting discards them.');
  await expect.poll(() => aborted).toBeGreaterThan(0);
  expect(openWhenSaid).toBe(true);
  await page.locator('#k-ccancel').click();
  await expect(page.locator('#k-confirm')).toBeHidden();
  await expect.poll(() => canceled.length, { timeout: 5000 }).toBeGreaterThan(1);
  await expect(frameOf(page, 1).locator('#lan-address')).toHaveValue('127.0.0.1:1');
  expect(app.child.exitCode).toBe(null);
});

test("a tab's close answered after the window's ask leaves the window's confirmation, and closes no tab", async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan() });
  addGarden(app);
  await openShell(page, app);
  await page.getByRole('button', { name: 'Open a profile' }).click();
  await row(page, 'Garden').click();
  await expect(frameOf(page, 2).locator('#quit')).toBeEnabled();
  await ptab(page, 'Default').click();
  await frameOf(page, 1).locator('#lan-address').fill('127.0.0.1:1');
  // The tab's close, as its × asks it, waits for the tabs as the window
  // asks.
  let release, received, first = true;
  const gate = new Promise((resolve) => release = resolve), entered = new Promise((resolve) => received = resolve);
  await page.route(tabsAsk, async (route) => {
    if (!first) return route.continue();
    first = false;
    const response = await route.fetch();
    received();
    await gate;
    await route.fulfill({ response });
  });
  const closing = page.evaluate(() => askClose('/p/1/'));
  await entered;
  await page.evaluate(() => window.confirmQuit(1));
  await expect(page.locator('#k-ctitle')).toHaveText('Quit seestar-wormhole?');
  const canceled = page.waitForRequest((r) => tabsAsk.test(r.url()) && asked(r) === 'canceled');
  release();
  await closing;
  await expect(page.locator('#k-ctitle')).toHaveText('Quit seestar-wormhole?');
  await expect(page.locator('#k-cgo')).toHaveText('Quit');
  await page.locator('#k-ccancel').click();
  expect(new URL((await canceled).url()).searchParams.get('canceled')).toBe('1');
  await expect(page.locator('#profile-tabs').getByRole('tab')).toHaveCount(2);
  expect(app.child.exitCode).toBe(null);
});

test("a Copy Save under way is unsaved for the window's ask, its form edited back to the old settings", async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan('127.0.0.1:1'), 'copy.json': (folder) => ({ version: 1, folder }) });
  await openShell(page, app);
  const profile = frameOf(page, 1);
  await profile.getByRole('tab', { name: 'Copy', exact: true }).click();
  await profile.locator('#s-change').click();
  // The Save is written, but its answer, and any status read that would
  // tell the page of it, are held.
  let release, written;
  const gate = new Promise((resolve) => release = resolve), saved = new Promise((resolve) => written = resolve);
  await page.route('**/copy/api/status', async (route) => {
    await gate;
    await route.continue();
  });
  await page.route('**/copy/api/settings', async (route) => {
    const response = await route.fetch();
    written();
    await gate;
    await route.fulfill({ response });
  });
  try {
    await profile.getByLabel('Leave out', { exact: true }).fill('being-saved');
    await profile.locator('#f-save').click();
    await saved;
    await profile.getByLabel('Leave out', { exact: true }).fill('');
    expect(JSON.parse(fs.readFileSync(app.copyFile, 'utf8')).excludes).toEqual(['being-saved']);
    await expect(profile.locator('#tab-copy-unsaved')).toBeVisible();
    await page.evaluate(() => window.confirmQuit(1));
    await expect(page.locator('#k-confirm')).toBeVisible();
    await expect(page.locator('#k-cbody')).toHaveText('Copy settings have unsaved changes. Quitting discards them.');
    expect(await page.evaluate(() => said)).toBe('shown');
    await page.locator('#k-ccancel').click();
  } finally {
    release();
  }
  // Saved, the edit back is an edit from the new settings.
  const frame = page.frames().find((f) => f.url().includes('/p/1/'));
  await expect.poll(() => frame.evaluate(() => copySaving)).toBe(false);
  await expect(profile.locator('#tab-copy-unsaved')).toBeVisible();
  expect(app.child.exitCode).toBe(null);
});

test("a Copy Save whose answer is lost stays unsaved for the window's ask and the tab's close, its form edited back to the old settings", async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan('127.0.0.1:1'), 'copy.json': (folder) => ({ version: 1, folder }) });
  await openShell(page, app);
  const profile = frameOf(page, 1);
  await profile.getByRole('tab', { name: 'Copy', exact: true }).click();
  await profile.locator('#s-change').click();
  // The Save is written, then its connection drops; status reads are held
  // until the end.
  let release, written, resume;
  const gate = new Promise((resolve) => release = resolve), saved = new Promise((resolve) => written = resolve);
  const statusGate = new Promise((resolve) => resume = resolve);
  await page.route('**/copy/api/status', async (route) => {
    await statusGate;
    await route.continue();
  });
  await page.route('**/copy/api/settings', async (route) => {
    await route.fetch();
    written();
    await gate;
    await route.abort('connectionreset');
  });
  const closes = [];
  page.on('request', (r) => {
    if (r.url().endsWith('/api/tabs/close')) closes.push(r.url());
  });
  try {
    await profile.getByLabel('Leave out', { exact: true }).fill('being-saved');
    await profile.locator('#f-save').click();
    await saved;
    await profile.getByLabel('Leave out', { exact: true }).fill('');
    release();
    const frame = page.frames().find((f) => f.url().includes('/p/1/'));
    await expect.poll(() => frame.evaluate(() => copySaving)).toBe(false);
    expect(JSON.parse(fs.readFileSync(app.copyFile, 'utf8')).excludes).toEqual(['being-saved']);
    await expect(profile.locator('#f-saved')).toHaveText("Couldn't hear back from the save. Your changes may not have been saved; the app is checking.");
    await expect(profile.locator('#tab-copy-unsaved')).toBeVisible();
    await expect(profile.locator('#c-wait')).toBeVisible();
    await page.evaluate(() => window.confirmQuit(1));
    await expect(page.locator('#k-cbody')).toHaveText('Copy settings have unsaved changes. Quitting discards them.');
    expect(await page.evaluate(() => said)).toBe('shown');
    await page.locator('#k-ccancel').click();
    await page.getByRole('button', { name: 'Close Default' }).click();
    await expect(page.locator('#k-confirm')).toBeVisible();
    await expect(page.locator('#k-cgo')).toHaveText('Close and quit');
    await page.locator('#k-ccancel').click();
    expect(closes).toEqual([]);
  } finally {
    release();
    resume();
  }
  // Read since, the saved settings are what the edit back is unsaved
  // against.
  const frame = page.frames().find((f) => f.url().includes('/p/1/'));
  await expect.poll(() => frame.evaluate(() => copyBase.excludes.join())).toBe('being-saved');
  await expect(profile.locator('#tab-copy-unsaved')).toBeVisible();
  await expect(profile.getByLabel('Leave out', { exact: true })).toHaveValue('');
  expect(closes).toEqual([]);
  expect(app.child.exitCode).toBe(null);
});

test("with nothing to ask, the window's ask says so and shows nothing", async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan() });
  await openShell(page, app);
  const said = page.waitForRequest((r) => tabsAsk.test(r.url()) && asked(r) === 'clean');
  await page.evaluate(() => window.confirmQuit(1));
  expect(new URL((await said).url()).searchParams.get('clean')).toBe('1');
  await expect(page.locator('#k-confirm')).toBeHidden();
});

test("a reloaded shell says nothing of the window's ask its confirmation showed", async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan() });
  await openShell(page, app);
  await frameOf(page, 1).locator('#lan-address').fill('127.0.0.1:1');
  const shown = page.waitForRequest((r) => tabsAsk.test(r.url()) && asked(r) === 'shown');
  await page.evaluate(() => window.confirmQuit(1));
  await shown;
  const polls = [];
  page.on('request', (r) => {
    if (tabsAsk.test(r.url())) polls.push(asked(r));
  });
  await page.reload();
  await expect(frameOf(page, 1).locator('#quit')).toBeEnabled();
  await expect(page.locator('#k-confirm')).toBeHidden();
  await expect.poll(() => polls.length, { timeout: 5000 }).toBeGreaterThan(2);
  expect(polls.every((q) => q === '')).toBe(true);
});
