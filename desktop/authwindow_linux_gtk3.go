//go:build linux && gtk3

package main

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func authWindowSupported() bool { return true }

const (
	gtkWindowToplevel int32 = 0
	gtkWinPosCenter   int32 = 1

	gtkOrientationHorizontal int32 = 0
	gtkOrientationVertical   int32 = 1

	pangoEllipsizeMiddle int32 = 2

	webkitTLSErrorsPolicyFail uint32 = 1

	webkitPolicyDecisionTypeNavigationAction uint32 = 0
	webkitPolicyDecisionTypeNewWindowAction  uint32 = 1
	webkitPolicyDecisionTypeResponse         uint32 = 2

	gSourceRemove int32 = 0
)

var (
	linuxAuthOnce sync.Once
	linuxAuthErr  error

	gtk_window_new               func(windowType int32) uintptr
	gtk_window_set_title         func(win uintptr, title string)
	gtk_window_set_default_size  func(win uintptr, width, height int32)
	gtk_window_set_position      func(win uintptr, pos int32)
	gtk_window_set_transient_for func(win, parent uintptr)
	gtk_window_present           func(win uintptr)
	gtk_widget_show_all          func(widget uintptr)
	gtk_widget_destroy           func(widget uintptr)
	gtk_box_new                  func(orientation, spacing int32) uintptr
	gtk_box_pack_start           func(box, child uintptr, expand, fill int32, padding uint32)
	gtk_container_add            func(container, widget uintptr)
	gtk_separator_new            func(orientation int32) uintptr
	gtk_label_new                func(text string) uintptr
	gtk_label_set_text           func(label uintptr, text string)
	gtk_label_set_xalign         func(label uintptr, xalign float32)
	gtk_label_set_ellipsize      func(label uintptr, mode int32)
	gtk_widget_set_margin_start  func(widget uintptr, margin int32)
	gtk_widget_set_margin_end    func(widget uintptr, margin int32)
	gtk_widget_set_margin_top    func(widget uintptr, margin int32)
	gtk_widget_set_margin_bottom func(widget uintptr, margin int32)

	webkit_web_context_new_ephemeral                        func() uintptr
	webkit_web_context_get_website_data_manager             func(ctx uintptr) uintptr
	webkit_website_data_manager_set_tls_errors_policy       func(mgr uintptr, policy uint32)
	webkit_web_context_set_tls_errors_policy                func(ctx uintptr, policy uint32)
	webkit_web_view_new_with_context                        func(ctx uintptr) uintptr
	webkit_web_view_get_settings                            func(view uintptr) uintptr
	webkit_settings_set_enable_developer_extras             func(settings uintptr, enabled int32)
	webkit_web_view_load_uri                                func(view uintptr, uri string)
	webkit_web_view_get_uri                                 func(view uintptr) uintptr
	webkit_web_view_stop_loading                            func(view uintptr)
	webkit_navigation_policy_decision_get_navigation_action func(decision uintptr) uintptr
	webkit_navigation_action_get_request                    func(action uintptr) uintptr
	webkit_uri_request_get_uri                              func(req uintptr) uintptr
	webkit_policy_decision_ignore                           func(decision uintptr)

	g_object_unref        func(obj uintptr)
	g_signal_connect_data func(instance uintptr, detailedSignal string, cHandler, data, destroyData uintptr, connectFlags uint32) uint64
	g_idle_add            func(fn, data uintptr) uint32

	linuxDecidePolicyCB uintptr
	linuxLoadChangedCB  uintptr
	linuxDeleteEventCB  uintptr
	linuxDestroyCB      uintptr
	linuxIdleCloseCB    uintptr

	linuxNextHandle atomic.Uintptr
	linuxSessionsMu sync.Mutex
	linuxSessions   = map[uintptr]*linuxAuthSession{}
)

type linuxAuthOutcome struct {
	url string
	err error
}

type linuxAuthSession struct {
	handle      uintptr
	win         uintptr
	webView     uintptr
	originLabel uintptr
	destroyed   bool
	finishOnce  sync.Once
	resCh       chan linuxAuthOutcome
}

func (s *linuxAuthSession) deliver(out linuxAuthOutcome) {
	s.finishOnce.Do(func() {
		s.resCh <- out
	})
}

func (s *linuxAuthSession) setOriginText(text string) {
	if s == nil || s.destroyed || s.originLabel == 0 || text == "" {
		return
	}
	gtk_label_set_text(s.originLabel, text)
}

func (s *linuxAuthSession) destroyOnMain() {
	if s == nil || s.destroyed {
		return
	}
	if s.webView != 0 {
		webkit_web_view_stop_loading(s.webView)
	}
	if s.win != 0 {
		gtk_widget_destroy(s.win)
	}
}

