# Product checklist

What a shipped web surface must have. Applied to the Audiliberate GitHub Pages site (`docs/`) and repository surface (`README.md`).

- Check an item against the production surface (`https://crueber.github.io/audiliberate/`), not only the local build.
- Mark an item `N/A` with a written reason. An unchecked required item is a release blocker before declaring production verification complete.
- Legal text, the consent position, and the analytics choice are owner decisions (`@crueber`).
- Re-run the list for a new page, form, script, or dependency, not only at launch.

## Answers

| Question | Answer |
|---|---|
| Public origin | `https://crueber.github.io/audiliberate/` |
| Product in one sentence | Pure-Go desktop app and CLI that downloads, decrypts without re-encoding, and organizes your Audible library into lossless Author/Book M4B audiobooks. |
| Primary call to action | Download Latest Release (`https://github.com/crueber/audiliberate/releases/latest`) |
| Collects personal data, accounts or payments | No — static GitHub Pages documentation and download site with zero forms, accounts, cookies, analytics, or payments. |
| OIDC issuer(s); Passage is the reference | N/A on the static web surface (no user accounts); desktop/CLI authenticates directly with Amazon/Audible via PKCE in an isolated in-app webview. |
| Agent surfaces: API / MCP / CLI | CLI (`cmd/audiliberate`); MCP deferred (see `docs/DECISIONS/0001-architecture-and-auth.md`) |
| Privacy policy URL | none (`N/A — no collection`) |
| Terms URL | none (`N/A — no accounts, payments, or acceptable-use rules; MIT License`) |
| Owner who approves legal text (when published) | Christopher Rueber (`@crueber`) |
| Legal contact address (when published) | GitHub repository / `@crueber` (`N/A` while no privacy/terms pages are required) |
| Analytics provider and property | none |
| Consent regime (EEA/UK, US state, other) | none; essential only (zero cookies or client storage) |
| Cookie inventory owner | Christopher Rueber (`@crueber`) — zero cookies set or read |
| Spam protection in use | N/A — zero public forms or submission endpoints |
| Oldest supported browser and screen | Evergreen Chromium, Firefox, and Safari (plus WebKit2GTK 4.1 / WKWebView / WebView2 in desktop shell); `320 px` minimum mobile viewport width |
| Budgets: LCP / INP / CLS | `2.5 s` / `200 ms` / `0.1` |
| Accessibility target | WCAG 2.2 AA |

## Legal and trust

1. [x] **Privacy policy.** `N/A — no collection.` Static GitHub Pages site collects no personal data, has no accounts, takes no payments, runs no analytics, sets no cookies, and embeds no third-party scripts or frames.
2. [x] **Terms & conditions.** `N/A — no accounts, payments, or acceptable-use rules.` Software and site content are offered under the [MIT License](LICENSE).
3. [x] **Cookie consent banner.** `N/A — essential only (zero cookies, zero localStorage/sessionStorage, zero non-essential scripts).` Verified locally in Obscura; no banner required.
4. [x] **Analytics setup.** `N/A — no analytics provider or tracking tags configured.`

## Security

5. [x] **Remove frontend secrets.** Static `docs/` bundle contains only public HTML, CSS, icons, screenshots, and a small screenshot-switcher script (`docs/index.html`). Zero API keys, tokens, source maps, `.env` files, or secrets; desktop/CLI Audible PKCE tokens live locally in `0600` SQLite.
6. [ ] **Enforce HTTPS.** GitHub Pages serves `https://crueber.github.io/audiliberate/` over TLS 1.2+ with HTTP-to-HTTPS redirection and no mixed content.
   - **Post-deploy verification (`v1.0.1`):** Verify HTTP `301` redirect to HTTPS and HSTS response header against `https://crueber.github.io/audiliberate/`.

## Discoverability

7. [x] **Meta titles and descriptions.** `docs/index.html` sets `<title>` (`Audiliberate — Lossless Audible to M4B App & CLI`, 48 chars `<= 60`), `<meta name="description">` (154 chars), `<link rel="canonical" href="https://crueber.github.io/audiliberate/"/>`, and complete absolute Open Graph + Twitter tags. `docs/404.html` carries `<meta name="robots" content="noindex"/>`.
   - Verified in local Obscura DOM inspection; **re-verify production HTML after `v1.0.1` deploy**.
8. [x] **Social preview image.** `assets/brand/icon.svg` is the vector mark master; `assets/social/card.svg` is the vector card source; `scripts/render-social-card.py` (`make social-card`) renders `assets/social/card.png` (`1200x630`, `273,646` bytes) and `docs/assets/social-preview.png` (`1280x640`, `272,364` bytes), both `< 300 KB` with text inside safe margins. `og:image`, `og:image:width`, `og:image:height`, `og:image:alt`, `og:title`, `og:description`, `og:url`, and `twitter:card=summary_large_image` are set.
   - **Post-deploy verification (`v1.0.1`):** Check live URL with social card validators after deploy.
9. [x] **Favicon.** Derived from master icon via `scripts/render-social-card.py` and `assets/brand/icon.svg` with full-bleed dark squircle and zero transparent halo: `docs/favicon.svg` (`4,699` bytes), `docs/favicon.ico` (`7,857` bytes, `16x16` / `32x32` / `48x48`), `docs/apple-touch-icon.png` (`35,828` bytes, `180x180` opaque), and `docs/assets/icon-512.png` (`218,551` bytes, `512x512` `any maskable`) referenced in `docs/site.webmanifest` and `<head>`.
10. [x] **Sitemap and robots.txt.** `docs/sitemap.xml` lists canonical `https://crueber.github.io/audiliberate/`; `docs/robots.txt` allows crawling and points to `https://crueber.github.io/audiliberate/sitemap.xml`.

