// Copy, Browse and Free up space, against the production markup and the
// server's own statuses.
const copyAssert = (ok, message) => {if (!ok) throw new Error(message);};

function copyFixture(st, status) {
  initialized = connected = true;
  pending = lanPending = '';
  lanReach = null;
  load(status.settings);
  render(status);
}

async function checkCopyUnlock(st) {
  copyAssert(!st.locked.copy_unlocked && st.unlocked.copy_unlocked && st.unlocked.copy_reach === '', 'server statuses changed shape');
  copyFixture(st, st.locked);
  for (const tab of copyTabNames) {
    copyAssert($('tab-' + tab).disabled && $('tab-' + tab).getAttribute('aria-describedby') === 'tabs-note', tab + ' opened before a route was saved');
  }
  copyAssert(!$('tabs-note').hidden, 'the locked tabs lost their note');
  render(st.unlocked);
  for (const tab of copyTabNames) {
    copyAssert(!$('tab-' + tab).disabled && $('tab-' + tab).getAttribute('aria-describedby') === null, tab + ' did not open after a LAN save');
  }
  copyAssert($('tabs-note').hidden, 'the note stayed after the tabs opened');
  selectTab('copy');
  copyAssert(currentTab === 'copy' && !$('panel-copy').hidden && $('panel-connection').hidden, 'Copy could not be selected');
  copyAssert($('copy-reach').hidden, 'a ready route showed the reach notice');
  // Each reach state words the notice, and its link opens what it names.
  for (const [reach, wording, link, focus] of [
    ['not_connected', 'Not connected.', 'Go to Connection', 'start'],
    ['no_lan_address', "Save the telescope's address on the Connection tab first.", 'Go to Connection', 'lan-address']
  ]) {
    render({...st.unlocked, copy_reach: reach});
    selectTab('free');
    copyAssert(!$('copy-reach').hidden && $('copy-reach-text').textContent === wording && $('copy-reach-go').textContent === link, reach + ' notice');
    $('advanced').open = false;
    goReach();
    copyAssert(currentTab === 'connection' && !$('panel-connection').hidden && $('copy-reach').hidden, reach + ' link did not open Connection');
    copyAssert(document.activeElement === $(focus) || document.activeElement === $('tab-connection'), reach + ' link focused ' + JSON.stringify(document.activeElement?.attributes));
    copyAssert($('advanced').open === false, reach + ' link opened Advanced');
    if (reach === 'no_lan_address') copyAssert(routeChoice === 'lan', 'the LAN link did not choose On this network');
  }
  // Only a repeating copy, and only on Copy, says it resumes.
  render({...st.unlocked, copy_reach: 'not_connected'});
  for (const [copy, settings, tab, wording] of [
    [st.after.copy, st.after.settings, 'copy', 'Not connected.'],
    [{...st.after.copy, on: true}, st.after.settings, 'copy', 'Not connected. Copying resumes at the next check after you connect.'],
    [{...st.after.copy, on: true}, st.after.settings, 'browse', 'Not connected.'],
    [{...st.after.copy, on: true}, st.after.settings, 'free', 'Not connected.'],
    [{...st.after.copy, on: true}, {...st.after.settings, once: true}, 'copy', 'Not connected.']
  ]) {
    copyRender({...st.after, copy, settings});
    selectTab(tab);
    copyAssert(!$('copy-reach').hidden && $('copy-reach-text').textContent === wording, tab + (copy.on ? ' on' : ' off') + (settings.once ? ' once' : '') + ': ' + $('copy-reach-text').textContent);
  }
  // Losing the route while on a copy tab falls back to Connection.
  render(st.unlocked);
  selectTab('browse');
  render(st.locked);
  copyAssert(currentTab === 'connection' && $('panel-browse').hidden && $('tab-browse').disabled, 'a locked tab stayed selected');
  // The header chip shows only once copy is set up.
  copyRender(st.before);
  copyAssert($('copy-chip').hidden, 'the copy chip shows before setup');
}

async function checkCopySetup(st) {
  copyFixture(st, st.unlocked);
  copyAssert(!st.before.set_up && st.after.set_up && st.saved.browse_changed, 'server statuses changed shape');
  copyRender(st.before);
  // The form and its controls are on the Copy tab, where focus can go back.
  selectTab('copy');
  copyAssert($('c-main').hidden && !$('s-first').hidden && $('s-line').hidden, 'the first visit shows the copy controls');
  copyAssert(!$('copy-form').hidden && $('f-cancel').hidden && $('f-save').textContent === 'Save', 'the first visit lacks the form or Save, or has Cancel');
  copyAssert($('f-builtin').textContent === st.before.default_excludes.join(' · '), 'built-in excludes');
  copyAssert($('b-frame').src === 'browse/', 'Browse waited for settings');
  // A first setup starts on FITS files only, with Only copy hidden.
  copyAssert($('f-what').value === 'fits' && $('f-in').value === '*.fit\n*.fits' && $('f-in-box').hidden && !$('f-what-help').hidden, 'the first setup is not on FITS files only: ' + $('f-what').value);
  // A field error goes under its field and takes focus.
  const calls = [];
  api = async (action, body, base) => {
    calls.push([action, base]);
    throw {fields: {folder: 'Choose a folder.'}};
  };
  await copySave();
  copyAssert(!$('f-folder-err').hidden && $('f-folder-err').textContent === 'Choose a folder.' && $('f-folder').getAttribute('aria-invalid') === 'true', 'the folder error is not shown');
  copyAssert(document.activeElement === $('f-folder') && !$('f-save').disabled, 'the folder error did not take focus');
  copyAssert(calls.length === 1 && calls[0][0] === 'settings' && calls[0][1] === '/copy/api/', 'Save posted elsewhere');
  // The first Save: the summary replaces the form, and Browse loads.
  let sent = null;
  api = async (action, body) => {
    if (action === 'settings') {
      sent = body;
      return st.saved;
    }
    return st.after;
  };
  $('f-folder').value = st.saved.settings.folder;
  $('f-ex').value = 'Video';
  await copySave();
  copyAssert(sent && sent.folder === st.saved.settings.folder && sent.interval === '5' && sent.files_at_once === '4' && sent.excludes.join() === 'Video' && sent.includes.join() === '*.fit,*.fits', 'Save sent ' + JSON.stringify(sent));
  // The Save names the telescope, and its folder, the page showed.
  copyAssert(st.before.telescope.token && sent.token === st.before.telescope.token, 'Save sent token ' + sent.token);
  copyAssert($('f-folder-err').hidden && !$('f-folder').getAttribute('aria-invalid'), 'the old error stayed');
  copyAssert(!$('c-main').hidden && $('s-first').hidden && !$('s-line').hidden && $('copy-form').hidden, 'the summary did not replace the form');
  copyAssert($('s-summary').textContent === 'Copying to ' + st.saved.settings.folder + ' every 5 min, skipping logs and system files, leaving out Video.', 'summary: ' + $('s-summary').textContent);
  copyAssert($('b-frame').src === 'browse/', 'Browse did not load after the first save');
  copyAssert(document.activeElement === $('c-next') && !$('c-next').hidden, 'the first save did not say Start copying is next');
  copyAssert(!$('h-details').hidden && $('h-path').textContent === st.after.history, 'Copy history');
  // Change… opens the form; Cancel puts the saved values back.
  openCopyForm();
  copyAssert(!$('copy-form').hidden && $('s-change').getAttribute('aria-expanded') === 'true' && !$('f-cancel').hidden && $('f-save').textContent === 'Save', 'Change… did not open the form');
  $('f-folder').value = '/elsewhere';
  renderHistory();
  copyAssert($('h-saved').hidden && !$('h-unsaved').hidden, 'an unsaved folder showed the old history');
  closeCopyForm();
  copyAssert($('copy-form').hidden && $('f-folder').value === st.saved.settings.folder && $('s-change').getAttribute('aria-expanded') === 'false' && document.activeElement === $('s-change'), 'Cancel kept the edit');
  // A later save says so in place.
  openCopyForm();
  await copySave();
  copyAssert($('f-saved').textContent === 'Settings saved.' && document.activeElement === $('s-change'), 'a later save lacks its confirmation');
  copyAssert($('copy-chip').hidden && !st.after.copy.chip, 'the copy chip shows while copying is off');
  copyAssert($('preview-chip').hidden && $('free-chip').hidden, 'an idle preview or delete showed its bubble');
  // While copying runs, its chip shows and opens Copy.
  const running = {...st.after, copy: {...st.after.copy, state: 'copying', on: true, chip: 'Copying'}};
  copyRender(running);
  copyAssert(!$('copy-chip').hidden && $('copy-chip').textContent === 'Copying' && $('copy-chip').className === 'chip on', 'the copy chip is hidden while copying');
  selectTab('connection');
  $('copy-chip').dispatchEvent({type: 'click'});
  copyAssert(currentTab === 'copy' && document.activeElement === $('tab-copy'), 'the copy chip did not open Copy');
  render(st.locked);
  copyRender(running);
  copyAssert($('copy-chip').hidden, 'the copy chip shows without a route');
}

async function checkCopyWhat(st) {
  copyFixture(st, st.unlocked);
  // What to copy is derived from Only copy's patterns.
  // Saved patterns are compared exactly as saved, since selection keeps
  // their spaces; Save drops blank lines typed in the box.
  for (const [includes, want] of [
    [[], 'all'],
    [[''], 'custom'],
    [['  '], 'custom'],
    [['*.fit', '*.fits'], 'fits'],
    [['*.fits', '*.fit'], 'fits'],
    [['', '*.fit', '  ', '*.fits', ''], 'custom'],
    [[' *.fit ', '*.fits'], 'custom'],
    [[' *.fit', '*.fits'], 'custom'],
    [['*.fit\t', '*.fits'], 'custom'],
    [['*.fit', '*.fits', '*.fit'], 'fits'],
    [['*.fit', '*.fits', '*.jpg'], 'custom'],
    [['*.fit'], 'custom'],
    [['*.FIT', '*.fits'], 'custom'],
    [['*.tif'], 'custom']
  ]) {
    copyAssert(copyWhat(includes) === want, JSON.stringify(includes) + ' is ' + copyWhat(includes) + ', not ' + want);
  }
  // A saved file shows its derived option, and Only copy only for Custom.
  for (const [includes, want] of [[[], 'all'], [['*.fits', '*.fit'], 'fits'], [['*.jpg'], 'custom']]) {
    copyFilled = false;
    copyRender({...st.after, settings: {...st.after.settings, includes}});
    copyAssert($('f-what').value === want && $('f-in').value === includes.join('\n'), JSON.stringify(includes) + ' loaded as ' + $('f-what').value);
    copyAssert($('f-in-box').hidden === (want !== 'custom') && $('f-what-help').hidden === (want !== 'fits'), want + ' showed the wrong fields');
  }
  // Each pick fills or empties Only copy, and Save sends it; the saved
  // patterns show their own option, so Custom saved as the FITS pair comes
  // back as FITS files only.
  let sent = null, saved = st.after.settings;
  api = async (action, body) => {
    if (action === 'settings') {
      sent = body;
      saved = {...st.saved.settings, includes: body.includes};
      return {...st.saved, settings: saved};
    }
    return {...st.after, settings: saved};
  };
  openCopyForm();
  $('f-in').value = '*.jpg\n*.png';
  for (const [what, want, saved] of [['custom', '*.jpg,*.png', 'custom'], ['fits', '*.fit,*.fits', 'fits'], ['custom', '*.fit,*.fits', 'fits'], ['all', '', 'all'], ['fits', '*.fit,*.fits', 'fits']]) {
    $('f-what').value = what;
    $('f-what').dispatchEvent({type: 'change'});
    copyAssert($('f-in-box').hidden === (what !== 'custom') && $('f-what-help').hidden === (what !== 'fits'), what + ' showed the wrong fields');
    await copySave();
    copyAssert(sent && sent.includes.join() === want, what + ' sent ' + JSON.stringify(sent?.includes));
    copyAssert($('f-what').value === saved, what + ' saved as ' + $('f-what').value);
    openCopyForm();
  }
  // Picking FITS files only or Everything drops an Only copy error.
  $('f-what').value = 'custom';
  $('f-what').dispatchEvent({type: 'change'});
  showErrors({includes: 'Bad pattern.'});
  copyAssert(!$('f-in-err').hidden && $('f-in').getAttribute('aria-invalid') === 'true', 'the Only copy error is not shown');
  $('f-what').value = 'all';
  $('f-what').dispatchEvent({type: 'change'});
  copyAssert($('f-in-err').hidden && !$('f-in').getAttribute('aria-invalid') && $('f-in').value === '', 'Everything kept the Only copy error');
}

