# ADR 0002: Neon Glass Prism Visual Identity & Brand Tokens

- **Status:** Accepted
- **Date:** 2026-12-15
- **Owners:** Christopher Rueber (`@crueber`)

## Context

Audiliberate ships a native desktop window, GitHub repository assets, and a GitHub Pages site (`docs/`). Consistent brand assets, color tokens, typography, and clear-space rules ensure icons, screenshots, social preview cards, and web documentation stay cohesive without external font or CDN dependencies.

## Decision

Adopt the **Neon Glass Prism** dark-first visual identity across the desktop app, repository assets, and GitHub Pages site.

### Canonical Brand Assets

- **Raster icon master:** `desktop/build/appicon.png` (platform derivatives in `desktop/build/darwin/icons.icns`, `desktop/build/windows/icon.ico`, and `docs/assets/icon.png`).
- **Vector mark:** `assets/brand/icon.svg` (used as the crisp geometric prism/waveform mark source and favicon base).
- **Social card source:** `assets/social/card.svg`, rendered and compressed into `docs/assets/social-preview.png` via `make social-card`.

### Color Palette Tokens

Defined in `docs/site.css` (`:root`):

| Token | Hex | Usage |
| --- | --- | --- |
| `--bg` | `#080a10` | Primary canvas background |
| `--panel` | `#10141f` | Card and window surface |
| `--panel-2` | `#151b2b` | Elevated panel / toolbar surface |
| `--line` | `#232b40` | Hairline borders and dividers |
| `--text` | `#eef1f8` | Primary high-contrast body text |
| `--muted` | `#98a2ba` | Secondary labels and metadata |
| `--accent` | `#8fb8ff` | Primary cool blue interactive accent |
| `--accent-2` | `#6ee7b7` | Mint emerald confirmation / CTA gradient pair |
| `--indigo` | `#7c5cff` | Ambient prism glow / hero gradient stop |

### Typography

Zero external webfont requests (privacy-preserving offline-safe system stacks):

- **Sans:** `-apple-system, BlinkMacSystemFont, "SF Pro Display", "Segoe UI", Roboto, sans-serif`
- **Monospace:** `ui-monospace, SFMono-Regular, "SF Mono", Menlo, Consolas, monospace`

### Clear-Space & Legibility Rules

- Maintain at least **12.5% padding** (1/8 icon width) clear space around the Neon Glass Prism mark on dark surfaces (`#080a10` or `#10141f`).
- Do not place the prism mark over busy photography or low-contrast light backgrounds without a dark glass container.
- Keep primary text (`#eef1f8`) on `--bg`/`--panel` above WCAG AA contrast, and reserve `--accent-2` (`#6ee7b7`) + `--accent` (`#8fb8ff`) gradients with dark ink (`#09101c`) for primary CTAs.

## Consequences

- `make social-card` and `make site` keep GitHub Pages assets synchronized with the vector brand sources.
- Both desktop UI and static web pages remain 100% self-contained with zero third-party font or tracking requests.
