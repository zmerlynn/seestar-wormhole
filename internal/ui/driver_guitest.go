//go:build gui && guitest

package ui

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"github.com/zmerlynn/seestar-wormhole/internal/localhttp"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/zmerlynn/seestar-wormhole/internal/diagnostic"
	"github.com/zmerlynn/seestar-wormhole/internal/guitest"
	"github.com/zmerlynn/seestar-wormhole/internal/session"
)

type guiTestDriver struct {
	ctx, windowCtx           context.Context
	app                      *application.App
	w                        *application.WebviewWindow
	runner                   *guiTestRunner
	url, dir, scenario, root string
	out                      io.Writer
	seq                      int
	// Headless tests replace only the native script and event boundaries.
	execJS func(string)
	on     func(string, func(*application.CustomEvent)) func()
}

// Each probe has a distinct acknowledgment, so late JS cannot satisfy the next
// assertion. The native postMessage bridge needs no HTTP runtime; a probe
// reaches a frame through eval, which only the fixture's pages allow.
// Probes and scripts run in the first tab's page; shellProbe's in the shell.
func (d *guiTestDriver) probe(expression string) error {
	return d.runProbe(guiTestProbeScript(expression, d.seq+1, true), false)
}

func (d *guiTestDriver) shellProbe(expression string) error {
	return d.runProbe(guiTestProbeScript(expression, d.seq+1, true), true)
}

// inTab runs js in the first tab's page, the shell's first frame, once it
// has loaded, or in the window's page when it is not the shell, as when it
// shows a page other than the app's. A shell whose first page hasn't loaded
// yet runs nothing and says where it is, so the caller retries. The
// window's ExecJS runs in the shell.
func inTab(js string) string {
	return `(() => {const js=` + strconv.Quote(js) + `,frames=document.getElementById('frames'),f=frames?.querySelector('iframe');
 if(!frames) {(0,eval)(js);return}
 const page=f?.contentWindow,ready=f?.contentDocument?.readyState,path=page?.location.pathname;
 if(ready==='complete' && path?.startsWith('/p/')) {page.eval(js);return}
 const wait='tab not ready: '+JSON.stringify({shell:location.pathname,frames:frames.children.length,frame:f?.id ?? null,path:path ?? null,ready:ready ?? null});
 if(window.__guitestTabWait===wait) return;
 window.__guitestTabWait=wait;
 const m='guitest:diagnostic:'+wait;
 if(window.chrome?.webview) window.chrome.webview.postMessage(m);
 else if(window.webkit?.messageHandlers?.external) window.webkit.messageHandlers.external.postMessage(m);
 else if(window.wails?.invoke) window.wails.invoke(m);
 })()`
}

// tabJS runs script in the first tab's page.
func (d *guiTestDriver) tabJS(script string) { d.w.ExecJS(inTab(script)) }

func (d *guiTestDriver) runProbe(js string, shell bool) error {
	execJS := d.execJS
	if execJS == nil {
		execJS = d.w.ExecJS
	}
	return d.probeWith(js, shell, nil, execJS)
}

// probeWith runs js through execJS until its receipt arrives or ended closes.
func (d *guiTestDriver) probeWith(js string, shell bool, ended <-chan struct{}, execJS func(string)) error {
	on := d.on
	// Headless tests run the script itself, with no shell around it.
	if d.execJS == nil && !shell {
		js = inTab(js)
	}
	if on == nil {
		on = d.app.Event.On
	}
	d.seq++
	name := "guitest:probe:" + strconv.Itoa(d.seq)
	ack := make(chan struct{}, 1)
	off := on(name, func(*application.CustomEvent) {
		select {
		case ack <- struct{}{}:
		default:
		}
	})
	defer off()
	var started, evaluated, matched atomic.Bool
	offStarted := on(name+":started", func(*application.CustomEvent) { started.Store(true) })
	offEvaluated := on(name+":evaluated", func(*application.CustomEvent) { evaluated.Store(true) })
	offMatched := on(name+":matched", func(*application.CustomEvent) { matched.Store(true) })
	defer offStarted()
	defer offEvaluated()
	defer offMatched()

	err := guitest.Wait(d.ctx, "DOM probe "+strconv.Itoa(d.seq), func() bool {
		select {
		case <-ack:
			return true
		case <-ended:
			return true
		default:
			execJS(js)
			return false
		}
	})
	if err != nil {
		// Native evidence survives a broken bridge, a parse error, or a hung JS call.
		// So does the window's native focus: key, and its web view the
		// first responder (macOS only). A main thread busy terminating
		// leaves them null rather than hold the driver.
		native := `"windowFocused":null,"webViewFocused":null`
		if d.w != nil {
			answer := make(chan string, 1)
			go func() {
				answer <- fmt.Sprintf(`"windowFocused":%t,"webViewFocused":%t`, d.w.IsFocused(), webViewFocused(d.w))
			}()
			select {
			case native = <-answer:
			case <-time.After(time.Second):
			}
		}
		fmt.Fprintf(d.out, "DOM diagnostics: {\"probe\":%d,\"started\":%t,\"evaluated\":%t,\"matched\":%t,\"timeout\":true,%s}\n", d.seq, started.Load(), evaluated.Load(), matched.Load(), native)
	}
	return err
}