async function checkActivityMerge(st) {
  copyFixture(st, st.unlocked);
  const events = [
    {time: '2026-01-01T19:10:00Z', message: 'Account telescopes: S30 synthetic', code: 'lifecycle', phase: '', reason: ''},
    {time: '2026-01-01T19:30:00Z', message: 'Connected to your Seestar', code: 'lifecycle', phase: '', reason: ''}
  ];
  const activity = [
    {time: '7:40 PM', at: '2026-01-01T19:40:00Z', source: 'delete', text: 'Deleted 2 files (6 B).'},
    {time: '7:20 PM', at: '2026-01-01T19:20:00Z', source: 'copy', warn: true, text: "Couldn't copy 1 file."}
  ];
  render({...st.unlocked, events, log_path: 'synthetic-log'});
  copyRender({...st.after, activity, activity_seq: 2});
  const want = [['delete', 'Deleted 2 files (6 B).'], ['connection', 'Connected to your Seestar'], ['copy', "Couldn't copy 1 file."], ['connection', 'Account telescopes: S30 synthetic']];
  const names = {connection: 'Connection', copy: 'Copy', delete: 'Free up space'};
  const rows = $('events').children;
  copyAssert(rows.length === want.length, 'merged ' + rows.length + ' rows');
  want.forEach(([source, message], i) => {
    copyAssert(rows[i].textContent.endsWith('  ' + names[source] + '  ' + message) && rows[i].getAttribute('data-source') === source, 'row ' + i + ': ' + rows[i].textContent);
  });
  copyAssert(rows[2].getAttribute('data-warn') === 'true' && rows[0].getAttribute('data-warn') === null, 'the warning row is not marked');
  const copied = JSON.parse(diagnostic);
  copyAssert(Object.keys(copied).join() === 'app,version,error_code,settings,copy_settings,failures,events,log_path', 'diagnostic keys ' + Object.keys(copied));
  copyAssert(JSON.stringify(copied.copy_settings) === JSON.stringify(st.after.settings) && JSON.stringify(copied.settings) === JSON.stringify(st.unlocked.effective), 'diagnostic settings');
  copyAssert(copied.log_path === 'synthetic-log' && copied.events.map(e => e.source + ':' + e.message).join('|') === want.filter(w => w[0] === 'connection').map(w => w.join(':')).join('|'), 'diagnostic events or log path');
  copyAssert($('copy-settings').textContent === JSON.stringify(st.after.settings, null, 2), 'Copy settings in Details');
  copyAssert($('config-file').textContent.startsWith('Connection settings: ') && $('copy-file').textContent.startsWith('Copy settings: '), 'Files lacks the settings files');
  // An unchanged poll writes nothing.
  const before = Array.from(rows);
  copyRender({...st.after, activity, activity_seq: 2});
  copyAssert(Array.from($('events').children).every((row, i) => row === before[i]), 'an unchanged poll replaced the rows');
}

async function checkFreePreview(st) {
  copyFixture(st, st.unlocked);
  copyRender(st.after);
  copyAssert(st.after.free.state === 'start' && !$('x-find').hidden && $('x-go').hidden, 'Free starts elsewhere: ' + st.after.free.state);
  const preview = {
    state: 'preview', id: 7, title: '3 files (6 B) are copied and safe to delete.', groups: [
      {folder: 'MyWorks/M 31', name: 'M 31', count: 2, bytes: 4, size: '4 B', files: [{path: 'MyWorks/M 31/a.fit', size: '2 B'}, {path: 'MyWorks/M 31/b.fit', size: '2 B'}]},
      {folder: 'MyWorks/M 42', name: 'M 42', count: 1, bytes: 2, size: '2 B', files: [{path: 'MyWorks/M 42/c.fit', size: '2 B'}]}
    ]
  };
  renderFree(preview);
  copyAssert(!$('x-preview').hidden && !$('x-go').hidden && $('x-find').hidden && $('x-groups').children.length === 2, 'the preview is not shown');
  copyAssert($('x-go').textContent === 'Delete 3 files…' && !$('x-go').disabled, 'Delete label ' + $('x-go').textContent);
  freeShown.boxes[0].checked = false;
  freeCount();
  copyAssert($('x-go').textContent === 'Delete 1 file…', 'unchecking did not recount');
  let modal = false;
  $('x-confirm').showModal = () => {modal = true; $('x-confirm').open = true;};
  $('x-confirm').close = () => {$('x-confirm').open = false;};
  freeAsk();
  copyAssert(modal && $('x-ctitle').textContent === 'Delete 1 file from the telescope?' && $('x-cbody').textContent.startsWith('This frees 2 B.'), 'confirm wording');
  let sent = null;
  api = async (action, body) => {
    sent = [action, body];
    return {state: 'deleting', title: 'Deleting…', progress: {done: 0, total: 1}};
  };
  await confirmDelete();
  copyAssert(sent[0] === 'delete' && sent[1].action === 'delete' && sent[1].id === 7 && sent[1].folders.join() === 'MyWorks/M 42', 'deleted ' + JSON.stringify(sent));
  copyAssert(!$('x-confirm').open && $('x-preview').hidden && !$('x-stop').hidden, 'the delete did not start');
  freeShown.boxes.forEach(box => {box.checked = false;});
  renderFree(preview);
  freeCount();
  copyAssert($('x-go').disabled && $('x-go').textContent === 'Delete 0 files…', 'nothing checked still deletes');
  renderFree({...preview, id: 8, title: '3 files (6 B) are selected to delete.', ignore: true});
  freeAsk();
  copyAssert($('x-cbody').textContent.endsWith(" These files weren't checked against your copies. Any you haven't copied are gone for good."), 'unchecked confirm: ' + $('x-cbody').textContent);
  renderFree({...preview, id: 9});
  freeAsk();
  copyAssert(!$('x-cbody').textContent.includes("weren't checked"), 'a checked confirm warns: ' + $('x-cbody').textContent);
}

// Choose… shows only with the window's folder picker. A pick fills the
// folder, Cancel leaves it, and a failure says to type it; each focuses it.
async function checkCopyChoose(st) {
  copyFixture(st, st.unlocked);
  copyAssert(st.before.choose === false, 'the browser status offers a folder picker');
  copyRender(st.before);
  copyAssert($('f-choose').hidden, 'Choose… shows in a browser');
  copyRender({...st.before, choose: true});
  copyAssert(!$('f-choose').hidden, 'Choose… is hidden in a window');
  const calls = [];
  let answer = {folder: '/picked'};
  api = async (action, body, base) => {
    calls.push([action, JSON.stringify(body), base]);
    if (answer instanceof Error) throw {error: answer.message};
    return answer;
  };
  $('f-folder').value = '/typed';
  showErrors({interval: 'Enter whole minutes.'});
  await copyChoose('folder');
  copyAssert(calls.length === 1 && calls[0][0] === 'folder' && calls[0][1] === '{"folder":"/typed"}' && calls[0][2] === '/copy/api/', 'Choose… posted ' + JSON.stringify(calls));
  copyAssert($('f-folder').value === '/picked' && document.activeElement === $('f-folder'), 'the pick was not filled in');
  copyAssert(!$('f-int-err').hidden && $('f-int-err').textContent === 'Enter whole minutes.', 'the pick cleared another field\'s error');
  answer = {folder: ''};
  await copyChoose('folder');
  copyAssert($('f-folder').value === '/picked' && $('f-folder-err').hidden, 'Cancel changed the folder');
  answer = new Error("Couldn't open the folder picker: synthetic. Type the folder's full path instead.");
  await copyChoose('folder');
  copyAssert(!$('f-folder-err').hidden && $('f-folder-err').textContent === answer.message && $('f-folder').value === '/picked', 'the picker failure is not shown');
  copyAssert(document.activeElement === $('f-folder'), 'the failure did not focus the folder');
  copyAssert(!$('f-int-err').hidden, 'the failure cleared another field\'s error');
  // The history folder's Choose… starts at its default when it is empty,
  // and fills the history folder, not the images folder.
  calls.length = 0;
  answer = {folder: '/history'};
  $('f-hist').value = '';
  $('f-hist').placeholder = '/default-history';
  await copyChoose('history_dir');
  copyAssert(calls.length === 1 && calls[0][1] === '{"folder":"/default-history"}', 'the history Choose… posted ' + JSON.stringify(calls));
  copyAssert($('f-hist').value === '/history' && $('f-folder').value === '/picked' && document.activeElement === $('f-hist'), 'the history pick was not filled in');
}

// Browse shows the telescope's files once a route is saved, without
// waiting for Copy's folder, and loads again, with statuses, once the
// folder is saved.
async function checkBrowseSetup(st) {
  copyFixture(st, st.locked);
  copyRender(st.before);
  copyAssert(!$('b-frame').src && $('b-frame').hidden, 'Browse loaded before a route was saved');
  render(st.unlocked);
  copyRender(st.before);
  selectTab('browse');
  copyAssert(!$('panel-browse').hidden && !$('b-frame').hidden && $('b-frame').src === 'browse/', 'Browse waited for a folder');
  copyAssert(st.after.browse_view !== st.before.browse_view, 'server statuses changed shape');
  $('b-frame').src = 'loaded';
  copyRender(st.before);
  copyAssert($('b-frame').src === 'loaded', 'Browse loaded again with nothing changed');
  copyRender(st.after);
  copyAssert(!$('b-frame').hidden && $('b-frame').src === 'browse/', 'Browse did not load again after setup');
}

