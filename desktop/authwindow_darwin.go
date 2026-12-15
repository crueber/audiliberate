//go:build darwin

package main

import (
	"context"
	"fmt"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func authWindowSupported() bool { return true }

type cgFloat = float64

type cgPoint struct {
	_    structs.HostLayout
	X, Y cgFloat
}

type cgSize struct {
	_             structs.HostLayout
	Width, Height cgFloat
}

type nsRect struct {
	_      structs.HostLayout
	Origin cgPoint
	Size   cgSize
}

func makeRect(x, y, w, h cgFloat) nsRect {
	return nsRect{Origin: cgPoint{X: x, Y: y}, Size: cgSize{Width: w, Height: h}}
}

const (
	wkNavigationActionPolicyCancel uintptr = 0
	wkNavigationActionPolicyAllow  uintptr = 1

	nsWindowStyleMaskTitled    uint = 1 << 0
	nsWindowStyleMaskClosable  uint = 1 << 1
	nsWindowStyleMaskResizable uint = 1 << 3
	nsBackingStoreBuffered     uint = 2

	nsViewWidthSizable  uint = 1 << 1
	nsViewMinYMargin    uint = 1 << 3
	nsViewHeightSizable uint = 1 << 4

	nsLineBreakByTruncatingMiddle uint = 5
	nsBoxSeparator                uint = 2
)

var (
	darwinAuthOnce      sync.Once
	darwinAuthErr       error
	darwinDelegateClass objc.Class
	darwinAuthSessions  sync.Map // uintptr(delegate) -> *darwinAuthSession

	selAlloc                                    objc.SEL
	selInit                                     objc.SEL
	selNew                                      objc.SEL
	selRelease                                  objc.SEL
	selAutorelease                              objc.SEL
	selRespondsToSelector                       objc.SEL
	selStringWithUTF8String                     objc.SEL
	selUTF8String                               objc.SEL
	selURLWithString                            objc.SEL
	selRequestWithURL                           objc.SEL
	selAbsoluteString                           objc.SEL
	selURL                                      objc.SEL
	selRequest                                  objc.SEL
	selTargetFrame                              objc.SEL
	selIsMainFrame                              objc.SEL
	selCode                                     objc.SEL
	selDomain                                   objc.SEL
	selLocalizedDescription                     objc.SEL
	selNonPersistentDataStore                   objc.SEL
	selSetWebsiteDataStore                      objc.SEL
	selPreferences                              objc.SEL
	selSetFraudulentWebsiteWarningEnabled       objc.SEL
	selSetJavaScriptCanOpenWindowsAutomatically objc.SEL
	selInitWithContentRect                      objc.SEL
	selInitWithFrame                            objc.SEL
	selInitWithFrameConfig                      objc.SEL
	selSetReleasedWhenClosed                    objc.SEL
	selSetTitle                                 objc.SEL
	selSetMinSize                               objc.SEL
	selSetContentView                           objc.SEL
	selSetDelegate                              objc.SEL
	selSetNavigationDelegate                    objc.SEL
	selSetUIDelegate                            objc.SEL
	selBounds                                   objc.SEL
	selSetAutoresizingMask                      objc.SEL
	selAddSubview                               objc.SEL
	selSetEditable                              objc.SEL
	selSetSelectable                            objc.SEL
	selSetBezeled                               objc.SEL
	selSetBordered                              objc.SEL
	selSetDrawsBackground                       objc.SEL
	selSetUsesSingleLineMode                    objc.SEL
	selSetLineBreakMode                         objc.SEL
	selSetMaximumNumberOfLines                  objc.SEL
	selSystemFontOfSize                         objc.SEL
	selSetFont                                  objc.SEL
	selSecondaryLabelColor                      objc.SEL
	selSetTextColor                             objc.SEL
	selSetStringValue                           objc.SEL
	selSetBoxType                               objc.SEL
	selLoadRequest                              objc.SEL
	selStopLoading                              objc.SEL
	selCenter                                   objc.SEL
	selMakeKeyAndOrderFront                     objc.SEL
	selOrderOut                                 objc.SEL
)

type authWindowOutcome struct {
	url string
	err error
}

type darwinAuthSession struct {
	win         objc.ID
	webView     objc.ID
	originField objc.ID
	delegate    objc.ID
	closed      bool
	finishOnce  sync.Once
	resCh       chan authWindowOutcome
}

func (s *darwinAuthSession) deliver(out authWindowOutcome) {
	s.finishOnce.Do(func() {
		s.resCh <- out
	})
}

func (s *darwinAuthSession) setOriginText(text string) {
	if s == nil || s.closed || s.originField == 0 || text == "" {
		return
	}
	s.originField.Send(selSetStringValue, nsString(text))
}

func (s *darwinAuthSession) teardownOnMain(fromWillClose bool) {
	if s == nil || s.closed {
		return
	}
	s.closed = true
	if s.delegate != 0 {
		darwinAuthSessions.Delete(uintptr(s.delegate))
	}
	if s.webView != 0 {
		s.webView.Send(selStopLoading)
		s.webView.Send(selSetNavigationDelegate, objc.ID(0))
		s.webView.Send(selSetUIDelegate, objc.ID(0))
	}
	if s.win != 0 {
		s.win.Send(selSetDelegate, objc.ID(0))
		if !fromWillClose {
			s.win.Send(selOrderOut, objc.ID(0))
		}
		s.win.Send(selSetContentView, objc.ID(0))
		s.win.Send(selAutorelease)
		s.win = 0
	}
	s.originField = 0
	if s.webView != 0 {
		s.webView.Send(selAutorelease)
		s.webView = 0
	}
	if s.delegate != 0 {
		s.delegate.Send(selAutorelease)
		s.delegate = 0
	}
}

func ensureDarwinAuthKit() error {
	darwinAuthOnce.Do(func() {
		for _, fw := range []string{
			"/System/Library/Frameworks/Foundation.framework/Foundation",
			"/System/Library/Frameworks/AppKit.framework/AppKit",
			"/System/Library/Frameworks/WebKit.framework/WebKit",
		} {
			if _, err := purego.Dlopen(fw, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
				darwinAuthErr = fmt.Errorf("load %s: %w", fw, err)
				return
			}
		}

		selAlloc = objc.RegisterName("alloc")
		selInit = objc.RegisterName("init")
		selNew = objc.RegisterName("new")
		selRelease = objc.RegisterName("release")
		selAutorelease = objc.RegisterName("autorelease")
		selRespondsToSelector = objc.RegisterName("respondsToSelector:")
		selStringWithUTF8String = objc.RegisterName("stringWithUTF8String:")
		selUTF8String = objc.RegisterName("UTF8String")
		selURLWithString = objc.RegisterName("URLWithString:")
		selRequestWithURL = objc.RegisterName("requestWithURL:")
		selAbsoluteString = objc.RegisterName("absoluteString")
		selURL = objc.RegisterName("URL")
		selRequest = objc.RegisterName("request")
		selTargetFrame = objc.RegisterName("targetFrame")
		selIsMainFrame = objc.RegisterName("isMainFrame")
		selCode = objc.RegisterName("code")
		selDomain = objc.RegisterName("domain")
		selLocalizedDescription = objc.RegisterName("localizedDescription")
		selNonPersistentDataStore = objc.RegisterName("nonPersistentDataStore")
		selSetWebsiteDataStore = objc.RegisterName("setWebsiteDataStore:")
		selPreferences = objc.RegisterName("preferences")
		selSetFraudulentWebsiteWarningEnabled = objc.RegisterName("setFraudulentWebsiteWarningEnabled:")
		selSetJavaScriptCanOpenWindowsAutomatically = objc.RegisterName("setJavaScriptCanOpenWindowsAutomatically:")
		selInitWithContentRect = objc.RegisterName("initWithContentRect:styleMask:backing:defer:")
		selInitWithFrame = objc.RegisterName("initWithFrame:")
		selInitWithFrameConfig = objc.RegisterName("initWithFrame:configuration:")
		selSetReleasedWhenClosed = objc.RegisterName("setReleasedWhenClosed:")
		selSetTitle = objc.RegisterName("setTitle:")
		selSetMinSize = objc.RegisterName("setMinSize:")
		selSetContentView = objc.RegisterName("setContentView:")
		selSetDelegate = objc.RegisterName("setDelegate:")
		selSetNavigationDelegate = objc.RegisterName("setNavigationDelegate:")
		selSetUIDelegate = objc.RegisterName("setUIDelegate:")
		selBounds = objc.RegisterName("bounds")
		selSetAutoresizingMask = objc.RegisterName("setAutoresizingMask:")
		selAddSubview = objc.RegisterName("addSubview:")
		selSetEditable = objc.RegisterName("setEditable:")
		selSetSelectable = objc.RegisterName("setSelectable:")
		selSetBezeled = objc.RegisterName("setBezeled:")
		selSetBordered = objc.RegisterName("setBordered:")
		selSetDrawsBackground = objc.RegisterName("setDrawsBackground:")
		selSetUsesSingleLineMode = objc.RegisterName("setUsesSingleLineMode:")
		selSetLineBreakMode = objc.RegisterName("setLineBreakMode:")
		selSetMaximumNumberOfLines = objc.RegisterName("setMaximumNumberOfLines:")
		selSystemFontOfSize = objc.RegisterName("systemFontOfSize:")
		selSetFont = objc.RegisterName("setFont:")
		selSecondaryLabelColor = objc.RegisterName("secondaryLabelColor")
		selSetTextColor = objc.RegisterName("setTextColor:")
		selSetStringValue = objc.RegisterName("setStringValue:")
		selSetBoxType = objc.RegisterName("setBoxType:")
		selLoadRequest = objc.RegisterName("loadRequest:")
		selStopLoading = objc.RegisterName("stopLoading")
		selCenter = objc.RegisterName("center")
		selMakeKeyAndOrderFront = objc.RegisterName("makeKeyAndOrderFront:")
		selOrderOut = objc.RegisterName("orderOut:")

		nsObject := objc.GetClass("NSObject")
		if nsObject == 0 {
			darwinAuthErr = fmt.Errorf("Objective-C class NSObject not found")
			return
		}
		for _, req := range []string{"NSWindow", "NSView", "NSTextField", "NSBox", "WKWebView", "WKWebViewConfiguration", "WKWebsiteDataStore"} {
			if objc.GetClass(req) == 0 {
				darwinAuthErr = fmt.Errorf("Objective-C class %s not found", req)
				return
			}
		}

		cls, err := objc.RegisterClass(
			"AudiliberateAuthWindowDelegate",
			nsObject,
			nil,
			nil,
			[]objc.MethodDef{
				{
					Cmd: objc.RegisterName("webView:decidePolicyForNavigationAction:decisionHandler:"),
					Fn: func(self objc.ID, cmd objc.SEL, webView, navAction, decisionHandler objc.ID) {
						sess := lookupDarwinSession(self)
						if sess == nil || sess.closed {
							invokeForeignBlock1(decisionHandler, wkNavigationActionPolicyCancel)
							return
						}
						rawURL := nsStringToGo(navAction.Send(selRequest).Send(selURL).Send(selAbsoluteString))
						tf := navAction.Send(selTargetFrame)
						isMain := tf == 0 || objc.Send[bool](tf, selIsMainFrame)
						if isMain {
							if cbURL, ok := extractAuthCallbackURL(rawURL); ok {
								invokeForeignBlock1(decisionHandler, wkNavigationActionPolicyCancel)
								sess.deliver(authWindowOutcome{url: cbURL})
								return
							}
							if isAllowedAuthMainURL(rawURL) {
								if origin := formatAuthOrigin(rawURL); origin != "" {
									sess.setOriginText(origin)
								}
								invokeForeignBlock1(decisionHandler, wkNavigationActionPolicyAllow)
								return
							}
							invokeForeignBlock1(decisionHandler, wkNavigationActionPolicyCancel)
							return
						}
						if isAllowedAuthSubframeURL(rawURL) {
							invokeForeignBlock1(decisionHandler, wkNavigationActionPolicyAllow)
							return
						}
						invokeForeignBlock1(decisionHandler, wkNavigationActionPolicyCancel)
					},
				},
				{
					Cmd: objc.RegisterName("webView:didReceiveServerRedirectForProvisionalNavigation:"),
					Fn: func(self objc.ID, cmd objc.SEL, webView, nav objc.ID) {
						sess := lookupDarwinSession(self)
						if sess == nil || sess.closed {
							return
						}
						rawURL := nsStringToGo(webView.Send(selURL).Send(selAbsoluteString))
						if cbURL, ok := extractAuthCallbackURL(rawURL); ok {
							webView.Send(selStopLoading)
							sess.deliver(authWindowOutcome{url: cbURL})
							return
						}
						if origin := formatAuthOrigin(rawURL); origin != "" {
							sess.setOriginText(origin)
						}
					},
				},
				{
					Cmd: objc.RegisterName("webView:didCommitNavigation:"),
					Fn: func(self objc.ID, cmd objc.SEL, webView, nav objc.ID) {
						sess := lookupDarwinSession(self)
						if sess == nil || sess.closed {
							return
						}
						rawURL := nsStringToGo(webView.Send(selURL).Send(selAbsoluteString))
						if origin := formatAuthOrigin(rawURL); origin != "" {
							sess.setOriginText(origin)
						}
					},
				},
				{
					Cmd: objc.RegisterName("webView:didFinishNavigation:"),
					Fn: func(self objc.ID, cmd objc.SEL, webView, nav objc.ID) {
						sess := lookupDarwinSession(self)
						if sess == nil || sess.closed {
							return
						}
						rawURL := nsStringToGo(webView.Send(selURL).Send(selAbsoluteString))
						if cbURL, ok := extractAuthCallbackURL(rawURL); ok {
							sess.deliver(authWindowOutcome{url: cbURL})
							return
						}
						if origin := formatAuthOrigin(rawURL); origin != "" {
							sess.setOriginText(origin)
						}
					},
				},
				{
					Cmd: objc.RegisterName("webView:didFailProvisionalNavigation:withError:"),
					Fn: func(self objc.ID, cmd objc.SEL, webView, nav, nsErr objc.ID) {
						sess := lookupDarwinSession(self)
						if sess == nil || sess.closed || nsErr == 0 {
							return
						}
						code := objc.Send[int](nsErr, selCode)
						domain := nsStringToGo(nsErr.Send(selDomain))
						if (domain == "NSURLErrorDomain" && code == -999) || (domain == "WebKitErrorDomain" && code == 102) {
							return
						}
						desc := nsStringToGo(nsErr.Send(selLocalizedDescription))
						if desc != "" {
							sess.setOriginText("Connection error: " + desc)
						}
					},
				},
				{
					Cmd: objc.RegisterName("webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:"),
					Fn: func(self objc.ID, cmd objc.SEL, webView, config, navAction, features objc.ID) objc.ID {
						sess := lookupDarwinSession(self)
						if sess == nil || sess.closed {
							return 0
						}
						req := navAction.Send(selRequest)
						rawURL := nsStringToGo(req.Send(selURL).Send(selAbsoluteString))
						if cbURL, ok := extractAuthCallbackURL(rawURL); ok {
							sess.deliver(authWindowOutcome{url: cbURL})
							return 0
						}
						if isAllowedAuthMainURL(rawURL) && req != 0 {
							webView.Send(selLoadRequest, req)
						}
						return 0
					},
				},
				{
					Cmd: objc.RegisterName("windowWillClose:"),
					Fn: func(self objc.ID, cmd objc.SEL, notif objc.ID) {
						sess := lookupDarwinSession(self)
						if sess == nil {
							return
						}
						sess.teardownOnMain(true)
						sess.deliver(authWindowOutcome{err: errAuthWindowCancelled})
					},
				},
			},
		)
		if err != nil {
			darwinAuthErr = fmt.Errorf("register auth delegate class: %w", err)
			return
		}
		darwinDelegateClass = cls
	})
	return darwinAuthErr
}

func lookupDarwinSession(delegate objc.ID) *darwinAuthSession {
	v, ok := darwinAuthSessions.Load(uintptr(delegate))
	if !ok {
		return nil
	}
	return v.(*darwinAuthSession)
}

func objcCls(name string) objc.ID {
	return objc.ID(objc.GetClass(name))
}

func nsString(s string) objc.ID {
	return objcCls("NSString").Send(selStringWithUTF8String, s)
}

func nsStringToGo(id objc.ID) string {
	if id == 0 {
		return ""
	}
	cstr := objc.Send[uintptr](id, selUTF8String)
	if cstr == 0 {
		return ""
	}
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&cstr))
	n := 0
	for *(*byte)(unsafe.Add(ptr, n)) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(ptr), n))
}

