// The app's Copy tab: real passes from the Samba fixture's browse tree,
// on the route on this network, Stop and Check now, Folder in use from the
// CLI and from a second app, and the status, progress and focus rules with
// synthetic states.
const fs = require('node:fs');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { test, expect, share, refused, env, lan, readJSON, tab, field, openCopy, fakeStatus, longPath, copyViews } = require('./app');

// The browse tree has 7 files, all older than the first pass's age.
const copiedAll = /^Copied 7 files \(\d.* in .*\.$/;
const upToDate = /^Up to date\. Next check at \d\d:\d\d\.$/;
const off = 'Copying is off.';
const inUse = 'Another copy or delete is using this folder.';
const inUseText = "It's in another seestar-wormhole window, or a seestar-wormhole-cli sync or delete. Stop it, then start copying here.";

// copying is a saved route to the fixture, at address, and copy settings
// that copy to the app's folder.
const copying = (start, address = share) => ({
  'config.json': lan(address), 'copy.json': (folder) => ({ version: 1, folder, start_copying: start }),
});

const title = (page) => page.locator('#c-title');
const button = (page, name) => page.getByRole('button', { name, exact: true });
const chip = (page) => page.locator('#copy-chip');
// Copy's lines on Activity: the time, the source, then the message.
const copyEvents = (page, hasText) => page.locator('#events li[data-source="copy"]', { hasText });
const passes = (page) => copyEvents(page, /  pass done( |$)/);

test('Start copying after the first Save runs a pass, and the settings are locked while copying is on', async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan() });
  await openCopy(page, app.url);
  await field(page, 'Folder for your images').fill(app.folder);
  // This pass copies everything; a first setup copying FITS files only is
  // its own test.
  await page.getByLabel('What to copy').selectOption('Everything');
  await button(page, 'Save').click();

  await expect(title(page)).toHaveText(off);
  // Saving didn't start copying; the notice says Start copying is next.
  await expect(page.locator('#c-next')).toBeVisible();
  await button(page, 'Start copying').click();
  await expect(title(page)).toHaveText(upToDate, { timeout: 30000 });
  await expect(page.locator('#c-next')).toBeHidden();
  await expect(title(page)).toBeFocused();
  await expect(page.locator('#c-live')).toHaveText(upToDate);
  await expect(page.locator('#c-summary')).toHaveText(copiedAll);
  await expect(chip(page)).toHaveText('Up to date');
  await expect(button(page, 'Check now')).toBeVisible();
  await expect(button(page, 'Stop copying')).toBeVisible();
  await expect(button(page, 'Start copying')).toBeHidden();
  await expect(page.locator('#c-help')).toBeVisible();
  for (const f of ['00-notes.txt', 'empty.txt', 'MyWorks/M 31/Stacked_M 31.fit', 'MyWorks/M 31/Notes/log.txt']) {
    expect(fs.existsSync(path.join(app.folder, f)), f).toBe(true);
  }
  expect(fs.readFileSync(path.join(app.folder, 'MyWorks/M 31/Stacked_M 31.fit')).length).toBe(5760);
  await expect(passes(page)).toHaveCount(1);
  await expect(copyEvents(page, '  copying started')).toHaveCount(1);
  await tab(page, 'Activity').click();
  await expect(passes(page).first()).toBeVisible();
  await tab(page, 'Copy').click();

  // The settings can't change, nor the history clear, while copying is
  // on; its Stop copying unlocks them.
  await button(page, 'Change…').click();
  await expect(page.locator('#s-locked')).toBeVisible();
  await expect(field(page, 'Folder for your images')).toBeDisabled();
  await page.getByText('Copy history', { exact: true }).click();
  await expect(button(page, 'Clear history…')).toBeDisabled();
  await expect(page.locator('#h-clip')).toBeEnabled();
  await page.locator('#s-stop').click();
  await expect(page.locator('#s-locked')).toBeHidden();
  await expect(field(page, 'Folder for your images')).toBeEnabled();
  await expect(field(page, 'Folder for your images')).toBeFocused();
  await expect(button(page, 'Clear history…')).toBeEnabled();
  await expect(chip(page)).toBeHidden();
  await expect(title(page)).toHaveText(off);
  // The last pass's summary stays.
  await expect(page.locator('#c-summary')).toHaveText(copiedAll);
});

test('A first setup copies FITS files only, and leaves the JPG previews and other files', async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan() });
  await openCopy(page, app.url);
  const what = page.getByLabel('What to copy');
  await expect(what).toHaveValue('fits');
  await expect(what).toHaveAccessibleDescription("Copies .fit and .fits files; leaves the telescope's JPG previews and other files.");
  await expect(field(page, 'Only copy')).toBeHidden();
  await field(page, 'Folder for your images').fill(app.folder);
  await button(page, 'Save').click();
  await expect(page.locator('#c-next')).toBeVisible();
  expect(readJSON(app.copyFile).includes).toEqual(['*.fit', '*.fits']);

  await button(page, 'Start copying').click();
  await expect(title(page)).toHaveText(upToDate, { timeout: 30000 });
  await expect(page.locator('#c-summary')).toHaveText(/^Copied 1 file \(\d.* in .*\.$/);
  expect(fs.readFileSync(path.join(app.folder, 'MyWorks/M 31/Stacked_M 31.fit')).length).toBe(5760);
  for (const f of ['Stacked_M 31.jpg', 'Stacked_M 31_thn.jpg', '00-notes.txt', 'empty.txt', 'MyWorks/M 31/Notes/log.txt']) {
    expect(fs.existsSync(path.join(app.folder, f)), f).toBe(false);
  }
});

