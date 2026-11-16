import {Clipboard, Events} from "@wailsio/runtime";
import {AppService, SystemService} from "../bindings/audiliberate/desktop";

interface AppState {
    dbPath: string;
    authOk: boolean;
    authName: string;
    marketplace: string;
    libraryDir: string;
    workDir: string;
    prefer: string;
    running: boolean;
    bookCount: number;
    lastSync: string;
    logs: string[] | null;
    lastError: string;
    closeToTray: boolean;
    autostart: boolean;
    firstRun: boolean;
    notice: string;
}

interface LibraryRow {
    asin: string;
    parentAsin?: string;
    title: string;
    author: string;
    delivery: string;
    runtimeMin: number;
    aaxc: boolean;
    aax: boolean;
    status: string;
    path?: string;
    part?: number;
}

interface RunSummary {
    done: number;
    skipped: number;
    failed: number;
    error?: string;
}

interface SyncResult {
    fetched: number;
    new: number;
    full: boolean;
}

interface ScheduleStatus {
    enabled: boolean;
    dailyAt: string;
    intervalHours: number;
    runOnLaunch: boolean;
    catchUp: boolean;
    running: boolean;
    lastRun: string;
    nextRun: string;
    nextIn: string;
    note: string;
}

let state: AppState | null = null;
let sched: ScheduleStatus | null = null;
let rows: LibraryRow[] = [];
let selected = new Set<string>();
let partsCache = new Map<string, LibraryRow[]>();
let expanded = new Set<string>();
let loginURL = "";

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

// errorText strips the "Error: " prefix Wails puts on rejected calls so the
// message reads like a sentence in the UI.
function errorText(err: unknown): string {
    const text = err instanceof Error ? err.message : String(err);
    return text.replace(/^Error:\s*/i, "").trim();
}

function logLine(line: string) {
    const pre = $("log");
    pre.textContent = (pre.textContent ?? "") + line + "\n";
    const lines = pre.textContent.split("\n");
    if (lines.length > 600) pre.textContent = lines.slice(-600).join("\n");
    pre.scrollTop = pre.scrollHeight;
}

function showError(msg: string) {
    const el = $("app-error");
    el.textContent = msg;
    el.hidden = !msg;
}

function setText(id: string, text: string) {
    const el = document.getElementById(id);
    if (el) el.textContent = text;
}

function badge(status: string): HTMLSpanElement {
    const span = document.createElement("span");
    span.className = "badge " + status;
    span.textContent = status;
    return span;
}

function deliveryLabel(d: string): string {
    if (d === "MultiPartBook") return "multipart";
    if (d === "SinglePartBook") return "single";
    if (d === "AudioPart") return "part";
    return d || "—";
}

function renderState() {
    if (!state) return;
    setText("auth-status", state.authOk ? "Connected" : "Not connected");
    setText("auth-name", state.authOk
        ? (state.authName || "device in database")
        : (state.lastError || "No device yet — sign in to connect."));
    setText("auth-signin", state.authOk ? "Reconnect" : "Sign in");
    setText("library-dir", state.libraryDir);
    setText("work-dir", state.workDir);
    setText("db-path", state.dbPath);
    setText("db-count", String(state.bookCount));
    setText("last-sync", state.lastSync ? new Date(state.lastSync).toLocaleString() : "never");
    setText("library-count", String(state.bookCount));
    setText("settings-db", state.dbPath);
    setText("settings-auth", state.authOk ? (state.authName || "Connected") : "Not connected");
    setText("welcome-library", state.libraryDir || "your library folder");
    $<HTMLInputElement>("set-library").value = state.libraryDir;
    $<HTMLInputElement>("set-work").value = state.workDir;
    $<HTMLSelectElement>("set-prefer").value = state.prefer || "best";
    $<HTMLSelectElement>("set-marketplace").value = state.marketplace || "us";
    $<HTMLSelectElement>("welcome-marketplace").value = state.marketplace || "us";
    ($<HTMLButtonElement>("run-all")).disabled = state.running || !state.authOk;
    ($<HTMLButtonElement>("dry-run")).disabled = state.running || !state.authOk;
    ($<HTMLButtonElement>("sync")).disabled = state.running || !state.authOk;
    ($<HTMLButtonElement>("sync-library")).disabled = state.running || !state.authOk;
    ($<HTMLButtonElement>("stop")).disabled = !state.running;

    // A default that could not be used (unwritable home, unusable folder) is a
    // message in the window, not a failed launch.
    const notice = $("app-notice");
    notice.textContent = state.notice || "";
    notice.hidden = !state.notice;
    $("welcome-notice").hidden = !state.notice;
    setText("welcome-notice", state.notice || "");

    if (state.logs && state.logs.length) {
        const pre = $("log");
        pre.textContent = state.logs.join("\n") + "\n";
        pre.scrollTop = pre.scrollHeight;
    }
}