// The connected page's copying step leads with Copy and Browse, its Go to
// Copy opens the tab, and other SMB apps come second.
async function checkCopySteps(st) {
  copyFixture(st, st.unlocked);
  const connected = {...st.unlocked, active: true, effective: {...st.unlocked.effective, ports: {...st.unlocked.effective.ports, 445: 1234}}};
  render(connected);
  const steps = $('copy-steps').textContent, lead = steps.indexOf("Use the Copy tab to save your images to a folder on this computer, or Browse to view the telescope's files. Go to Copy"), other = steps.indexOf('Another file-sharing (SMB) app can also connect to this computer on port');
  let holder = $('copy-steps-go').parentElement;
  while (holder && holder !== $('copy-steps')) holder = holder.parentElement;
  copyAssert(!$('copy-steps').hidden && !$('copy-steps-go').hidden && holder, 'the copying step lacks Go to Copy');
  copyAssert(lead > 0 && other > lead && String($('copy-port').textContent) === '1234', 'the copying step does not lead with Copy: ' + steps);
  copyRender(st.before);
  $('copy-steps-go').dispatchEvent({type: 'click'});
  copyAssert(currentTab === 'copy' && !$('panel-copy').hidden && document.activeElement === $('f-folder'), 'Go to Copy did not open the folder field');
  // Saved, with the form closed, it opens at the tab.
  selectTab('connection');
  copyFormOpen = false;
  copyRender(st.after);
  $('copy-steps-go').dispatchEvent({type: 'click'});
  copyAssert(currentTab === 'copy' && document.activeElement === $('tab-copy'), 'Go to Copy after setup focused ' + JSON.stringify(document.activeElement?.attributes));
  render({...connected, copy_unlocked: false});
  copyAssert($('copy-steps-go').hidden, 'Go to Copy shows while Copy is locked');
}

// Free up space before Copy's folder is saved says where to set it, as
// Browse does.
async function checkFreeSetup(st) {
  copyFixture(st, st.unlocked);
  copyRender(st.before);
  selectTab('free');
  copyAssert(!$('x-setup').hidden && $('x-main').hidden, 'Free up space offers its form before setup');
  copyAssert($('x-setup').textContent.startsWith('Choose the folder for your images on the Copy tab before freeing up space.'), 'setup wording: ' + $('x-setup').textContent);
  $('x-setup-go').dispatchEvent({type: 'click'});
  copyAssert(currentTab === 'copy' && document.activeElement === $('f-folder'), 'Go to Copy did not open the folder field');
  copyFormOpen = false;
  copyRender(st.after);
  selectTab('free');
  copyAssert($('x-setup').hidden && !$('x-main').hidden && !$('x-options').hidden, 'Free up space hides its form after setup');
}

// Free up space names the saved folder whose copies, or copy history, its
// check uses, and links to Copy.
async function checkFreeFolder(st) {
  copyFixture(st, st.unlocked);
  copyFormOpen = false;
  copyRender(st.after);
  selectTab('free');
  const folder = st.after.settings.folder;
  copyAssert($('x-folder-text').textContent === 'Copies in: ' + folder, 'proof folder: ' + $('x-folder-text').textContent);
  copyAssert($('x-none-warn').hidden && !$('x-folder-go').hidden, 'checking copies warns or hides the folder link');
  $('x-proof').value = 'state';
  $('x-proof').dispatchEvent({type: 'change'});
  copyAssert($('x-folder-text').textContent === 'Copy history for: ' + folder, 'record folder: ' + $('x-folder-text').textContent);
  copyAssert($('x-none-warn').hidden, 'checking the copy history warns');
  $('x-proof').value = 'none';
  $('x-proof').dispatchEvent({type: 'change'});
  copyAssert($('x-folder-text').textContent === "Your copies aren't checked.", 'unchecked folder: ' + $('x-folder-text').textContent);
  copyAssert(!$('x-none-warn').hidden && $('x-folder-go').hidden, 'checking nothing does not warn');
  copyAssert($('x-intro').textContent.startsWith("Free up space deletes what's selected"), 'unchecked intro: ' + $('x-intro').textContent);
  $('x-proof').value = 'hash';
  $('x-proof').dispatchEvent({type: 'change'});
  copyAssert($('x-none-warn').hidden && $('x-folder-text').textContent === 'Copies in: ' + folder, 'back to checking copies kept the warning');
  $('x-folder-go').dispatchEvent({type: 'click'});
  copyAssert(currentTab === 'copy' && document.activeElement === $('tab-copy'), 'the folder link did not open Copy');
}

// With the check for new files off, the interval is disabled, keeps its
// last valid value, and doesn't block Save.
async function checkCopyOnceInterval(st) {
  copyFixture(st, st.unlocked);
  copyRender(st.before);
  copyAssert($('f-repeat').checked && !$('f-int').disabled && $('f-int').value === '5', 'repeat starts on with its interval');
  $('f-int').value = '12';
  $('f-int').dispatchEvent({type: 'input'});
  $('f-int').value = '';
  $('f-int').dispatchEvent({type: 'input'});
  showErrors({interval: 'Enter a whole number of minutes from 1 to 1440.'});
  $('f-repeat').checked = false;
  $('f-repeat').dispatchEvent({type: 'change'});
  copyAssert($('f-int').disabled && $('f-int').value === '12', 'copy once left the interval at ' + JSON.stringify($('f-int').value) + (($('f-int').disabled) ? '' : ', enabled'));
  copyAssert($('f-int-err').hidden && $('f-int').getAttribute('aria-invalid') === null, 'copy once kept the interval error');
  let sent = null;
  const saved = {...st.saved.settings, once: true, interval_minutes: 12};
  api = async (action, body) => {
    if (action === 'settings') {
      sent = body;
      return {...st.saved, settings: saved};
    }
    return {...st.after, settings: saved};
  };
  $('f-folder').value = st.saved.settings.folder;
  await copySave();
  copyAssert(sent && sent.once === true && sent.interval === '12', 'Save sent ' + JSON.stringify(sent));
  $('f-repeat').checked = true;
  $('f-repeat').dispatchEvent({type: 'change'});
  copyAssert(!$('f-int').disabled && $('f-int').value === '12', 'repeating again lost the interval');
  // A whole number in another spelling is kept in the digits the server
  // reads.
  for (const [spelling, want] of [['12.0', '12'], ['1e1', '10'], ['+12', '12']]) {
    $('f-repeat').checked = true;
    $('f-repeat').dispatchEvent({type: 'change'});
    $('f-int').value = spelling;
    $('f-int').dispatchEvent({type: 'input'});
    $('f-repeat').checked = false;
    $('f-repeat').dispatchEvent({type: 'change'});
    copyAssert($('f-int').value === want, spelling + ' was kept as ' + JSON.stringify($('f-int').value));
    sent = null;
    await copySave();
    copyAssert(sent && sent.interval === want, spelling + ' was sent as ' + JSON.stringify(sent && sent.interval));
  }
}

// Copy's and Free up space's action errors are alerts, written only when
// they change, so a poll doesn't announce one again.
async function checkActionAlerts(st) {
  copyFixture(st, st.unlocked);
  copyRender(st.after);
  for (const [id, act] of [['c-err', () => copyAction('start')], ['x-err', () => freeAction({action: 'find'})]]) {
    copyAssert($(id).getAttribute('role') === 'alert', id + ' is not an alert');
    let writes = 0, shown = '';
    Object.defineProperty($(id), 'textContent', {get: () => shown, set: value => {writes++; shown = value;}, configurable: true});
    api = async () => {throw {error: "Couldn't preview: synthetic."};};
    await act();
    await act();
    copyAssert(shown === "Couldn't preview: synthetic." && writes === 1, id + ' wrote ' + writes + ' times: ' + shown);
    api = async () => st.after[id === 'c-err' ? 'copy' : 'free'];
    await act();
    copyAssert(shown === '' && writes === 2, id + ' was not cleared');
  }
}

// A failed poll is said above every tab, on either route: the copy tabs
// keep their last known state, marked stale, with their actions off and
// their drafts kept, until a poll succeeds.
async function checkLostLine(st) {
  copyFixture(st, st.unlocked);
  copyRender(st.after);
  $('x-days').value = '30';
  openCopyForm();
  $('f-ex').value = 'Draft';
  const views = ['c-box', 'c-preview', 'x-box', 'x-preview'], actions = ['c-start', 'c-pbtn', 'x-find', 'f-set', 'h-clear'];
  // Browse asks the server itself: only the controls' loss makes it inert.
  const browseOff = off => ['data-stale', 'inert'].every(name => ($('b-frame').getAttribute(name) === '') === off);
  const everyTab = (what, wording, known) => {
    for (const tab of tabNames) {
      selectTab(tab);
      copyAssert(currentTab === tab && !$('lost').hidden && $('lost-text').textContent === wording, what + ' on ' + tab + ': ' + $('lost-text').textContent);
      copyAssert($('last-known').hidden === !known && (!known || $('last-known').textContent === known), what + ' last known: ' + $('last-known').textContent);
    }
    for (const id of views) copyAssert($(id).getAttribute('data-stale') === '', id + ' is not stale: ' + what);
    for (const id of actions) copyAssert($(id).disabled, id + ' is on: ' + what);
  };
  // Copy's status alone: the LAN route's own controls stay on.
  api = async (action, body, base) => {
    if (base === '/copy/api/') throw {code: 'controls', message: lostCopy};
    return st.unlocked;
  };
  await poll();
  everyTab('copy lost', "Couldn't read the status of Copy and Free up space. They show their last known state until it can be read again.", '');
  copyAssert(!$('lan-options').disabled && browseOff(false), 'a lost copy status turned off the LAN form or Browse');
  // Copy's status read again clears it.
  api = async (action, body, base) => base === '/copy/api/' ? st.after : st.unlocked;
  await poll();
  copyAssert($('lost').hidden && !$('x-find').disabled, 'copy stayed lost after its status was read');
  // The controls too: on this network the header line is the last known
  // state.
  api = async () => {
    throw new TypeError('Load failed');
  };
  await poll();
  everyTab('controls lost on this network', lostCopy, '');
  copyAssert($('lan-options').disabled && $('notice').hidden && browseOff(true), 'the LAN form or Browse stayed on, or the notice repeated the loss');
  // Through the account, the last known state is the connection's.
  render({...st.unlocked, active: true, ready: true, status: 'Connected to your Seestar', settings: {...st.unlocked.settings, route: 'account'}});
  everyTab('controls lost through the account', lostCopy, 'Last known state: Connected to your Seestar');
  copyAssert($('start').disabled, 'Stop stayed on');
  // The controls come back at once, and Browse with them; the copy tabs
  // stay stale until copy's status has been read again.
  let reached, release;
  const atCopy = new Promise(resolve => reached = resolve);
  api = async (action, body, base) => {
    if (base !== '/copy/api/') return st.unlocked;
    reached();
    return new Promise(resolve => release = resolve);
  };
  const polled = poll();
  await atCopy;
  copyAssert($('lost').hidden && $('last-known').hidden && !$('lan-options').disabled && !$('start').disabled && browseOff(false), 'the controls did not come back before copy status');
  for (const id of views) copyAssert($(id).getAttribute('data-stale') === '', id + ' was current before copy status came back');
  for (const id of actions) copyAssert($(id).disabled, id + ' came on before copy status came back');
  // Copy's status read again puts it all back, drafts kept.
  release(st.after);
  await polled;
  copyAssert($('lost').hidden && $('last-known').hidden, 'the loss stayed after a poll succeeded');
  for (const id of views) copyAssert($(id).getAttribute('data-stale') === null, id + ' stayed stale');
  // The draft holds Copy's runs, which wait for its Save or Cancel.
  for (const id of actions) copyAssert($(id).disabled === ['c-start', 'c-pbtn'].includes(id), id + ' stayed off, or the draft did not hold it');
  copyAssert($('x-days').value === '30' && $('f-ex').value === 'Draft', 'a draft was lost');
}