test('Clear history forgets the folder, and the next pass copies nothing again', async ({ page, startApp }) => {
  const app = await startApp(copying(true));
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText(upToDate, { timeout: 30000 });
  await expect(page.locator('#c-summary')).toHaveText(copiedAll);
  await button(page, 'Stop copying').click();
  await expect(title(page)).toHaveText(off);

  await page.getByText('Copy history', { exact: true }).click();
  const history = await page.locator('#h-path').textContent();
  expect(fs.existsSync(history)).toBe(true);
  // Cancel keeps it; focus goes back to the button.
  await button(page, 'Clear history…').click();
  await expect(page.getByRole('dialog', { name: 'Clear the copy history?' })).toContainText('No images will be deleted.');
  await page.keyboard.press('Escape');
  await expect(button(page, 'Clear history…')).toBeFocused();
  expect(fs.existsSync(history)).toBe(true);

  await button(page, 'Clear history…').click();
  await button(page, 'Clear history').click();
  await expect(page.locator('#h-result')).toHaveText('Copy history cleared.');
  expect(fs.existsSync(history)).toBe(false);

  // The files still in the folder are adopted, not copied again.
  await button(page, 'Start copying').click();
  await expect(title(page)).toHaveText(upToDate, { timeout: 30000 });
  await expect(page.locator('#c-summary')).toHaveText('No files were copied. 7 were already in your folder.');
  expect(fs.existsSync(history)).toBe(true);
});

test('Check now runs another pass, and Stop and Start move focus to the heading', async ({ page, startApp }) => {
  const app = await startApp(copying(true));
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText(upToDate, { timeout: 30000 });
  await expect(passes(page)).toHaveCount(1);

  await button(page, 'Check now').click();
  await expect(passes(page)).toHaveCount(2);
  await expect(title(page)).toHaveText(upToDate);
  await expect(page.locator('#c-summary')).toHaveText('No files were copied.');

  await button(page, 'Stop copying').click();
  await expect(title(page)).toHaveText(off);
  await expect(title(page)).toBeFocused();
  await expect(page.locator('#c-live')).toHaveText(off);
  await expect(button(page, 'Start copying')).toBeVisible();
  await expect(button(page, 'Check now')).toBeHidden();
  await expect(chip(page)).toBeHidden();

  await button(page, 'Start copying').click();
  await expect(title(page)).toHaveText(upToDate);
  await expect(title(page)).toBeFocused();
  await expect(passes(page)).toHaveCount(3);
});

// With the check for new files off, Start copying runs one pass, then
// copying turns itself off and says so; starting when the app opens does
// the same.
const once = 'Up to date. Checked once; copying is off.';
test('with the check for new files off, Start copying copies once and stops', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  await button(page, 'Change…').click();
  const repeat = page.getByRole('checkbox', { name: 'Check for new files every' });
  await expect(repeat).toBeChecked();
  await expect(repeat).toHaveAccessibleDescription("Turn this off to copy once: Start copying then copies what's new and stops.");
  await expect(page.getByRole('spinbutton', { name: 'Minutes between checks' })).toHaveValue('5');
  await repeat.uncheck();
  await button(page, 'Save').click();
  await expect(page.locator('#f-saved')).toHaveText('Settings saved.');
  await expect(page.locator('#s-summary')).toHaveText(`Copying to ${app.folder} once each time you start, skipping logs and system files.`);
  expect(JSON.parse(fs.readFileSync(app.copyFile, 'utf8'))).toMatchObject({ once: true, interval_minutes: 5 });

  await button(page, 'Start copying').click();
  await expect(title(page)).toHaveText(once, { timeout: 30000 });
  await expect(page.locator('#c-live')).toHaveText(once);
  await expect(page.locator('#c-summary')).toHaveText(copiedAll);
  await expect(chip(page)).toBeHidden();
  await expect(button(page, 'Start copying')).toBeVisible();
  await expect(button(page, 'Preview')).toBeVisible();
  await expect(button(page, 'Check now')).toBeHidden();
  await expect(button(page, 'Stop copying')).toBeHidden();
  await expect(page.locator('#c-help')).toBeHidden();
  await expect(passes(page)).toHaveCount(1);
  // Settings unlock once the check is done.
  await button(page, 'Change…').click();
  await expect(field(page, 'Folder for your images')).toBeEnabled();
  await expect(repeat).not.toBeChecked();

  // A whole number typed in another spelling is the interval copy once
  // keeps, saved as the server reads it.
  for (const [spelling, want] of [['12.0', 12], ['1e1', 10], ['+12', 12]]) {
    await repeat.check();
    await page.getByRole('spinbutton', { name: 'Minutes between checks' }).fill(spelling);
    await repeat.uncheck();
    await expect(page.getByRole('spinbutton', { name: 'Minutes between checks' })).toHaveValue(String(want));
    await button(page, 'Save').click();
    await expect(page.locator('#f-saved')).toHaveText('Settings saved.');
    expect(JSON.parse(fs.readFileSync(app.copyFile, 'utf8')), spelling).toMatchObject({ once: true, interval_minutes: want });
    await button(page, 'Change…').click();
  }
  await button(page, 'Cancel').click();

  // Starting when the app opens copies once too.
  const opens = await startApp({
    'config.json': lan(), 'copy.json': (folder) => ({ version: 1, folder, start_copying: true, once: true }),
  });
  await openCopy(page, opens.url);
  await expect(title(page)).toHaveText(once, { timeout: 30000 });
  await expect(page.locator('#c-summary')).toHaveText(copiedAll);
  await expect(button(page, 'Start copying')).toBeVisible();
  await expect(passes(page)).toHaveCount(1);
});