async function refreshState() {
    try {
        state = await AppService.State() as AppState;
        renderState();
        renderSchedule();
        if (state.lastError) logLine("auth: " + state.lastError);
    } catch (err) {
        showError(String(err));
    }
}

function clockLabel(value: string): string {
    if (!value) return "—";
    const when = new Date(value);
    if (Number.isNaN(when.getTime())) return value;
    return when.toLocaleString();
}

// setField writes a control value unless the user is editing it, so a pushed
// scheduler update never overwrites half-typed settings.
function setField(id: string, value: string) {
    const el = document.getElementById(id) as HTMLInputElement | null;
    if (!el || document.activeElement === el) return;
    if (el.value !== value) el.value = value;
}

function setCheck(id: string, value: boolean) {
    const el = document.getElementById(id) as HTMLInputElement | null;
    if (!el) return;
    el.checked = value;
}

function renderSchedule() {
    const s = sched;
    const nextValue = $("now-next-run");
    const detail = $("now-schedule-detail");
    const settingsNext = $("schedule-next");

    if (!s) {
        nextValue.textContent = "—";
        detail.textContent = "Scheduler not reporting yet.";
        return;
    }

    if (!s.enabled) {
        nextValue.textContent = "Automatic runs off";
        detail.textContent = "Enable a schedule in Settings, or use the headless daemon.";
    } else if (s.running) {
        nextValue.textContent = "Running now";
        detail.textContent = s.nextRun ? `Next after this run: ${clockLabel(s.nextRun)}` : "Run in progress.";
    } else if (s.nextRun) {
        nextValue.textContent = s.nextIn || clockLabel(s.nextRun);
        detail.textContent = `Next run ${clockLabel(s.nextRun)}${s.note ? " · " + s.note : ""}`;
    } else {
        nextValue.textContent = "Not scheduled";
        detail.textContent = s.note || "Set a daily time or an interval in Settings.";
    }

    settingsNext.textContent = s.nextRun
        ? `Next run: ${clockLabel(s.nextRun)} (${s.nextIn})`
        : (s.enabled ? "Next run: —" : "Automatic runs are off.");

    $<HTMLInputElement>("set-schedule-enabled").checked = s.enabled;
    setField("set-schedule-daily", s.dailyAt || "");
    setField("set-schedule-interval", String(s.intervalHours || 0));
    setCheck("set-schedule-launch", s.runOnLaunch);
    setCheck("set-schedule-catchup", s.catchUp);

    if (state) {
        setCheck("set-close-to-tray", state.closeToTray);
        setCheck("set-autostart", state.autostart);
    }
}

async function refreshSchedule() {
    try {
        sched = await AppService.ScheduleStatus() as ScheduleStatus;
        renderSchedule();
    } catch (err) {
        showError(String(err));
    }
}