// The header's line names the route's telescope and its state, then its
// folder, in each state, and the folder opens Copy's settings.
async function checkTelescopeLine(st) {
  // The fixture's copy names every telescope Seestar.
  copyAssert(st.after.set_up && st.after.telescope.name === 'Seestar' && st.after.telescope.folder && !st.after.telescope.address, 'server statuses changed shape');
  const line = () => $('connection-text').textContent;
  const folder = () => $('telescope-to').hidden ? '' : $('telescope-folder').textContent;
  const shows = (what, want, wantFolder, title = '', tone = '') => {
    copyAssert(line() === want, what + ': ' + line());
    copyAssert(folder() === wantFolder, what + ' folder: ' + folder());
    copyAssert($('telescope-folder').title === title, what + ' title: ' + $('telescope-folder').title);
    copyAssert(!line().includes('@') && !folder().includes('@'), what + ' shows an email');
    if (tone) copyAssert($('connection-dot').getAttribute('data-tone') === tone, what + ' tone: ' + $('connection-dot').getAttribute('data-tone'));
    if (wantFolder) {
      const label = wantFolder === 'no folder yet' ? 'No folder yet. Open Copy settings' : 'Copy folder: ' + wantFolder + '. Open Copy settings';
      copyAssert($('telescope-folder').getAttribute('aria-label') === label, what + ' folder label: ' + $('telescope-folder').getAttribute('aria-label'));
    }
  };
  // Each status keys its telescope alike, and Copy's shows only beside the
  // app status of the same key.
  copyAssert(st.unlocked.telescope_key && st.unlocked.telescope_key === st.after.telescope.key, 'the statuses key the telescope apart: ' + st.unlocked.telescope_key + ' ' + st.after.telescope.key);
  const name = 'Seestar S50 Pro SYNTH0004', home = '~/Seestar/S50 Pro SYNTH0004', full = '/synthetic/home/Seestar/S50 Pro SYNTH0004';
  const email = {email: 'synthetic@example.invalid'};
  const account = {...st.unlocked.settings, ...email, route: 'account', serial: 'SYNTH0004', model: 'Seestar S50 Pro', choice_label: 'synthetic choice label'};
  const savedKey = 'serial:SYNTH0004', onKey = savedKey + ' Seestar (account connection)', lanKey = savedKey + ' 192.0.2.20:445';
  const serialAt = (address, address_saved, key) => ({...st.after, telescope: {...st.after.telescope, name, key, address, address_saved, folder: home}, settings: {...st.after.settings, folder: full}});
  const notSetUp = key => ({...st.after, set_up: false, telescope: {...st.after.telescope, name, key, folder: ''}, settings: {...st.after.settings, folder: '/synthetic/home/Seestar/suggested'}});
  const saved = {...st.unlocked, settings: account, telescope_name: name, telescope_key: savedKey};
  const connected = {...saved, active: true, ready: true, status: 'Connected to ' + name, selected_device: name, telescope_key: onKey};
  const lan = {...st.unlocked, telescope_name: name, telescope_key: lanKey};
  copyFixture(st, st.unlocked);

  // Through the account: nothing saved, saved, failed, connecting,
  // connected, busy.
  render({...st.locked, settings: {...st.locked.settings, ...email, route: 'account', serial: '', choice_label: ''}, devices_email: email.email, telescope_name: '', telescope_key: ''});
  shows('nothing saved', 'Not connected. No telescope chosen yet.', '', '', 'off');
  render({...st.locked, settings: {...account, serial: '', choice_label: ''}, telescope_name: '', telescope_key: '', failure: {code: 'cloud'}});
  shows('failed without a telescope', 'Could not connect.', '', '', 'off');
  render(saved);
  copyRender(serialAt('', false, savedKey));
  shows('saved', 'Not connected to ' + name, home, full, 'off');
  render({...saved, status: 'Could not connect', failure: {code: 'cloud'}});
  shows('failed', 'Could not connect to ' + name, home, full, 'off');
  render({...saved, failure: {code: 'release'}});
  shows('released', 'Not connected to ' + name, home, full, 'off');
  render({...st.unlocked, settings: account, active: true, status: 'Connecting to your Seestar…', selected_device: name, telescope_name: '', telescope_key: ''});
  copyRender({...st.after, telescope: {...st.after.telescope, name: '', key: '', folder: ''}, set_up: false});
  shows('connecting', 'Connecting to your Seestar…', '', '', 'busy');
  render(connected);
  copyRender(serialAt('', false, onKey));
  shows('connected', 'Connected to ' + name + ' through Telescope Network', home, full, 'on');
  copyRender(notSetUp(onKey));
  shows('no folder yet', 'Connected to ' + name + ' through Telescope Network', 'no folder yet', '', 'on');
  copyRender(serialAt('', false, onKey));
  for (const status of [name + ' is occupied. Retrying automatically.', 'Waiting for an app to connect to ' + name, 'Connection to ' + name + ' interrupted. Retrying automatically.']) {
    render({...connected, ready: false, status});
    shows(status, status, home, full, 'busy');
  }
  // Copy off: the telescope part stays, named by the server.
  render({...connected, copy_unlocked: false});
  shows('copy locked', 'Connected to ' + name + ' through Telescope Network', '');
  render({...connected, copy_refused: true});
  shows('copy refused', 'Connected to ' + name + ' through Telescope Network', '');
  render({...saved, copy_refused: true});
  shows('copy refused, saved', 'Not connected to ' + name, '');

  // On this network: nothing saved, a telescope saved by its address, one
  // saved with its serial before and after a session reached it.
  render({...st.unlocked, settings: {...st.unlocked.settings, lan_address: ''}, copy_unlocked: false, telescope_name: '', telescope_key: ''});
  shows('no address', 'On this network: no telescope saved yet.', '', '', 'off');
  // With Copy off, the line names the telescope saved with its serial, not
  // Copy's last telescope, and no folder shows.
  render({...lan, copy_refused: true});
  shows('copy refused here', name + ' on this network', '');
  render(st.unlocked);
  copyRender(st.after);
  shows('address only', st.unlocked.telescope_name + ' on this network', st.after.telescope.folder, st.after.settings.folder);
  const savedAddress = st.unlocked.settings.lan_address;
  render({...st.unlocked, telescope_name: ''});
  shows('no name', savedAddress + ' on this network', '');
  render(lan);
  copyRender(serialAt('192.0.2.20:445', true, lanKey));
  shows('saved address', name + ' on this network', home, full, 'off');
  copyRender(serialAt('192.0.2.21:4445', false, lanKey));
  shows('address in use', name + ' on this network', home, full, 'off');
  lanReach = {address: savedAddress, ok: true};
  controls();
  shows('reachable', name + ' on this network, reachable', home, full, 'on');
  lanReach = {address: savedAddress, ok: false};
  controls();
  shows('unreachable', "Can't reach " + name + ' at ' + savedAddress, home, full, 'error');
  render({...st.unlocked, telescope_name: ''});
  shows('unreachable, no name', "Can't reach " + savedAddress, '', '', 'error');
  // Saved without a port, it is on 445: a Test reaching it there is its
  // Test, and so is a Cancel's; one on another port isn't.
  const portless = {...lan, settings: {...lan.settings, lan_address: '192.0.2.20'}};
  const header = () => $('connection-text').textContent + ' ' + $('connection-dot').getAttribute('data-tone');
  render(portless);
  lanReach = {address: '192.0.2.20:445', ok: true};
  controls();
  copyAssert(header() === name + ' on this network, reachable on', 'reachable, saved without a port: ' + header());
  lanReach = {address: '192.0.2.20:445', ok: false};
  controls();
  copyAssert(header() === "Can't reach " + name + ' at 192.0.2.20 error', 'unreachable, saved without a port: ' + header());
  lanReach = {address: '192.0.2.20:4445', ok: true};
  controls();
  copyAssert(header() === name + ' on this network off', 'another port, saved without a port: ' + header());
  // A Test of the saved address says nothing of saving it, and Cancel
  // keeps its result.
  $('lan-address').value = '192.0.2.20';
  const was = api;
  api = async (action, body, base) => action === 'test' ? {ok: true, address: '192.0.2.20:445', message: 'Reached SMB.'} : {telescopes: []};
  await lanTest();
  api = was;
  copyAssert(/^Reached SMB\./.test($('lan-result').textContent) && !$('lan-result').textContent.includes('Save to use this address'), 'a Test of the address saved without a port says to save it: ' + $('lan-result').textContent);
  lanCancel();
  copyAssert(header() === name + ' on this network, reachable on', 'Cancel dropped the Test of the address saved without a port: ' + header());
  render(lan);
  lanReach = null;
  copyRender(notSetUp(lanKey));
  shows('no folder yet here', name + ' on this network', 'no folder yet');

  // A route saved since Copy's last status names the new telescope alone,
  // never with the old one's folder, until Copy's status of it is read;
  // Copy's tabs keep the status they have.
  const other = 'Seestar S30 SYNTH0005', otherKey = 'serial:SYNTH0005 192.0.2.30:445';
  const before = serialAt('192.0.2.21:4445', false, lanKey);
  copyRender(before);
  render({...lan, settings: {...lan.settings, lan_address: '192.0.2.30:445'}, telescope_name: other, telescope_key: otherKey});
  shows('another telescope, Copy behind', other + ' on this network', '');
  copyAssert(copyStatus === before, "Copy's status changed with the app's");
  render({...connected, telescope_name: other, telescope_key: 'serial:SYNTH0005 Seestar (account connection)'});
  shows('another route, Copy behind', 'Connected to ' + other + ' through Telescope Network', '');
  // The same telescope saved at another address is another key too.
  render({...lan, settings: {...lan.settings, lan_address: '192.0.2.31:445'}, telescope_key: savedKey + ' 192.0.2.31:445'});
  shows('a new address, Copy behind', name + ' on this network', '');
  // A Copy poll that fails, or answers late, changes nothing; the one that
  // reads the new telescope shows it whole.
  const now = {...lan, settings: {...lan.settings, lan_address: '192.0.2.30:445'}, telescope_name: other, telescope_key: otherKey};
  let copyRead;
  api = async (action, body, base) => {
    if (base !== '/copy/api/') return now;
    if (!copyRead) throw {code: 'controls', message: lostCopy};
    return copyRead;
  };
  await poll();
  shows('Copy lost', other + ' on this network', '');
  copyRead = before;
  await poll();
  shows('Copy read late', other + ' on this network', '');
  copyRead = {...before, telescope: {...before.telescope, name: other, key: otherKey, address: '192.0.2.30:445', address_saved: true, folder: '~/Seestar/S30 SYNTH0005'}};
  await poll();
  shows('Copy caught up', other + ' on this network', '~/Seestar/S30 SYNTH0005', full);

  render(lan);
  // The folder, or no folder yet, opens Copy's settings.
  for (const status of [notSetUp(lanKey), serialAt('192.0.2.21:4445', false, lanKey)]) {
    copyRender(status);
    selectTab('activity');
    copyFormOpen = false;
    $('telescope-folder').dispatchEvent({type: 'click'});
    copyAssert(currentTab === 'copy' && copyFormOpen && !$('copy-form').hidden && document.activeElement === $('f-folder'), 'the folder did not open Copy settings');
  }
}

