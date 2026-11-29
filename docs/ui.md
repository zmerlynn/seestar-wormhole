# Using the UI

seestar-wormhole connects apps on your computer and phone to your remote Seestar.
They share one connection to the telescope.

![Choose Telescope Network or On this network on the Connection tab.](images/gui-setup.png)

## Tabs

The header shows one line: a dot, a sentence naming the telescope and how it
stands, and the folder its files go to. Through Telescope Network the
sentence is **Not connected. No telescope chosen yet.** until a telescope is
saved, then **Not connected to** it, **Could not connect to** it after a
failed attempt, the status while connecting, or **Connected to** it
**through Telescope Network**. On this network it names the saved telescope,
for example **Seestar S50 Pro &lt;serial&gt; on this network**, or its
address when it has no name, then adds **reachable**, or says **Can't
reach** it at the saved address, once **Test** has run; with nothing saved it
says **On this network: no telescope saved yet.** The dot is green only while
connected or reachable and red when Test can't reach the telescope; while
connecting, reconnecting, waiting for a busy telescope or releasing an idle
session it shows busy. After the sentence, an arrow points to the
telescope's own folder, with your home folder shown as `~` except on
Windows, or to **no folder yet**; select it to open Copy settings, or, while
copying runs, to see that copying must stop first. The folder shows once
Copy has read the telescope: not while the Copy tab is unavailable, nor just
after you change the route until Copy has read the new telescope. While
copying is on, a chip follows and says how it stands: **Copying**, **Up to
date**, how many files were not copied, or **Copying is on**. A copy once
shows **Copying** while its check runs. With copying off, there is no chip.
While a run is busy, a chip of its own follows: **Previewing copy**,
**Checking what to delete**, **Checking N files again** or **Deleting 3 of
12**. It goes away when the run ends. Each chip opens its tab, Copy or Free
up space. A run's start is announced once when another tab is open, each
time it starts.

Below it are the tabs **Connection**, **Copy**, **Browse**, **Free up space**
and **Activity**. Use the Left and Right arrow keys, Home and End to move
between them. Copy, Browse and Free up space open once you connect remotely
through Telescope Network, or save an address on this network; until then
they are dimmed, show a padlock, and say so. Quit and the version are below every tab.

## Reaching the telescope

**Connection** starts with **Reach the telescope**, and a line under it says
what each choice gives: through Telescope Network, one connection serves
both the Seestar app and the telescope's files; on this network, it serves
only the telescope's files, for Copy, Browse and Free up space.

- **Remotely through Telescope Network** is the setup on the rest of this
  page: the proxy signs in with your Seestar account and connects to your
  Seestar through Telescope Network, and copying will use its file-sharing
  (SMB) port.