function renderLibrary() {
    const body = $("library-body");
    body.innerHTML = "";
    const q = ($<HTMLInputElement>("search").value || "").toLowerCase().trim();
    const visible: LibraryRow[] = [];
    for (const row of rows) {
        if (q && !(row.title + " " + row.author).toLowerCase().includes(q)) continue;
        visible.push(row);
        if (row.delivery === "MultiPartBook" && expanded.has(row.asin)) {
            const parts = partsCache.get(row.asin);
            if (parts) visible.push(...parts);
        }
    }
    if (!visible.length) {
        const tr = document.createElement("tr");
        const td = document.createElement("td");
        td.colSpan = 7;
        td.className = "muted pad";
        td.textContent = rows.length ? "No matches." : "Database is empty. Use Sync.";
        tr.appendChild(td);
        body.appendChild(tr);
        return;
    }

    for (const row of visible) {
        const tr = document.createElement("tr");
        if (row.parentAsin) tr.className = "part-row";

        const check = document.createElement("td");
        check.className = "check";
        const cb = document.createElement("input");
        cb.type = "checkbox";
        cb.checked = selected.has(row.asin);
        cb.disabled = !!row.parentAsin;
        cb.addEventListener("change", () => {
            if (cb.checked) selected.add(row.asin);
            else selected.delete(row.asin);
        });
        check.appendChild(cb);
        tr.appendChild(check);

        const title = document.createElement("td");
        title.className = "title-cell";
        if (row.parentAsin) title.classList.add("indent");
        title.textContent = row.title || row.asin;
        tr.appendChild(title);

        const author = document.createElement("td");
        author.textContent = row.author || "—";
        author.className = "muted";
        tr.appendChild(author);

        const type = document.createElement("td");
        type.textContent = deliveryLabel(row.delivery);
        type.className = "muted";
        tr.appendChild(type);

        const len = document.createElement("td");
        len.textContent = row.runtimeMin ? `${Math.round(row.runtimeMin / 60)}h ${row.runtimeMin % 60}m` : "—";
        len.className = "mono small";
        tr.appendChild(len);

        const status = document.createElement("td");
        status.appendChild(badge(row.status || "new"));
        tr.appendChild(status);

        const action = document.createElement("td");
        action.className = "row-actions";
        if (row.delivery === "MultiPartBook" && !row.parentAsin) {
            const b = document.createElement("button");
            b.className = "mini";
            b.textContent = expanded.has(row.asin) ? "Hide parts" : "Parts";
            b.addEventListener("click", () => toggleParts(row.asin));
            action.appendChild(b);
        }
        if (row.path) {
            const b = document.createElement("button");
            b.className = "mini";
            b.textContent = "Open";
            b.addEventListener("click", () => AppService.Reveal(row.path!).catch((e) => showError(String(e))));
            action.appendChild(b);
        }
        tr.appendChild(action);
        body.appendChild(tr);
    }
}

async function toggleParts(asin: string) {
    if (expanded.has(asin)) {
        expanded.delete(asin);
        renderLibrary();
        return;
    }
    try {
        const parts = await AppService.ListParts(asin) as LibraryRow[] | null;
        partsCache.set(asin, parts || []);
        expanded.add(asin);
        renderLibrary();
    } catch (err) {
        showError(String(err));
    }
}

async function loadLibrary() {
    try {
        rows = (await AppService.ListLibrary() as LibraryRow[] | null) || [];
        setText("library-count", String(rows.length));
        renderLibrary();
    } catch (err) {
        showError(String(err));
        rows = [];
        renderLibrary();
    }
}

async function startRun(asins: string[], all: boolean, dryRun: boolean) {
    showError("");
    if (all && !dryRun && !window.confirm("Run the whole database? Titles already in the library are skipped.")) {
        return;
    }
    try {
        await AppService.Run(asins, all, dryRun, "");
        await refreshState();
    } catch (err) {
        showError(String(err));
    }
}

async function doSync() {
    try {
        const res = await AppService.Sync(false) as SyncResult;
        logLine(`sync: ${res.fetched} fetched, ${res.new} new`);
        await refreshState();
        await loadLibrary();
    } catch (err) {
        showError(String(err));
    }
}

async function doReconcile() {
    try {
        const res = await AppService.Reconcile();
        logLine(`reconcile: ${res.scanned} scanned, ${res.linked} linked, ${res.unmatched} unmatched, ${res.missing} missing`);
        await refreshState();
        await loadLibrary();
    } catch (err) {
        showError(String(err));
    }
}