// On this network, the Connection tab says where Copy last reached the
// saved telescope when that isn't its saved address, and only for the
// saved telescope's own Copy status.
async function checkLANReached(st) {
  const name = 'Seestar S50 Pro SYNTH0004', lanKey = 'serial:SYNTH0004 192.0.2.20:445';
  const lan = {...st.unlocked, settings: {...st.unlocked.settings, lan_address: '192.0.2.20:445'}, telescope_name: name, telescope_key: lanKey};
  const at = (address, address_saved, key = lanKey) => ({...st.after, telescope: {...st.after.telescope, name, key, address, address_saved}});
  const reached = () => $('lan-reached').hidden ? '' : $('lan-reached').textContent;
  copyFixture(st, lan);
  copyAssert($('lan-reached').parentElement === $('lan-route'), 'the line is not on the On this network panel');
  copyRender(at('192.0.2.20:445', true));
  copyAssert(reached() === '', 'shown for the saved address: ' + reached());
  // Copy's own saved address, not one it reached, says nothing either.
  copyRender(at('192.0.2.21:4445', true));
  copyAssert(reached() === '', "shown for Copy's saved address: " + reached());
  copyRender(at('192.0.2.21:4445', false));
  copyAssert(reached() === 'Copy last reached ' + name + ' at 192.0.2.21:4445.', 'reached: ' + reached());
  // Reached at the saved address itself, in another spelling, is the saved one.
  copyRender(at('192.0.2.20:0445', false));
  copyAssert(reached() === '', 'shown for the saved address reached: ' + reached());
  // Another telescope's status, or one read before the route changed,
  // says nothing.
  copyRender(at('192.0.2.21:4445', false, 'serial:SYNTH0005 192.0.2.20:445'));
  copyAssert(reached() === '', "shown for another telescope's status: " + reached());
  copyRender(at('192.0.2.21:4445', false));
  render({...lan, settings: {...lan.settings, lan_address: '192.0.2.31:445'}, telescope_key: 'serial:SYNTH0004 192.0.2.31:445'});
  copyAssert(reached() === '', 'shown after the route changed: ' + reached());
  render(lan);
  copyAssert(reached() === '', 'shown from a status read before the route changed: ' + reached());
  copyRender(at('192.0.2.21:4445', false));
  copyAssert(reached() === 'Copy last reached ' + name + ' at 192.0.2.21:4445.', 'reached again: ' + reached());
  // Copy off says nothing.
  render({...lan, copy_refused: true});
  copyAssert(reached() === '', 'shown with Copy off: ' + reached());
  // Through the account, there is no address.
  render({...lan, settings: {...lan.settings, route: 'account'}});
  copyAssert(reached() === '', 'shown through the account: ' + reached());
  // Saved without a port, it is on 445: reached there, it is the saved one.
  render({...lan, settings: {...lan.settings, lan_address: '192.0.2.20'}});
  copyRender(at('192.0.2.20:445', false));
  copyAssert(reached() === '', 'shown for the address saved without a port: ' + reached());
  copyRender(at('192.0.2.20:4445', false));
  copyAssert(reached() === 'Copy last reached ' + name + ' at 192.0.2.20:4445.', 'another port, saved without a port: ' + reached());
}

// Back at a telescope after another route, the header shows nothing of a
// Copy status read before, kept or answering late, until Copy's status is
// read again, and a late one answering after that changes nothing in it;
// Copy's tabs keep the status they have, and their drafts.
async function checkTelescopeReturn(st) {
  const name = 'Seestar S50 Pro SYNTH0004', key = 'serial:SYNTH0004 192.0.2.20:445';
  const lan = {...st.unlocked, telescope_name: name, telescope_key: key};
  const away = {...st.unlocked, settings: {...st.unlocked.settings, route: 'account', serial: 'SYNTH0005'}, telescope_name: 'Seestar S30 SYNTH0005', telescope_key: 'serial:SYNTH0005'};
  const at = (address, address_saved, folder, full) => ({...st.after, telescope: {...st.after.telescope, name, key, address, address_saved, folder}, settings: {...st.after.settings, folder: full}});
  const old = at('192.0.2.99:4445', false, '~/Old', '/synthetic/Old'), fresh = at('192.0.2.20:445', true, '~/New', '/synthetic/New');
  const line = () => $('connection-text').textContent;
  const shows = (what, title, reached = '') => {
    copyAssert(line() === name + ' on this network', what + ': ' + line());
    copyAssert($('lan-reached').hidden === !reached && (!reached || $('lan-reached').textContent === 'Copy last reached ' + name + ' at ' + reached + '.'), what + ' reached: ' + $('lan-reached').textContent);
    copyAssert($('telescope-to').hidden === !title && $('telescope-folder').title === title, what + ' folder: ' + $('telescope-to').hidden + ' ' + $('telescope-folder').title);
  };
  copyFixture(st, lan);
  copyRender(old);
  shows('first visit', '/synthetic/Old', '192.0.2.99:4445');
  openCopyForm();
  $('f-ex').value = 'Draft';
  // A kept status: away and back to the same telescope and address.
  render(away);
  copyAssert($('telescope-to').hidden, 'the folder stayed on another route');
  render(lan);
  shows('back, Copy kept', '');
  copyAssert(copyStatus === old && $('f-ex').value === 'Draft', "Copy's tabs lost their status or draft");
  api = async (action, body, base) => base === '/copy/api/' ? fresh : lan;
  await copyRefresh();
  shows('back, Copy read', '/synthetic/New');
  // The app's status read again, unchanged, while Copy's is being read,
  // leaves the header as it is, and Copy's answer is still shown.
  for (let i = 0; i < 3; i++) {
    let answer;
    api = async (action, body, base) => base === '/copy/api/' ? new Promise(resolve => answer = resolve) : lan;
    const reading = copyRefresh();
    render({...lan});
    shows('unchanged app, Copy reading', '/synthetic/New');
    answer(fresh);
    await reading;
    shows('unchanged app, Copy read', '/synthetic/New');
  }
  // A late status: read before the route changed, answering after it
  // came back.
  let asked, release;
  const reached = new Promise(resolve => asked = resolve);
  api = async (action, body, base) => {
    if (base !== '/copy/api/') return lan;
    asked();
    return new Promise(resolve => release = resolve);
  };
  const reading = copyRefresh();
  await reached;
  render(away);
  render(lan);
  shows('back, Copy reading', '');
  release(old);
  await reading;
  shows('back, Copy late', '');
  copyAssert(copyStatus === old && $('f-ex').value === 'Draft', "Copy's tabs lost the late status or the draft");
  api = async (action, body, base) => base === '/copy/api/' ? fresh : lan;
  await copyRefresh();
  shows('back, Copy read again', '/synthetic/New');
  // A status read before another round trip, answering only after a
  // fresh one, leaves the header as the fresh one showed it: none of its
  // address, folder, title or "no folder yet" reaches it.
  let releaseRetired;
  const retiredStatus = {...old, set_up: false};
  api = async (action, body, base) => base === '/copy/api/' ? new Promise(resolve => releaseRetired = resolve) : lan;
  const retired = copyRefresh();
  render(away);
  render(lan);
  api = async (action, body, base) => base === '/copy/api/' ? fresh : lan;
  await copyRefresh();
  shows('fresh before retired', '/synthetic/New');
  releaseRetired(retiredStatus);
  await retired;
  shows('fresh after retired', '/synthetic/New');
  copyAssert($('telescope-folder').textContent === '~/New', 'retired status replaced the current folder');
  copyAssert(copyStatus === retiredStatus && $('f-ex').value === 'Draft', "Copy's tabs lost the retired status or the draft");
}

// Copy settings… and Change… both open the form, and focus goes back to
// whichever opened it; Copy settings… hides while copying, and the status
// line's folder then shows why the settings can't change.
async function checkCopySettingsButton(st) {
  copyFixture(st, st.unlocked);
  api = async action => action === 'settings' ? st.saved : st.after;
  copyRender(st.after);
  selectTab('copy');
  const expanded = want => ['s-change', 'c-settings'].every(id => $(id).getAttribute('aria-expanded') === want && $(id).getAttribute('aria-controls') === 'copy-form');
  copyAssert(!$('c-settings').hidden && $('c-settings').textContent === 'Copy settings…' && $('copy-form').hidden && expanded('false'), 'Copy settings… is not offered');
  for (const id of ['c-settings', 's-change']) {
    $(id).dispatchEvent({type: 'click'});
    copyAssert(!$('copy-form').hidden && expanded('true') && document.activeElement === $('f-folder'), id + ' did not open the form');
    closeCopyForm();
    copyAssert($('copy-form').hidden && expanded('false') && document.activeElement === $(id), 'Cancel did not go back to ' + id);
    $(id).dispatchEvent({type: 'click'});
    await copySave();
    copyAssert($('f-saved').textContent === 'Settings saved.' && document.activeElement === $(id), 'Save did not go back to ' + id);
    copyFormOpen = false;
    renderSetup();
  }
  // The folder opens the form too, and brings it into view.
  selectTab('activity');
  const scrolled = $('s-box').scrolled || 0;
  $('telescope-folder').dispatchEvent({type: 'click'});
  copyAssert(currentTab === 'copy' && !$('copy-form').hidden && document.activeElement === $('f-folder') && $('s-box').scrolled === scrolled + 1, 'the folder did not open the form in view');
  closeCopyForm();
  copyAssert(document.activeElement === $('telescope-folder'), 'Cancel did not go back to the folder');

  // While copying, Copy settings… hides, as Preview does.
  const running = {...st.after, copy: {...st.after.copy, state: 'copying', on: true, chip: 'Copying'}};
  copyRender(running);
  copyAssert($('c-settings').hidden && $('c-pbtn').hidden && !$('s-change').hidden, 'Copy settings… shows while copying');
  // The folder shows the notice, not a form that can't be saved.
  selectTab('activity');
  $('telescope-folder').dispatchEvent({type: 'click'});
  copyAssert(currentTab === 'copy' && $('copy-form').hidden && !$('s-locked').hidden && document.activeElement === $('s-stop') && $('s-box').scrolled === scrolled + 2, 'the folder did not say to stop copying first');
  // Once copying stops, the form it asked for opens.
  copyRender(st.after);
  copyAssert(!$('c-settings').hidden && !$('copy-form').hidden && $('s-locked').hidden && expanded('true'), 'the form did not open once copying stopped');
  // Its Cancel goes back to the folder that asked for it.
  closeCopyForm();
  copyAssert($('copy-form').hidden && document.activeElement === $('telescope-folder'), 'Cancel did not go back to the folder: ' + document.activeElement?.id);

  // A Cancel after the folder asked for the form, while copying, cancels
  // that too: the form doesn't open once copying stops.
  copyRender(running);
  $('s-change').dispatchEvent({type: 'click'});
  $('telescope-folder').dispatchEvent({type: 'click'});
  closeCopyForm();
  copyRender(st.after);
  copyAssert($('copy-form').hidden && expanded('false'), 'the form opened after Cancel once copying stopped');
  // Nor does one asked for by another telescope's folder.
  copyRender(running);
  $('telescope-folder').dispatchEvent({type: 'click'});
  const other = {...running, telescope: {...running.telescope, id: running.telescope.id + 1}};
  copyRender(other);
  copyRender({...other, copy: st.after.copy});
  copyAssert($('copy-form').hidden && $('s-locked').hidden, "the form opened for another telescope's folder");
  copyRender(st.after);

  // Focus goes back only to a control that is shown: when the folder's
  // part of the line is hidden, to Change…, and when that is disabled, to
  // the tab.
  $('telescope-folder').dispatchEvent({type: 'click'});
  $('telescope-to').hidden = true;
  closeCopyForm();
  copyAssert($('telescope-folder').offsetParent === null && document.activeElement === $('s-change'), 'focus went to a hidden folder: ' + document.activeElement?.id);
  $('telescope-to').hidden = false;
  $('telescope-folder').dispatchEvent({type: 'click'});
  $('telescope-to').hidden = $('s-change').disabled = true;
  closeCopyForm();
  copyAssert(document.activeElement === $('tab-copy'), 'focus did not go to the tab: ' + document.activeElement?.id);
  $('telescope-to').hidden = $('s-change').disabled = false;
}