## Content and performance

11. [x] **Image alt text.** Every `<img>` in `docs/index.html` and `docs/404.html` includes descriptive `alt` text and explicit `width`/`height` attributes (`brokenCount: 0` verified locally via Obscura).
12. [x] **Image compression.** Measured asset weights in `docs/`:
    - `docs/assets/icon.png`: `79,566` bytes (`256x256` RGBA, displayed at `30x30` nav / `96x96` README)
    - `docs/assets/social-preview.png`: `272,364` bytes (`1280x640`)
    - `docs/assets/screenshot-library.png`: `248,417` bytes (`1280x820`, eager + `fetchpriority="high"`)
    - `docs/assets/screenshot-settings.png`: `251,795` bytes (`1280x820`, `loading="lazy"`)
    - Initial landing load weight (`index.html` + `site.css` + `icon.png` + `screenshot-library.png` + `favicon.svg`): `358,944` bytes (`350.5 KiB`); with lazy settings image: `610,739` bytes (`596.4 KiB`).
13. [ ] **Page load speed check.**
    - **Pending post-deploy production measurement (`v1.0.1`):** Run 3 cold-cached mobile Lighthouse runs and inspect CrUX/RUM field data against `https://crueber.github.io/audiliberate/` (budgets: Performance `>= 90`, LCP `<= 2.5 s`, INP `<= 200 ms`, CLS `<= 0.1`). Local Obscura layout checks are not a substitute for production Lighthouse/CrUX.
14. [x] **Color contrast fixes.** High-contrast dark palette (`#eef1f8` / `#98a2ba` on `#080a10` / `#10141f`), explicit `:focus-visible` outline (`2px solid var(--accent)`, `2px` offset) in `docs/site.css`, and non-color indicators on interactive tabs/FAQ items.
    - **Post-deploy verification (`v1.0.1`):** Run automated axe/Pa11y check against live URL.
15. [x] **Mobile responsiveness.** Verified locally via Obscura CDP against `docs/index.html` at `320x700` (`sw=320`, `overflow=false`), `390x844` (`sw=390`, `overflow=false`), `414x896` (`sw=414`, `overflow=false`), and `1280x720` (`sw=1280`, `overflow=false`), with `16px` body font size, `min-height: 44px` buttons/mobile touch targets, and `overflow-wrap: anywhere` on `.mono`.
    - **Post-deploy verification (`v1.0.1`):** Spot-check on a physical phone in portrait, landscape, and 200% zoom.
16. [x] **Custom 404 page.** Branded `docs/404.html` (`3,547` bytes) matching `site.css` layout with `<meta name="robots" content="noindex"/>` and links to Home (`./`), Latest Release, GitHub Source, FAQ (`./#faq`), and GitHub Issues. Verified locally in Obscura (`overflowX: false`, `brokenCount: 0`).
    - **Post-deploy verification (`v1.0.1`):** Confirm GitHub Pages returns HTTP `404` status on a missing URL.
17. [ ] **Broken link fixes.** Local relative assets and internal `#` anchors verified.
    - **Post-deploy verification (`v1.0.1`):** Crawl `https://crueber.github.io/audiliberate/` and verify all GitHub `main` links (`docs/ARCHITECTURE.md`, `docs/OPERATIONS.md`, `docs/DEVELOPMENT.md`, `docs/PACKAGING.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CHANGELOG.md`, `LICENSE`) resolve `200` after `v1.0.1` is published.

## Conversion and input

18. [x] **Form validation.** `N/A — static documentation and download site with zero forms or user-input fields.`
19. [x] **Spam protection.** `N/A — zero public forms or submission endpoints.`
20. [x] **Single clear CTA.** Primary CTA (`Download Latest Release` -> `https://github.com/crueber/audiliberate/releases/latest`) appears consistently in the sticky header, hero primary button, and footer.

## Verify

- **2026-12-15 (local pre-deploy checks via Obscura & Pillow 13.0.0):**
  - `python3 scripts/render-social-card.py` generated/optimized favicons, `icon.png` (`79,566` B), `social-preview.png` (`272,364` B), and `assets/social/card.png` (`273,646` B).
  - Obscura `fetch` and CDP viewport checks verified `docs/index.html` and `docs/404.html` (`brokenCount: 0`, `overflow: false` at `320px`, `390px`, `414px`, `1280px`, `bodyFontSize: 16px`, interactive screenshot tab switching verified).
  - **Production verification (`v1.0.1`):** Re-verify items `6`, `13`, `16` (HTTP 404 status), and `17` against `https://crueber.github.io/audiliberate/` immediately after `v1.0.1` release/Pages deploy and record Lighthouse scores + commit hash here.

## Launch gate

- Every static/discoverability/asset item is verified locally; `N/A` items have written reasons; `README.md` leads with the current icon and screenshots; `docs/index.html` and `README.md` match the v1.0.x in-app sign-in window and `CGO_ENABLED=0` test flow.
- Items `6` (live HTTPS/HSTS check), `13` (3x production mobile Lighthouse + CrUX), `16` (live HTTP 404 status), and `17` (post-publish link crawl) remain open until `v1.0.1` is published to GitHub and GitHub Pages builds.
