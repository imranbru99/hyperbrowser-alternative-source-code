// Package cdp speaks the DevTools protocol with one browser and decides what a program from outside may say to it.
package cdp

import (
	"strings"

	"github.com/imranbru99/hyperbrowser-alternative-source-code/internal/guard"
)

// allowed lists every command a program may send. What is not here is refused, also commands that future browsers add.
var allowed = func() map[string]bool {
	m := map[string]bool{}
	for d, cs := range map[string]string{
		"Accessibility":        "disable enable getPartialAXTree getFullAXTree getRootAXNode getAXNodeAndAncestors getChildAXNodes queryAXTree",
		"Animation":            "disable enable getCurrentTime getPlaybackRate releaseAnimations resolveAnimation seekAnimations setPaused setPlaybackRate setTiming",
		"Audits":               "disable enable checkFormsIssues getEncodedResponse",
		"Browser":              "setPermission grantPermissions resetPermissions setDownloadBehavior cancelDownload close getVersion getWindowBounds getWindowForTarget setWindowBounds",
		"CSS":                  "addRule collectClassNames createStyleSheet disable enable forcePseudoState getBackgroundColors getComputedStyleForNode getInlineStylesForNode getMatchedStylesForNode getMediaQueries getPlatformFontsForNode getStyleSheetText getLayersForNode setEffectivePropertyValueForNode setKeyframeKey setMediaText setRuleSelector setStyleSheetText setStyleTexts startRuleUsageTracking stopRuleUsageTracking takeCoverageDelta setLocalFontsEnabled",
		"CacheStorage":         "deleteCache deleteEntry requestCacheNames requestCachedResponse requestEntries",
		"Console":              "clearMessages disable enable",
		"DOM":                  "collectClassNamesFromSubtree copyTo describeNode scrollIntoViewIfNeeded disable discardSearchResults enable focus getAttributes getBoxModel getContentQuads getDocument getFlattenedDocument getNodesForSubtreeByStyle getNodeForLocation getOuterHTML getRelayoutBoundary getSearchResults hideHighlight highlightNode highlightRect markUndoableState moveTo performSearch pushNodeByPathToFrontend pushNodesByBackendIdsToFrontend querySelector querySelectorAll getTopLayerElements redo removeAttribute removeNode requestChildNodes requestNode resolveNode setAttributeValue setAttributesAsText setFileInputFiles setInspectedNode setNodeName setNodeValue setOuterHTML undo getFrameOwner getContainerForNode",
		"DOMDebugger":          "getEventListeners removeDOMBreakpoint removeEventListenerBreakpoint removeXHRBreakpoint setBreakOnCSPViolation setDOMBreakpoint setEventListenerBreakpoint setXHRBreakpoint",
		"DOMSnapshot":          "disable enable captureSnapshot",
		"DOMStorage":           "clear disable enable getDOMStorageItems removeDOMStorageItem setDOMStorageItem",
		"Debugger":             "continueToLocation disable enable evaluateOnCallFrame getPossibleBreakpoints getScriptSource getStackTrace pause removeBreakpoint restartFrame resume searchInContent setAsyncCallStackDepth setBlackboxPatterns setBlackboxedRanges setBreakpoint setInstrumentationBreakpoint setBreakpointByUrl setBreakpointOnFunctionCall setBreakpointsActive setPauseOnExceptions setReturnValue setScriptSource setSkipAllPauses setVariableValue stepInto stepOut stepOver",
		"DeviceOrientation":    "clearDeviceOrientationOverride setDeviceOrientationOverride",
		"Emulation":            "canEmulate clearDeviceMetricsOverride clearGeolocationOverride resetPageScaleFactor setFocusEmulationEnabled setAutoDarkModeOverride setCPUThrottlingRate setDefaultBackgroundColorOverride setDeviceMetricsOverride setScrollbarsHidden setDocumentCookieDisabled setEmitTouchEventsForMouse setEmulatedMedia setEmulatedVisionDeficiency setGeolocationOverride setIdleOverride clearIdleOverride setPageScaleFactor setScriptExecutionDisabled setTouchEmulationEnabled setVirtualTimePolicy setLocaleOverride setTimezoneOverride setVisibleSize setDisabledImageTypes setUserAgentOverride",
		"Fetch":                "disable enable failRequest fulfillRequest continueRequest continueWithAuth continueResponse getResponseBody takeResponseBodyAsStream",
		"HeadlessExperimental": "disable enable",
		"HeapProfiler":         "collectGarbage disable enable getHeapObjectId getObjectByHeapObjectId",
		"IO":                   "close read resolveBlob",
		"IndexedDB":            "clearObjectStore deleteDatabase deleteObjectStoreEntries disable enable requestData getMetadata requestDatabase requestDatabaseNames",
		"Input":                "dispatchDragEvent dispatchKeyEvent insertText imeSetComposition dispatchMouseEvent dispatchTouchEvent cancelDragging emulateTouchFromMouseEvent setIgnoreInputEvents setInterceptDrags synthesizePinchGesture synthesizeScrollGesture synthesizeTapGesture",
		"Inspector":            "disable enable",
		"LayerTree":            "disable enable",
		"Log":                  "clear disable enable startViolationsReport stopViolationsReport",
		"Media":                "disable enable",
		"Network":              "canClearBrowserCache canClearBrowserCookies canEmulateNetworkConditions clearBrowserCache clearBrowserCookies deleteCookies disable emulateNetworkConditions emulateNetworkConditionsByRule overrideNetworkState enable getAllCookies getCertificate getCookies getResponseBody getRequestPostData replayXHR searchInResponseBody setBlockedURLs setBypassServiceWorker setCacheDisabled setCookie setCookies setExtraHTTPHeaders setAttachDebugStack setUserAgentOverride streamResourceContent getSecurityIsolationStatus loadNetworkResource",
		"Overlay":              "disable enable hideHighlight highlightNode highlightQuad highlightRect setInspectMode setShowFPSCounter setShowPaintRects setShowViewportSizeOnResize",
		"Page":                 "addScriptToEvaluateOnLoad addScriptToEvaluateOnNewDocument bringToFront captureScreenshot captureSnapshot clearDeviceMetricsOverride clearGeolocationOverride createIsolatedWorld disable enable getAppManifest getFrameTree getLayoutMetrics getNavigationHistory resetNavigationHistory getResourceContent getResourceTree handleJavaScriptDialog navigate navigateToHistoryEntry printToPDF reload removeScriptToEvaluateOnLoad removeScriptToEvaluateOnNewDocument screencastFrameAck searchInResource setBypassCSP setDeviceMetricsOverride setDocumentContent setDownloadBehavior setFontFamilies setFontSizes setGeolocationOverride setLifecycleEventsEnabled setTouchEmulationEnabled startScreencast stopLoading close setWebLifecycleState stopScreencast setInterceptFileChooserDialog setPrerenderingAllowed",
		"Performance":          "disable enable setTimeDomain getMetrics",
		"PerformanceTimeline":  "enable",
		"Preload":              "enable disable",
		"Profiler":             "disable enable getBestEffortCoverage setSamplingInterval start startPreciseCoverage stop stopPreciseCoverage takePreciseCoverage",
		"Runtime":              "awaitPromise callFunctionOn compileScript disable discardConsoleEntries enable evaluate getIsolateId getHeapUsage getProperties globalLexicalScopeNames queryObjects releaseObject releaseObjectGroup runIfWaitingForDebugger runScript setAsyncCallStackDepth setCustomObjectFormatterEnabled setMaxCallStackSizeToCapture terminateExecution addBinding removeBinding getExceptionDetails",
		"Schema":               "getDomains",
		"Security":             "disable enable",
		"ServiceWorker":        "disable enable setForceUpdateOnPageLoad skipWaiting stopAllWorkers stopWorker unregister updateRegistration",
		"Storage":              "getStorageKeyForFrame getStorageKey clearDataForOrigin clearDataForStorageKey getCookies setCookies clearCookies getUsageAndQuota overrideQuotaForOrigin trackIndexedDBForStorageKey untrackIndexedDBForStorageKey",
		"Target":               "activateTarget attachToTarget attachToBrowserTarget closeTarget createBrowserContext getBrowserContexts createTarget detachFromTarget disposeBrowserContext getTargetInfo getTargets setAutoAttach autoAttachRelated setDiscoverTargets",
		"WebAudio":             "disable enable getRealtimeData",
		"WebAuthn":             "enable disable addVirtualAuthenticator removeVirtualAuthenticator addCredential getCredential getCredentials removeCredential clearCredentials setUserVerified setAutomaticPresenceSimulation",
	} {
		for _, c := range strings.Fields(cs) {
			m[d+"."+c] = true
		}
	}
	return m
}()

