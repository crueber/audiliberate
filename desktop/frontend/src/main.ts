import {Clipboard, Events} from "@wailsio/runtime";
import {AppService, SystemService} from "../bindings/audiliberate/desktop";

interface UpdateInfo {
    currentVersion: string;
    latestVersion?: string;
    releaseUrl?: string;
    assetName?: string;
    assetUrl?: string;
    assetSize?: number;
    checksumsUrl?: string;
    canAutoUpdate: boolean;
    autoUpdateDisabled?: string;
    available: boolean;
    isDevBuild?: boolean;
    checked: boolean;
    error?: string;
}

interface UpdateProgress {
    phase: string;
    bytesDone: number;
    bytesTotal: number;
    message?: string;
}

interface AppState {
    dbPath: string;
    authOk: boolean;
    authName: string;
    marketplace: string;
    libraryDir: string;
    workDir: string;
    prefer: string;
    naming: string;
    keepSource: boolean;
    recentLimit: number;
    running: boolean;
    activeStage: string;
    bookCount: number;
    lastSync: string;
    fullSynced: boolean;
    lastFullSync?: string;
    logs: string[] | null;
    lastError: string;
    firstRun: boolean;
    inAppLoginSupported: boolean;
    checkUpdates: boolean;
    update?: UpdateInfo;
    notice: string;
}

interface BookRow {
    asin: string;
    title: string;
    author: string;
    narrator?: string;
    series?: string;
    runtimeMin: number;
    purchaseDate?: string;
    dateAdded?: string;
    coverUrl?: string;
    delivery: string;
    status: string;
    stagedSourcePath?: string;
    stagedM4BPath?: string;
    outputPath?: string;
    error?: string;
    duration?: number;
    chapters?: number;
    bytes?: number;
    hasCover?: boolean;
    hasPdf?: boolean;
    outputPdfPath?: string;
}

interface SyncResult {
    fetched: number;
    new: number;
    full: boolean;
}

interface StageSummary {
    stage: string;
    done: number;
    skipped: number;
    failed: number;
    error?: string;
}

interface StageProgress {
    stage: string;
    current: number;
    total: number;
    asin: string;
    title: string;
    bytesDone: number;
    bytesTotal: number;
}

let state: AppState | null = null;
let books: BookRow[] = [];
let selected = new Set<string>();
let scope: "recent" | "all" = "recent";
let currentView: "books" | "settings" = "books";
let logExpanded = false;
let syncing = false;
let loginURL = "";
let inAppSwitchToBrowser = false;
let latestUpdate: UpdateInfo | null = null;
let updateDismissed = false;
let updateInstalling = false;

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

function errorText(err: unknown): string {
    const text = err instanceof Error ? err.message : String(err);
    return text.replace(/^Error:\s*/i, "").trim();
}

function setText(id: string, text: string) {
    const el = document.getElementById(id);
    if (el) el.textContent = text;
}

function formatVersionTag(raw?: string): string {
    const s = (raw || "").trim();
    if (!s) return "";
    return s.startsWith("v") || s.startsWith("V") ? `v${s.slice(1)}` : `v${s}`;
}

function renderUpdate(info?: UpdateInfo | null) {
    if (!info) return;
    latestUpdate = info;
    const banner = $("update-banner");
    const installBtn = $<HTMLButtonElement>("update-install-btn");
    const downloadBtn = $<HTMLButtonElement>("update-download-btn");
    const dismissBtn = $<HTMLButtonElement>("update-dismiss-btn");
    const cur = formatVersionTag(info.currentVersion);
    if (info.available && !updateDismissed) {
        const latest = info.latestVersion || "a newer release";
        let summary = `Update available: ${latest} (running ${cur || "current build"})`;
        if (info.canAutoUpdate) {
            installBtn.hidden = false;
            installBtn.disabled = updateInstalling;
            installBtn.textContent = updateInstalling ? "Updating…" : "Update & Restart";
            downloadBtn.className = "btn btn-ghost btn-sm";
            downloadBtn.textContent = "Release notes";
        } else {
            installBtn.hidden = true;
            downloadBtn.className = "btn btn-primary btn-sm";
            downloadBtn.textContent = "Download";
            if (info.autoUpdateDisabled) {
                summary += ` · ${info.autoUpdateDisabled}`;
            }
        }
        dismissBtn.hidden = updateInstalling;
        setText("update-banner-text", summary);
        banner.hidden = false;
    } else if (!updateInstalling) {
        banner.hidden = true;
    }

    if (info.error) {
        setText("update-status", info.error);
    } else if (info.available) {
        const note = !info.canAutoUpdate && info.autoUpdateDisabled ? ` (${info.autoUpdateDisabled})` : "";
        setText("update-status", `Update available: ${info.latestVersion}${note}`);
    } else if (info.checked) {
        if (info.isDevBuild && info.latestVersion) {
            setText("update-status", `Latest release: ${info.latestVersion} (dev build)`);
        } else if (info.latestVersion) {
            setText("update-status", `Up to date (${cur || info.latestVersion})`);
        } else {
            setText("update-status", "No published releases found.");
        }
    }
}

