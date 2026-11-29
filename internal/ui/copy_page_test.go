package ui

import (
	"encoding/json/v2"
	"path/filepath"
	"testing"
)

// copyPageStatuses is the server's own status and copy status before and
// after a LAN save and a copy settings save, and the settings save's reply.
func copyPageStatuses(t *testing.T) string {
	t.Helper()
	s, _ := copyServer(t)
	locked := serve(s, request(s, "GET", "/api/status", "")).Body.String()
	before := serve(s, request(s, "GET", "/copy/api/status", "")).Body.String()
	if w := serve(s, request(s, "POST", "/api/route", `{"settings":{"route":"lan","lan_address":"192.0.2.20"}}`)); w.Code != 200 {
		t.Fatalf("save lan = %d %s", w.Code, w.Body)
	}
	unlocked := serve(s, request(s, "GET", "/api/status", "")).Body.String()
	folder, _ := json.Marshal(filepath.Join(t.TempDir(), "Seestar"))
	body := `{"folder":` + string(folder) + `,"interval":"5","files_at_once":"4","excludes":["Video"],"includes":[],"skip_built_in":true,"start_copying":false}`
	w := serve(s, request(s, "POST", "/copy/api/settings", body))
	if w.Code != 200 {
		t.Fatalf("copy settings = %d %s", w.Code, w.Body)
	}
	after := serve(s, request(s, "GET", "/copy/api/status", "")).Body.String()
	return `{locked:` + locked + `,unlocked:` + unlocked + `,before:` + before + `,saved:` + w.Body.String() + `,after:` + after + `}`
}

// The copy tabs stay disabled until a route is saved, and the reach notice
// links to what it names.
func TestCopyUnlockPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkCopyUnlock("+copyPageStatuses(t)+")")
}

// The first visit has the settings form open without Cancel; after
// it, a summary line and Change….
func TestCopySetupPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkCopySetup("+copyPageStatuses(t)+")")
}

// What to copy shows the option Only copy's patterns make, shows Only copy
// for Custom only, and each pick fills or empties it for Save.
func TestCopyWhatPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkCopyWhat("+copyPageStatuses(t)+")")
}

// Activity merges the connection's events and copy's activity, newest
// first, each tagged; the diagnostic holds both settings and the log path.
func TestActivityMergePage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkActivityMerge("+copyPageStatuses(t)+")")
}

// Free up space's preview counts the checked folders and deletes only them.
func TestFreePreviewPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkFreePreview("+copyPageStatuses(t)+")")
}

// Choose… is the window's: it fills the folder, and a failure says to type
// it.
func TestCopyChoosePage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkCopyChoose("+copyPageStatuses(t)+")")
}

// Browse opens with the route, before Copy's folder is saved.
func TestBrowseSetupPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkBrowseSetup("+copyPageStatuses(t)+")")
}

// The connected page's copying step leads with the Copy tab.
func TestCopyStepsPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkCopySteps("+copyPageStatuses(t)+")")
}

// Free up space waits for Copy's folder.
func TestFreeSetupPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkFreeSetup("+copyPageStatuses(t)+")")
}

// Free up space names the folder its check uses.
func TestFreeFolderPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkFreeFolder("+copyPageStatuses(t)+")")
}

// Copy once disables the interval and saves without it.
func TestCopyOnceIntervalPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkCopyOnceInterval("+copyPageStatuses(t)+")")
}

// Copy's and Free up space's action errors are announced once.
func TestActionAlertsPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkActionAlerts("+copyPageStatuses(t)+")")
}

// A failed poll is said on every tab, and the copy tabs' views go stale
// and their actions off until a poll succeeds.
func TestLostLinePage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkLostLine("+copyPageStatuses(t)+")")
}

// The header's line names the telescope and its state, then its folder,
// which opens Copy's settings.
func TestTelescopeLinePage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkTelescopeLine("+copyPageStatuses(t)+")")
}

// On this network, the Connection tab names the address Copy last reached
// the saved telescope at when it isn't the saved one.
func TestLANReachedPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkLANReached("+copyPageStatuses(t)+")")
}

// Back at a telescope after another route, the header shows no Copy
// status read before, kept or late, until one is read again.
func TestTelescopeReturnPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkTelescopeReturn("+copyPageStatuses(t)+")")
}

// Copy settings… and Change… open one form and take focus back when it
// closes; while copying, the folder says to stop copying first.
func TestCopySettingsButtonPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkCopySettingsButton("+copyPageStatuses(t)+")")
}

// Unsaved Copy settings or an unsaved address turn off the actions that
// would use the saved ones, with a note, and mark their tab, until they
// match again or Cancel puts them back.
func TestUnsavedPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkUnsaved("+copyPageStatuses(t)+")")
}

// Unsaved edits hold the actions where they would ask the server, whether
// the form shows, is locked or is a first setup, and so does a Save under
// way; a held action with focus passes it to its note.
func TestUnsavedHoldsPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkUnsavedHolds("+copyPageStatuses(t)+")")
}

// A Copy status read begun before a Save or adoption, answered after
// it, doesn't put back the settings from before it.
func TestCopyStatusOrderPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkCopyStatusOrder("+copyPageStatuses(t)+")")
}

// A Save or adoption under way is unsaved for quitting and closing the
// tab, an edit back to the old settings included.
func TestSaveUnderWayUnsavedPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkSaveUnderWayUnsaved("+copyPageStatuses(t)+")")
}

// A refused Save drops no status read, and a read after a Save of
// another telescope shows its settings.
func TestCopyStatusAfterSavePage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkCopyStatusAfterSave("+copyPageStatuses(t)+")")
}

// A Save or adoption whose answer is lost keeps the form unsaved until a
// status read begun since says what is saved; a refusal doesn't.
func TestLostSaveAnswerPage(t *testing.T) {
	runPageRegression(t, "copy-page-test.js", "checkLostSaveAnswer("+copyPageStatuses(t)+")")
}