// waits lists the commands that act on a page or read it. They wait while a person has the page.
func waits(method string) bool {
	d, c, _ := strings.Cut(method, ".")
	switch d {
	case "Input", "DOMSnapshot", "Accessibility", "CSS", "Debugger", "DOMStorage", "IndexedDB", "CacheStorage", "IO", "HeapProfiler", "Storage":
		return c != "enable" && c != "disable"
	case "DOM":
		return c != "enable" && c != "disable" && c != "getFrameOwner"
	}
	switch method {
	case "Runtime.evaluate", "Runtime.callFunctionOn", "Runtime.getProperties", "Runtime.runScript", "Runtime.queryObjects", "Page.navigate", "Page.reload", "Page.navigateToHistoryEntry", "Page.captureScreenshot", "Page.captureSnapshot",
		"Page.printToPDF", "Page.setDocumentContent", "Page.startScreencast", "Page.getResourceContent", "Page.close", "Target.closeTarget", "Target.createTarget", "Network.getResponseBody", "Network.getRequestPostData", "Network.getCookies", "Network.getAllCookies", "Network.replayXHR", "Network.searchInResponseBody", "Network.streamResourceContent":
		return true
	}
	return false
}

// Filter holds the rules of one session.
type Filter struct {
	Agent     string                       // what the browser calls itself
	Mark      string                       // the part of it that has to stay
	Profile   bool                         // the session uses somebody's sign-ins
	File      func(string) (string, error) // path of a file that was handed to this session
	Pages     func() int                   // open pages
	MostPages int
}