function renderUpdateProgress(p?: UpdateProgress | null) {
    if (!p) return;
    $("update-banner").hidden = false;
    $("update-progress-wrap").hidden = false;
    const bar = $("update-progress-bar");
    switch (p.phase) {
        case "checksums":
            bar.style.width = "0%";
            setText("update-progress-detail", p.message || "Fetching SHA256SUMS…");
            break;
        case "downloading":
            if (p.bytesTotal > 0) {
                const ratio = Math.min(1, Math.max(0, p.bytesDone / p.bytesTotal));
                const pct = Math.round(ratio * 100);
                bar.style.width = `${pct}%`;
                setText("update-progress-detail", `${formatBytesMB(p.bytesDone)} / ${formatBytesMB(p.bytesTotal)} (${pct}%)`);
            } else {
                setText("update-progress-detail", `${formatBytesMB(p.bytesDone)} downloaded…`);
            }
            break;
        case "verifying":
            bar.style.width = "100%";
            setText("update-progress-detail", p.message || "Verifying SHA-256 checksum…");
            break;
        case "installing":
        case "restarting":
            bar.style.width = "100%";
            setText("update-progress-detail", p.message || "Installing update…");
            break;
        case "error":
            setText("update-progress-detail", p.message || "Update failed.");
            break;
    }
}

function showError(msg: string) {
    const el = $("app-error");
    el.textContent = msg;
    el.hidden = !msg;
}

function logLine(line: string) {
    const pre = $("log");
    pre.textContent = (pre.textContent ?? "") + line + "\n";
    const lines = pre.textContent.split("\n");
    if (lines.length > 600) pre.textContent = lines.slice(-600).join("\n");
    pre.scrollTop = pre.scrollHeight;
    setText("log-latest", line);
}

function formatRuntime(mins: number): string {
    if (!mins || mins <= 0) return "";
    const h = Math.floor(mins / 60);
    const m = mins % 60;
    return h > 0 ? `${h}h ${m}m` : `${m}m`;
}

function formatShortDate(raw?: string): string {
    if (!raw) return "";
    const d = new Date(raw);
    if (Number.isNaN(d.getTime())) return "";
    return d.toLocaleDateString(undefined, {month: "short", day: "numeric", year: "numeric"});
}

function formatBytesMB(bytes: number): string {
    return (bytes / (1024 * 1024)).toFixed(1) + " MB";
}

const ALLOWED_STATUS_CLASSES = new Set(["new", "downloaded", "converted", "done", "failed", "missing"]);

function safeCoverURL(raw?: string): string {
    if (!raw) return "";
    try {
        const u = new URL(raw);
        return u.protocol === "https:" ? u.toString() : "";
    } catch {
        return "";
    }
}

function statusLabel(status: string): string {
    switch (status) {
        case "new": return "Ready";
        case "downloaded": return "Downloaded";
        case "converted": return "Converted";
        case "done": return "Moved";
        case "failed": return "Failed";
        case "missing": return "Missing";
        default: return status || "Ready";
    }
}

function canDownload(b: BookRow): boolean {
    return b.status === "new" || b.status === "failed" || b.status === "missing" || b.status === "";
}

function canConvert(b: BookRow): boolean {
    return b.status === "downloaded" || (b.status === "failed" && !!b.stagedSourcePath);
}

function canDownloadOrConvert(b: BookRow): boolean {
    return canDownload(b) || canConvert(b);
}

function needsDownload(b: BookRow): boolean {
    return !canConvert(b) && canDownload(b);
}

function canMove(b: BookRow): boolean {
    return b.status === "converted" || (b.status === "failed" && !!b.stagedM4BPath);
}

function canReset(b: BookRow): boolean {
    return b.status !== "new" && b.status !== "";
}

function eligibleASINs(pred: (b: BookRow) => boolean): string[] {
    const byASIN = new Map(books.map((b) => [b.asin, b]));
    const out: string[] = [];
    for (const asin of selected) {
        const b = byASIN.get(asin);
        if (b && pred(b)) out.push(asin);
    }
    return out;
}

function updateActionBar() {
    const busy = !!state?.running;
    const authOK = !!state?.authOk;

    const byASIN = new Map(books.map((b) => [b.asin, b]));
    const dc = eligibleASINs(canDownloadOrConvert);
    const mv = eligibleASINs(canMove);
    const rs = eligibleASINs(canReset);
    const dcNeedsAuth = dc.some((asin) => {
        const b = byASIN.get(asin);
        return b ? needsDownload(b) : false;
    });

    setText("selected-count", `${selected.size} selected`);
    setText("count-download-convert", String(dc.length));
    setText("count-move", String(mv.length));

    ($<HTMLButtonElement>("btn-download-convert")).disabled = busy || dc.length === 0 || (dcNeedsAuth && !authOK);
    ($<HTMLButtonElement>("btn-move")).disabled = busy || mv.length === 0;
    ($<HTMLButtonElement>("select-all")).disabled = busy || books.length === 0;
    ($<HTMLButtonElement>("clear-selection")).disabled = busy || selected.size === 0;
    const resetBtn = $<HTMLButtonElement>("btn-reset");
    resetBtn.disabled = busy || rs.length === 0;
    resetBtn.textContent = rs.length > 0 ? `Reset (${rs.length})` : "Reset";

    $("progress-row").hidden = !busy;
}