// A one-pass run can be done before the page hears that it started: the
// first state the page sees is done, which shows Start copying again, but
// the notice that Start copying is next still goes.
test('a one-pass Start done before its answer still clears the first-Save notice', async ({ page, startApp }) => {
  const app = await startApp({ 'config.json': lan() });
  await openCopy(page, app.url);
  await field(page, 'Folder for your images').fill(app.folder);
  await page.getByRole('checkbox', { name: 'Check for new files every' }).uncheck();
  await button(page, 'Save').click();
  await expect(page.locator('#c-next')).toBeVisible();

  // Status answers stay in hand from the press until the pass is done,
  // and then all say done; so does the answer to Start.
  let pressed = false, finished;
  const done = new Promise((resolve) => (finished = resolve));
  await page.route('**/copy/api/status', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    if (pressed) json.copy = await done;
    await route.fulfill({ response, json });
  });
  await page.route('**/copy/api/copy', async (route) => {
    const response = await route.fetch();
    if (route.request().postDataJSON().action !== 'start') return route.fulfill({ response });
    const headers = route.request().headers();
    let view;
    await expect.poll(async () => {
      view = (await (await page.request.get(new URL('copy/api/status', app.url).href, { headers })).json()).copy;
      return view.on ? 'copying' : view.state;
    }, { timeout: 30000 }).toBe('done');
    finished(view);
    await route.fulfill({ response, json: view });
  });
  pressed = true;
  await button(page, 'Start copying').click();
  await expect(title(page)).toHaveText(once, { timeout: 30000 });
  await expect(button(page, 'Start copying')).toBeVisible();
  await expect(page.locator('#c-next')).toBeHidden();
  await expect(passes(page)).toHaveCount(1);
});

test('the CLI copying to the same folder shows Folder in use until it stops', async ({ page, startApp }, testInfo) => {
  const home = testInfo.outputPath('cli');
  const folder = path.join(home, 'Seestar');
  fs.mkdirSync(home, { recursive: true });
  const cli = spawn(process.env.CLI_BIN, ['sync', '--endpoint', share, '--dest', folder], { env: env(home), stdio: ['ignore', 'pipe', 'pipe'] });
  let log = '';
  const exited = new Promise((resolve) => cli.on('exit', resolve));
  const passed = new Promise((resolve) => {
    const read = (b) => {
      log += b;
      if (log.includes('pass done')) resolve();
    };
    cli.stdout.on('data', read);
    cli.stderr.on('data', read);
  });
  try {
    await Promise.race([passed, exited.then((code) => { throw new Error('the CLI exited ' + code + ': ' + log); })]);

    const app = await startApp(copying(true), home);
    await openCopy(page, app.url);
    await expect(title(page)).toHaveText(inUse);
    await expect(page.locator('#c-text')).toHaveText(inUseText);
    await expect(page.locator('#c-box')).toHaveClass('notice err');
    await expect(page.locator('#c-live')).toHaveText(inUse);
    await expect(chip(page)).toBeHidden();
    await expect(button(page, 'Start copying')).toBeVisible();
    await expect(button(page, 'Stop copying')).toBeHidden();
    // The settings stay open: nothing is copying here.
    await button(page, 'Change…').click();
    await expect(page.locator('#s-locked')).toBeHidden();
    await expect(field(page, 'Folder for your images')).toBeEnabled();
    await button(page, 'Cancel').click();

    cli.kill('SIGINT');
    await exited;
    await button(page, 'Start copying').click();
    await expect(title(page)).toHaveText(upToDate, { timeout: 30000 });
    // The CLI copied everything into the same state.
    await expect(page.locator('#c-summary')).toHaveText('No files were copied.');
  } finally {
    cli.kill('SIGINT');
    await exited;
    await testInfo.attach('CLI log', { body: log, contentType: 'text/plain' });
  }
});

test('a second app on the same folder shows Folder in use until the first stops', async ({ page, context, startApp }) => {
  const first = await startApp(copying(true));
  await openCopy(page, first.url);
  await expect(title(page)).toHaveText(upToDate, { timeout: 30000 });

  const second = await startApp(copying(true), first.home);
  const other = await context.newPage();
  await openCopy(other, second.url);
  await expect(title(other)).toHaveText(inUse);
  await expect(button(other, 'Start copying')).toBeVisible();
  await expect(chip(other)).toBeHidden();

  await button(page, 'Stop copying').click();
  await expect(title(page)).toHaveText(off);
  await button(other, 'Start copying').click();
  await expect(title(other)).toHaveText(upToDate, { timeout: 30000 });
  await expect(other.locator('#c-summary')).toHaveText('No files were copied.');
  await expect(title(other)).toBeFocused();
});