// State assertions wait for paint; dispatch receipts must survive a click that
// starts native shutdown before the next animation frame.
func guiTestProbeScript(expression string, sequence int, waitForPaint bool) string {
	name := "guitest:probe:" + strconv.Itoa(sequence)
	acknowledge := `send(` + strconv.Quote("wails:event:emit:"+name) + `);`
	if waitForPaint {
		acknowledge = `if(document.hidden) diagnose(JSON.stringify({paintBlocked:'document-hidden',visibility:document.visibilityState,documentFocused:document.hasFocus()}));
 requestAnimationFrame(() => requestAnimationFrame(() => {` + acknowledge + `}));`
	}
	// A frame's page sends through the window's own page, whose messages
	// alone the native side takes.
	return `(() => {
 const host=window.top ?? window;
 const send=m=>{if(host.chrome?.webview) host.chrome.webview.postMessage(m);
 else if(host.webkit?.messageHandlers?.external) host.webkit.messageHandlers.external.postMessage(m);
 else if(host.wails?.invoke) host.wails.invoke(m)};
 const el=id=>document.getElementById(id);
 const check=(ok,detail)=>ok ? true : detail;
 const probe=` + strconv.Itoa(sequence) + `;
 const diagnose=detail=>{detail='probe '+probe+': '+detail+' at '+JSON.stringify({path:typeof location==='object' ? location.pathname : null,inFrame:host!==window,ready:document.readyState ?? null});
 if(window.__guitestDiagnostic!==detail){window.__guitestDiagnostic=detail;send('guitest:diagnostic:'+detail)}};
 send(` + strconv.Quote("wails:event:emit:"+name+":started") + `);
 try {const result=(` + expression + `);
 if(result===true) {send(` + strconv.Quote("wails:event:emit:"+name+":matched") + `);
 ` + acknowledge + `}
 else diagnose(typeof result==='string' ? result : JSON.stringify(result));
 } catch(e) {diagnose(JSON.stringify({probeError:String(e)}))}
 finally {send(` + strconv.Quote("wails:event:emit:"+name+":evaluated") + `)}
 })()`
}

func (d *guiTestDriver) click(id string) error {
	return d.runProbe(guiTestClickProbeScript(id, d.seq+1), false)
}

func (d *guiTestDriver) shellClick(id string) error {
	return d.runProbe(guiTestClickProbeScript(id, d.seq+1), true)
}

// quitClick clicks a control that quits the app, in the shell or the first
// tab's page. Quitting can take the native main thread before the click's
// receipt arrives, and a retry's ExecJS would then wait on that thread, which
// waits for the driver in OnShutdown. So the end of the window's lifetime,
// which precedes that, is a receipt too, and ExecJS runs off the driver.
// The harness still checks that the process exits. A Quit that asks first or
// waits for a slow release leaves time for the receipt: click is for those.
func (d *guiTestDriver) quitClick(id string, shell bool) error {
	if d.windowCtx.Err() != nil {
		return fmt.Errorf("window lifetime ended before %s was clicked", id)
	}
	execJS := d.execJS
	if execJS == nil {
		execJS = d.w.ExecJS
	}
	idle := make(chan struct{}, 1)
	idle <- struct{}{}
	return d.probeWith(guiTestClickProbeScript(id, d.seq+1), shell, d.windowCtx.Done(), func(js string) {
		select {
		case <-idle:
			go func() { execJS(js); idle <- struct{}{} }()
		default: // The last one still waits for the main thread.
		}
	})
}