func registerLinuxSession(s *linuxAuthSession) uintptr {
	h := linuxNextHandle.Add(1)
	s.handle = h
	linuxSessionsMu.Lock()
	linuxSessions[h] = s
	linuxSessionsMu.Unlock()
	return h
}

func lookupLinuxSession(h uintptr) *linuxAuthSession {
	linuxSessionsMu.Lock()
	s := linuxSessions[h]
	linuxSessionsMu.Unlock()
	return s
}

func unregisterLinuxSession(h uintptr) {
	linuxSessionsMu.Lock()
	delete(linuxSessions, h)
	linuxSessionsMu.Unlock()
}

func openFirstLib(candidates []string) (uintptr, error) {
	var lastErr error
	for _, name := range candidates {
		h, err := purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err == nil && h != 0 {
			return h, nil
		}
		lastErr = err
	}
	return 0, fmt.Errorf("open shared library %v: %w", candidates, lastErr)
}

func bindSym(lib uintptr, name string, target any) error {
	sym, err := purego.Dlsym(lib, name)
	if err != nil {
		return fmt.Errorf("dlsym %s: %w", name, err)
	}
	purego.RegisterFunc(target, sym)
	return nil
}

func bindOptionalSym(lib uintptr, name string, target any) {
	if sym, err := purego.Dlsym(lib, name); err == nil && sym != 0 {
		purego.RegisterFunc(target, sym)
	}
}

func cStringToGo(c uintptr) string {
	if c == 0 {
		return ""
	}
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&c))
	n := 0
	for *(*byte)(unsafe.Add(ptr, n)) != 0 {
		n++
	}
	return string(unsafe.Slice((*byte)(ptr), n))
}