test('the status region, bars and focus follow the stage, not each tick', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  let v = null;
  await fakeStatus(page, () => v);
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText(off);
  const live = page.locator('#c-live');
  const busy = page.locator('#c-busy');
  const bar = page.locator('#c-bar');
  // The Copy tab's status regions: its state, and the answers to an
  // address's folder offered, to Save and to the history's buttons.
  expect(await page.locator('#panel-copy [role=status]').evaluateAll((els) => els.map((e) => e.id))).toEqual(['c-live', 's-offer-result', 'f-saved', 'h-result']);
  await expect(live).toHaveAttribute('role', 'status');

  // Connecting and listing have an indeterminate bar with a label.
  v = { state: 'connecting', title: 'Connecting to ' + share + '…', contact: 'connecting' };
  await expect(live).toHaveText('Connecting to ' + share + '…');
  await expect(busy).toBeVisible();
  await expect(busy).toHaveAttribute('aria-label', 'Connecting');
  expect(await busy.evaluate((el) => el.hasAttribute('value') || el.hasAttribute('max'))).toBe(false);
  await expect(page.locator('#c-copying')).toBeHidden();

  v = { state: 'listing', title: 'Looking for new files…' };
  await expect(live).toHaveText('Looking for new files…');
  await expect(busy).toHaveAttribute('aria-label', 'Looking for new files');
  // Folder counts within listing change the heading, and the folder being
  // listed the line under the bar, not the status region.
  const path = page.locator('#c-path');
  v = { state: 'listing', title: 'Looking for new files… 3 folders checked.', path: 'Listing MyWorks/M 31…' };
  await expect(title(page)).toHaveText('Looking for new files… 3 folders checked.');
  await expect(path).toHaveText('Listing MyWorks/M 31…');
  v = { state: 'listing', title: 'Looking for new files… 4 folders checked.', path: 'Listing MyWorks/M 42…', tocopy: '312 to copy so far (4.1 GB)' };
  await expect(title(page)).toHaveText('Looking for new files… 4 folders checked.');
  await expect(path).toHaveText('Listing MyWorks/M 42…');
  // What is found to copy so far is under the title, not in the status
  // region, and wraps rather than losing its size.
  const tocopy = page.locator('#c-tocopy');
  await expect(tocopy).toHaveText('312 to copy so far (4.1 GB)');
  await expect(tocopy).toHaveCSS('white-space', 'normal');
  expect(await page.evaluate(() => {
    const t = document.querySelector('#c-title');
    return t.nextElementSibling.id;
  })).toBe('c-tocopy');
  // It keeps one line, with the whole path in its title.
  await expect(path).toHaveAttribute('title', 'Listing MyWorks/M 42…');
  await expect(path).toHaveCSS('white-space', 'nowrap');
  await expect(path).toHaveCSS('text-overflow', 'ellipsis');
  await expect(live).toHaveText('Looking for new files…');

  // Copying has a determinate bar with value and max, and per-file lines
  // outside the status region.
  const progress = (done, n) => ({
    state: 'copying', title: `Copying ${n} of 4 files`,
    progress: {
      done, total: 4000, bytes: `${done / 1000} kB of 4.0 kB`, speed: '1.2 MB/s', left: 'Less than a minute left',
      found: 'Found already in your folder: 1', flight: [{ path: 'MyWorks/M 31/Stacked_M 31.fit', percent: 25 }],
    },
  });
  v = progress(1000, 1);
  await expect(title(page)).toHaveText('Copying 1 of 4 files');
  await expect(live).toHaveText('Copying 1 of 4 files');
  await expect(busy).toBeHidden();
  await expect(path).toBeHidden();
  await expect(tocopy).toBeHidden();
  await expect(bar).toBeVisible();
  await expect(bar).toHaveAttribute('aria-label', 'Copied so far');
  await expect(bar).toHaveJSProperty('max', 4000);
  await expect(bar).toHaveJSProperty('value', 1000);
  await expect(page.locator('#c-bytes')).toHaveText('1 kB of 4.0 kB');
  await expect(page.locator('#c-speed')).toHaveText('1.2 MB/s');
  await expect(page.locator('#c-left')).toHaveText('Less than a minute left');
  await expect(page.locator('#c-found')).toHaveText('Found already in your folder: 1');
  await expect(page.locator('#c-flight li')).toHaveText(['MyWorks/M 31/Stacked_M 31.fit25%']);
  await expect(chip(page)).toHaveText('Copying');

  // Ticks within copying change the heading and bar, not the status region.
  v = progress(3000, 3);
  await expect(title(page)).toHaveText('Copying 3 of 4 files');
  await expect(bar).toHaveJSProperty('value', 3000);
  await expect(live).toHaveText('Copying 1 of 4 files');

  // A pass with failures: the notice and Show files, and a warning chip.
  v = {
    state: 'failures', title: 'Check finished with 1 file not copied. Next check at 21:40.', chip: '1 file not copied',
    summary: 'Copied 3 files (3.0 kB) in 2 s. 1 failed.',
    notice: '1 file couldn\'t be copied. It will be tried again at the next check.',
    failed: [{ path: 'MyWorks/M 31/Stacked_M 31.fit', reason: 'the connection was reset' }],
  };
  await expect(live).toHaveText('Check finished with 1 file not copied. Next check at 21:40.');
  await expect(bar).toBeHidden();
  await expect(page.locator('#c-failed')).toBeVisible();
  await expect(chip(page)).toHaveText('1 file not copied');
  await expect(chip(page)).toHaveClass('chip warn');
  await page.getByText('Show files').click();
  await expect(page.locator('#c-files li')).toHaveText(['MyWorks/M 31/Stacked_M 31.fit — the connection was reset']);

  // Background updates never move focus.
  await tab(page, 'Copy').focus();
  v = { state: 'unreachable', title: `Can't reach the telescope at ${share}.`, contact: 'err' };
  await expect(live).toHaveText(`Can't reach the telescope at ${share}.`);
  await expect(page.locator('#c-failed')).toBeHidden();
  await expect(tab(page, 'Copy')).toBeFocused();
});