func guiTestClickProbeScript(id string, sequence int) string {
	return guiTestProbeScript(guiTestClickExpression(id, sequence), sequence, false)
}

func guiTestClickExpression(id string, sequence int) string {
	// A status poll can disable the control during the probe's paint wait.
	// Check and click in one JS turn, and acknowledge dispatch rather than
	// readiness. Repeated or late evaluations must never dispatch it twice.
	return `(() => {
 const click=` + strconv.Itoa(sequence) + `,id=` + strconv.Quote(id) + `;
 if((window.__guitestClick ?? 0)>=click) return true;
 const e=el(id);
 const ready=()=>e?.disabled===false && !e.matches(':disabled');
 const detail=()=>({id,exists:!!e,disabled:e?.disabled ?? null});
 if(!ready()) return check(false,detail());
 e.scrollIntoView({block:'center'}); e.focus();
 if(!ready()) return check(false,detail());
 window.__guitestClick=click;
 e.click();
 return true;
 })()`
}

func (d *guiTestDriver) start() error {
	if err := d.click("start"); err != nil {
		return err
	}
	select {
	case <-d.runner.entered:
		return nil
	case <-d.ctx.Done():
		return errors.New("fake runner never entered Connecting")
	}
}

func (d *guiTestDriver) state(want string, active bool, shot string) error {
	serverWant := want
	// The chosen pair is a page draft until Connect submits it.
	if want == "Ready to connect" || want == "Enter a serial number." {
		serverWant = "Choose a telescope"
	}
	if err := d.serverState(serverWant, active); err != nil {
		return err
	}

	// Finish the action's DOM/focus transition before choosing a viewport.
	if err := d.probe(`(() => {const want=` + strconv.Quote(want) + `,active=` + strconv.FormatBool(active) + `,status=el('status').textContent,hidden=el('settings').hidden;return check(status===want && hidden===active && (pending==='' || (state.stopping && ['stop','quit'].includes(pending))),{want,status,active,hidden,pending,stopping:state?.stopping ?? null})})()`); err != nil {
		return err
	}
	if shot == "telescope-picker" || shot == "telescope-picker-again" {
		// Observe the app's reveal before any screenshot positioning can mask it.
		if err := d.probe(guiTestPickerTransitionViewportProbe); err != nil {
			return err
		}
	}
	if shot == "setup" {
		// Check launch visibility before any driver scrolling can conceal a defect.
		if err := d.probe(`(() => {const start=el('start').getBoundingClientRect(),focused=document.activeElement?.id;return check(start.top>=0 && start.bottom<innerHeight && document.activeElement===el('start'),{start,innerHeight,focused,documentFocused:document.hasFocus(),focusTrace:window.__guitestFocus ?? null,shellTrace:window.top.__guitestFocus ?? null})})()`); err != nil {
			return err
		}
	}
	switch shot {
	case "details-expanded":
		d.tabJS(`document.getElementById('copy').scrollIntoView({block:'center'})`)
		if err := d.probe(`(() => {const events=document.getElementById('events').getBoundingClientRect(),copy=document.getElementById('copy').getBoundingClientRect();return check(events.top<innerHeight && events.bottom>0 && copy.top>=0 && copy.bottom<=innerHeight,{events,copy,innerHeight})})()`); err != nil {
			return err
		}
	case "ready-ports":
		d.tabJS(`document.getElementById('running-ports-box').scrollIntoView({block:'start'})`)
		if err := d.probe(`(() => {const b=el('running-ports-box'),r=b.getBoundingClientRect();return check(b.open && r.top>=-1 && r.top<innerHeight,{open:b.open,rect:r,innerHeight})})()`); err != nil {
			return err
		}
	case "telescope-picker", "telescope-chosen", "telescope-picker-again", "telescope-manual":
		// Scroll on every poll: the page can still shift after the state change.
		if err := d.probe(guiTestPickerViewportProbe); err != nil {
			return err
		}
	case "advanced-top", "advanced-network":
		// Capture the opened Advanced section in two views so its grouping is reviewable.
		target := map[string]string{"advanced-top": "#advanced", "advanced-network": `label[for="listen"]`}[shot]
		d.tabJS(`document.querySelector(` + strconv.Quote(target) + `).scrollIntoView({block:'start'})`)
		if err := d.probe(`(() => {const r=document.querySelector(` + strconv.Quote(target) + `).getBoundingClientRect();return check(r.top>=-1 && r.top<innerHeight,{rect:r,innerHeight})})()`); err != nil {
			return err
		}
	case "classified-error", "credential-rejected", "discovery-incompatible":
		d.tabJS(`document.querySelector('p.error[role="alert"]:not([hidden])')?.scrollIntoView({block:'center'})`)
		if err := d.probe(`(() => {
   const error=document.querySelector('p.error[role="alert"]:not([hidden])'),invalid=document.querySelector('[aria-invalid="true"]');
   const control=invalid?.id==='ports' ? invalid.querySelector('input') : invalid;
   const rect=error?.getBoundingClientRect(),controlRect=control?.getBoundingClientRect(),guide=el('port-permissions');
   const visible=r=>!!r && r.top>=0 && r.bottom<=innerHeight;
   return check(!!error?.textContent && visible(rect) && visible(controlRect) && (guide.hidden || visible(guide.getBoundingClientRect())),{error:error?.id ?? null,rect:rect ?? null,control:control?.id ?? null,controlRect:controlRect ?? null,innerHeight});
  })()`); err != nil {
			return err
		}
	default:
		d.tabJS(`window.scrollTo(0,0)`)
		if err := d.probe(`(() => {const start=el('start').getBoundingClientRect(),status=el('status').getBoundingClientRect();return check(start.bottom<innerHeight && status.top>=0,{start,status,innerHeight})})()`); err != nil {
			return err
		}
	}
	if shot == "setup" {
		if err := d.probe(`(() => {
 const select=getComputedStyle(document.getElementById('goal'));
 const input=getComputedStyle(document.getElementById('email'));
 const legendElement=document.querySelector('#account legend'),legend=legendElement.getBoundingClientRect(),legendStyle=getComputedStyle(legendElement);
 const legendTextLeft=legend.left+parseFloat(legendStyle.paddingLeft)+parseFloat(legendStyle.borderLeftWidth);
 const email=document.getElementById('email').getBoundingClientRect();
 const disabled=document.getElementById('save-password');
 const opacity=Number(getComputedStyle(disabled).opacity);
 const checks={appearance:select.appearance==='none',background:select.backgroundColor===input.backgroundColor,color:select.color===input.color,legendAligned:Math.abs(legendTextLeft-email.left)<1 && parseFloat(legendStyle.paddingLeft)===0,disabledDimmed:!disabled.disabled || opacity<.7};
 return check(Object.values(checks).every(Boolean),{checks,appearance:select.appearance ?? null,webkitAppearance:select.getPropertyValue('-webkit-appearance'),selectBackground:select.backgroundColor,inputBackground:input.backgroundColor,selectColor:select.color,inputColor:input.color,legendLeft:legend.left,legendTextLeft,legendPadding:legendStyle.paddingLeft,emailLeft:email.left,disabled:disabled.disabled,opacity});
 })()`); err != nil {
			return err
		}
	}
	// Calculate WCAG luminance using the rendered CSS colors, without changing
	// the page's styles or emulating a media query.
	if err := d.probe(`(() => {
   const expectDark=` + strconv.FormatBool(strings.HasPrefix(d.scenario, "dark")) + `;
   const dark=matchMedia('(prefers-color-scheme: dark)').matches;
   const root=getComputedStyle(document.documentElement).backgroundColor;
   const canvas=document.createElement('canvas');canvas.width=canvas.height=1;
   const resolver=document.createElement('span');
   // Keep a rendered style context; hidden/display:none has no renderer.
   canvas.style.cssText=resolver.style.cssText='position:fixed;left:-2px;top:-2px;width:1px;height:1px;pointer-events:none';
   document.documentElement.append(canvas,resolver);
   try {
   const paint=canvas.getContext('2d',{willReadFrequently:true});
   // Resolve system colors as the element's used color, independent of canvas
   // platform-color parsing and color-mix support in the engine.
   const absolute=c=>{resolver.style.color='';resolver.style.color=c;
    if(!resolver.style.color) throw new Error('CSS color resolution failed: '+c);
    return getComputedStyle(resolver).color};
   const sample=(...colors)=>{paint.clearRect(0,0,1,1);for(const c of colors){paint.fillStyle=absolute(c);paint.fillRect(0,0,1,1)}
    return Array.from(paint.getImageData(0,0,1,1).data).slice(0,3)};
   const l=rgb=>{const v=rgb.map(n=>{n/=255;return n<=.04045?n/12.92:((n+.055)/1.055)**2.4});return .2126*v[0]+.7152*v[1]+.0722*v[2]};
   const rootRGB=sample(root),rootLuminance=l(rootRGB),failures=[];
   for(const id of ['device-choice','status','email','password','password-note','goal','forget','start','quit','events','custom-help','discovery-help','releases-link']){
    const e=document.getElementById(id),s=getComputedStyle(e);if(e.matches(':disabled') || e.getClientRects().length===0) continue;
    const fg=sample(root,s.backgroundColor,s.color),bg=sample(root,s.backgroundColor);
    const x=l(fg),y=l(bg),ratio=(Math.max(x,y)+.05)/(Math.min(x,y)+.05);
    if(ratio<4.5) failures.push({id,disabled:e.matches(':disabled'),color:s.color,background:s.backgroundColor,fg,bg,ratio});
   }
   return check(dark===expectDark && (dark ? rootLuminance<.2 : rootLuminance>.5) && failures.length===0,{expectDark,dark,root,rootRGB,rootLuminance,failures,colorMix:CSS.supports("color","color-mix(in srgb, red, blue)")});
   } finally { canvas.remove();resolver.remove(); }
  })()`); err != nil {
		return err
	}
	path := filepath.Join(d.dir, shot+".png")
	if err := d.capture(d.ctx, path); err != nil {
		return err
	}
	if strings.HasPrefix(d.scenario, "dark") {
		return guitest.CheckDarkPixels(path)
	}
	return nil
}