function renderState() {
    if (!state) return;

    const chip = $("account-btn");
    chip.textContent = state.authOk ? (state.authName || "Connected") : "Sign in";
    chip.classList.toggle("is-ok", state.authOk);

    setText("dest-dir-label", state.libraryDir || "~/Audiobooks");
    setText("welcome-library", state.libraryDir || "~/Audiobooks");
    setText("settings-db", state.dbPath);
    setText("settings-auth", state.authOk ? (state.authName || "Connected") : "Not connected");

    ($<HTMLButtonElement>("refresh-books")).disabled = state.running || syncing || !state.authOk;
    ($<HTMLButtonElement>("sync-all")).disabled = state.running || syncing || !state.authOk;
    ($<HTMLButtonElement>("empty-refresh")).disabled = state.running || syncing || !state.authOk;

    const scopeAll = $("scope-all");
    if (syncing && scope === "all") {
        scopeAll.textContent = "All Books (syncing…)";
    } else if (state.fullSynced && state.bookCount > 0) {
        scopeAll.textContent = `All Books (${state.bookCount})`;
    } else {
        scopeAll.textContent = "All Books";
    }

    $<HTMLInputElement>("set-library").value = state.libraryDir;
    $<HTMLInputElement>("set-work").value = state.workDir;
    $<HTMLSelectElement>("set-prefer").value = state.prefer || "best";
    $<HTMLSelectElement>("set-marketplace").value = state.marketplace || "us";
    $<HTMLSelectElement>("welcome-marketplace").value = state.marketplace || "us";
    $<HTMLInputElement>("set-naming").value = state.naming || "";
    $<HTMLInputElement>("set-keep-source").checked = !!state.keepSource;
    $<HTMLInputElement>("set-check-updates").checked = !!state.checkUpdates;
    if (state.update) {
        renderUpdate(state.update);
    }
    void refreshNamingPreview();

    const notice = $("app-notice");
    notice.textContent = state.notice || "";
    notice.hidden = !state.notice;
    $("welcome-notice").hidden = !state.notice;
    setText("welcome-notice", state.notice || "");

    if (state.logs && state.logs.length) {
        const pre = $("log");
        pre.textContent = state.logs.join("\n") + "\n";
        pre.scrollTop = pre.scrollHeight;
        setText("log-latest", state.logs[state.logs.length - 1]);
    }

    updateActionBar();
}