func ensureLinuxAuthKit() error {
	linuxAuthOnce.Do(func() {
		// Load WebKit2GTK 4.1 before 4.0 so we never mix libsoup-3.0 and libsoup-2.4.
		webkitLib, err := openFirstLib([]string{
			"libwebkit2gtk-4.1.so.0",
			"libwebkit2gtk-4.1.so",
			"libwebkit2gtk-4.0.so.37",
			"libwebkit2gtk-4.0.so",
		})
		if err != nil {
			linuxAuthErr = err
			return
		}
		gtkLib, err := openFirstLib([]string{"libgtk-3.so.0", "libgtk-3.so"})
		if err != nil {
			linuxAuthErr = err
			return
		}
		gobjLib, err := openFirstLib([]string{"libgobject-2.0.so.0", "libgobject-2.0.so"})
		if err != nil {
			linuxAuthErr = err
			return
		}
		glibLib, err := openFirstLib([]string{"libglib-2.0.so.0", "libglib-2.0.so"})
		if err != nil {
			linuxAuthErr = err
			return
		}

		required := []struct {
			lib  uintptr
			name string
			fn   any
		}{
			{gtkLib, "gtk_window_new", &gtk_window_new},
			{gtkLib, "gtk_window_set_title", &gtk_window_set_title},
			{gtkLib, "gtk_window_set_default_size", &gtk_window_set_default_size},
			{gtkLib, "gtk_window_set_position", &gtk_window_set_position},
			{gtkLib, "gtk_window_set_transient_for", &gtk_window_set_transient_for},
			{gtkLib, "gtk_window_present", &gtk_window_present},
			{gtkLib, "gtk_widget_show_all", &gtk_widget_show_all},
			{gtkLib, "gtk_widget_destroy", &gtk_widget_destroy},
			{gtkLib, "gtk_box_new", &gtk_box_new},
			{gtkLib, "gtk_box_pack_start", &gtk_box_pack_start},
			{gtkLib, "gtk_container_add", &gtk_container_add},
			{gtkLib, "gtk_separator_new", &gtk_separator_new},
			{gtkLib, "gtk_label_new", &gtk_label_new},
			{gtkLib, "gtk_label_set_text", &gtk_label_set_text},
			{gtkLib, "gtk_label_set_xalign", &gtk_label_set_xalign},
			{gtkLib, "gtk_label_set_ellipsize", &gtk_label_set_ellipsize},
			{gtkLib, "gtk_widget_set_margin_start", &gtk_widget_set_margin_start},
			{gtkLib, "gtk_widget_set_margin_end", &gtk_widget_set_margin_end},
			{gtkLib, "gtk_widget_set_margin_top", &gtk_widget_set_margin_top},
			{gtkLib, "gtk_widget_set_margin_bottom", &gtk_widget_set_margin_bottom},
			{webkitLib, "webkit_web_context_new_ephemeral", &webkit_web_context_new_ephemeral},
			{webkitLib, "webkit_web_view_new_with_context", &webkit_web_view_new_with_context},
			{webkitLib, "webkit_web_view_get_settings", &webkit_web_view_get_settings},
			{webkitLib, "webkit_settings_set_enable_developer_extras", &webkit_settings_set_enable_developer_extras},
			{webkitLib, "webkit_web_view_load_uri", &webkit_web_view_load_uri},
			{webkitLib, "webkit_web_view_get_uri", &webkit_web_view_get_uri},
			{webkitLib, "webkit_web_view_stop_loading", &webkit_web_view_stop_loading},
			{webkitLib, "webkit_navigation_policy_decision_get_navigation_action", &webkit_navigation_policy_decision_get_navigation_action},
			{webkitLib, "webkit_navigation_action_get_request", &webkit_navigation_action_get_request},
			{webkitLib, "webkit_uri_request_get_uri", &webkit_uri_request_get_uri},
			{webkitLib, "webkit_policy_decision_ignore", &webkit_policy_decision_ignore},
			{gobjLib, "g_object_unref", &g_object_unref},
			{gobjLib, "g_signal_connect_data", &g_signal_connect_data},
			{glibLib, "g_idle_add", &g_idle_add},
		}
		for _, item := range required {
			if err := bindSym(item.lib, item.name, item.fn); err != nil {
				linuxAuthErr = err
				return
			}
		}

		bindOptionalSym(webkitLib, "webkit_web_context_get_website_data_manager", &webkit_web_context_get_website_data_manager)
		bindOptionalSym(webkitLib, "webkit_website_data_manager_set_tls_errors_policy", &webkit_website_data_manager_set_tls_errors_policy)
		bindOptionalSym(webkitLib, "webkit_web_context_set_tls_errors_policy", &webkit_web_context_set_tls_errors_policy)

		linuxIdleCloseCB = purego.NewCallback(func(userData uintptr) int32 {
			if sess := lookupLinuxSession(userData); sess != nil {
				sess.destroyOnMain()
			}
			return gSourceRemove
		})

		linuxDecidePolicyCB = purego.NewCallback(func(webView, decision uintptr, decisionType uint32, userData uintptr) int32 {
			sess := lookupLinuxSession(userData)
			if sess == nil || sess.destroyed {
				webkit_policy_decision_ignore(decision)
				return 1
			}
			switch decisionType {
			case webkitPolicyDecisionTypeNavigationAction:
				action := webkit_navigation_policy_decision_get_navigation_action(decision)
				if action == 0 {
					return 0
				}
				req := webkit_navigation_action_get_request(action)
				if req == 0 {
					return 0
				}
				rawURI := cStringToGo(webkit_uri_request_get_uri(req))
				if cbURL, ok := extractAuthCallbackURL(rawURI); ok {
					webkit_policy_decision_ignore(decision)
					sess.deliver(linuxAuthOutcome{url: cbURL})
					g_idle_add(linuxIdleCloseCB, userData)
					return 1
				}
				if !isAllowedAuthSubframeURL(rawURI) {
					webkit_policy_decision_ignore(decision)
					return 1
				}
				return 0

			case webkitPolicyDecisionTypeNewWindowAction:
				action := webkit_navigation_policy_decision_get_navigation_action(decision)
				if action != 0 {
					if req := webkit_navigation_action_get_request(action); req != 0 {
						rawURI := cStringToGo(webkit_uri_request_get_uri(req))
						if cbURL, ok := extractAuthCallbackURL(rawURI); ok {
							webkit_policy_decision_ignore(decision)
							sess.deliver(linuxAuthOutcome{url: cbURL})
							g_idle_add(linuxIdleCloseCB, userData)
							return 1
						}
						if isAllowedAuthMainURL(rawURI) {
							webkit_web_view_load_uri(webView, rawURI)
						}
					}
				}
				webkit_policy_decision_ignore(decision)
				return 1

			case webkitPolicyDecisionTypeResponse:
				return 0
			default:
				return 0
			}
		})

		linuxLoadChangedCB = purego.NewCallback(func(webView uintptr, loadEvent uint32, userData uintptr) {
			sess := lookupLinuxSession(userData)
			if sess == nil || sess.destroyed {
				return
			}
			mainURI := cStringToGo(webkit_web_view_get_uri(webView))
			if mainURI == "" {
				return
			}
			if cbURL, ok := extractAuthCallbackURL(mainURI); ok {
				webkit_web_view_stop_loading(webView)
				sess.deliver(linuxAuthOutcome{url: cbURL})
				g_idle_add(linuxIdleCloseCB, userData)
				return
			}
			if !isAllowedAuthMainURL(mainURI) {
				webkit_web_view_stop_loading(webView)
				return
			}
			if origin := formatAuthOrigin(mainURI); origin != "" {
				sess.setOriginText(origin)
			}
		})

		linuxDeleteEventCB = purego.NewCallback(func(widget, event, userData uintptr) int32 {
			return 0
		})

		linuxDestroyCB = purego.NewCallback(func(widget, userData uintptr) {
			sess := lookupLinuxSession(userData)
			if sess == nil {
				return
			}
			sess.destroyed = true
			sess.win = 0
			sess.webView = 0
			sess.originLabel = 0
			unregisterLinuxSession(userData)
			sess.deliver(linuxAuthOutcome{err: errAuthWindowCancelled})
		})
	})
	return linuxAuthErr
}