func (d *guiTestDriver) step(e session.Event) error {
	select {
	case d.runner.steps <- e:
		return nil
	case <-d.ctx.Done():
		return d.ctx.Err()
	}
}
func (d *guiTestDriver) mark(name string) error {
	return os.WriteFile(filepath.Join(d.dir, name), []byte("ready\n"), 0600)
}
func (d *guiTestDriver) release() error {
	select {
	case <-d.runner.releasing:
	case <-d.ctx.Done():
		return errors.New("release never started")
	}
	time.Sleep(400 * time.Millisecond)
	if d.windowCtx.Err() != nil {
		return errors.New("window lifetime ended before release joined")
	}
	// Accepted AppKit termination joins OnShutdown on the native main thread.
	// Native queries/ExecJS must not wait on that thread during the join.
	if d.scenario != "apple" {
		if !d.w.IsVisible() {
			return errors.New("window closed before release joined")
		}
		if err := d.state("Stopping — releasing the Seestar session…", true, "releasing"); err != nil {
			return err
		}
	}
	if err := d.mark("release-wait-observed"); err != nil {
		return err
	}
	select {
	case <-d.runner.released:
		return nil
	case <-d.ctx.Done():
		return errors.New("release did not join")
	}
}

func (d *guiTestDriver) drive() error {
	if copyScenario(d.scenario) {
		return d.driveCopy()
	}
	if err := d.state("Not connected", false, "setup"); err != nil {
		return err
	}
	if d.scenario == "fresh" || d.scenario == "dark" {
		d.js(`applyGoal('custom');document.getElementById('advanced').open=true;`)
		if err := d.state("Not connected", false, "custom-help"); err != nil {
			return err
		}
		for _, shot := range []string{"advanced-top", "advanced-network"} {
			if err := d.state("Not connected", false, shot); err != nil {
				return err
			}
		}
		// Details and logs are on the Activity tab.
		d.js(`selectTab('activity');document.getElementById('details').open=true;`)
		if err := d.probe(`check(!el('panel-activity').hidden && el('panel-connection').hidden && el('tab-activity').getAttribute('aria-selected')==='true',{activityHidden:el('panel-activity').hidden,connectionHidden:el('panel-connection').hidden})`); err != nil {
			return err
		}
		if err := d.state("Not connected", false, "activity"); err != nil {
			return err
		}
		d.js(`selectTab('connection');applyGoal('phone');document.getElementById('advanced').open=false;document.getElementById('start').focus();`)
	}
	if d.scenario == "fresh" {
		if err := d.pageStateRegressions(); err != nil {
			return err
		}
	}
	if d.scenario == "relaunch" || d.scenario == "dark-relaunch" || d.scenario == "saved-relaunch" {
		if d.scenario == "saved-relaunch" {
			if err := d.probe(`check(el('password').disabled && el('password').value==='Saved in keychain',{disabled:el('password').disabled,savedPlaceholder:el('password').value==='Saved in keychain'})`); err != nil {
				return err
			}
		}
		return d.quitClick("quit", false)
	}
	if err := d.probe(`check(el('email').value==='' && el('goal').value==='phone' && !el('trust').hidden,{emailLength:el('email').value.length,goal:el('goal').value,trustHidden:el('trust').hidden})`); err != nil {
		return err
	}
	d.tabJS(`for(const [id,value] of [['email','gui@example.invalid'],['password','synthetic-password']]) {const e=document.getElementById(id);e.focus();e.value=value;e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}));}`)
	if err := d.uxSetup(); err != nil {
		return err
	}
	if d.scenario == "telescope-picker" || d.scenario == "dark-telescope-picker" {
		return d.telescopePicker()
	}
	if err := d.start(); err != nil {
		return err
	}
	switch d.scenario {
	case "bind-error", "http-permission", "http-conflict", "discovery-error":
		if err := d.state("Could not connect", false, "classified-error"); err != nil {
			return err
		}
		if err := d.probe(`check(!!document.querySelector('p.error[role="alert"]:not([hidden])') && el('advanced').open,{advancedOpen:el('advanced').open})`); err != nil {
			return err
		}
		return d.quitClick("quit", false)
	}
	if err := d.state("Connecting to your Seestar…", true, "connecting"); err != nil {
		return err
	}
	connecting := strings.Contains(d.scenario, "connecting")
	if !connecting {
		if err := d.step(session.Event{Kind: session.Progress}); err != nil {
			return err
		}
		if err := d.state("Connected to your Seestar", true, "ready"); err != nil {
			return err
		}
		if err := d.uxRunning(); err != nil {
			return err
		}
		if d.scenario == "fresh" || d.scenario == "dark" {
			d.tabJS(`document.getElementById('running-ports-box').open=true`)
			if err := d.state("Connected to your Seestar", true, "ready-ports"); err != nil {
				return err
			}
			d.tabJS(`document.getElementById('running-ports-box').open=false`)
		}
	}
	switch d.scenario {
	case "fresh", "dark":
		if err := d.click("start"); err != nil {
			return err
		}
		if err := d.release(); err != nil {
			return err
		}
		if err := d.state("Stopped. Seestar may still be releasing the session.", false, "stopped"); err != nil {
			return err
		}
		if err := d.start(); err != nil {
			return err
		}
		if err := d.state("Connecting to your Seestar…", true, "restart-connecting"); err != nil {
			return err
		}
		if err := d.step(session.Event{Kind: session.Progress}); err != nil {
			return err
		}
		if err := d.state("Connected to your Seestar", true, "restart-ready"); err != nil {
			return err
		}
	case "errors":
		for i, e := range []session.Event{{Kind: session.Failed, Err: session.ErrBusy}, {Kind: session.Failed, Err: session.ErrTransport}, {Kind: session.Progress}} {
			if err := d.step(e); err != nil {
				return err
			}
			if err := d.state([]string{"Seestar is occupied. Retrying automatically.", "Connection interrupted. Retrying automatically.", "Connected to your Seestar"}[i], true, []string{"busy", "transport-retry", "recovered"}[i]); err != nil {
				return err
			}
		}
		if err := d.step(session.Event{Kind: session.Failed, Err: diagnostic.NewTerminal(session.Cloud, "unauthorized", session.ErrUncertain)}); err != nil {
			return err
		}
		// Credential rejection cancels and joins through runObserved, then exposes
		// the terminal message. It is not a permanent fake controller override.
		select {
		case <-d.runner.releasing:
		case <-d.ctx.Done():
			return d.ctx.Err()
		}
		select {
		case <-d.runner.released:
		case <-d.ctx.Done():
			return d.ctx.Err()
		}
		if err := d.state("Could not connect", false, "credential-rejected"); err != nil {
			return err
		}
		return d.quitClick("quit", false)
	case "activate":
		d.w.Hide()
		if err := d.mark("trigger"); err != nil {
			return err
		}
		if err := guitest.Wait(d.ctx, "owner shown and focused", func() bool { return d.w.IsVisible() && d.w.IsFocused() }); err != nil {
			return err
		}
		if err := d.state("Connected to your Seestar", true, "activated"); err != nil {
			return err
		}
	case "strand":
		// The window shows the shell, its first tab's page in a frame.
		origin := strings.Join(strings.SplitN(d.url, "/", 4)[:3], "/")
		// about:blank has a different URL origin and requires no network or server.
		// Use page navigation, not the native SetURL whose recovery we are testing.
		d.w.ExecJS(`location.href='about:blank'`)
		if err := d.probe(`(() => {const origin=` + strconv.Quote(origin) + `;return check(location.href==='about:blank' && location.origin!==origin && !el('status'),{href:location.href.split('#')[0],origin:location.origin,appOrigin:origin,statusExists:!!el('status')})})()`); err != nil {
			return err
		}
		if err := d.serverState("Connected to your Seestar", true); err != nil {
			return err
		}
		if err := d.runnerUninterrupted(); err != nil {
			return err
		}
		if err := d.mark("off-origin"); err != nil {
			return err
		}
		if err := d.mark("trigger"); err != nil {
			return err
		}
		if err := d.probe(`(() => {const origin=` + strconv.Quote(origin) + `;return check(location.origin===origin && el('status')?.textContent==='Connected to your Seestar',{origin:location.origin,appOrigin:origin,status:el('status')?.textContent ?? null})})()`); err != nil {
			return err
		}
		// Ready in the reloaded DOM requires app.js's authenticated status fetch;
		// also independently check that the same authenticated server stayed active.
		if err := d.state("Connected to your Seestar", true, "restored"); err != nil {
			return err
		}
		if err := d.runnerUninterrupted(); err != nil {
			return err
		}
		if err := d.mark("restored"); err != nil {
			return err
		}

	case "close-ready", "close-connecting":
		if runtime.GOOS != "windows" {
			d.w.Close()
			return d.release()
		}
		fallthrough
	case "term", "interrupt", "apple":
		if err := d.mark("trigger"); err != nil {
			return err
		}
		return d.release()
	case "release-uncertain":
		if err := d.click("start"); err != nil {
			return err
		}
		if err := d.release(); err != nil {
			return err
		}
		if err := d.state(errorCopy("release"), false, "release-uncertain"); err != nil {
			return err
		}
		return d.quitClick("quit", false)
	case "computer", "incompatible", "saved-password", "save-denied", "save-timeout", "remove-denied", "remove-timeout", "settings-failure", "browser-copy", "details", "lost-controls":
	case "quit-ready", "quit-connecting":
	default:
		return fmt.Errorf("unknown GUI scenario %q", d.scenario)
	}
	if err := d.click("quit"); err != nil {
		return err
	}
	return d.release()
}