// Copy settings and the address on this network are unsaved only while
// they differ from the saved ones as Save sends them; meanwhile the
// actions that use the saved ones are off, with a note, and the form's tab
// is marked.
async function checkUnsaved(st) {
  copyFixture(st, st.unlocked);
  copyRender(st.after);
  selectTab('copy');
  const saved = copySaved, waits = () => ['c-start', 'c-check', 'c-pbtn'].every(id => $(id).disabled && $(id).getAttribute('aria-describedby').split(' ').includes('c-wait'));
  openCopyForm($('s-change'));
  copyAssert(!copyDirty() && !$('c-start').disabled && $('c-wait').hidden && $('tab-copy-unsaved').hidden && $('c-pbtn').getAttribute('aria-describedby') === 'c-pnote', 'an unedited form is unsaved');
  const edit = (id, value) => {
    const was = $(id).value;
    $(id).value = value;
    unsavedGuard();
    const dirty = copyDirty();
    $(id).value = was;
    unsavedGuard();
    return dirty;
  };
  // What Save sends as saved isn't unsaved: blank lines, a CR, spaces
  // around a field, a number's spelling.
  for (const [id, value] of [['f-ex', 'Video\n\n  \n'], ['f-ex', '\nVideo\r'], ['f-int', ' 05 '], ['f-files', '+4'], ['f-folder', ' ' + saved.folder + ' '], ['f-hist', '  ']]) {
    copyAssert(!edit(id, value), id + ' ' + JSON.stringify(value) + ' is unsaved');
  }
  // Spaces inside a pattern count, as does any other change.
  for (const [id, value] of [['f-ex', ' Video'], ['f-ex', 'Video\nM 33'], ['f-in', '/My Work/M 33 sub'], ['f-int', '6'], ['f-int', '5.0'], ['f-files', '3'], ['f-folder', saved.folder + '2'], ['f-hist', '/elsewhere']]) {
    copyAssert(edit(id, value), id + ' ' + JSON.stringify(value) + ' is saved');
  }
  $('f-in').value = '/My Work/M 33 sub';
  unsavedGuard();
  copyAssert(waits() && $('c-wait').textContent === 'Save or cancel your changes to Copy settings first.' && !$('c-wait').hidden, 'unsaved Copy settings left the actions on');
  copyAssert(!$('tab-copy-unsaved').hidden && $('tab-copy').getAttribute('aria-describedby') === 'unsaved-note' && $('unsaved-note').textContent === 'Unsaved changes.', 'the Copy tab is not marked');
  copyAssert(!$('x-unsaved').hidden && !$('b-unsaved').hidden && !$('x-find').disabled && $('x-wait').hidden && $('b-frame').getAttribute('inert') === null, 'Browse and Free up space do not say they use the saved settings');
  copyAssert(JSON.stringify(unsavedLines()) === '["Copy settings have unsaved changes."]', 'Quit names ' + JSON.stringify(unsavedLines()));
  // A checkbox counts too; Cancel puts the saved ones back.
  $('f-in').value = '';
  $('f-skip').checked = !saved.skip_built_in;
  unsavedGuard();
  copyAssert(waits(), 'a checkbox left the actions on');
  closeCopyForm();
  copyAssert(!copyDirty() && !$('c-start').disabled && $('c-wait').hidden && $('tab-copy-unsaved').hidden && $('tab-copy').getAttribute('aria-describedby') === null && $('x-unsaved').hidden, 'Cancel left the form unsaved');

  // The address: without a port it is on 445, and as tested it is what
  // its Test reached.
  routeChoice = 'lan';
  controls();
  const address = state.settings.lan_address;
  copyAssert(address === '192.0.2.20:445' && !lanDirty() && $('lan-cancel').hidden, 'the saved address is unsaved: ' + address);
  for (const typed of ['192.0.2.20', ' 192.0.2.20:445 ', '192.0.2.20:0445']) {
    $('lan-address').value = typed;
    copyAssert(!lanDirty(), JSON.stringify(typed) + ' is unsaved');
  }
  $('lan-address').value = '192.0.2.20';
  lanReach = {typed: '192.0.2.20', address: '192.0.2.20:4445', ok: true};
  copyAssert(lanDirty(), 'a Test reaching another port is saved');
  lanReach = {typed: '192.0.2.20', address, ok: true};
  copyAssert(!lanDirty(), 'a Test reaching the saved address is unsaved');
  lanReach = null;
  // A saved address may be without a port too, as a person wrote it in
  // the settings file, and is shown as it was saved. A Test of it reaches
  // it on 445, which is still the saved address; on another port it isn't.
  for (const [saved, reached] of [['192.0.2.20', '192.0.2.20:445'], ['[2001:db8::20]', '[2001:db8::20]:445'], ['2001:db8::20', '[2001:db8::20]:445']]) {
    state.settings.lan_address = saved;
    $('lan-address').value = saved;
    copyAssert(!lanDirty(), 'the saved ' + JSON.stringify(saved) + ' is unsaved');
    lanReach = {typed: saved, address: reached, ok: true};
    unsavedGuard();
    copyAssert(!lanDirty() && !waits() && $('tab-connection-unsaved').hidden && $('b-wait').hidden, 'a Test reaching ' + reached + ' is saved against the saved ' + JSON.stringify(saved));
    lanReach.address = reached.replace(':445', ':4445');
    unsavedGuard();
    copyAssert(lanDirty() && waits() && !$('tab-connection-unsaved').hidden, 'a Test reaching another port is unsaved against the saved ' + JSON.stringify(saved));
    lanReach = null;
    unsavedGuard();
  }
  state.settings.lan_address = '192.0.2.20';
  for (const typed of ['192.0.2.20:445', '192.0.2.20']) {
    $('lan-address').value = typed;
    copyAssert(!lanDirty(), JSON.stringify(typed) + ' is unsaved against a saved address without a port');
  }
  $('lan-address').value = '192.0.2.20:4445';
  copyAssert(lanDirty(), 'another port is saved against a saved address without a port');
  state.settings.lan_address = address;
  $('lan-address').value = address;
  $('lan-address').value = '192.0.2.21';
  $('lan-address').dispatchEvent({type: 'input'});
  lanResult('Picked Seestar at 192.0.2.21. Test or Save to use it.');
  copyAssert(lanDirty() && waits() && $('c-wait').textContent === 'Save or cancel the address on the Connection tab first.', 'an unsaved address left Copy on');
  copyAssert($('x-find').disabled && $('x-find').getAttribute('aria-describedby') === 'x-find-note x-wait' && !$('x-wait').hidden && !$('b-wait').hidden && $('b-frame').getAttribute('inert') === '', 'an unsaved address left Browse or Free up space on');
  copyAssert(!$('lan-cancel').hidden && !$('tab-connection-unsaved').hidden && $('tab-connection').getAttribute('aria-describedby') === 'unsaved-note', 'the Connection tab is not marked');
  copyAssert(JSON.stringify(unsavedLines()) === '["The telescope address has unsaved changes."]', 'Quit names ' + JSON.stringify(unsavedLines()));
  // Cancel puts the saved address back and drops the result it made stale.
  $('lan-cancel').dispatchEvent({type: 'click'});
  copyAssert($('lan-address').value === address && !lanDirty() && $('lan-result').textContent === '' && $('lan-cancel').hidden && document.activeElement === $('lan-address'), 'Cancel kept the address');
  copyAssert(!$('c-start').disabled && !$('x-find').disabled && $('b-frame').getAttribute('inert') === null && $('tab-connection-unsaved').hidden && $('tab-connection').getAttribute('aria-describedby') === null, 'Cancel left the actions off');
}