test('Preview shows what Start would copy by folder and copies nothing; Start discards it', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText(off);
  const ptitle = page.locator('#c-ptitle');
  await expect(page.locator('#c-preview')).toBeHidden();
  await expect(page.locator('#c-pnote')).toHaveText('Nothing is copied until you start.');
  // The three buttons share one row, in order, and the hint is its own
  // line under them. Start's thicker border makes it taller, so the row
  // is compared at the buttons' middles.
  const row = [];
  for (const name of ['Start copying', 'Preview', 'Copy settings…']) row.push(await button(page, name).boundingBox());
  const middle = (b) => b.y + b.height / 2;
  for (let i = 1; i < row.length; i++) {
    expect(middle(row[i])).toBeCloseTo(middle(row[0]), 0);
    expect(row[i].x).toBeGreaterThan(row[i - 1].x + row[i - 1].width);
  }
  const note = await page.locator('#c-pnote').boundingBox();
  expect(note.y).toBeGreaterThanOrEqual(Math.max(...row.map((b) => b.y + b.height)));
  expect(note.x).toBe(row[0].x);
  await button(page, 'Preview').click();
  await expect(ptitle).toHaveText(/^Would copy 7 files \(\d.*\)$/, { timeout: 30000 });
  await expect(ptitle).toBeFocused();
  await expect(page.locator('#c-live')).toHaveText(/^Would copy 7 files /);
  await expect(page.locator('#c-psub')).toBeHidden();
  await expect(page.locator('#c-pgroups tr')).toHaveCount(4);
  await expect(page.locator('#c-pgroups tr').first()).toHaveText(/^Share2\d/);
  await expect(page.locator('#c-pgroups tr').nth(2)).toHaveText(/^MyWorks\/M 313\d/);
  // The buttons stay above the folder rows, however many there are.
  const start = await button(page, 'Start copying').boundingBox();
  expect(start.y).toBeLessThan((await page.locator('#c-ptable').boundingBox()).y);
  await expect(title(page)).toHaveText(off);
  await expect(chip(page)).toBeHidden();
  await expect(page.locator('#preview-chip')).toBeHidden();
  expect(fs.existsSync(app.folder) ? fs.readdirSync(app.folder) : []).toEqual([]);
  await expect(passes(page)).toHaveCount(0);

  // Start copies and drops the preview; after it, nothing is left to copy.
  await button(page, 'Start copying').click();
  await expect(title(page)).toHaveText(upToDate, { timeout: 30000 });
  await expect(page.locator('#c-preview')).toBeHidden();
  await expect(button(page, 'Preview')).toBeHidden();
  await button(page, 'Stop copying').click();
  await expect(title(page)).toHaveText(off);
  await button(page, 'Preview').click();
  await expect(ptitle).toHaveText('Nothing to copy.', { timeout: 30000 });
  await expect(page.locator('#c-psub')).toHaveText('Already copied or in your folder 7');
  await expect(page.locator('#c-ptable')).toBeHidden();
});

test('Saving a new selection discards the preview', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  await button(page, 'Preview').click();
  await expect(page.locator('#c-ptitle')).toHaveText(/^Would copy 7 files /, { timeout: 30000 });

  await button(page, 'Change…').click();
  await field(page, 'Leave out').fill('Video');
  await button(page, 'Save').click();
  await expect(page.locator('#f-saved')).toHaveText('Settings saved.');
  await expect(page.locator('#c-preview')).toBeHidden();
  await expect(page.locator('#c-live')).toHaveText(off);
});

test('an unreachable telescope is worded as Copy words it', async ({ page, startApp }) => {
  const app = await startApp(copying(false, refused));
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText(off);
  await button(page, 'Preview').click();
  await expect(page.locator('#c-ptitle')).toHaveText(`Can't reach the telescope at ${refused}.`, { timeout: 30000 });
  await expect(page.locator('#c-ptext')).toHaveText(/ Preview again to retry\.$/);
  await expect(page.locator('#c-preview')).toHaveClass('notice err');
  await expect(button(page, 'Preview')).toBeVisible();
});