type verdict int

const (
	pass   verdict = iota
	refuse         // answer with an error
	fine           // answer with success without asking the browser
	leave          // the program wants to close the browser
)

// check decides about one command and changes its parameters where needed.
func (f *Filter) check(method string, p map[string]any) (verdict, string) {
	if !allowed[method] {
		return refuse, method + " is not available here. The list of commands is in the documentation."
	}
	open := func(k string) (verdict, string) {
		v, has := p[k]
		if !has {
			return pass, ""
		}
		if s, ok := v.(string); !ok || !guard.Openable(s) {
			return refuse, "Only http and https addresses can be opened."
		}
		return pass, ""
	}
	switch method {
	case "Browser.close":
		return leave, ""
	case "Browser.setDownloadBehavior", "Page.setDownloadBehavior":
		return fine, "" // the session has its own rule for downloads and its own folder
	case "Page.navigate", "Network.loadNetworkResource", "Fetch.continueRequest", "Target.createTarget":
		if v, why := open("url"); v != pass {
			return v, why
		}
		if method == "Target.createTarget" && f.Pages != nil && f.Pages() >= f.MostPages {
			return refuse, "This session has as many open pages as it may have."
		}
		if hs, ok := p["headers"].([]any); ok {
			keep := []any{}
			for _, h := range hs {
				m, _ := h.(map[string]any)
				n, _ := m["name"].(string)
				if m == nil || forged(n) {
					continue
				}
				if strings.EqualFold(strings.TrimSpace(n), "user-agent") {
					v, _ := m["value"].(string)
					keep = append(keep, map[string]any{"name": n, "value": f.honest(v)})
					continue
				}
				keep = append(keep, map[string]any{"name": n, "value": m["value"]})
			}
			p["headers"] = keep
		}
	case "Network.setExtraHTTPHeaders":
		hs, _ := p["headers"].(map[string]any)
		for k := range hs {
			if forged(k) || strings.EqualFold(strings.TrimSpace(k), "user-agent") {
				delete(hs, k)
			}
		}
	case "Emulation.setUserAgentOverride", "Network.setUserAgentOverride":
		s, _ := p["userAgent"].(string)
		p["userAgent"] = f.honest(s)
		delete(p, "userAgentMetadata")
		delete(p, "platform")
	case "Target.createBrowserContext":
		for _, k := range []string{"proxyServer", "proxyBypassList", "originsWithUniversalNetworkAccess"} {
			delete(p, k) // the way out of a session is decided by its machine
		}
	case "Target.attachToTarget", "Target.setAutoAttach":
		p["flatten"] = true
	case "DOM.setFileInputFiles":
		fs, _ := p["files"].([]any)
		out := []any{}
		for _, x := range fs {
			s, _ := x.(string)
			if f.File == nil {
				return refuse, "This session has no files."
			}
			at, err := f.File(s)
			if err != nil {
				return refuse, err.Error()
			}
			out = append(out, at)
		}
		for k := range p {
			if k != "nodeId" && k != "backendNodeId" && k != "objectId" {
				delete(p, k)
			}
		}
		p["files"] = out
	case "Input.dispatchDragEvent":
		if d, ok := p["data"].(map[string]any); ok {
			delete(d, "files")
		}
	case "Network.getAllCookies", "Network.getCookies", "Storage.getCookies", "Storage.clearCookies", "Network.clearBrowserCookies":
		if f.Profile {
			return refuse, "The cookies of a profile cannot be read or cleared by a program."
		}
	}
	return pass, ""
}

// forged are headers with which a program could speak for somebody else.
func forged(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return strings.HasPrefix(n, "sec-") || strings.HasPrefix(n, "proxy-") || strings.HasPrefix(n, "x-forwarded-") || n == "forwarded" || n == "x-real-ip" || n == "via" || n == "host"
}

// honest keeps the name of the robot in a name a program wants to use.
func (f *Filter) honest(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 127 {
			return -1
		}
		return r
	}, s)
	if strings.TrimSpace(s) == "" {
		return f.Agent
	}
	if len(s) > 400 {
		s = strings.ToValidUTF8(s[:400], "")
	}
	if strings.Contains(s, f.Mark) {
		return s
	}
	return s + " " + f.Mark
}