// Unsaved edits hold the actions at the point they would ask the server,
// whatever shows, and a Save under way holds them until its answer is in.
async function checkUnsavedHolds(st) {
  const settle = async () => {
    for (let i = 0; i < 20; i++) await Promise.resolve();
  };
  let calls = [];
  const asked = () => calls.map(([action, body]) => action + (body?.action ? ':' + body.action : ''));
  const record = answer => async (action, body, base) => {
    calls.push([action, body]);
    return answer(action, body, base);
  };
  const enter = {type: 'keydown', key: 'Enter', preventDefault() {}, currentTarget: $('x-days')};
  const fresh = () => {
    copyFixture(st, st.unlocked);
    copyFilled = false;
    copyFormOpen = false;
    copyRender(st.after);
    selectTab('copy');
    calls = [];
    api = record((action, body, base) => base === '/copy/api/' ? st.after : st.unlocked);
  };
  const pressAll = async () => {
    for (const action of ['start', 'check', 'preview']) await press({currentTarget: $('c-start')}, action);
    $('x-days').dispatchEvent(enter);
    await freeFind({currentTarget: $('x-find')});
  };

  // An address edited, then hidden by choosing the account route, or
  // locked by a run, is still unsaved, and still holds every action.
  for (const how of ['route', 'busy']) {
    fresh();
    routeChoice = 'lan';
    controls();
    $('lan-address').value = '192.0.2.21';
    unsavedGuard();
    if (how === 'route') {
      routeChoice = 'account';
      controls();
    } else render({...st.unlocked, copy_busy: true});
    copyAssert(lanDirty() && $('c-pbtn').disabled && $('x-find').disabled && !$('tab-connection-unsaved').hidden && $('b-frame').getAttribute('data-paused') === '', how + ' cleared the unsaved address');
    await pressAll();
    copyAssert(!calls.length, how + ': the held actions asked ' + JSON.stringify(asked()));
    // Resuming reloads a Browse that loaded, and leaves alone a frame
    // still blank, whose first load of Browse a reload would stop.
    const loaded = how === 'busy', reloads = [];
    $('b-frame').contentWindow = {location: {href: loaded ? 'http://127.0.0.1/browse/' : 'about:blank', reload: () => reloads.push(how)}};
    $('lan-cancel').dispatchEvent({type: 'click'});
    copyAssert(!lanDirty() && $('b-frame').getAttribute('data-paused') === null, how + ': Cancel kept the address unsaved');
    copyAssert(reloads.length === (loaded ? 1 : 0), how + ': resuming reloaded Browse ' + reloads.length + ' times');
    delete $('b-frame').contentWindow;
  }
  // Enter in Free up space's days field, with the address unsaved, asks
  // for no preview of what would be deleted; once it is saved it does.
  fresh();
  $('lan-address').value = '192.0.2.21';
  unsavedGuard();
  $('x-days').dispatchEvent(enter);
  copyAssert(!calls.length, 'Enter in the days field asked ' + JSON.stringify(asked()));
  $('lan-cancel').dispatchEvent({type: 'click'});
  $('x-days').dispatchEvent(enter);
  await settle();
  copyAssert(asked().includes('delete:find'), 'Enter in the days field with the address saved asked ' + JSON.stringify(asked()));

  // Unsaved Copy settings hold Copy's runs; a closed form shows the saved
  // settings, so a status read refills only a closed one.
  fresh();
  openCopyForm($('s-change'));
  $('f-in').value = 'different';
  copyRender(st.after);
  lostLine();
  unsavedGuard();
  copyAssert(copyDirty() && $('c-pbtn').disabled && $('f-in').value === 'different', 'a status read lost the edits');
  calls = [];
  await pressAll();
  copyAssert(asked().every(a => a === 'delete:find'), 'unsaved Copy settings let Copy ask ' + JSON.stringify(asked()));
  // Copying that begins to wait to start as the app opens, with the form
  // edited, locks it as copying on does and keeps the edits unsaved; once
  // the wait ends they are there to save.
  fresh();
  openCopyForm($('s-change'));
  $('f-in').value = 'while waiting';
  copyRender({...st.after, copy: {...st.after.copy, waiting: true}});
  lostLine();
  copyAssert($('f-set').disabled && !$('s-locked').hidden && copyDirty() && $('f-in').value === 'while waiting' && !$('tab-copy-unsaved').hidden, 'the wait to start left the form unlocked or lost its edits');
  copyRender(st.after);
  lostLine();
  copyAssert(!$('f-set').disabled && $('s-locked').hidden && copyDirty() && $('f-in').value === 'while waiting', 'the end of the wait left the form locked or lost its edits');
  // Closed, the form's notice is hidden; Stop copying shows in place of
  // Start copying, as when copying is on.
  fresh();
  copyRender({...st.after, copy: {...st.after.copy, waiting: true, title: 'Copying starts once the connection is ready.'}});
  lostLine();
  copyAssert(!copyFormOpen && !$('c-stop').hidden && $('c-start').hidden && !$('c-stop').disabled, 'the wait to start has no Stop copying');
  calls = [];
  $('c-stop').dispatchEvent({type: 'click', currentTarget: $('c-stop')});
  await settle();
  copyAssert(JSON.stringify(asked()) === '["copy:stop"]', 'Stop copying while waiting asked ' + JSON.stringify(asked()));
  copyRender(st.after);
  copyAssert($('c-stop').hidden && !$('c-start').hidden, 'Stop copying stayed after the wait');
  // Settings saved elsewhere fill a closed form, which stays saved.
  fresh();
  copyRender({...st.after, settings: {...st.after.settings, excludes: ['external-change']}});
  unsavedGuard();
  copyAssert(!copyFormOpen && $('f-ex').value === 'external-change' && !copyDirty() && !$('c-pbtn').disabled, 'settings saved elsewhere left a closed form unsaved');
  openCopyForm($('s-change'));
  $('f-in').value = 'different';
  unsavedGuard();
  // A refused Save keeps them unsaved.
  api = record(async action => {
    if (action === 'settings') throw {fields: {includes: 'Refused.'}};
    return st.after;
  });
  await copySave();
  copyAssert(copyDirty() && $('c-pbtn').disabled && !$('tab-copy-unsaved').hidden, 'a refused Save cleared the edits');

  // A Save under way holds the actions and Cancel until its answer is in,
  // edited back or not; an edit made meanwhile stays, unsaved.
  for (const during of ['cancel', 'revert', 'edit']) {
    fresh();
    openCopyForm($('s-change'));
    const was = $('f-in').value;
    $('f-in').value = 'different';
    unsavedGuard();
    let finish;
    api = record((action, body, base) => action === 'settings' ? new Promise(resolve => finish = resolve) : base === '/copy/api/' ? st.after : st.unlocked);
    const saving = copySave();
    copyAssert($('f-cancel').disabled && $('c-pbtn').disabled, during + ': Cancel or Preview is on while saving');
    if (during === 'cancel') closeCopyForm();
    else $('f-in').value = during === 'revert' ? was : 'second edit';
    unsavedGuard();
    calls = calls.filter(([action]) => action === 'settings');
    await pressAll();
    copyAssert(copyFormOpen && $('c-pbtn').disabled && JSON.stringify(asked().filter(a => a !== 'delete:find')) === '["settings"]', during + ': while saving, asked ' + JSON.stringify(asked()));
    finish({...st.saved, settings: {...st.saved.settings, includes: ['different']}});
    await saving;
    if (during === 'edit') copyAssert(copyFormOpen && $('f-in').value === 'second edit' && copyDirty() && $('c-pbtn').disabled, 'Save replaced the edit made while it was saving');
    else copyAssert(!$('f-cancel').disabled && !copySaving, during + ': the Save stayed under way');
  }

  // Taking the address's folder waits for unsaved Copy settings too, and
  // leaves their form open.
  fresh();
  copyRender({...st.after, telescope: {...st.after.telescope, offer: {name: 'synthetic', folder: copySaved.folder, token: 'offer'}}});
  copyAssert(!$('s-offer').hidden, 'no offer shown');
  openCopyForm($('s-change'));
  $('f-in').value = 'only this';
  unsavedGuard();
  calls = [];
  // Asked while its button shows as on, say from a stale render.
  $('s-adopt').disabled = false;
  await copyAdopt();
  copyAssert(!calls.length && copyFormOpen && $('f-in').value === 'only this' && copyDirty(), 'taking the folder asked ' + JSON.stringify(asked()) + ' or hid the form');
  unsavedGuard();
  copyAssert($('s-adopt').disabled && !$('s-wait').hidden && $('s-wait').textContent === 'Save or cancel your changes to Copy settings first.' && $('s-adopt').getAttribute('aria-describedby') === 's-wait', 'taking the folder does not say it waits');

  // Taking the folder, under way, locks the form and holds its Save, as a
  // status read comes; untouched, the form closes once it is taken, but
  // an edit made meanwhile stays, unsaved, in the open form, as it does
  // when taking it is refused.
  for (const outcome of ['untouched', 'taken', 'refused']) {
    fresh();
    copyRender({...st.after, telescope: {...st.after.telescope, offer: {name: 'synthetic', folder: copySaved.folder, token: 'offer'}}});
    let finish, fail;
    api = record((action, body, base) => action === 'adopt' ? new Promise((resolve, reject) => {
      finish = resolve;
      fail = reject;
    }) : base === '/copy/api/' ? st.after : st.unlocked);
    unsavedGuard();
    copyAssert(!$('s-adopt').disabled, outcome + ': the folder cannot be taken');
    const adopting = copyAdopt();
    openCopyForm($('s-change'));
    copyAssert($('f-set').disabled, outcome + ': the form opened to edits while taking the folder');
    copyRender(st.after);
    lostLine();
    copyAssert($('f-set').disabled, outcome + ': a status read unlocked the form while taking the folder');
    if (outcome !== 'untouched') $('f-in').value = 'during adoption';
    unsavedGuard();
    await copySave();
    copyAssert(!asked().includes('settings'), outcome + ': Save asked while taking the folder');
    if (outcome === 'refused') fail({error: 'Refused.'});
    else finish(st.saved);
    await adopting;
    if (outcome === 'untouched') copyAssert(!copyFormOpen && !copyDirty(), 'taking the folder left the untouched form open');
    else copyAssert(copyFormOpen && copyDirty() && $('f-in').value === 'during adoption' && !$('f-set').disabled && !$('tab-copy-unsaved').hidden, outcome + ': taking the folder lost the edit made meanwhile');
  }

  // A held action with focus passes it to its note; one without keeps
  // focus where it is.
  fresh();
  openCopyForm($('s-change'));
  $('c-pbtn').focus();
  $('f-in').value = 'focus';
  unsavedGuard();
  copyAssert(document.activeElement === $('c-wait') && $('c-wait').getAttribute('tabindex') === '-1', 'focus stayed on the held Preview');
  closeCopyForm();
  $('x-days').focus();
  $('lan-address').value = '192.0.2.21';
  unsavedGuard();
  copyAssert(document.activeElement === $('x-days'), 'focus moved off the days field');
  $('x-find').disabled = false;
  $('lan-cancel').dispatchEvent({type: 'click'});
  $('x-find').focus();
  $('lan-address').value = '192.0.2.21';
  unsavedGuard();
  copyAssert(document.activeElement === $('x-wait'), 'focus stayed on the held Find');

  // First setup: the settings the form was set up with are its baseline,
  // so an untouched form is saved and an edited one isn't, as it is for
  // another telescope with no folder saved.
  copyFixture(st, st.unlocked);
  copyFilled = false;
  copySaved = null;
  copyRender(st.before);
  copyAssert(copyFormOpen && !copyDirty() && $('tab-copy-unsaved').hidden, 'the untouched setup form is unsaved');
  $('f-in').value = 'new pattern';
  unsavedGuard();
  copyAssert(copyDirty() && !$('tab-copy-unsaved').hidden && JSON.stringify(unsavedLines()) === '["Copy settings have unsaved changes."]', 'first setup edits are not unsaved');
  copyRender({...st.before, telescope: {...st.before.telescope, id: 'another', key: 'serial:SYNTH0009'}, settings: {...st.before.settings, folder: '/synthetic/Another'}});
  copyAssert(copyFormOpen && copyDirty() && $('f-in').value === 'new pattern', 'another telescope lost the setup edits');
  $('f-in').value = st.before.settings.includes.join('\n');
  unsavedGuard();
  copyAssert(!copyDirty() && $('f-folder').value === '/synthetic/Another', 'another telescope with no folder is unsaved untouched');
  // Its set up form closes when it is saved elsewhere, untouched, but not
  // with edits.
  $('f-in').value = 'kept';
  copyRender({...st.after, telescope: {...st.after.telescope, id: 'third'}});
  copyAssert(copyFormOpen && $('f-in').value === 'kept' && copyDirty(), 'a set up telescope closed a form with edits');
}