func openAuthWindow(ctx context.Context, cfg authWindowConfig) (string, error) {
	if !isAllowedAuthMainURL(cfg.URL) {
		return "", fmt.Errorf("refusing to open untrusted sign-in URL")
	}
	if err := ensureLinuxAuthKit(); err != nil {
		return "", err
	}

	sess := &linuxAuthSession{
		resCh: make(chan linuxAuthOutcome, 1),
	}

	err := application.InvokeSyncWithError(func() error {
		title := cfg.Title
		if title == "" {
			title = "Sign in to Audible — Amazon"
		}

		ephemeralCtx := webkit_web_context_new_ephemeral()
		if ephemeralCtx == 0 {
			return fmt.Errorf("failed to create ephemeral WebKit context")
		}
		if webkit_web_context_get_website_data_manager != nil && webkit_website_data_manager_set_tls_errors_policy != nil {
			if mgr := webkit_web_context_get_website_data_manager(ephemeralCtx); mgr != 0 {
				webkit_website_data_manager_set_tls_errors_policy(mgr, webkitTLSErrorsPolicyFail)
			}
		} else if webkit_web_context_set_tls_errors_policy != nil {
			webkit_web_context_set_tls_errors_policy(ephemeralCtx, webkitTLSErrorsPolicyFail)
		}

		view := webkit_web_view_new_with_context(ephemeralCtx)
		g_object_unref(ephemeralCtx)
		if view == 0 {
			return fmt.Errorf("failed to create WebKit web view")
		}
		if settings := webkit_web_view_get_settings(view); settings != 0 {
			webkit_settings_set_enable_developer_extras(settings, 0)
		}

		win := gtk_window_new(gtkWindowToplevel)
		if win == 0 {
			return fmt.Errorf("failed to create GTK sign-in window")
		}
		gtk_window_set_title(win, title)
		gtk_window_set_default_size(win, 480, 720)
		gtk_window_set_position(win, gtkWinPosCenter)
		if app := application.Get(); app != nil {
			if cur := app.Window.Current(); cur != nil {
				if parent := uintptr(cur.NativeWindow()); parent != 0 {
					gtk_window_set_transient_for(win, parent)
				}
			}
		}

		box := gtk_box_new(gtkOrientationVertical, 0)
		origin := formatAuthOrigin(cfg.URL)
		if origin == "" {
			origin = "https://www.amazon.com"
		}
		label := gtk_label_new(origin)
		gtk_label_set_xalign(label, 0)
		gtk_label_set_ellipsize(label, pangoEllipsizeMiddle)
		gtk_widget_set_margin_start(label, 10)
		gtk_widget_set_margin_end(label, 10)
		gtk_widget_set_margin_top(label, 6)
		gtk_widget_set_margin_bottom(label, 6)
		sep := gtk_separator_new(gtkOrientationHorizontal)

		gtk_box_pack_start(box, label, 0, 0, 0)
		gtk_box_pack_start(box, sep, 0, 0, 0)
		gtk_box_pack_start(box, view, 1, 1, 0)
		gtk_container_add(win, box)

		sess.win = win
		sess.webView = view
		sess.originLabel = label
		handleID := registerLinuxSession(sess)

		g_signal_connect_data(view, "decide-policy", linuxDecidePolicyCB, handleID, 0, 0)
		g_signal_connect_data(view, "load-changed", linuxLoadChangedCB, handleID, 0, 0)
		g_signal_connect_data(win, "delete-event", linuxDeleteEventCB, handleID, 0, 0)
		g_signal_connect_data(win, "destroy", linuxDestroyCB, handleID, 0, 0)

		webkit_web_view_load_uri(view, cfg.URL)
		gtk_widget_show_all(win)
		gtk_window_present(win)
		return nil
	})
	if err != nil {
		return "", err
	}

	defer application.InvokeSync(func() {
		sess.destroyOnMain()
	})

	select {
	case out := <-sess.resCh:
		return out.url, out.err
	case <-ctx.Done():
		return "", errAuthWindowCancelled
	}
}