test('a running preview has a bar and Cancel, which moves focus to the heading and is announced', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  let v = null;
  await fakeStatus(page, () => v);
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText(off);
  const base = { state: 'off', on: false, chip: '', title: off };
  v = { ...base, preview: { state: 'running', title: 'Looking for new files… 3 folders checked.', chip: 'Previewing copy' } };
  await expect(page.locator('#c-ptitle')).toHaveText('Looking for new files… 3 folders checked.');
  await expect(page.locator('#c-live')).toHaveText('Looking for new files… 3 folders checked.');
  await expect(page.locator('#c-pbusy')).toBeVisible();
  // The header's bubble names it while it runs.
  await expect(page.locator('#preview-chip')).toHaveText('Previewing copy');
  await expect(page.locator('#preview-chip')).toBeVisible();
  await expect(page.locator('#c-pbusy')).toHaveAttribute('aria-label', 'Previewing');
  await expect(button(page, 'Preview')).toBeHidden();
  await expect(button(page, 'Start copying')).toBeVisible();
  // Folder counts change the heading, and the folder being listed the line
  // under the bar, not the status region.
  v = { ...base, preview: { state: 'running', title: 'Looking for new files… 4 folders checked.', path: 'Listing MyWorks/M 31…', tocopy: '1 to copy so far (2 B)' } };
  await expect(page.locator('#c-ptitle')).toHaveText('Looking for new files… 4 folders checked.');
  await expect(page.locator('#c-ptocopy')).toHaveText('1 to copy so far (2 B)');
  await expect(page.locator('#c-ptocopy')).toHaveCSS('white-space', 'normal');
  await expect(page.locator('#c-ppath')).toHaveText('Listing MyWorks/M 31…');
  await expect(page.locator('#c-ppath')).toHaveAttribute('title', 'Listing MyWorks/M 31…');
  await expect(page.locator('#c-ppath')).toHaveCSS('text-overflow', 'ellipsis');
  await expect(page.locator('#c-live')).toHaveText('Looking for new files… 3 folders checked.');

  // A preview that ends while Cancel has focus moves it to the result.
  await button(page, 'Cancel').focus();
  v = { ...base, preview: { state: 'done', title: 'Would copy 2 files (2 B)' } };
  await expect(page.locator('#c-ptitle')).toBeFocused();
  await expect(page.locator('#c-live')).toHaveText('Would copy 2 files (2 B)');
  await expect(page.locator('#preview-chip')).toBeHidden();
  await expect(button(page, 'Cancel')).toBeHidden();
  await expect(page.locator('#c-ppath')).toBeHidden();
  await expect(page.locator('#c-ptocopy')).toBeHidden();

  // Cancel goes to the app, which has no preview to drop.
  v = { ...base, preview: { state: 'running', title: 'Looking for new files…' } };
  await expect(button(page, 'Cancel')).toBeVisible();
  await page.route('**/copy/api/copy', async route => {
    const request = route.request();
    if (request.method() === 'POST' && request.postDataJSON().action === 'cancel') v = null;
    await route.continue();
  });
  await button(page, 'Cancel').click();
  await expect(page.locator('#c-preview')).toBeHidden();
  await expect(button(page, 'Cancel')).toBeHidden();
  await expect(button(page, 'Preview')).toBeVisible();
  await expect(title(page)).toBeFocused();
  await expect(page.locator('#c-live')).toHaveText('Preview canceled. Nothing was copied.');
});

for (const colorScheme of ['light', 'dark']) {
  test(`Copy tab screenshots in ${colorScheme}`, async ({ page, startApp }, testInfo) => {
    await page.emulateMedia({ colorScheme });
    const shot = (name) => page.screenshot({
      fullPage: true,
      path: path.join(__dirname, '..', 'screenshots', `${testInfo.project.name}-${colorScheme}-copy-${name}.png`),
    });
    const app = await startApp(copying(false));
    let v = null;
    await fakeStatus(page, () => v);
    await openCopy(page, app.url);
    await expect(title(page)).toHaveText(off);
    await shot('off');
    v = copyViews.copying;
    await expect(page.locator('#c-flight li').first()).toHaveText(longPath + '40%');
    await shot('copying');
    v = copyViews.failures;
    await expect(page.locator('#c-failed')).toBeVisible();
    await page.getByText('Show files').click();
    await shot('failures');
    v = { state: 'inuse', on: false, chip: '', title: inUse, text: inUseText };
    await expect(title(page)).toHaveText(inUse);
    await shot('inuse');
  });
}

// The actions that use the saved Copy settings, and the note they wait on.
const waiting = ['Start copying', 'Preview'];
const copyWait = 'Save or cancel your changes to Copy settings first.';
const lanWait = 'Save or cancel the address on the Connection tab first.';
const marker = (page, name) => page.locator('#tab-' + name + '-unsaved');

test('unsaved Copy settings stop Preview and Start until Save or Cancel, and mark the Copy tab', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText(off);
  await button(page, 'Change…').click();
  const out = field(page, 'Leave out');
  // A blank line is saved as nothing, so it isn't an unsaved change.
  await out.fill('\n\n');
  await expect(page.locator('#c-wait')).toBeHidden();
  await expect(marker(page, 'copy')).toBeHidden();

  await out.fill('MyWorks');
  const wait = page.locator('#c-wait');
  await expect(wait).toHaveText(copyWait);
  for (const name of waiting) {
    await expect(button(page, name)).toBeDisabled();
    await expect(button(page, name)).toHaveAccessibleDescription(new RegExp(copyWait.replace('.', '\\.') + '$'));
  }
  await expect(marker(page, 'copy')).toBeVisible();
  await expect(tab(page, 'Copy')).toHaveAccessibleDescription('Unsaved changes.');
  await expect(marker(page, 'connection')).toBeHidden();

  // The edits stay across a tab switch, and Browse and Free up space say
  // they use the saved settings.
  await tab(page, 'Browse').click();
  await expect(page.locator('#b-unsaved')).toHaveText("Browse's statuses use the saved Copy settings, not your unsaved changes.");
  await expect(page.locator('#b-wait')).toBeHidden();
  await tab(page, 'Free up space').click();
  await expect(page.locator('#x-unsaved')).toHaveText('Free up space uses the saved Copy settings, not your unsaved changes.');
  await expect(button(page, 'Preview what to delete')).toBeEnabled();
  await tab(page, 'Copy').click();
  await expect(out).toHaveValue('MyWorks');
  await expect(marker(page, 'copy')).toBeVisible();

  // Back to the saved value is saved again.
  await out.fill('');
  await expect(wait).toBeHidden();
  for (const name of waiting) await expect(button(page, name)).toBeEnabled();
  await expect(marker(page, 'copy')).toBeHidden();
  await expect(tab(page, 'Copy')).toHaveAccessibleDescription('');

  // Cancel puts the saved settings back.
  await out.fill('MyWorks');
  await expect(button(page, 'Preview')).toBeDisabled();
  await button(page, 'Cancel').click();
  await expect(wait).toBeHidden();
  await expect(button(page, 'Preview')).toBeEnabled();
  await expect(marker(page, 'copy')).toBeHidden();
  await tab(page, 'Browse').click();
  await expect(page.locator('#b-unsaved')).toBeHidden();
  await tab(page, 'Copy').click();

  // Save does too, and Preview then uses what was saved.
  await button(page, 'Change…').click();
  await out.fill('MyWorks');
  await button(page, 'Save').click();
  await expect(page.locator('#f-saved')).toHaveText('Settings saved.');
  await expect(wait).toBeHidden();
  await expect(marker(page, 'copy')).toBeHidden();
  await button(page, 'Preview').click();
  await expect(page.locator('#c-ptitle')).toHaveText(/^Would copy \d+ files? /, { timeout: 30000 });
  await expect(page.locator('#c-pgroups tr', { hasText: 'MyWorks' })).toHaveCount(0);
});

