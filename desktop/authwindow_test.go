package main

import "testing"

func TestAuthURLSecurityPolicies(t *testing.T) {
	mainAllowed := []string{
		"about:blank",
		"https://www.amazon.com/ap/signin?foo=bar",
		"https://www.amazon.co.uk/ap/signin",
		"https://www.amazon.de/ap/cvf/request",
		"https://www.audible.com/ap/signin",
		"https://auth.amazon.co.jp/ap/signin",
	}
	for _, u := range mainAllowed {
		if !isAllowedAuthMainURL(u) {
			t.Fatalf("isAllowedAuthMainURL(%q) = false, want true", u)
		}
	}

	mainBlocked := []string{
		"",
		"   ",
		"about:srcdoc",
		"http://www.amazon.com/ap/signin",
		"https://amazon.com.evil.example/ap/signin",
		"https://evil-amazon.com/ap/signin",
		"wails://localhost/wails/runtime?object=0&method=0",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"blob:https://www.amazon.com/123",
	}
	for _, u := range mainBlocked {
		if isAllowedAuthMainURL(u) {
			t.Fatalf("isAllowedAuthMainURL(%q) = true, want false", u)
		}
	}

	subAllowed := []string{
		"about:blank",
		"about:srcdoc",
		"https://www.amazon.com/ap/signin",
		"https://captcha.example.com/challenge.html",
		"data:text/html,ok",
		"blob:https://www.amazon.com/chunk",
	}
	for _, u := range subAllowed {
		if !isAllowedAuthSubframeURL(u) {
			t.Fatalf("isAllowedAuthSubframeURL(%q) = false, want true", u)
		}
	}

	subBlocked := []string{
		"",
		"wails://localhost/wails/runtime?object=0&method=0",
		"file:///etc/passwd",
		"http://www.amazon.com/",
		"javascript:alert(1)",
	}
	for _, u := range subBlocked {
		if isAllowedAuthSubframeURL(u) {
			t.Fatalf("isAllowedAuthSubframeURL(%q) = true, want false", u)
		}
	}

	cbGood := "https://www.amazon.com/ap/maplanding?openid.oa2.authorization_code=AN_AUTH_CODE_123&openid.return_to=https%3A%2F%2Fwww.amazon.com%2Fap%2Fmaplanding"
	if got, ok := extractAuthCallbackURL("  " + cbGood + " "); !ok || got != cbGood {
		t.Fatalf("extractAuthCallbackURL valid = (%q, %v), want (%q, true)", got, ok, cbGood)
	}
	for _, bad := range []string{
		"https://www.amazon.com/ap/maplanding",
		"https://www.amazon.com/ap/signin?openid.oa2.authorization_code=AN_AUTH_CODE_123",
		"http://www.amazon.com/ap/maplanding?openid.oa2.authorization_code=AN_AUTH_CODE_123",
		"https://evil.com/ap/maplanding?openid.oa2.authorization_code=AN_AUTH_CODE_123",
		"wails://localhost/ap/maplanding?openid.oa2.authorization_code=AN_AUTH_CODE_123",
	} {
		if got, ok := extractAuthCallbackURL(bad); ok || got != "" {
			t.Fatalf("extractAuthCallbackURL(%q) = (%q, %v), want empty/false", bad, got, ok)
		}
	}

	if got := formatAuthOrigin("https://WWW.AMAZON.CO.UK/ap/signin?secret=123#frag"); got != "https://www.amazon.co.uk" {
		t.Fatalf("formatAuthOrigin = %q, want https://www.amazon.co.uk", got)
	}
	for _, emptyOrigin := range []string{"", "about:blank", "http://www.amazon.com/", "wails://localhost/"} {
		if got := formatAuthOrigin(emptyOrigin); got != "" {
			t.Fatalf("formatAuthOrigin(%q) = %q, want empty", emptyOrigin, got)
		}
	}
}