// --- First-run welcome / sign-in ---------------------------------------------

// showWelcome is the one sign-in screen in the app. It runs as the whole window
// on first launch and as a re-entry point from the Auth card and Settings.
function showWelcome(mode: "first-run" | "reauth") {
    setWelcomeStep("start");
    setWelcomeStatus("");
    $<HTMLTextAreaElement>("welcome-response").value = "";
    $("welcome-close").hidden = mode === "first-run";
    setText("welcome-title", mode === "first-run"
        ? "Your Audible library, one tidy M4B per book."
        : "Reconnect your Audible account");
    if (state) {
        setText("welcome-library", state.libraryDir || "your library folder");
        setText("welcome-notice", state.notice || "");
        $("welcome-notice").hidden = !state.notice;
    }
    $("welcome").hidden = false;
    hideShell(true);
    $<HTMLButtonElement>("welcome-signin").focus();
}

function hideWelcome() {
    $("welcome").hidden = true;
    hideShell(false);
}

function hideShell(hidden: boolean) {
    const shell = document.querySelector(".shell") as HTMLElement | null;
    if (shell) shell.hidden = hidden;
}

function setWelcomeStep(step: "start" | "paste" | "done") {
    $("welcome-step-start").hidden = step !== "start";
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

// signInURLProblem mirrors the Go-side validation so the user gets the fix
// before a network round-trip. It returns "" for an acceptable paste.
function signInURLProblem(raw: string): string {
    const text = (raw || "").trim();
    if (!text) {
        return "Paste the address-bar URL from the Amazon page first.";
    }
    if (!looksLikeMaplanding(text)) {
        return "That doesn't look like the Amazon sign-in page. After you sign in, the browser stops on an amazon.com/ap/maplanding address — copy that whole address-bar URL.";
    }
    if (!hasAuthorizationCode(text)) {
        return "That sign-in link has expired or was already used. Choose Start over, sign in again, and paste the new URL.";
    }
    return "";
}

// prefillFromClipboard uses the Wails runtime clipboard (no extra dependency)
// and only when the text already looks like a finished sign-in URL.
async function prefillFromClipboard() {
    const field = $<HTMLTextAreaElement>("welcome-response");
    if (field.value.trim()) return;
    try {
        const text = await Clipboard.Text();
        if (!looksLikeMaplanding(text) || !hasAuthorizationCode(text)) return;
        field.value = text.trim();
        setWelcomeStatus("Filled in from your clipboard. Press Finish sign-in.", "ok");
    } catch {
        // No clipboard access (or a plain browser during development): skip.
    }
}

async function startWelcomeSignIn() {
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
            setWelcomeStatus("Couldn't open your browser automatically. Copy the address below into any browser, then come back.", "error");
        }
    } catch (err) {
        setWelcomeStatus("Couldn't start sign-in: " + errorText(err), "error");
        button.disabled = false;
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
        // Auth now exists: refresh everything so the normal UI is immediately
        // usable, with books and the next run already populated.
        await refreshState();
        await loadLibrary();
        await refreshSchedule();
        $<HTMLButtonElement>("welcome-sync").focus();
    } catch (err) {
        setWelcomeStatus(errorText(err), "error");
    } finally {
        button.disabled = false;
    }
}

// completeWelcome leaves the welcome screen with the main UI ready to use.
async function completeWelcome() {
    await refreshState();
    await refreshSchedule();
    await loadLibrary();
    hideWelcome();
    navigate("now");
}

async function syncFromWelcome() {
    const button = $<HTMLButtonElement>("welcome-sync");
    button.disabled = true;
    setText("welcome-sync-status", "Syncing your library…");
    $("welcome-sync-status").hidden = false;
    $("welcome-sync-status").className = "welcome-status is-busy";
    try {
        const res = await AppService.Sync(false) as SyncResult;
        logLine(`sync: ${res.fetched} fetched, ${res.new} new`);
        await completeWelcome();
    } catch (err) {
        setText("welcome-sync-status", "Couldn't sync yet: " + errorText(err));
        $("welcome-sync-status").className = "welcome-status is-error";
        button.disabled = false;
    }
}