test('an unsaved address stops Copy, Browse and Free up space until Save or Cancel, and marks Connection', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText(off);
  await tab(page, 'Connection').click();
  const address = page.locator('#lan-address');
  const cancel = page.locator('#lan-cancel');
  await expect(cancel).toBeHidden();
  // The saved address in another spelling is the saved address.
  await address.fill(' ' + share + ' ');
  await expect(cancel).toBeHidden();
  await expect(marker(page, 'connection')).toBeHidden();

  await address.fill(refused);
  await expect(cancel).toBeVisible();
  await expect(marker(page, 'connection')).toBeVisible();
  await expect(tab(page, 'Connection')).toHaveAccessibleDescription('Unsaved changes.');
  await page.getByRole('button', { name: 'Test', exact: true }).click();
  await expect(page.locator('#lan-result')).toHaveText(/refused port 1/);
  await expect(cancel).toBeVisible();

  await tab(page, 'Copy').click();
  await expect(page.locator('#c-wait')).toHaveText(lanWait);
  for (const name of waiting) {
    await expect(button(page, name)).toBeDisabled();
    await expect(button(page, name)).toHaveAccessibleDescription(new RegExp(lanWait.replace('.', '\\.') + '$'));
  }
  await tab(page, 'Browse').click();
  await expect(page.locator('#b-wait')).toHaveText(lanWait);
  await expect(page.locator('#b-frame')).toHaveAttribute('inert', '');
  await tab(page, 'Free up space').click();
  const find = button(page, 'Preview what to delete');
  await expect(find).toBeDisabled();
  await expect(find).toHaveAccessibleDescription('Nothing is deleted until you confirm. ' + lanWait);
  await expect(page.locator('#x-wait')).toBeVisible();

  // Cancel puts the saved address back and clears what Test said of the
  // other one.
  await tab(page, 'Connection').click();
  await cancel.click();
  await expect(address).toHaveValue(share);
  await expect(address).toBeFocused();
  await expect(page.locator('#lan-result')).toHaveText('');
  await expect(page.locator('#lan-address-error')).toBeHidden();
  await expect(cancel).toBeHidden();
  await expect(marker(page, 'connection')).toBeHidden();
  await tab(page, 'Free up space').click();
  await expect(find).toBeEnabled();
  await expect(page.locator('#x-wait')).toBeHidden();
  await tab(page, 'Browse').click();
  await expect(page.locator('#b-wait')).toBeHidden();
  await expect(page.locator('#b-frame')).not.toHaveAttribute('inert', '');
  await tab(page, 'Copy').click();
  for (const name of waiting) await expect(button(page, name)).toBeEnabled();
});

test('an unsaved address pauses Browse, its history and a reload included, keeping its view', async ({ page, startApp }) => {
  let lists = 0;
  await page.route('**/browse/api/list?**', route => {
    lists++;
    return route.continue();
  });
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  await tab(page, 'Browse').click();
  const frame = page.frameLocator('#b-frame');
  await frame.getByRole('link', { name: 'MyWorks/' }).click();
  await expect(frame.locator('#crumbs')).toContainText('MyWorks');
  await tab(page, 'Connection').click();
  await page.locator('#lan-address').fill(refused);
  await tab(page, 'Browse').click();
  await expect(page.locator('#b-frame')).toHaveAttribute('data-paused', '');
  // Back, or a reload of the frame, lists nothing while the address is
  // unsaved; the folder shown stays.
  const before = lists;
  await page.evaluate(() => document.getElementById('b-frame').contentWindow.history.back());
  await page.waitForTimeout(1500);
  expect(lists).toBe(before);
  await expect(frame.locator('#crumbs')).toContainText('MyWorks');
  await page.evaluate(() => document.getElementById('b-frame').contentWindow.location.reload());
  await page.waitForTimeout(1500);
  expect(lists).toBe(before);
  // Cancel resumes it, at the folder last asked for.
  await tab(page, 'Connection').click();
  await page.locator('#lan-cancel').click();
  await expect.poll(() => lists).toBeGreaterThan(before);
  await tab(page, 'Browse').click();
  await expect(frame.getByRole('link', { name: 'MyWorks/' })).toBeVisible();
});

test('a Save under way holds Preview and Cancel until its answer is in', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  await button(page, 'Change…').click();
  await field(page, 'Leave out').fill('MyWorks');
  let release, received;
  const gate = new Promise(resolve => release = resolve), entered = new Promise(resolve => received = resolve);
  await page.route('**/copy/api/settings', async route => {
    received();
    await gate;
    await route.continue();
  });
  await page.locator('#f-save').click();
  await entered;
  try {
    await expect(page.locator('#f-cancel')).toBeDisabled();
    await expect(button(page, 'Preview')).toBeDisabled();
    await expect(page.locator('#c-wait')).toHaveText(copyWait);
  } finally {
    release();
  }
  await expect(page.locator('#f-saved')).toHaveText('Settings saved.');
  await expect(button(page, 'Preview')).toBeEnabled();
  await expect(page.locator('#c-wait')).toBeHidden();
});