function renderBooks() {
    const list = $("books-list");
    const empty = $("books-empty");
    list.innerHTML = "";

    const validASINs = new Set(books.map((b) => b.asin));
    for (const asin of [...selected]) {
        if (!validASINs.has(asin)) selected.delete(asin);
    }

    if (!books.length) {
        empty.hidden = false;
        const query = ($<HTMLInputElement>("search").value || "").trim();
        if (query) {
            setText("empty-title", "No matching books.");
            setText("empty-sub", "Try clearing your search filter or switch to All Books.");
            $("empty-refresh").hidden = true;
        } else {
            setText("empty-title", "No books loaded yet.");
            setText(
                "empty-sub",
                scope === "all"
                    ? "Click Refresh to load your full Audible library."
                    : "Click Refresh to fetch the last 20 books added to your Audible account.",
            );
            $("empty-refresh").hidden = !state?.authOk;
        }
        updateActionBar();
        return;
    }

    empty.hidden = true;
    const frag = document.createDocumentFragment();

    for (const b of books) {
        const row = document.createElement("div");
        row.className = "book-row";
        if (selected.has(b.asin)) row.classList.add("is-selected");
        row.dataset.asin = b.asin;

        const toggle = () => {
            if (selected.has(b.asin)) selected.delete(b.asin);
            else selected.add(b.asin);
            row.classList.toggle("is-selected", selected.has(b.asin));
            cb.checked = selected.has(b.asin);
            updateActionBar();
        };

        row.addEventListener("click", toggle);

        const cb = document.createElement("input");
        cb.type = "checkbox";
        cb.className = "book-check";
        cb.checked = selected.has(b.asin);
        cb.setAttribute("aria-label", `Select ${b.title}`);
        cb.addEventListener("click", (ev) => {
            ev.stopPropagation();
            if (cb.checked) selected.add(b.asin);
            else selected.delete(b.asin);
            row.classList.toggle("is-selected", cb.checked);
            updateActionBar();
        });
        row.appendChild(cb);

        const cover = document.createElement("div");
        cover.className = "book-cover";
        const coverURL = safeCoverURL(b.coverUrl);
        if (coverURL) {
            const img = document.createElement("img");
            img.src = coverURL;
            img.alt = "";
            img.loading = "lazy";
            img.referrerPolicy = "no-referrer";
            img.addEventListener("error", () => {
                cover.innerHTML = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20"/><path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2Z"/></svg>`;
            });
            cover.appendChild(img);
        } else {
            cover.innerHTML = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6"><path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20"/><path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2Z"/></svg>`;
        }
        row.appendChild(cover);

        const info = document.createElement("div");
        info.className = "book-info";

        const titleLine = document.createElement("div");
        titleLine.className = "book-title-line";
        const title = document.createElement("span");
        title.className = "book-title";
        title.textContent = b.title || b.asin;
        titleLine.appendChild(title);
        if (b.delivery === "MultiPartBook") {
            const mp = document.createElement("span");
            mp.className = "badge multipart";
            mp.textContent = "multipart";
            titleLine.appendChild(mp);
        }
        if (b.hasPdf) {
            const pdf = document.createElement("span");
            pdf.className = "badge pdf";
            pdf.textContent = "PDF";
            pdf.title = b.outputPdfPath ? `Companion PDF saved: ${b.outputPdfPath}` : "Includes companion PDF";
            titleLine.appendChild(pdf);
        }
        info.appendChild(titleLine);

        const meta = document.createElement("div");
        meta.className = "book-meta";
        const parts: string[] = [];
        parts.push(b.author || "Unknown Author");
        if (b.series) parts.push(b.series);
        const rt = formatRuntime(b.runtimeMin);
        if (rt) parts.push(rt);
        const added = formatShortDate(b.dateAdded || b.purchaseDate);
        if (added) parts.push(`Added ${added}`);
        meta.textContent = parts.join(" · ");
        info.appendChild(meta);

        if (b.status === "failed" && b.error) {
            const err = document.createElement("div");
            err.className = "book-error";
            err.textContent = b.error;
            info.appendChild(err);
        }
        row.appendChild(info);

        const right = document.createElement("div");
        right.className = "book-right";
        const badge = document.createElement("span");
        const statusCls = ALLOWED_STATUS_CLASSES.has(b.status) ? b.status : "new";
        badge.className = "badge " + statusCls;
        badge.textContent = statusLabel(b.status);
        right.appendChild(badge);

        if (b.outputPath) {
            const openBtn = document.createElement("button");
            openBtn.className = "mini";
            openBtn.type = "button";
            openBtn.textContent = "Open";
            openBtn.addEventListener("click", (ev) => {
                ev.stopPropagation();
                AppService.Reveal(b.outputPath!).catch((e) => showError(errorText(e)));
            });
            right.appendChild(openBtn);
        }
        if (canReset(b)) {
            const resetBtn = document.createElement("button");
            resetBtn.className = "mini";
            resetBtn.type = "button";
            resetBtn.textContent = "Reset";
            resetBtn.title = "Clear staging and reset status to Ready (keeps existing library file until replaced on Move)";
            resetBtn.disabled = !!state?.running;
            resetBtn.addEventListener("click", async (ev) => {
                ev.stopPropagation();
                showError("");
                resetBtn.disabled = true;
                try {
                    await AppService.ResetBooks([b.asin]);
                    selected.add(b.asin);
                    await loadBooks();
                    await refreshState();
                } catch (err) {
                    resetBtn.disabled = false;
                    showError(errorText(err));
                }
            });
            right.appendChild(resetBtn);
        }
        row.appendChild(right);

        frag.appendChild(row);
    }

    list.appendChild(frag);
    updateActionBar();
}

async function refreshState() {
    try {
        state = await AppService.State() as AppState;
        renderState();
    } catch (err) {
        showError(errorText(err));
    }
}

async function loadBooks() {
    try {
        const limit = scope === "recent" ? (state?.recentLimit || 20) : 0;
        const search = ($<HTMLInputElement>("search").value || "").trim();
        books = (await AppService.ListBooks(limit, search) as BookRow[] | null) || [];
        renderBooks();
    } catch (err) {
        showError(errorText(err));
        books = [];
        renderBooks();
    }
}

async function syncLibrary(full: boolean): Promise<SyncResult | null> {
    if (syncing) return null;
    showError("");
    syncing = true;
    const refreshBtn = $<HTMLButtonElement>("refresh-books");
    const syncAllBtn = $<HTMLButtonElement>("sync-all");
    refreshBtn.disabled = true;
    refreshBtn.textContent = full ? "Syncing all…" : "Refreshing…";
    syncAllBtn.disabled = true;
    if (full) {
        syncAllBtn.textContent = "Syncing full library…";
    }
    renderState();
    try {
        const res = (full ? await AppService.SyncAll() : await AppService.SyncRecent()) as SyncResult;
        logLine(full
            ? `full sync: ${res.fetched} fetched, ${res.new} new`
            : `refreshed recent books: ${res.fetched} fetched, ${res.new} new`);
        await refreshState();
        await loadBooks();
        return res;
    } catch (err) {
        showError(errorText(err));
        return null;
    } finally {
        syncing = false;
        refreshBtn.textContent = "Refresh";
        syncAllBtn.textContent = "Sync full library";
        if (state) {
            renderState();
        } else {
            refreshBtn.disabled = true;
            syncAllBtn.disabled = true;
            $<HTMLButtonElement>("empty-refresh").disabled = true;
        }
    }
}

async function refreshFromAudible() {
    await syncLibrary(scope === "all");
}

async function refreshNamingPreview() {
    try {
        const tmpl = $<HTMLInputElement>("set-naming").value;
        const preview = await AppService.PreviewNaming("Brandon Sanderson", "Mistborn", "Mistborn", "1", tmpl);
        setText("naming-preview", preview);
    } catch {
        // ignore
    }
}

function navigate(view: "books" | "settings") {
    currentView = view;
    $("view-books").hidden = view !== "books";
    $("view-settings").hidden = view !== "settings";
    $("nav-settings").classList.toggle("btn-primary", view === "settings");
    $("nav-settings").classList.toggle("btn-ghost", view !== "settings");
    if (view === "settings") void refreshNamingPreview();
}

// --- Welcome / Sign-in ----------------------------------------------------

function showWelcome(mode: "first-run" | "reauth") {
    inAppSwitchToBrowser = false;
    setWelcomeStep("start");
    setWelcomeStatus("");
    $<HTMLButtonElement>("welcome-signin").disabled = false;
    $<HTMLButtonElement>("welcome-finish").disabled = false;
    $<HTMLButtonElement>("welcome-sync").disabled = false;
    $<HTMLTextAreaElement>("welcome-response").value = "";
    $("welcome-close").hidden = mode === "first-run";
    const supportsInApp = !!state?.inAppLoginSupported;
    $("welcome-signin-browser").hidden = !supportsInApp;
    setText(
        "welcome-signin-hint",
        supportsInApp
            ? "Opens a private Amazon sign-in window inside Audiliberate. Session cookies are cleared as soon as sign-in finishes."
            : "A browser window opens on Amazon. Nothing downloads until you pick books.",
    );
    setText("welcome-title", mode === "first-run"
        ? "Your Audible books, converted to M4B."
        : "Reconnect your Audible account");
    if (state) {
        setText("welcome-library", state.libraryDir || "~/Audiobooks");
        setText("welcome-notice", state.notice || "");
        $("welcome-notice").hidden = !state.notice;
    }
    $("welcome").hidden = false;
    ($(".app-shell") as HTMLElement).hidden = true;
    $<HTMLButtonElement>("welcome-signin").focus();
}

function hideWelcome() {
    $("welcome").hidden = true;
    ($(".app-shell") as HTMLElement).hidden = false;
}

function setWelcomeStep(step: "start" | "inapp" | "paste" | "done") {
    $("welcome-step-start").hidden = step !== "start";
    $("welcome-step-inapp").hidden = step !== "inapp";
    $("welcome-step-paste").hidden = step !== "paste";
    $("welcome-step-done").hidden = step !== "done";
}

function setWelcomeStatus(message: string, kind: "error" | "ok" | "busy" = "error") {
    const el = $("welcome-status");
    el.textContent = message;
    el.classList.toggle("is-error", !!message && kind === "error");
    el.classList.toggle("is-ok", !!message && kind === "ok");
    el.classList.toggle("is-busy", !!message && kind === "busy");
    el.hidden = !message;
}

function looksLikeMaplanding(text: string): boolean {
    return /maplanding/i.test(text || "");
}

function hasAuthorizationCode(text: string): boolean {
    return /openid\.oa2\.authorization_code=/i.test(text || "");
}

function signInURLProblem(raw: string): string {
    const text = (raw || "").trim();
    if (!text) return "Paste the address-bar URL from the Amazon page first.";
    if (!looksLikeMaplanding(text)) {
        return "That doesn't look like the Amazon sign-in page. Copy the amazon.com/ap/maplanding URL.";
    }
    if (!hasAuthorizationCode(text)) {
        return "That sign-in link has expired or was already used. Choose Start over and try again.";
    }
    return "";
}

async function prefillFromClipboard() {
    const field = $<HTMLTextAreaElement>("welcome-response");
    if (field.value.trim()) return;
    try {
        const text = await Clipboard.Text();
        if (!looksLikeMaplanding(text) || !hasAuthorizationCode(text)) return;
        field.value = text.trim();
        setWelcomeStatus("Filled in from your clipboard. Press Finish sign-in.", "ok");
    } catch {
        // ignore
    }
}

async function startExternalSignIn() {
    const button = $<HTMLButtonElement>("welcome-signin");
    const marketplace = $<HTMLSelectElement>("welcome-marketplace").value || state?.marketplace || "us";
    button.disabled = true;
    setWelcomeStatus("");
    try {
        loginURL = await AppService.StartLogin(marketplace);
        setText("welcome-url-text", loginURL);
        ($("welcome-url") as HTMLAnchorElement).href = loginURL;
        setWelcomeStep("paste");
        await prefillFromClipboard();
        const fromClipboard = $<HTMLTextAreaElement>("welcome-response").value.trim() !== "";
        try {
            await AppService.OpenURL(loginURL);
            setWelcomeStatus(
                fromClipboard
                    ? "Filled in from your clipboard. Press Finish sign-in."
                    : "A browser window opened. Sign in there, then paste the final URL below.",
                "ok",
            );
        } catch {
            setWelcomeStatus("Couldn't open your browser automatically. Copy the address below into any browser.", "error");
        }
    } catch (err) {
        setWelcomeStatus("Couldn't start sign-in: " + errorText(err), "error");
        button.disabled = false;
    }
}

async function startInAppSignIn() {
    if (!state?.inAppLoginSupported) {
        await startExternalSignIn();
        return;
    }
    const button = $<HTMLButtonElement>("welcome-signin");
    const marketplace = $<HTMLSelectElement>("welcome-marketplace").value || state?.marketplace || "us";
    button.disabled = true;
    inAppSwitchToBrowser = false;
    setWelcomeStep("inapp");
    setWelcomeStatus("Waiting for Amazon sign-in…", "busy");
    try {
        const name = await AppService.SignInInApp(marketplace);
        setWelcomeStatus("");
        setText("welcome-name", name || "your account");
        setWelcomeStep("done");
        await refreshState();
        await loadBooks();
        $<HTMLButtonElement>("welcome-sync").focus();
    } catch (err) {
        const msg = errorText(err);
        if (inAppSwitchToBrowser) {
            inAppSwitchToBrowser = false;
            return;
        }
        setWelcomeStep("start");
        button.disabled = false;
        if (/cancel/i.test(msg)) {
            setWelcomeStatus("Sign-in cancelled.", "ok");
        } else {
            setWelcomeStatus(msg || "Sign-in did not complete. You can try again or use your default browser.", "error");
        }
    }
}

async function finishWelcomeSignIn() {
    const field = $<HTMLTextAreaElement>("welcome-response");
    const raw = field.value.trim();
    const problem = signInURLProblem(raw);
    if (problem) {
        setWelcomeStatus(problem, "error");
        field.focus();
        return;
    }
    const button = $<HTMLButtonElement>("welcome-finish");
    button.disabled = true;
    setWelcomeStatus("Talking to Amazon…", "busy");
    try {
        const marketplace = $<HTMLSelectElement>("welcome-marketplace").value || state?.marketplace || "us";
        const name = await AppService.FinishLogin(raw, marketplace);
        field.value = "";
        setWelcomeStatus("");
        setText("welcome-name", name || "your account");
        setWelcomeStep("done");
        await refreshState();
        await loadBooks();
        $<HTMLButtonElement>("welcome-sync").focus();
    } catch (err) {
        setWelcomeStatus(errorText(err), "error");
    } finally {
        button.disabled = false;
    }
}

async function completeWelcome() {
    await refreshState();
    await loadBooks();
    hideWelcome();
    navigate("books");
}

async function syncFromWelcome() {
    const button = $<HTMLButtonElement>("welcome-sync");
    button.disabled = true;
    setText("welcome-sync-status", "Loading your recent 20 books…");
    $("welcome-sync-status").hidden = false;
    $("welcome-sync-status").className = "welcome-status is-busy";
    try {
        const res = await AppService.SyncRecent() as SyncResult;
        logLine(`loaded recent books: ${res.fetched} fetched, ${res.new} new`);
        await completeWelcome();
    } catch (err) {
        setText("welcome-sync-status", "Couldn't load books yet: " + errorText(err));
        $("welcome-sync-status").className = "welcome-status is-error";
        button.disabled = false;
    }
}

// --- Boot -----------------------------------------------------------------

async function boot() {
    try {
        const info = await SystemService.Info();
        setText("version", `v${info.version}`);
    } catch {
        // ignore
    }

    await refreshState();
    await loadBooks();

    $("scope-recent").addEventListener("click", () => {
        scope = "recent";
        $("scope-recent").classList.add("is-active");
        $("scope-all").classList.remove("is-active");
        renderState();
        void loadBooks();
    });
    $("scope-all").addEventListener("click", async () => {
        scope = "all";
        $("scope-all").classList.add("is-active");
        $("scope-recent").classList.remove("is-active");
        renderState();
        await loadBooks();
        if (state?.authOk && !state?.fullSynced && !syncing) {
            await syncLibrary(true);
        }
    });

    $("search").addEventListener("input", () => void loadBooks());
    $("refresh-books").addEventListener("click", refreshFromAudible);
    $("empty-refresh").addEventListener("click", refreshFromAudible);
    $("account-btn").addEventListener("click", () => showWelcome("reauth"));
    $("nav-settings").addEventListener("click", () => navigate(currentView === "settings" ? "books" : "settings"));
    $("back-to-books").addEventListener("click", () => navigate("books"));

    $("select-all").addEventListener("click", () => {
        for (const b of books) selected.add(b.asin);
        renderBooks();
    });
    $("clear-selection").addEventListener("click", () => {
        selected.clear();
        renderBooks();
    });

    $("btn-download-convert").addEventListener("click", async () => {
        showError("");
        const asins = eligibleASINs(canDownloadOrConvert);
        if (!asins.length) return;
        try {
            await AppService.DownloadAndConvertBooks(asins);
        } catch (err) {
            showError(errorText(err));
        }
    });
    $("btn-move").addEventListener("click", async () => {
        showError("");
        const asins = eligibleASINs(canMove);
        if (!asins.length) return;
        try {
            await AppService.MoveBooks(asins, state?.libraryDir || "");
        } catch (err) {
            showError(errorText(err));
        }
    });
    $("btn-choose-dest").addEventListener("click", async () => {
        try {
            const path = await AppService.ChooseLibraryDir();
            if (path) {
                await refreshState();
            }
        } catch (err) {
            showError(errorText(err));
        }
    });
    $("btn-stop").addEventListener("click", () => {
        AppService.Stop().catch((e) => showError(errorText(e)));
    });
    $("btn-reset").addEventListener("click", async () => {
        showError("");
        const asins = eligibleASINs(canReset);
        if (!asins.length) return;
        const btn = $<HTMLButtonElement>("btn-reset");
        btn.disabled = true;
        try {
            await AppService.ResetBooks(asins);
            for (const asin of asins) selected.add(asin);
            await loadBooks();
            await refreshState();
        } catch (err) {
            showError(errorText(err));
        } finally {
            updateActionBar();
        }
    });

    const toggleLog = () => {
        logExpanded = !logExpanded;
        $("log").hidden = !logExpanded;
        $("log-toggle").setAttribute("aria-expanded", String(logExpanded));
        setText("log-expand-btn", logExpanded ? "Hide log" : "Show log");
    };
    $("log-toggle").addEventListener("click", toggleLog);
    $("log-expand-btn").addEventListener("click", toggleLog);
    $("clear-log").addEventListener("click", () => {
        $("log").textContent = "";
        setText("log-latest", "Log cleared.");
    });

    // Welcome listeners
    $("welcome-signin").addEventListener("click", () => void startInAppSignIn());
    $("welcome-signin-browser").addEventListener("click", () => void startExternalSignIn());
    $("welcome-cancel-inapp").addEventListener("click", () => {
        void AppService.CancelLogin().catch(() => {});
    });
    $("welcome-switch-browser").addEventListener("click", async () => {
        inAppSwitchToBrowser = true;
        await AppService.CancelLogin().catch(() => {});
        await startExternalSignIn();
    });
    $("welcome-finish").addEventListener("click", finishWelcomeSignIn);
    $("welcome-restart").addEventListener("click", () => {
        $<HTMLTextAreaElement>("welcome-response").value = "";
        setWelcomeStatus("Getting a fresh Amazon sign-in link…", "busy");
        void startExternalSignIn();
    });
    $("welcome-sync").addEventListener("click", syncFromWelcome);
    $("welcome-skip").addEventListener("click", completeWelcome);
    $("welcome-close").addEventListener("click", () => {
        void AppService.CancelLogin().catch(() => {});
        hideWelcome();
    });
    $("welcome-url").addEventListener("click", (ev) => {
        ev.preventDefault();
        if (loginURL) {
            AppService.OpenURL(loginURL).catch(() => {
                setWelcomeStatus("Couldn't open your browser. Copy the address below into any browser.", "error");
            });
        }
    });
    $("welcome-response").addEventListener("keydown", (ev) => {
        const key = ev as KeyboardEvent;
        if (key.key === "Enter" && !key.shiftKey) {
            ev.preventDefault();
            void finishWelcomeSignIn();
        }
    });
    $("welcome-import").addEventListener("click", async () => {
        const path = await AppService.ChooseAuthFile();
        if (!path) return;
        try {
            const marketplace = $<HTMLSelectElement>("welcome-marketplace").value || "us";
            const name = await AppService.ImportAuth(path, marketplace);
            setText("welcome-name", name || "your account");
            setWelcomeStep("done");
            await refreshState();
            await loadBooks();
        } catch (err) {
            setWelcomeStatus("Couldn't import that file: " + errorText(err), "error");
        }
    });

    // Settings listeners
    $("settings-signin").addEventListener("click", () => showWelcome("reauth"));
    $("import-auth").addEventListener("click", async () => {
        const path = await AppService.ChooseAuthFile();
        if (!path) return;
        try {
            const name = await AppService.ImportAuth(path, $<HTMLSelectElement>("set-marketplace").value);
            setText("settings-status", "Imported: " + (name || "connected"));
            await refreshState();
            await loadBooks();
        } catch (err) {
            setText("settings-status", errorText(err));
        }
    });
    $("sync-all").addEventListener("click", async () => {
        const res = await syncLibrary(true);
        if (res) {
            setText("settings-status", `Full sync: ${res.fetched} fetched, ${res.new} new.`);
        }
    });
    $("browse-library").addEventListener("click", async () => {
        const path = await AppService.ChooseLibraryDir();
        if (path) {
            $<HTMLInputElement>("set-library").value = path;
            await refreshState();
        }
    });
    $("browse-work").addEventListener("click", async () => {
        const path = await AppService.ChooseWorkDir();
        if (path) {
            $<HTMLInputElement>("set-work").value = path;
            await refreshState();
        }
    });
    $("set-naming").addEventListener("input", () => void refreshNamingPreview());
    $("settings-form").addEventListener("submit", async (ev) => {
        ev.preventDefault();
        try {
            await AppService.SaveSettings(
                $<HTMLInputElement>("set-library").value,
                $<HTMLInputElement>("set-work").value,
                $<HTMLSelectElement>("set-prefer").value,
                $<HTMLSelectElement>("set-marketplace").value,
                $<HTMLInputElement>("set-naming").value,
                $<HTMLInputElement>("set-keep-source").checked,
                $<HTMLInputElement>("set-check-updates").checked,
            );
            setText("settings-status", "Saved.");
            await refreshState();
        } catch (err) {
            setText("settings-status", errorText(err));
        }
    });
    $("reconcile").addEventListener("click", async () => {
        try {
            const res = await AppService.Reconcile();
            const msg = `${res.scanned} scanned, ${res.linked} linked, ${res.unmatched} unmatched, ${res.missing} missing`;
            setText("reconcile-status", msg);
            logLine("reconcile: " + msg);
            await refreshState();
            await loadBooks();
        } catch (err) {
            setText("reconcile-status", errorText(err));
        }
    });
    $("check-updates").addEventListener("click", async () => {
        const btn = $<HTMLButtonElement>("check-updates");
        btn.disabled = true;
        setText("update-status", "Checking…");
        try {
            const info = await AppService.CheckForUpdates();
            if (info.available) updateDismissed = false;
            renderUpdate(info);
        } catch (err) {
            setText("update-status", errorText(err));
        } finally {
            btn.disabled = false;
        }
    });
    $("update-install-btn").addEventListener("click", async () => {
        if (updateInstalling) return;
        const btn = $<HTMLButtonElement>("update-install-btn");
        updateInstalling = true;
        btn.disabled = true;
        btn.textContent = "Updating…";
        $("update-dismiss-btn").hidden = true;
        $("update-progress-wrap").hidden = false;
        $("update-progress-bar").style.width = "0%";
        setText("update-progress-detail", "Starting update…");
        showError("");
        try {
            await AppService.InstallUpdate();
        } catch (err) {
            updateInstalling = false;
            btn.disabled = false;
            btn.textContent = "Update & Restart";
            $("update-dismiss-btn").hidden = false;
            const msg = errorText(err);
            setText("update-progress-detail", msg);
            showError(msg);
        }
    });
    $("update-download-btn").addEventListener("click", () => {
        AppService.OpenReleaseURL(latestUpdate?.releaseUrl || "").catch((err) => showError(errorText(err)));
    });
    $("update-dismiss-btn").addEventListener("click", () => {
        if (updateInstalling) return;
        updateDismissed = true;
        $("update-banner").hidden = true;
    });

    const stageVerb = (stage: string): string => {
        switch (stage) {
            case "download": return "Downloading";
            case "convert": return "Converting";
            case "download_convert": return "Downloading & converting";
            case "move": return "Moving";
            default: return stage ? stage[0].toUpperCase() + stage.slice(1) + "ing" : "Working";
        }
    };

    const stageDisplayName = (stage: string): string => {
        if (stage === "download_convert") return "download & convert";
        return stage || "stage";
    };

    // Live stage events
    Events.On("app:update", (event) => renderUpdate(event.data as UpdateInfo));
    Events.On("app:update-progress", (event) => renderUpdateProgress(event.data as UpdateProgress));
    Events.On("stage:log", (event) => logLine(String(event.data ?? "")));
    Events.On("stage:start", (event) => {
        const d = event.data as { stage: string; total: number };
        if (!d) return;
        if (state) {
            state.running = true;
            state.activeStage = d.stage;
        }
        $("progress-bar").style.width = "0%";
        setText("progress-title", `${stageVerb(d.stage)}…`);
        setText("progress-detail", `0 / ${d.total}`);
        updateActionBar();
    });
    Events.On("stage:progress", (event) => {
        const p = event.data as StageProgress;
        if (!p) return;
        setText("progress-title", `${stageVerb(p.stage)}: ${p.title}`);
        if (p.bytesTotal > 0) {
            const ratio = Math.min(1, Math.max(0, p.bytesDone / p.bytesTotal));
            const pct = Math.round(ratio * 100);
            setText("progress-detail", `${p.current}/${p.total} · ${formatBytesMB(p.bytesDone)} / ${formatBytesMB(p.bytesTotal)} (${pct}%)`);
            const overall = ((p.current - 1) + ratio) / Math.max(1, p.total);
            $("progress-bar").style.width = `${Math.round(Math.min(1, Math.max(0, overall)) * 100)}%`;
        } else {
            setText("progress-detail", `${p.current} / ${p.total}`);
            const overall = Math.max(0, p.current - 1) / Math.max(1, p.total);
            $("progress-bar").style.width = `${Math.round(Math.min(1, Math.max(0, overall)) * 100)}%`;
        }
    });
    Events.On("stage:book", (event) => {
        const updated = event.data as BookRow;
        if (!updated?.asin) return;
        const idx = books.findIndex((b) => b.asin === updated.asin);
        if (idx >= 0) {
            books[idx] = updated;
            renderBooks();
        }
    });
    Events.On("stage:done", (event) => {
        const sum = event.data as StageSummary;
        if (state) {
            state.running = false;
            state.activeStage = "";
        }
        $("progress-bar").style.width = "100%";
        if (sum?.error) {
            showError(sum.error);
        } else if ((sum?.failed || 0) > 0) {
            showError(`${stageDisplayName(sum.stage)} failed for ${sum.failed} book(s). See failed rows or Activity log for details.`);
        }
        logLine(`${stageDisplayName(sum?.stage)} complete: ${sum?.done || 0} done, ${sum?.skipped || 0} skipped, ${sum?.failed || 0} failed`);
        void refreshState();
        void loadBooks();
    });

    if (state?.firstRun) {
        showWelcome("first-run");
    } else if (state?.notice) {
        logLine("setup: " + state.notice);
    }
}

document.addEventListener("DOMContentLoaded", boot);