func invokeForeignBlock1(block objc.ID, arg uintptr) {
	if block == 0 {
		return
	}
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&block))
	invoke := *(*uintptr)(unsafe.Add(ptr, 16))
	purego.SyscallN(invoke, uintptr(block), arg)
}

func openAuthWindow(ctx context.Context, cfg authWindowConfig) (string, error) {
	if !isAllowedAuthMainURL(cfg.URL) {
		return "", fmt.Errorf("refusing to open untrusted sign-in URL")
	}
	if err := ensureDarwinAuthKit(); err != nil {
		return "", err
	}

	sess := &darwinAuthSession{
		resCh: make(chan authWindowOutcome, 1),
	}

	err := application.InvokeSyncWithError(func() error {
		title := cfg.Title
		if title == "" {
			title = "Sign in to Audible — Amazon"
		}

		nsURL := objcCls("NSURL").Send(selURLWithString, nsString(cfg.URL))
		if nsURL == 0 {
			return fmt.Errorf("invalid Amazon sign-in URL")
		}
		req := objcCls("NSURLRequest").Send(selRequestWithURL, nsURL)
		if req == 0 {
			return fmt.Errorf("failed to construct sign-in request")
		}

		config := objcCls("WKWebViewConfiguration").Send(selAlloc).Send(selInit)
		store := objcCls("WKWebsiteDataStore").Send(selNonPersistentDataStore)
		config.Send(selSetWebsiteDataStore, store)

		prefs := config.Send(selPreferences)
		if prefs != 0 {
			if objc.Send[bool](prefs, selRespondsToSelector, selSetFraudulentWebsiteWarningEnabled) {
				prefs.Send(selSetFraudulentWebsiteWarningEnabled, true)
			}
			if objc.Send[bool](prefs, selRespondsToSelector, selSetJavaScriptCanOpenWindowsAutomatically) {
				prefs.Send(selSetJavaScriptCanOpenWindowsAutomatically, false)
			}
		}

		const w, h = cgFloat(480), cgFloat(720)
		const barH = cgFloat(30)

		styleMask := nsWindowStyleMaskTitled | nsWindowStyleMaskClosable | nsWindowStyleMaskResizable
		win := objcCls("NSWindow").Send(selAlloc).Send(
			selInitWithContentRect,
			makeRect(0, 0, w, h),
			styleMask,
			nsBackingStoreBuffered,
			false,
		)
		win.Send(selSetReleasedWhenClosed, false)
		win.Send(selSetTitle, nsString(title))
		win.Send(selSetMinSize, cgSize{Width: 420, Height: 480})

		container := objcCls("NSView").Send(selAlloc).Send(selInitWithFrame, makeRect(0, 0, w, h))
		container.Send(selSetAutoresizingMask, nsViewWidthSizable|nsViewHeightSizable)
		win.Send(selSetContentView, container)
		container.Send(selRelease)

		bounds := objc.Send[nsRect](container, selBounds)
		cw, ch := bounds.Size.Width, bounds.Size.Height

		urlField := objcCls("NSTextField").Send(selAlloc).Send(
			selInitWithFrame,
			makeRect(10, ch-barH+6, cw-20, 18),
		)
		urlField.Send(selSetEditable, false)
		urlField.Send(selSetSelectable, false)
		urlField.Send(selSetBezeled, false)
		urlField.Send(selSetBordered, false)
		urlField.Send(selSetDrawsBackground, false)
		urlField.Send(selSetUsesSingleLineMode, true)
		urlField.Send(selSetLineBreakMode, nsLineBreakByTruncatingMiddle)
		if objc.Send[bool](urlField, selRespondsToSelector, selSetMaximumNumberOfLines) {
			urlField.Send(selSetMaximumNumberOfLines, int(1))
		}
		urlField.Send(selSetFont, objcCls("NSFont").Send(selSystemFontOfSize, cgFloat(12)))
		urlField.Send(selSetTextColor, objcCls("NSColor").Send(selSecondaryLabelColor))
		if origin := formatAuthOrigin(cfg.URL); origin != "" {
			urlField.Send(selSetStringValue, nsString(origin))
		}
		urlField.Send(selSetAutoresizingMask, nsViewWidthSizable|nsViewMinYMargin)
		container.Send(selAddSubview, urlField)
		urlField.Send(selRelease)

		sep := objcCls("NSBox").Send(selAlloc).Send(selInitWithFrame, makeRect(0, ch-barH, cw, 1))
		sep.Send(selSetBoxType, nsBoxSeparator)
		sep.Send(selSetAutoresizingMask, nsViewWidthSizable|nsViewMinYMargin)
		container.Send(selAddSubview, sep)
		sep.Send(selRelease)

		webView := objcCls("WKWebView").Send(selAlloc).Send(
			selInitWithFrameConfig,
			makeRect(0, 0, cw, ch-barH),
			config,
		)
		config.Send(selRelease)
		webView.Send(selSetAutoresizingMask, nsViewWidthSizable|nsViewHeightSizable)
		container.Send(selAddSubview, webView)

		delegate := objc.ID(darwinDelegateClass).Send(selNew)
		sess.win = win
		sess.webView = webView
		sess.originField = urlField
		sess.delegate = delegate
		darwinAuthSessions.Store(uintptr(delegate), sess)

		webView.Send(selSetNavigationDelegate, delegate)
		webView.Send(selSetUIDelegate, delegate)
		win.Send(selSetDelegate, delegate)

		webView.Send(selLoadRequest, req)
		win.Send(selCenter)
		win.Send(selMakeKeyAndOrderFront, objc.ID(0))
		return nil
	})
	if err != nil {
		return "", err
	}

	defer application.InvokeSync(func() {
		sess.teardownOnMain(false)
	})

	select {
	case out := <-sess.resCh:
		return out.url, out.err
	case <-ctx.Done():
		return "", errAuthWindowCancelled
	}
}