// Captures must survive a timed-out driver or an unresponsive JS bridge.
// Successful state probes already wait for animation frames; Capture checks paint.
func (d *guiTestDriver) capture(ctx context.Context, path string) error {
	return guitest.Capture(ctx, path, uintptr(d.w.NativeWindow()))
}

// The driver can authenticate independently while the window is on a foreign page.
func (d *guiTestDriver) serverState(want string, active bool) error {
	parts := strings.Split(d.url, "/#")
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: time.Second}
	defer client.CloseIdleConnections()
	if err := guitest.Wait(d.ctx, "server status "+want, func() bool {
		req, _ := http.NewRequestWithContext(d.ctx, "GET", parts[0]+"/p/1/api/status", nil)
		req.Header.Set("X-Seestar-Token", parts[1])
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		var s struct {
			Status  string `json:"status"`
			Active  bool   `json:"active"`
			LogPath string `json:"log_path"`
		}
		return resp.StatusCode == 200 && json.UnmarshalRead(io.LimitReader(resp.Body, localhttp.MaxJSON), &s) == nil && s.Status == want && s.Active == active && s.LogPath == filepath.Join(d.root, "gui.log")
	}); err != nil {
		return err
	}
	return nil
}

func (d *guiTestDriver) runnerUninterrupted() error {
	select {
	case <-d.runner.releasing:
		return errors.New("runner stopped while window was stranded")
	case <-d.runner.entered:
		return errors.New("runner restarted during window recovery")
	default:
		return nil
	}
}