// A status read that answers after a Save or adoption is dropped, so an
// edit back to the settings before it stays unsaved, and holds Preview.
async function checkCopyStatusOrder(st) {
  const newer = {...st.after, settings: {...st.after.settings, includes: ['newly-saved']}};
  for (const how of ['save', 'adopt']) {
    copyFixture(st, st.unlocked);
    copyFilled = false;
    copyFormOpen = false;
    copyRender(how === 'save' ? st.after : {...st.after, telescope: {...st.after.telescope, offer: {name: 'synthetic', folder: newer.settings.folder, token: 'offer'}}});
    selectTab('copy');
    if (how === 'save') openCopyForm($('s-change'));
    unsavedGuard();
    copyAssert(!$(how === 'save' ? 'f-save' : 's-adopt').disabled, how + ' is off');
    let finishOld, finishSaved, reads = 0;
    api = action => {
      if (action === 'settings' || action === 'adopt') return new Promise(resolve => finishSaved = resolve);
      if (action === 'status') return ++reads === 1 ? new Promise(resolve => finishOld = resolve) : Promise.resolve(newer);
      throw new Error(action);
    };
    // A status read begun before the Save or adoption answers after it.
    const reading = copyRefresh();
    let saving;
    if (how === 'save') {
      $('f-in').value = 'newly-saved';
      unsavedGuard();
      saving = copySave();
    } else saving = copyAdopt();
    finishSaved({settings: newer.settings});
    await saving;
    // An edit back to the old settings is unsaved against the new ones.
    openCopyForm($('s-change'));
    $('f-in').value = st.after.settings.includes.join('\n');
    unsavedGuard();
    finishOld(st.after);
    await reading;
    copyAssert(JSON.stringify(copyBase.includes) === '["newly-saved"]' && copyDirty() && !$('tab-copy-unsaved').hidden, how + ': the older status replaced the saved settings: ' + JSON.stringify(copyBase.includes));
    const calls = [];
    api = (action, body) => {
      calls.push([action, body]);
      return Promise.resolve(st.after.copy);
    };
    await press({currentTarget: $('c-pbtn')}, 'preview');
    copyAssert($('c-pbtn').disabled && !calls.length, how + ': Preview asked with the settings unsaved: ' + JSON.stringify(calls));
  }
}

// A Save or the address's folder taken, under way, counts as unsaved for
// quitting and closing the tab, the form edited back to the old settings
// included, until its answer is in; the form stays as editable as it was.
async function checkSaveUnderWayUnsaved(st) {
  const offer = {...st.after, telescope: {...st.after.telescope, offer: {name: 'synthetic', folder: st.after.settings.folder, token: 'offer'}}};
  for (const how of ['save', 'adopt']) {
    copyFixture(st, st.unlocked);
    copyFilled = false;
    copyFormOpen = false;
    copyRender(how === 'save' ? st.after : offer);
    selectTab('copy');
    let finish;
    api = action => action === 'settings' || action === 'adopt' ? new Promise(resolve => finish = resolve) : Promise.resolve(st.after);
    let saving;
    if (how === 'save') {
      openCopyForm($('s-change'));
      $('f-in').value = 'being-saved';
      unsavedGuard();
      saving = copySave();
      $('f-in').value = st.after.settings.includes.join('\n');
      unsavedGuard();
      copyAssert(!$('f-in').disabled && !copyDirty(), 'save: the form was locked, or the edit back unsaved');
    } else saving = copyAdopt();
    copyAssert(!$('tab-copy-unsaved').hidden && $('tab-copy').getAttribute('aria-describedby') === 'unsaved-note' && JSON.stringify(unsavedLines()) === '["Copy settings have unsaved changes."]', how + ': quitting under way sees nothing unsaved: ' + JSON.stringify(unsavedLines()));
    // Alone, the page's Quit asks first.
    const asked = [];
    let shown = false;
    act = action => asked.push(action);
    $('q-confirm').showModal = () => shown = true;
    $('quit').dispatchEvent({type: 'click'});
    copyAssert(shown && $('q-cbody').textContent === 'Copy settings have unsaved changes. Quitting discards them.' && !asked.length, how + ': Quit asked nothing: ' + JSON.stringify(asked));
    finish({settings: st.after.settings});
    await saving;
    copyAssert($('tab-copy-unsaved').hidden && !unsavedLines().length, how + ': still unsaved once saved');
  }
}

// A refused Save leaves a status read begun before it to show, and the
// form unsaved; a read after a Save, of another telescope, shows that
// telescope's settings.
async function checkCopyStatusAfterSave(st) {
  copyFixture(st, st.unlocked);
  copyFilled = false;
  copyFormOpen = false;
  copyRender(st.after);
  openCopyForm($('s-change'));
  let finish, refuse;
  const next = {...st.after, copy: {...st.after.copy, title: 'after the refused Save'}};
  api = action => action === 'status' ? new Promise(resolve => finish = resolve) : new Promise((_, reject) => refuse = reject);
  const reading = copyRefresh();
  $('f-in').value = 'draft';
  unsavedGuard();
  const saving = copySave();
  refuse({error: 'save refused'});
  await saving;
  finish(next);
  await reading;
  copyAssert(copyStatus.copy.title === next.copy.title && copyDirty() && !$('tab-copy-unsaved').hidden, 'a refused Save dropped the status read, or the edit');

  copyFixture(st, st.unlocked);
  copyFilled = false;
  copyFormOpen = false;
  copyRender(st.after);
  openCopyForm($('s-change'));
  let finishOld, finishSaved, reads = 0;
  const newer = {...st.after, settings: {...st.after.settings, includes: ['newly-saved']}};
  const changed = {...newer, telescope: {...newer.telescope, id: 'changed-telescope'}, settings: {...newer.settings, folder: '/synthetic/changed'}};
  api = action => action === 'settings' ? new Promise(resolve => finishSaved = resolve) : ++reads === 1 ? new Promise(resolve => finishOld = resolve) : Promise.resolve(changed);
  const old = copyRefresh();
  $('f-in').value = 'newly-saved';
  unsavedGuard();
  const saved = copySave();
  association++;
  finishSaved({settings: newer.settings});
  await saved;
  finishOld(st.after);
  await old;
  copyAssert(copyTelescope === 'changed-telescope' && copySaved.folder === '/synthetic/changed' && $('f-folder').value === '/synthetic/changed', 'the read after the Save, of another telescope, was dropped');
}

// A Save or the address's folder taken whose answer is lost, as a dropped
// connection or a reply not read, may have saved: the form stays unsaved
// and the actions wait, a status read begun before it is dropped, and a
// read begun since sets what the form is unsaved against, the edit made
// meanwhile kept. A refusal is no such doubt.
async function checkLostSaveAnswer(st) {
  const settle = async () => {for (let i = 0; i < 20; i++) await Promise.resolve();};
  const offer = {...st.after, telescope: {...st.after.telescope, offer: {name: 'synthetic', folder: st.after.settings.folder, token: 'offer'}}};
  const saved = {...st.after, settings: {...st.after.settings, includes: ['being-saved']}};
  for (const how of ['save', 'adopt']) {
    copyFixture(st, st.unlocked);
    copyFilled = false;
    copyFormOpen = false;
    copyRender(how === 'save' ? st.after : offer);
    selectTab('copy');
    unsavedGuard();
    let fail, finishOld, finishNew, reads = 0;
    api = action => action === 'settings' || action === 'adopt' ? new Promise((_, reject) => fail = reject) : ++reads === 1 ? new Promise(resolve => finishOld = resolve) : new Promise(resolve => finishNew = resolve);
    const old = copyRefresh();
    let saving;
    if (how === 'save') {
      openCopyForm($('s-change'));
      $('f-in').value = 'being-saved';
      unsavedGuard();
      saving = copySave();
      $('f-in').value = st.after.settings.includes.join('\n');
      unsavedGuard();
      fail(new TypeError('Failed to fetch'));
    } else {
      saving = copyAdopt();
      fail(new SyntaxError('Unexpected end of JSON input'));
    }
    await saving;
    const unsure = () => !$('tab-copy-unsaved').hidden && JSON.stringify(unsavedLines()) === '["Copy settings have unsaved changes."]' && !$('c-wait').hidden && $('c-start').disabled;
    copyAssert(!copySaving && !copyAdopting && unsure(), how + ': a lost answer left the form saved against the old settings');
    const said = how === 'save' ? [$('f-saved'), "Couldn't hear back from the save. Your changes may not have been saved; the app is checking."] : [$('s-offer-result'), "Couldn't hear back from the save. The settings may not have been saved; the app is checking."];
    copyAssert(said[0].textContent === said[1], how + ': a lost answer said ' + said[0].textContent);
    // A start pressed meanwhile, as a key does, waits too.
    const pressedApi = api, asked = [];
    api = (action, ...rest) => (asked.push(action), pressedApi(action, ...rest));
    await press({currentTarget: $('c-start')}, 'start');
    api = pressedApi;
    copyAssert(!asked.length, how + ': a start ran on the old settings: ' + JSON.stringify(asked));
    finishOld(st.after);
    await old;
    copyAssert(unsure(), how + ': a status read begun before the lost answer settled it');
    if (how === 'save') {
      finishNew(saved);
      await settle();
      copyAssert(copyBase.includes[0] === 'being-saved' && $('f-in').value === '' && copyDirty() && !$('tab-copy-unsaved').hidden, 'save: the read since the lost answer was not what the form is unsaved against, or the edit was lost');
    } else {
      finishNew(st.after);
      await settle();
      copyAssert($('tab-copy-unsaved').hidden && !unsavedLines().length && $('c-wait').hidden, 'adopt: the read since the lost answer left the form unsaved');
    }
  }
  // Refused, nothing was saved: the form is as unsaved as it is.
  copyFixture(st, st.unlocked);
  copyFilled = false;
  copyFormOpen = false;
  copyRender(st.after);
  openCopyForm($('s-change'));
  api = action => action === 'settings' ? Promise.reject({error: 'save refused'}) : new Promise(() => {});
  $('f-in').value = 'refused';
  unsavedGuard();
  await copySave();
  $('f-in').value = st.after.settings.includes.join('\n');
  unsavedGuard();
  copyAssert($('tab-copy-unsaved').hidden && !unsavedLines().length, 'a refused Save left the form unsaved');
  copyAssert($('f-saved').textContent === 'save refused', 'a refused Save said ' + $('f-saved').textContent);
}