- **On this network** is for a Seestar on the same network as this computer.
  When you choose it, or when it shows with no address saved, it scans this
  network, unless **Scan for the saved telescope** is **Never**, the way the phone app does, for about 6 seconds, and lists each
  telescope that answers under **Telescopes on this network**, a row each,
  in columns: its name, its model, its status, and its addresses. The
  status is **busy** when it reports as many clients as the phone app
  allows (the line under the list says copying still works), and **saved**
  for the one saved here. Each address
  is a button that fills it in. In a narrow window, a row's status and
  addresses go on a second line. **Scan again** repeats the scan. When
  nothing answers, or the telescope's network doesn't pass the scan through,
  enter its [address](copying.md#find-the-telescopes-address) yourself, with an
  optional port (445 by default); its help says
  that Copy, Browse and Free up space read the telescope's files there.
  An address without a port that answered a scan with a serial number,
  such as one picked from the list, is tried on port 445 and then on 4445,
  the SMB port of a seestar-wormhole proxy that answers scans for its
  telescope, within the same wait; when 4445 answers, Test says so, and
  Save saves that port, such as `192.0.2.10:4445`. An address typed with a
  port is tried on that port only, and one that answered no scan on 445
  only.
  **Test** checks that it answers file sharing and saves nothing: when it
  passes for an address other than the saved one, it says to **Save**. Test
  also sends the scan request to that address alone, except under **Never**,
  and when a telescope answers it adds its name and model.
  **Save** tests it first, unless it has just passed, then checks that it
  still answers (the line under the address says **Checking…**) and saves
  it only if it does; Copy, Browse and Free up space then use it. Otherwise
  the saved route stays.
  While the address differs from the saved one, the Connection tab shows a
  dot for unsaved changes, **Cancel** puts the saved address back, and
  Copy's **Preview**, **Start copying** and **Check now**, **Use the
  address's folder**, Browse, and **Preview what to delete** wait, even
  with the other route chosen or a run under way, saying **Save or cancel
  the address on the Connection tab first.** Browse keeps the folder it
  shows and loads nothing, going back included, until then.
  On a Mac, when nothing answers at the address, Test or Save also says to
  enable seestar-wormhole in System Settings → Privacy & Security → Local
  Network, which macOS may be blocking; see [Local Network access](copying.md#things-to-know).
  A scan that macOS refuses says so, with the same hint, rather than that
  no telescope answered.
  An address picked from a scan is saved with the telescope's serial
  number. Copy, Browse and Free up space then scan for that serial and use
  the address that answers with it and accepts file sharing, the saved
  address first, on the saved port, or on 445 and then 4445 when the saved
  port is one of the two; a new address or port is saved, and Activity says so, naming the
  telescope, its model and serial, and both addresses. An address another
  telescope answers at, the saved one or any other, is never used. When the scan doesn't see
  the telescope, the saved address is tried, and Activity says it wasn't
  seen. When they last reached the saved telescope at an address other
  than the saved one, a line under the address says so, such as **Copy last
  reached Seestar S50 Pro &lt;serial&gt; at 192.0.2.85:4445.** Free up space deletes only at
  the address its preview connected to; if that changes or stops
  answering, preview again.
  **Scan for the saved telescope** chooses when they scan, and is saved as
  soon as you choose. Its help says that Copy, Browse and Free up space
  look for this telescope on the network, so they still find it after the
  router gives it a new address, and what each choice does:
  - **Once each time copying, Browse or Free up space starts**, the default:
    one scan when you start copying, for all its checks; one when Browse
    opens; one for each Copy preview and each Free up space check. Later
    connects in the same run go to the address that scan connected to, and
    scan again, once, only when that connect fails.
  - **Before every connection**: every connect scans.
  - **Never: use the saved address**: no connect scans, choosing On this
    network doesn't scan, and Test doesn't send the scan request; only
    **Scan** and **Scan again** scan. A telescope that moves isn't followed.

  It can't be changed while connected through Telescope Network, as the
  route can't.
  This route doesn't start the proxy or use your account.

You can't change the choice while a connection is running or while copying or
deleting is running, or copying waits to start; stop it first. **Connect** saves the Telescope Network route, so
it is refused too while copying or deleting runs on this network.

## Setting up

Under **Use with**, choose who can connect:

- **Phone on this network** is selected the first time. It listens on all
  networks, lets the Seestar app find your telescope, and serves image downloads
  on local port 80. Keep your phone on the same network as this computer. Use a
  trusted network: other devices on it can control your Seestar.
- **This computer only** accepts apps on this computer only. Discovery is off,
  and image downloads use local port 8080.
- **Custom** uses your own settings under **Advanced**. Changing any of them
  selects **Custom**; picking another setup replaces them.

Enter your Seestar account email and password. A Seestar account password
has 8 to 32 characters, and the field says so if yours doesn't. Nothing
connects until you choose **Connect**, and next time your choices are already
filled in.

Your password stays in memory until you quit. To skip typing it next time,
choose **Save password to keychain**; the field then shows **Saved in
keychain**. Your password is never saved in plain text.

To change a saved password, choose **Remove saved password** and type the new
one. If removal fails, unlock your keychain and choose **Retry removal**. See
[keychain troubleshooting](troubleshooting.md#the-os-keychain-is-unavailable).

## Connecting

Choose **Connect**. While a connection is running, the button becomes **Cancel**
or **Stop**. The status tells you what's happening:

| Message | What to do |
|---|---|
| **Connected to your Seestar** | Start using your apps. |
| **Waiting for an app to connect** | Connect an app to a forwarded port. The session starts when one does. |
| **Seestar is occupied. Retrying automatically.** | Disconnect any other remote session, or wait for it to let go. |
| **Seestar isn't reachable. Check this computer's internet connection and make sure Seestar is awake and connected to Wi-Fi. Retrying automatically.** | Check this computer's internet connection and make sure Seestar is awake and connected to Wi-Fi; seestar-wormhole keeps trying. |
| **Connection interrupted. Retrying automatically.** | Wait; seestar-wormhole reconnects on its own. |
| **Waiting before retrying the connection…** | Wait for cleanup and the retry delay. |
| **Stopped. Seestar may still be releasing the session.** | Give it time before using another remote session. |
| **Session release could not be confirmed. If Seestar is occupied, wait and try Connect again.** | Wait, then choose **Connect** again. |
| Could not sign in. Check your Seestar account email and password, then connect again. | Fix your account details and choose **Connect**. |

If a setting is wrong, its field shows what to fix.

Your settings are saved once a connection succeeds. If saving fails, the
connection keeps running and **Retry saving settings** appears.

If the window loses the controls, a warning above the tab contents says so on
every tab and on either route, with the last known state through the account,
and says the proxy may still be running. Reopen seestar-wormhole to reconnect.
Copy, Free up space and Browse are dimmed to show they may be out of date:
Copy's and Free up space's buttons that act on the controls are disabled, and
Browse takes no clicks or keys. If only the status of Copy and Free up space
can't be read, the warning says that instead, and only those two are dimmed.
What you've typed is kept. Connection and Browse come back as soon as the
controls answer; Copy and Free up space come back once their status has been
read again.

## While connected

The setup fields are replaced by a summary of listening, discovery, and
connection timing. Open **Ports forwarded to your Seestar** to see the ports in
use: **Local port** is on this computer, **Seestar port** is on the telescope,
and **Purpose** names the service. You can't edit them while connected.

When discovery is on, **Using the Seestar app** tells you to pick your
telescope from the **LAN** tab of the Seestar app. If it doesn't appear, see
the [phone app guide](phone-app.md). **Copying files** points you to the
**Copy** tab, with **Go to Copy**, and to **Browse**; below that, it shows the
local SMB port for [another file-sharing app](copying.md#copy-with-a-graphical-app)
when that port is on.

Keep seestar-wormhole open while you use the telescope.

## Copying images

**Copy**, **Browse** and **Free up space** copy your images from the
telescope's file share to a folder on this computer, show what is on the
share, and delete what is safely copied. They select files, keep the copy
history and take the folder's locks as `seestar-wormhole-cli`'s [`sync`,
`browse` and `delete`](reference/files-cli.md) do; see
[selection and copy history](reference/selection-and-history.md), which
also says [what each does when the other holds a lock](reference/selection-and-history.md#when-the-other-side-holds-a-lock).
The app keeps its copy settings in its own state
directory, as [`copy.json`](reference/app-settings.md#copyjson-version-1), which the CLI's file commands
read only when given `--profile default`, such as `seestar-wormhole-cli sync --profile default`
(see [use the app's saved settings](reference/files-cli.md#use-the-apps-saved-settings)). Through Telescope Network
they reach the share through the connection itself, so they work with the SMB
port off, and their errors name **Seestar (account connection)**. With
**Connect when an app needs Seestar**, they count as an app: they start the
session when they need it, and it releases once they and every other app are
done. On this network they reach the share at the saved address.

If they can't reach the share, each says why and links to the fix:

| Notice | Fix |
|---|---|
| **Not connected.** | **Go to Connection** and connect. On Copy, while copying repeats, the notice adds **Copying resumes at the next check after you connect.** Scheduled checks wait for the connection; they don't start it. |
| **Save the telescope's address on the Connection tab first.** | **Go to Connection**, choose **On this network**, and save the address. |

### Copy

The first time you open Copy, **Copy settings** is open: choose the folder for
your images, with **Choose…** in the app's window or by typing its full path,
then **Save**. Saving doesn't start copying: a notice above the
buttons says copying starts when you press **Start copying**, and that
**Preview** shows what it would copy first.

Each telescope has its own folder. When Copy reaches a telescope with no
folder while another has one, **Copy settings** is open again and says
**This telescope has no folder yet. Each telescope has its own: choose one
for its images, then press Save. Copying starts when you press Start
copying.** The folder field suggests a folder beside the first telescope's,
named `<model> <serial>`, or `<model or Seestar> <host> <port>` for an
address saved without a serial; the other settings are shared and keep
their values. **Start copying** and **Preview** answer **this telescope has
no folder yet; choose one in Copy** until it is saved. Through Telescope
Network with no telescope saved, the telescope is known only once the
connection is up, and Copy says **Connect to the telescope to choose its
folder. Each telescope has its own, and this one is known once it's
connected.** When the connection reaches another telescope, the folder
field shows that telescope's folder, or the one suggested for it.

When a scan or Test hears a serial number at an address that has its own
folder, and that telescope has none, Copy says **This telescope's address is
now known as** the model and serial, names the address's folder and offers
**Use the address's folder**. Nothing changes until you press it; it then
saves that folder for the telescope, with its copy history, and Copy opens.
When the address was saved without a serial number, it also saves the
serial with the address, as a Save on the Connection tab would, so stop
copying first.
See [more than one telescope](copying.md#more-than-one-telescope).

After that, Copy shows what
copying is doing, with
**Start copying**, **Preview**, **Check now** and **Stop copying**, and below
them a summary of the settings, such as "Copying to ~/Seestar every 5 min,
skipping logs and system files." **Copy settings…**, beside **Preview**, and
**Change…**, after the summary, open the settings; **Cancel** or **Save**
returns you to the button you pressed. While the form differs from the
saved settings, or from the ones it was set up with before the first Save,
**Preview**, **Start copying**, **Check now** and **Use the address's
folder** wait, saying **Save or cancel your changes to Copy settings
first.** The Copy tab shows a dot for unsaved changes, and Browse and Free
up space say they use the saved settings. The Copy actions also wait
while a Save is under way, and **Cancel** is off until its answer is in;
changes made meanwhile stay in the form, unsaved. Until then, and while
the address's folder is being taken, the dot shows, and Quit and closing
the tab ask first. If a Save's answer is lost, as when the connection
drops, it may have saved: the dot and the wait stay until the app has
read the saved settings again. A blank pattern line isn't a change. You can't
change the settings while copying runs, and **Copy settings…** is hidden
then:

- **Folder for your images.** Images are copied there in the same folders as
  on the telescope. Each folder has its own copy history, and each telescope
  its own folder. **Save** refuses another telescope's folder with
  **Another telescope copies to this folder. Choose a folder of its own for
  this telescope.**, a folder inside one with **This folder is inside
  another telescope's folder. Choose a folder outside it.**, and a folder
  that holds one with **Another telescope's folder is inside this folder.
  Choose a folder that doesn't hold it.** It compares the folders on disk
  too, so a symbolic link or another spelling doesn't get past it; a folder
  through a link that doesn't resolve is refused with **This folder's links
  can't be followed, so it can't be checked against the other telescopes'
  folders. Choose another folder.** If a link changes later so that the
  saved folders meet, Copy, its preview, Free up space and clearing the
  history refuse with **this telescope's folder is now another telescope's,
  or inside or around it; choose another in Copy**. Once another telescope
  has a folder, Telescope Network must identify this telescope before you
  can save its folder: **Connect to the telescope first: its folder is
  chosen once it is known.**
- **Copy history folder**, empty by default. Empty is the default
  [history location](reference/selection-and-history.md#location), the one
  `seestar-wormhole-cli sync` uses without `--history-dir`, so the app and
  `sync` share one history for the folder; the field shows
  that path as its placeholder. Otherwise type a full path to a folder
  outside the folder for your images, or use **Choose…** in the app's window;
  **Save** refuses a relative path or one inside the images folder with
  **Use a full path to a folder outside the folder for your images, or leave
  it empty for the default.** A folder that leads inside the images folder
  through a symbolic link is saved, and copying and Clear history then refuse it
  without changing anything in the images folder. Nothing
  moves the old history: a different folder starts a fresh one, so files
  still in your images folder are checked and recorded again, files you moved
  out of it are copied again, and Free up space can't use the old history to
  prove that older copies are safe. To share the history with a `sync`, give
  it the same folder as `--history-dir`.
- **Check for new files every** N minutes, 5 by default. Its checkbox, on by
  default, turns the repeating check off to copy once: **Start copying** then
  checks once, copies what is new and stops, and Copy says **Checked once;
  copying is off.** The summary then says "once each time you start". With
  the checkbox off, the minutes are disabled and keep their last valid
  value for when you turn it back on; they never block **Save**.
- **Files at once**: how many files copying runs at once, 1 to 4, 4 by
  default. Through Telescope Network, copying shares the connection with
  the Seestar app and seestar_alp; if they are slow to respond while copying,
  lower it to 1 or 2.
- **What to copy**: **FITS files only**, which copies `.fit` and `.fits` files
  in any folder and leaves the telescope's JPG previews and other files on it
  (exclusions still apply); **Everything**; or **Custom**, which shows **Only
  copy** under it. It is not saved but read from **Only copy**'s saved patterns:
  exactly `*.fit` and `*.fits`, ignoring order and duplicates, is FITS files
  only; an empty list is Everything; anything else is Custom. Save discards
  blank lines; spaces in a nonblank pattern are significant. Picking FITS
  files only or Everything fills or empties Only copy; Custom keeps its
  patterns to edit. A first setup, with no copy settings saved, starts on FITS
  files only; saved settings keep what they copy.
- **Only copy** and **Leave out**: one pattern per line, as `sync`'s
  `--include` and `--exclude`; see [selection](reference/selection-and-history.md#selection).
  Leave out and the built-in patterns apply whatever **What to copy** says.
- **Skip the telescope's logs, scratch and system files**, on by default: the
  [built-in patterns](reference/selection-and-history.md#built-in-patterns).
- **Start copying when the app opens**, off by default. Through Telescope
  Network, copying then starts once the connection is ready. While it
  waits, Copy says **Copying starts once the connection is ready.** and
  shows **Stop copying**, and what copying locks stays locked until you
  press it: the settings, and on the Connection tab the choice of route
  and the telescope's address. With the check for new files off, it
  copies once each time the app opens.

While copying is off, **Preview** shows what **Start copying** would do, from
one [dry run](reference/files-cli.md#dry-run) with the saved settings: how many
files it would copy and their size, with a row per folder, and how many are
already copied, still being written, or left out. Nothing is copied.
**Cancel** stops a preview that is running; starting, a Save that changes the
folder, the copy history folder or the selection, and Clear history discard
it.

While copying is on, Copy holds the folder's
[locks](reference/selection-and-history.md#locks) as `sync` does. If a
`sync`, a `delete --force` or another copy of the app holds one, Copy says
**Another copy or delete is using this folder.**: when you start copying,
copying stays off, so stop the other one first; at a later check, that check
is skipped and Copy tries again at the next one. See
[when the other side holds a lock](reference/selection-and-history.md#when-the-other-side-holds-a-lock).

**Copy history**, collapsed under the settings, shows the path of the saved
folder's [state file](reference/selection-and-history.md#copy-history) in the saved copy
history folder, which `sync` uses too with the same `--history-dir`. While
the folder field or the copy history folder field holds one not yet saved,
it says to save first. **Clear history…** deletes that state file after a confirmation, so the
app forgets what it copied to the folder. Files still in the folder are kept
and adopted on the next pass; files moved out of it are copied again. Clear
history is unavailable while copying is on, and refuses while Free up space
is checking or deleting, or while a `sync` holds the folder's lock.

### Browse

Browse is `seestar-wormhole-cli browse`'s page for the share, with the saved
folder's [statuses](reference/files-cli.md#statuses). What the settings leave out
shows as [`left out`](reference/files-cli.md#left-out-in-browse): with **FITS
files only**, a file is selected when its name or an ancestor folder's name
matches `*.fit` or `*.fits`, unless an exclusion applies. Other files show as
left out. After a Save that changes the folder or the selection, or a change
of how the telescope is reached, Browse loads again at the share's top when it
is next shown, so an error from before goes without a retry. Browse opens once
a route is saved: until Copy's folder is saved for this telescope it lists the
telescope's files without statuses, and the Save loads it again with them.
Statuses are always those of the connected telescope's folder. In the app's
window, a file's **Save** asks where to save it; in a browser, it downloads.
A save into Copy's saved folder, or a folder inside it, takes the folder's
[folder lock](reference/selection-and-history.md#the-folder-lock) until the file is in place:
while a check or a delete holds it, the save says **Another copy or delete
is using this folder. Try saving it again.** and saves nothing. A file named
`.seestar-wormhole.lock`, in any letter case, can't be saved at the top of
that folder: **That name is kept for the copy lock. Choose another name or
folder.** A save anywhere else takes no lock. A save into another
telescope's folder, or a folder inside it, also through a symbolic link, is
refused with **That folder is another telescope's. Save the file outside
it.** If the telescope or its folder changes while the dialog is open, the
save says **The telescope or its folder changed while you chose where to
save. Save the file again.** and saves nothing. If the folder becomes
another telescope's while the file is saved, the save says **That folder
became another telescope's while the file was saved. Save the file again
outside it.**, and a file already there is left as it was. If the
telescope's folder is moved or renamed while the file is saved, the save
says **The telescope or its folder changed while you chose where to save.
Save the file again.**, saves nothing and leaves a file already there as it
was. A save waits for the telescope's folder,
the first telescope's too: until it is chosen, **Save** says **This
telescope has no folder yet. Choose one in Copy, then save the file again.**
and saves nothing; in a browser, the download fails with that message.
Listing and viewing files need no folder.

### Free up space

Until Copy's folder is saved for this telescope, Free up space says to
choose it, with **Go to Copy**, and **Preview what to delete** answers **this
telescope has no folder yet; choose one in Copy**. When checking copies or
copy history, it uses the connected telescope's folder. A preview stays bound
to the telescope and folder it checked: its delete goes only to that
telescope, and only while the connection still reaches it. **Preview what to
delete** lists, per folder, the files selected for deletion under **Before
deleting, check**, using `delete`'s
[proof modes](reference/files-cli.md#proof-modes). Nothing is deleted until
you confirm. Uncheck a folder to keep it. **Only files older than** N days
(7 by default; 0 means any age) keeps recent sessions on the telescope.
**Before deleting, check** chooses the proof:
**That my copy matches**, the default, checks each copy itself; **Only the
copy history (copies moved or drive offline)** checks only the app's record
of each copy, as `--trust-state` does; and **Nothing: delete what's selected,
copied or not** checks no copy, as `--ignore-state` does, and warns **Files
you haven't copied are deleted too, and can't be recovered. Only free up needs
at least one pattern.** As `--ignore-state` needs an `--include`, **Only free
up** must then name at least one pattern: **Preview what to delete** with it
empty says **With Nothing checked, enter at least one pattern, such as `*.jpg`:
whatever is selected is deleted, copied or not.** under it and saves nothing.
A `copy.json` saved with `ignore_state` and no `free_includes` still loads,
but neither a preview nor a delete runs until a pattern is entered. With
Nothing, the preview says the files **are selected to delete**, and its confirm adds that they
weren't checked against your copies. Above the options, **Copies in:** names
Copy's saved folder, whose copies the check proves; with only the copy
history, **Copy history for:** names the folder whose history it uses
instead, and with nothing, the line says **Your copies aren't checked.**
Copy's folder is still needed in every mode. **Go to Copy** beside it is
where to change the folder. **Keep on the telescope** and **Only free up** take one pattern per
line, as `delete`'s `--exclude` and `--include`; see [selection](reference/selection-and-history.md#selection):
a file that matches Keep on the telescope is never deleted, and when Only free
up is not empty, only files that match it are. They are separate from Copy's
**Leave out** and **Only copy**, which don't change what is deleted.
**Always kept**, beside them, lists what is never deleted: the
[built-in patterns](reference/selection-and-history.md#built-in-patterns),
which `delete` leaves out by default too. A Copy Save that changes the folder discards a
preview, and so does a change of how the telescope is reached, which also
clears a check that couldn't finish. **Delete N files…** asks once more. The delete then lists the checked
folders again, and only those, saying **Checking N files again before
deleting…**, and proves each file again just before it removes it: a file
that changed or went away since the preview is kept. When nothing is
checked, only a file that went away since the preview, or changes while it
is being deleted, is kept; one changed between the preview and the confirm
is deleted, as with `delete --ignore-state`. **Stop** ends a delete
that is running. When checking copies or copy history, the delete holds the
folder's [folder lock](reference/selection-and-history.md#the-folder-lock)
from before it lists the folders until its last removal, and runs between
Copy's checks. While a check, a `sync` or another delete holds the lock, it
stops at once with **Another copy or delete is using this folder.** and
deletes nothing. A preview takes no lock. With **Nothing**, a delete also
takes no lock and can remove files that a running Copy pass has not opened
yet. Stop copying first, or keep those files out of the deletion, as with
[`delete --ignore-state`](reference/files-cli.md#delete-and-sync).

## Stopping and quitting

**Stop** releases the telescope and leaves the tab ready to connect again.
**Quit** quits the app: in every tab, browsing ends first, then copying, a
preview or a delete stops and is waited for, then the connection, then the
control page. A file partly copied is copied again next time. If any tab is
copying, or has unsaved Copy settings or an unsaved address, Quit asks once
first and names them. Closing the window does the same and waits for
the release. Logging out or shutting down also stops each connection first,
as far as your system allows.

Opening seestar-wormhole again while it is open brings the existing window
forward. If `seestar-wormhole-cli proxy` is already using the same ports,
stop it first.

## Profiles: two telescopes at once

A profile is its own tab with its own telescope, connection and copy
folder. Use one for each telescope to copy from several at once. The
profile you have always used is **Default**; each profile you add keeps its
own settings, log and Activity. Every open profile stays connected and
copying while you look at another tab.

The tab bar at the top of the window shows a tab for each open profile,
with a dot that matches its header: green while connected or reachable,
the copying color while copying, busy while connecting, and red when it
can't reach the telescope or files were not copied. Select a tab, or press
Ctrl+Tab and Ctrl+Shift+Tab, to switch between them; in the tab bar, the
Left and Right arrow keys, Home and End move between tabs too. A plain
launch opens Default only.

Select **+** at the end of the tab bar to open another profile. The menu
lists the profiles that aren't open, such as **Garden** and **Backyard**,
then **New profile…**, which asks only for a name, such as `Backyard S30`.
**Create and open** opens the new profile's tab on the Connection tab, where
you choose its telescope as you did the first time. **Cancel** or Escape
closes the menu. A name that is taken or can't be a folder name is refused
under the field.

Select **×** on a tab, or press Delete on the selected tab, to close it.
Closing a tab stops its copying and its connection and lets the profile
open elsewhere. If the profile is copying or connected, or has unsaved Copy
settings or an unsaved address, it asks first.
Closing the last tab quits the app.

To open a profile directly, run `seestar-wormhole ui --profile Garden`.
If seestar-wormhole is already open, it opens Garden's tab there, or selects
it, and brings the window forward. A profile that another seestar-wormhole
process holds isn't opened; the error names the lock it holds. See [`ui`](reference/connection-cli.md#ui).

With `--state-dir`, the app opens that one folder as its only tab, named
after the folder, and has no **+**.

### Sharing this computer's ports

The first profile to Connect through Telescope Network serves the Seestar
app. A telescope reached On this network uses no ports, so use that route
for any telescope on your network and there's nothing to share.

A second profile that connects through Telescope Network while another
tab serves the ports runs **for copying only**. Its header reads, for
example, **Connected to Seestar S50 TEST0002 through Telescope Network, for
copying only**, with the dot still green, and the Connection tab says which
tab serves the Seestar app, such as **The Garden tab**, and how to switch:
Stop the connection in that tab, then Stop and Connect here. Copy, Browse
and Free up space work as usual. **Using the Seestar app**, the SMB port
note and **Ports forwarded to your Seestar** are hidden, since those ports
belong to the other tab's telescope. Closing the tab that serves the ports
leaves the copying-only tab copying; Stop and Connect there to serve them.
The same applies when another seestar-wormhole window holds the ports. A
port another program holds, or `seestar-wormhole-cli proxy`, still stops
the connection with the port error.

The same telescope in two profiles connects in only one of them through
Telescope Network: the telescope allows one remote session, so the second
tab says the telescope is occupied and retries. Two profiles that copy
into the same folder share its copy history, so the second says **Another
copy or delete is using this folder.**, as for any other copy there.

To remove a profile, close its tab, or quit the app, and delete its folder,
`<state>/profiles/<name>`; see
[where settings live](reference/app-settings.md#where-settings-live).

## Telescope selection

The **Telescope** picker sits below the account fields. **Find on my account** is the
default: with one telescope on the account, Connect selects it. A saved Serial
and Model pair appears as a selected entry. If it is absent from the current
account's received list, its label is **Saved: {model} {serial}**, using the same
escaping and capping as received labels. When that is the only identity entry,
the picker help reads **Choose “Find on my account”, then Connect to load other telescopes.**
This replaces the discovery help. A received match has its normal label and
appears only once.

If the account has several telescopes, Connect shows **Choose a telescope**
and adds each model and full serial number to the picker. Its help reads
**Your account has several telescopes. Choose one, then Connect.** The picker
receives focus once, with Connect next in keyboard order. Choosing an entry
fills the exact account pair and shows **Ready to connect**; choose Connect
to start the session. The empty option now reads **Choose a telescope…**;
Connect with it still selected in this step keeps
the picker focused without another account request. Outside this step, including
a changed account, it reverts to **Find on my account**. Its associated help reads **Connect uses your only telescope, or asks which one if there are several.**
The selection-step help replaces that line; only one picker help line appears at a time.

Serials must be 1-64 printable ASCII bytes (0x21-0x7E; no spaces, controls, or non-ASCII). This bound also applies to saved settings and received picker choices. An invalid saved serial loads as none saved, with a warning in `gui.log` that names it. See the [connection command reference](reference/connection-cli.md#device-selection) for selection rules.

**Enter manually…** reveals **Serial number** and **Model (optional)** below
the picker for manual entry. Connect follows the revealed fields in visual and
keyboard order; Tab from the picker reaches Serial next. In manual entry, an
empty Serial shows **Enter a serial number.** Connect validates it locally without
an account request. The instruction and validation error are associated with Serial. A usable serial
shows **Ready to connect**; Model remains optional. Choosing another entry hides these fields and
fills its exact pair; Find on my account clears both. The received list stays in memory
for this app run, including when the controls page is reopened. Only Serial and
Model are saved in the existing settings format. A selection failure for a
chosen pair says **Choose “Find on my account” to reload telescopes, or check Serial and Model.**
Absence from the catalog alone does not invalidate a saved pair; the detail
fallback still applies. The received telescope list is included in Recent events, the private log, and Copy diagnostic summary; see [Activity](#activity).

After selection, status includes the escaped model and full serial. Valid serials preserve printable ASCII verbatim without truncation. Only the model is capped at 64 display characters. For example: **Connected to Seestar S50 Pro {serial}**.
An empty model uses **Seestar {serial}**. Recent events and Copy diagnostic
summary carry the same status text.
Stop is the only action below the running status. To switch telescopes, choose
Stop, choose **Find on my account** or another picker entry, then Connect.
Several telescopes still enter the existing selection step. See
[device selection](reference/connection-cli.md#device-selection).

## Advanced

### Timing and idle

Under **Connection timing**:

- **Keep connected** starts the session when you connect and holds it until you
  stop.
- **Connect when an app needs Seestar** waits for an app.
  **Release after apps disconnect (minutes)** sets how long to wait after the
  last app leaves. The next app starts the session again.

### Listening and discovery

Under **Listen on**, choose **All networks**, **This computer only**, or
**Other…**. For **Other…**, enter this computer's IPv4 address in **Local
network address**.

**Let the Seestar app find your Seestar** answers discovery requests on your
network. It needs **All networks** or a local network IPv4 address. See
[LAN discovery](reference/connection-cli.md#lan-discovery) for network requirements and limits.

### Services and ports

The **Services** table has eleven fixed rows, in Seestar port order. Leave a
**Local port** empty to turn that service off. Each enabled local port must be
unique and between 1 and 65535. A row is shaded when its local port differs
from its Seestar port. The phone setup maps local port 80 to Seestar port 80;
the computer-only setup uses local port 8080 instead. **File sharing for other apps (SMB)** uses
local port 4445 for Seestar port 445. It is for Finder, rclone, other SMB apps
and `seestar-wormhole-cli`'s file commands, including their `--profile default`
endpoint through the account: Copy, Browse and Free up space don't need it.
**Alpaca (NINA and other astronomy apps)** forwards Seestar port 32323, the
telescope's Alpaca server; see [NINA and other Alpaca clients](clients.md#nina-and-other-alpaca-clients).
The proxy doesn't inspect Alpaca requests, so an Alpaca app can change the
telescope's site and time.

**Add a port** forwards another Seestar port. Enter the **Seestar port**; the
**Local port** starts as the same number, and you can change it. **Remove**
takes the row out. An added port can't be one of the **Services** rows, and
it needs a local port. A local port used by another row is an error on the row
you changed last. Each problem shows under its field as you type, and a port
that Connect couldn't open shows on its row too.

Only Linux needs permission for a local port below 1024; there the page shows
the [port permissions guide](phone-app.md#port-80-and-permissions) under that
field. macOS and Windows need none, though macOS may refuse port 80 on one
specific address; the guide explains. **Ports forwarded to your Seestar** lists
added ports as **Added**. For other options, use the
[command line](reference/connection-cli.md#port-mappings).

## Activity

The **Activity** tab lists the connection's recent events, copying's and
deleting's activity, and Browse's failures and recoveries in one list, newest
first, each tagged **Connection**, **Copy**, **Browse** or **Free up space**.
A connection or Browse failure ends with its error's text.
**Details and logs** holds your connection and copy
settings as JSON, error codes, and the paths of the private log and the
settings files, `config.json` and `copy.json`.

**Copy diagnostic summary** copies one JSON object with the program name,
version, error code, connection and copy settings, the events, the current
failures, and the log's path. It names your telescope: the connection
settings include the route, the account telescope's serial and model, the
address and serial saved on this network, and the address the app listens
on, and the events name each
telescope a scan found, with its name, model, serial and address. It also
includes your telescopes' full serial numbers in connection and
account-catalog events, your copy folder and history folder, your patterns,
the private log's path, and each event's and current failure's error text,
which can name folders, files and addresses. It leaves out your password, the account email
and tokens; an account email inside an event's or failure's text shows as
`[account]`. Remove what you don't want to share before you post it.

<a id="what-logs-show"></a>
seestar-wormhole hides only access secrets: passwords and their hashes,
tokens, keys, license material, cloud session and connection IDs, the device
UID inside a cloud allocation, and relay credentials. The account email appears in logs but never in this
summary. Everything else shows in full in logs, Activity, errors and the
summary: each error's own text, folders, addresses, serials, telescope
names, the listen address and the site a client tried to set. An error's
text is cut at 512 bytes, and an access secret inside it prints as a marker
such as `[account token]`.

Logs, Activity and errors name the telescope too: its name, model, serial
number, LAN address and host name, as a scan, Test or connect saw them. A
failed connection or name lookup names the address or host and the DNS
server it asked. A log or summary you share shows the telescope's serial,
name and LAN address.
Lifecycle events include the selected telescope model and full serial with the
same representation and model display cap as status. Each Connect that reads the account
catalog also records its telescope list, even for a single telescope:
`Account telescopes: {telescope}, …`. Unproven lists use
`Account telescopes (list may be incomplete): {telescope}, …`; empty lists
read `Account telescopes: none`. Long lists end with `… and N more`.
The private log includes an INFO `device_catalog` record with the pairs, count,
and completeness; see the [log reference](reference/connection-cli.md#logs).

Unchanged status polls preserve the text and nodes in Details and the service
tables so selected text stays selected. Changed content updates on the next poll.

The private logs use UTC timestamps, classified failure phases and reasons,
and each failure's own error text, with no raw protocol traces.

If seestar-wormhole fails to start, your system shows the error. On Windows,
the error says when you need the WebView2 Runtime.

## Running without the window

Once the UI has saved your settings, `seestar-wormhole-cli proxy --config` can
use them without a window. See [Use saved settings headless](reference/connection-cli.md#use-saved-settings-headless)
for password sources, overrides, and service setup.

## Details for admins

Where the app keeps its settings, the formats of `config.json` and
`copy.json`, file permissions, the control page and the window engine's data
are in [App settings and internals](reference/app-settings.md):

- <a id="where-settings-live"></a>[Where settings live](reference/app-settings.md#where-settings-live)
- <a id="configjson-version-1"></a>[config.json version 1](reference/app-settings.md#configjson-version-1)
- <a id="copyjson-version-1"></a>[copy.json version 1](reference/app-settings.md#copyjson-version-1)
- <a id="file-permissions"></a>[File permissions](reference/app-settings.md#file-permissions)
- <a id="the-control-page"></a>[The control page](reference/app-settings.md#the-control-page)
- <a id="window-limits"></a>[Window limits](reference/app-settings.md#window-limits)
- <a id="engine-data"></a>[Engine data](reference/app-settings.md#engine-data)