test('a status read that a Save overtakes leaves an edit back to the old settings unsaved', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  await button(page, 'Change…').click();
  // The next status read is held until after the Save.
  let release, received, first = true, answered = false;
  const gate = new Promise(resolve => release = resolve), entered = new Promise(resolve => received = resolve);
  await page.route('**/copy/api/status', async route => {
    if (!first) return route.continue();
    first = false;
    const response = await route.fetch();
    received();
    await gate;
    await route.fulfill({ response });
    answered = true;
  });
  await page.evaluate(() => void copyRefresh());
  await entered;
  await field(page, 'Leave out').fill('newly-saved');
  await page.locator('#f-save').click();
  await expect(page.locator('#f-saved')).toHaveText('Settings saved.');
  await button(page, 'Change…').click();
  await field(page, 'Leave out').fill('');
  const asked = [];
  page.on('request', r => {
    if (/\/copy\/api\/(start|check|preview)/.test(r.url())) asked.push(r.url());
  });
  release();
  await expect.poll(() => answered).toBe(true);
  // As the late answer lands, before any later read could mend it.
  expect(await page.evaluate(() => ({ unsaved: !$('tab-copy-unsaved').hidden, preview: $('c-pbtn').disabled, wait: $('c-wait').textContent }))).toEqual({ unsaved: true, preview: true, wait: copyWait });
  await page.evaluate(() => press({ currentTarget: $('c-pbtn') }, 'preview'));
  expect(readJSON(app.copyFile).excludes).toEqual(['newly-saved']);
  expect(asked).toEqual([]);
});

test('a focused action turned off by unsaved changes passes focus to its note', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  // The address changes on another tab's form while Preview has focus.
  await button(page, 'Preview').focus();
  await page.locator('#lan-address').evaluate((input, address) => {
    input.value = address;
    input.dispatchEvent(new Event('input'));
  }, refused);
  await expect(page.locator('#c-wait')).toBeFocused();
  await expect(page.locator('#c-wait')).toHaveText(lanWait);
});

test('Quit asks first while a form has unsaved changes', async ({ page, startApp }) => {
  const app = await startApp(copying(false));
  await openCopy(page, app.url);
  await button(page, 'Change…').click();
  await field(page, 'Leave out').fill('MyWorks');
  const dialog = page.locator('#q-confirm');
  await page.locator('#quit').click();
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole('heading')).toHaveText('Quit seestar-wormhole?');
  await expect(page.locator('#q-cbody')).toHaveText('Copy settings have unsaved changes. Quitting discards them.');
  await expect(page.locator('#q-ccancel')).toBeFocused();
  await page.locator('#q-ccancel').click();
  await expect(dialog).toBeHidden();
  await expect(page.locator('#quit')).toBeFocused();
  expect(app.child.exitCode).toBe(null);

  await page.locator('#quit').click();
  await page.locator('#q-cgo').click();
  expect(await app.exited).toBe(0);
});

test('copying that waits to start as the app opens shows Stop copying, and locks the address and route until it is pressed', async ({ page, startApp }) => {
  const app = await startApp(copying(true, ''));
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText('Copying starts once the connection is ready.');
  await expect(button(page, 'Stop copying')).toBeVisible();
  await expect(button(page, 'Start copying')).toBeHidden();
  await tab(page, 'Connection').click();
  await expect(page.locator('#lan-address')).toBeDisabled();
  await expect(page.locator('#route-account')).toBeDisabled();
  await expect(page.locator('#route-help')).toBeVisible();
  await tab(page, 'Copy').click();
  await button(page, 'Stop copying').click();
  await expect(title(page)).toHaveText(off);
  await expect(button(page, 'Start copying')).toBeVisible();
  await expect(button(page, 'Stop copying')).toBeHidden();
  await tab(page, 'Connection').click();
  await expect(page.locator('#lan-address')).toBeEnabled();
  await expect(page.locator('#route-account')).toBeEnabled();
});

test('copying that waits to start as the app opens locks the settings until Stop, and nothing is copied after', async ({ page, startApp }) => {
  // With no address saved, the start waits for one.
  const app = await startApp(copying(true, ''));
  await openCopy(page, app.url);
  await expect(title(page)).toHaveText('Copying starts once the connection is ready.');
  await page.locator('#s-change').click();
  await expect(field(page, 'Folder for your images')).toBeDisabled();
  await expect(page.locator('#s-locked')).toHaveText(/^Stop copying to change settings\./);
  await page.locator('#s-stop').click();
  await expect(field(page, 'Folder for your images')).toBeEnabled();
  await expect(page.locator('#s-locked')).toBeHidden();
  await expect(title(page)).toHaveText(off);
  // The address comes, and the start as the app opens doesn't follow it.
  await tab(page, 'Connection').click();
  await page.locator('#lan-address').fill(share);
  await page.locator('#lan-save').click();
  await expect(page.locator('#lan-cancel')).toBeHidden();
  await page.waitForTimeout(3000);
  await tab(page, 'Copy').click();
  await expect(title(page)).toHaveText(off);
  await expect(passes(page)).toHaveCount(0);
  expect(fs.existsSync(path.join(app.folder, 'MyWorks'))).toBe(false);
});