function navigate(view: string) {
    for (const item of document.querySelectorAll<HTMLButtonElement>(".nav-item")) {
        item.classList.toggle("is-active", item.dataset.view === view);
    }
    for (const section of ["now", "library", "settings"]) {
        $("view-" + section).hidden = section !== view;
    }
    if (view === "library" && rows.length === 0) loadLibrary();
}

async function boot() {
    try {
        const info = await SystemService.Info();
        setText("version", `v${info.version}`);
    } catch {
        // ignore
    }
    await refreshState();
    await refreshSchedule();
    await loadLibrary();

    for (const item of document.querySelectorAll<HTMLButtonElement>(".nav-item")) {
        item.addEventListener("click", () => {
            const view = item.dataset.view;
            if (view) navigate(view);
        });
    }

    // One sign-in UI: the welcome screen. It is the whole window on first run
    // and the same guided flow when reconnecting later.
    $("welcome-signin").addEventListener("click", startWelcomeSignIn);
    $("welcome-finish").addEventListener("click", finishWelcomeSignIn);
    $("welcome-restart").addEventListener("click", () => {
        $<HTMLTextAreaElement>("welcome-response").value = "";
        setWelcomeStatus("Getting a fresh Amazon sign-in link…", "busy");
        startWelcomeSignIn();
    });
    $("welcome-sync").addEventListener("click", syncFromWelcome);
    $("welcome-skip").addEventListener("click", completeWelcome);
    $("welcome-close").addEventListener("click", hideWelcome);
    $("welcome-url").addEventListener("click", (ev) => {
        ev.preventDefault();
        if (loginURL) AppService.OpenURL(loginURL).catch(() => {
            setWelcomeStatus("Couldn't open your browser. Copy the address below into any browser.", "error");
        });
    });
    $("welcome-response").addEventListener("keydown", (ev) => {
        const key = (ev as KeyboardEvent);
        if (key.key === "Enter" && !key.shiftKey) {
            ev.preventDefault();
            finishWelcomeSignIn();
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
            await loadLibrary();
            await refreshSchedule();
        } catch (err) {
            setWelcomeStatus("Couldn't import that file: " + errorText(err), "error");
        }
    });
    $("auth-signin").addEventListener("click", () => showWelcome("reauth"));
    $("settings-signin").addEventListener("click", () => showWelcome("reauth"));

    $("run-all").addEventListener("click", () => startRun([], true, false));
    $("dry-run").addEventListener("click", () => startRun([], true, true));
    $("stop").addEventListener("click", () => AppService.Stop().catch((e) => showError(String(e))));
    $("sync").addEventListener("click", doSync);
    $("sync-library").addEventListener("click", doSync);
    $("reconcile").addEventListener("click", doReconcile);
    $("refresh-library").addEventListener("click", loadLibrary);
    $("search").addEventListener("input", renderLibrary);
    $("clear-log").addEventListener("click", () => {
        $("log").textContent = "";
    });
    $("download-selected").addEventListener("click", () => {
        if (!selected.size) {
            showError("Select at least one title first.");
            return;
        }
        startRun([...selected], false, false);
    });

    $("import-auth").addEventListener("click", async () => {
        const path = await AppService.ChooseAuthFile();
        if (!path) return;
        try {
            const name = await AppService.ImportAuth(path, $<HTMLSelectElement>("set-marketplace").value);
            setText("settings-status", "Imported: " + name);
            await refreshState();
            await loadLibrary();
        } catch (err) {
            setText("settings-status", String(err));
        }
    });

    $("browse-library").addEventListener("click", async () => {
        const path = await AppService.ChooseLibraryDir();
        if (path) $<HTMLInputElement>("set-library").value = path;
    });
    $("browse-work").addEventListener("click", async () => {
        const path = await AppService.ChooseWorkDir();
        if (path) $<HTMLInputElement>("set-work").value = path;
    });

    $("settings-form").addEventListener("submit", async (ev) => {
        ev.preventDefault();
        try {
            await AppService.SaveSettings(
                $<HTMLInputElement>("set-library").value,
                $<HTMLInputElement>("set-work").value,
                $<HTMLSelectElement>("set-prefer").value,
                $<HTMLSelectElement>("set-marketplace").value,
                $<HTMLInputElement>("set-naming").value,
            );
            setText("settings-status", "Saved.");
            await refreshState();
            await loadLibrary();
        } catch (err) {
            setText("settings-status", String(err));
        }
    });

    $("schedule-form").addEventListener("submit", async (ev) => {
        ev.preventDefault();
        const enabled = $<HTMLInputElement>("set-schedule-enabled").checked;
        const daily = $<HTMLInputElement>("set-schedule-daily").value.trim();
        const interval = Number.parseInt($<HTMLInputElement>("set-schedule-interval").value || "0", 10);
        try {
            sched = await AppService.SaveSchedule(
                enabled,
                daily,
                Number.isNaN(interval) ? 0 : interval,
                $<HTMLInputElement>("set-schedule-launch").checked,
                $<HTMLInputElement>("set-schedule-catchup").checked,
            ) as ScheduleStatus;
            renderSchedule();
            setText("schedule-status", "Saved.");
        } catch (err) {
            setText("schedule-status", String(err));
        }
    });

    $("schedule-run-now").addEventListener("click", async () => {
        try {
            await AppService.RunScheduled();
            await refreshState();
            await refreshSchedule();
        } catch (err) {
            setText("schedule-status", String(err));
        }
    });

    $("set-close-to-tray").addEventListener("change", async (ev) => {
        const checked = (ev.target as HTMLInputElement).checked;
        try {
            await AppService.SetCloseToTray(checked);
            setText("desktop-status", checked ? "Closing the window keeps Audiliberate running in the tray." : "Closing the window quits.");
            if (state) state.closeToTray = checked;
        } catch (err) {
            setText("desktop-status", String(err));
            await refreshState();
        }
    });

    $("set-autostart").addEventListener("change", async (ev) => {
        const checked = (ev.target as HTMLInputElement).checked;
        try {
            const actual = await AppService.SetAutostart(checked) as boolean;
            setText("desktop-status", actual ? "Starts at login, hidden in the tray." : "Autostart disabled.");
            if (state) state.autostart = actual;
            $<HTMLInputElement>("set-autostart").checked = actual;
        } catch (err) {
            setText("desktop-status", "Autostart unavailable: " + String(err));
            await refreshState();
        }
    });

    Events.On("run:log", (event) => logLine(String(event.data ?? "")));
    Events.On("run:progress", (event) => {
        const p = event.data as { current: number; total: number; title: string };
        if (!p) return;
        $("progress-title").textContent = p.title;
        setText("progress-count", `${p.current} / ${p.total}`);
        $("progress-bar").style.width = `${Math.round((p.current / Math.max(1, p.total)) * 100)}%`;
    });
    Events.On("schedule:next", (event) => {
        const next = event.data as ScheduleStatus;
        if (!next) return;
        sched = next;
        renderSchedule();
    });
    Events.On("schedule:fired", (event) => {
        const fired = event.data as { at: string } | null;
        logLine(`scheduler: automatic run started${fired?.at ? " at " + new Date(fired.at).toLocaleString() : ""}`);
        refreshSchedule();
    });
    Events.On("run:done", (event) => {
        const s = event.data as RunSummary;
        setText("progress-title", s.error ? "Stopped with error" : "Run complete");
        setText("progress-count", `${s.done} done · ${s.skipped} skipped · ${s.failed} failed`);
        $("progress-bar").style.width = "100%";
        if (s.error) showError(s.error);
        refreshState();
        refreshSchedule();
        loadLibrary();
    });

    // Decide the first screen once, with state already loaded: no device in the
    // database means the welcome screen *is* the app, not a buried card.
    if (state?.firstRun) {
        showWelcome("first-run");
    } else if (state?.notice) {
        logLine("setup: " + state.notice);
    }
}

document.addEventListener("DOMContentLoaded", boot);
