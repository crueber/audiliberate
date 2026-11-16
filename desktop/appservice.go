package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"audiliberate/internal/audible"
	"audiliberate/internal/mp4"
	"audiliberate/internal/pipeline"
	"audiliberate/internal/store"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// AppState is the UI's top-level state.
type AppState struct {
	DBPath      string   `json:"dbPath"`
	AuthOK      bool     `json:"authOk"`
	AuthName    string   `json:"authName"`
	Marketplace string   `json:"marketplace"`
	LibraryDir  string   `json:"libraryDir"`
	WorkDir     string   `json:"workDir"`
	Prefer      string   `json:"prefer"`
	Running     bool     `json:"running"`
	BookCount   int      `json:"bookCount"`
	LastSync    string   `json:"lastSync"`
	Logs        []string `json:"logs"`
	LastError   string   `json:"lastError"`
	CloseToTray bool     `json:"closeToTray"`
	Autostart   bool     `json:"autostart"`
	// FirstRun asks the UI to show the full-window welcome/sign-in screen.
	FirstRun bool `json:"firstRun"`
	// Notice is a short, actionable setup message (an unusable folder, a
	// database that could not be opened). Empty when everything is fine.
	Notice string `json:"notice"`
}

// LibraryRow is one parent or part in the UI.
type LibraryRow struct {
	ASIN       string `json:"asin"`
	ParentASIN string `json:"parentAsin,omitempty"`
	Title      string `json:"title"`
	Author     string `json:"author"`
	Delivery   string `json:"delivery"`
	RuntimeMin int    `json:"runtimeMin"`
	AAXC       bool   `json:"aaxc"`
	AAX        bool   `json:"aax"`
	Status     string `json:"status"`
	Path       string `json:"path,omitempty"`
	Part       int    `json:"part,omitempty"`
}

// RunSummary is emitted when a run finishes.
type RunSummary struct {
	Done    int    `json:"done"`
	Skipped int    `json:"skipped"`
	Failed  int    `json:"failed"`
	Error   string `json:"error,omitempty"`
}

// AppService is bound to the frontend.
type AppService struct {
	mu      sync.Mutex
	cfg     Config
	db      *store.Store
	auth    *audible.Auth
	login   *audible.LoginSession
	cancel  context.CancelFunc
	running bool
	logs    []string
	lastErr string
	notices []string
	sched   *Scheduler
}

func NewAppService(cfg Config) *AppService {
	s := &AppService{cfg: cfg}
	// Create the folders the defaults point at. A failure is a message in the
	// window, never a reason to refuse to start.
	s.notices = append(s.notices, cfg.Warnings...)
	s.notices = append(s.notices, cfg.ensureDirs()...)

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		s.lastErr = err.Error()
		s.notices = append(s.notices, "Audiliberate can't open its database at "+cfg.DBPath+" ("+shortError(err)+"). Check that the folder is writable.")
	} else {
		s.db = st
	}
	s.reloadAuth()
	return s
}

// firstRunRequired decides whether the welcome/sign-in screen replaces the
// main UI. It is true only while the database is open and no device is
// registered: with no database the window shows the error instead, and with
// auth the normal screens are usable immediately.
func firstRunRequired(dbOpen, hasAuth bool) bool {
	return dbOpen && !hasAuth
}

// SetScheduler attaches the automatic-run scheduler. It must be called before
// the scheduler starts so config changes and run completions reach it.
func (s *AppService) SetScheduler(sched *Scheduler) {
	s.mu.Lock()
	s.sched = sched
	s.mu.Unlock()
}

func (s *AppService) reloadAuth() {
	if s.db == nil {
		s.auth = nil
		return
	}
	// An empty database is the normal first run, not an error: only look for
	// a device when one has actually been registered.
	if !s.db.HasAuth() {
		s.auth = nil
		return
	}
	a, err := s.db.Auth()
	if err != nil {
		s.auth = nil
		s.lastErr = err.Error()
		return
	}
	s.auth = a
	s.lastErr = ""
}

// State returns config + DB/auth status + recent log.
func (s *AppService) State() AppState {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadAuth()
	st := AppState{
		DBPath:      s.cfg.DBPath,
		AuthOK:      s.auth != nil,
		Marketplace: s.cfg.Marketplace,
		LibraryDir:  s.cfg.LibraryDir,
		WorkDir:     s.cfg.WorkDir,
		Prefer:      s.cfg.Prefer,
		Running:     s.running,
		LastSync:    "",
		LastError:   s.lastErr,
		CloseToTray: s.cfg.CloseToTray,
		Autostart:   s.autostartEnabledLocked(),
		FirstRun:    firstRunRequired(s.db != nil, s.auth != nil),
		Notice:      strings.Join(s.notices, " "),
	}
	if s.db != nil {
		st.BookCount = s.db.CountBooks()
		st.LastSync = s.db.GetMeta("last_library_sync")
	}
	if s.auth != nil {
		st.AuthName = s.auth.File.CustomerInfo.Name
		if st.AuthName == "" {
			st.AuthName = s.auth.File.DeviceInfo.DeviceName
		}
	}
	if len(s.logs) > 400 {
		st.Logs = append([]string(nil), s.logs[len(s.logs)-400:]...)
	} else {
		st.Logs = append([]string(nil), s.logs...)
	}
	return st
}

// DefaultAuthPath returns ~/.audible/audible.json for import.
func (s *AppService) DefaultAuthPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".audible", "audible.json")
}

// ImportAuth imports an audible-cli auth file into the database.
func (s *AppService) ImportAuth(path, marketplace string) (string, error) {
	if s.db == nil {
		return "", fmt.Errorf("database not open")
	}
	if marketplace == "" {
		marketplace = s.cfg.Marketplace
	}
	if err := s.db.ImportAuthFile(path, marketplace); err != nil {
		return "", err
	}
	s.reloadAuth()
	if s.auth == nil {
		return "", fmt.Errorf("auth imported but could not be loaded")
	}
	return s.auth.File.CustomerInfo.Name, nil
}

// ChooseAuthFile opens a file picker and imports the selected auth file.
func (s *AppService) ChooseAuthFile() (string, error) {
	path, err := application.Get().Dialog.OpenFile().
		SetTitle("Select audible.json").
		AddFilter("JSON", "*.json").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	return path, nil
}

// ChooseLibraryDir opens a native directory picker.
func (s *AppService) ChooseLibraryDir() (string, error) {
	path, err := application.Get().Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		SetTitle("Select audiobook library folder").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	s.mu.Lock()
	s.cfg.LibraryDir = path
	s.mu.Unlock()
	return path, s.saveConfig()
}

// ChooseWorkDir opens a native directory picker.
func (s *AppService) ChooseWorkDir() (string, error) {
	path, err := application.Get().Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		SetTitle("Select staging folder").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	s.mu.Lock()
	s.cfg.WorkDir = path
	s.mu.Unlock()
	return path, s.saveConfig()
}

// SaveSettings persists paths and preferences.
func (s *AppService) SaveSettings(libraryDir, workDir, prefer, marketplace, naming string) error {
	s.mu.Lock()
	if libraryDir != "" {
		s.cfg.LibraryDir = libraryDir
	}
	if workDir != "" {
		s.cfg.WorkDir = workDir
	}
	if prefer != "" {
		s.cfg.Prefer = prefer
	}
	s.cfg.Marketplace = normalizeMarketplace(marketplace)
	s.cfg.Naming = naming
	s.cfg.StatePath = filepath.Join(s.cfg.WorkDir, "state.json")
	notices := append([]string(nil), s.cfg.Warnings...)
	notices = append(notices, s.cfg.ensureDirs()...)
	s.notices = notices
	s.mu.Unlock()
	return s.saveConfig()
}

// configSnapshot returns a copy of the current configuration.
func (s *AppService) configSnapshot() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// saveConfig writes the current configuration to disk.
func (s *AppService) saveConfig() error {
	cfg := s.configSnapshot()
	return cfg.save()
}

// IsRunning reports whether a pipeline run is in progress.
func (s *AppService) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// closeToTray reports whether closing the window should hide it instead of
// quitting. The window hook reads this on every close so the setting applies
// without a restart.
func (s *AppService) closeToTray() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.CloseToTray
}

// SetCloseToTray persists the close-to-tray preference.
func (s *AppService) SetCloseToTray(enabled bool) error {
	s.mu.Lock()
	s.cfg.CloseToTray = enabled
	s.mu.Unlock()
	return s.saveConfig()
}

// AutostartEnabled reports the live login-item registration, falling back to
// the remembered preference when the OS lookup is unavailable.
func (s *AppService) AutostartEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.autostartEnabledLocked()
}

func (s *AppService) autostartEnabledLocked() bool {
	if app := application.Get(); app != nil {
		if enabled, err := app.Autostart.IsEnabled(); err == nil {
			return enabled
		}
	}
	return s.cfg.Autostart
}

// SetAutostart registers or removes the login item. The registration passes
// --hidden so a login start lands in the tray instead of on screen.
func (s *AppService) SetAutostart(enabled bool) (bool, error) {
	app := application.Get()
	if app == nil {
		return false, fmt.Errorf("application is not ready")
	}

	var err error
	if enabled {
		err = app.Autostart.EnableWithOptions(application.AutostartOptions{
			Arguments: []string{"--hidden"},
		})
	} else {
		err = app.Autostart.Disable()
	}
	if err != nil {
		return s.AutostartEnabled(), err
	}

	actual, statusErr := app.Autostart.IsEnabled()
	if statusErr != nil {
		actual = enabled
	}
	s.mu.Lock()
	s.cfg.Autostart = actual
	s.mu.Unlock()
	if err := s.saveConfig(); err != nil {
		return actual, err
	}
	return actual, nil
}

// logf appends a line to the run log and forwards it to the UI.
func (s *AppService) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	s.mu.Lock()
	s.logs = append(s.logs, line)
	s.mu.Unlock()
	emit("run:log", line)
}

// RunScheduled is the automatic path used by the scheduler and the tray's
// "Run now": an incremental library sync first, then an all-books run. The
// pipeline skips books that are already in the library, so this stays cheap.
func (s *AppService) RunScheduled() error {
	if s.db == nil || s.auth == nil {
		return fmt.Errorf("no auth in database")
	}
	if s.IsRunning() {
		return fmt.Errorf("a run is already in progress")
	}
	if _, err := s.Sync(false); err != nil {
		s.logf("scheduler: sync warning: %v", err)
	}
	return s.Run(nil, true, false, "")
}

// Sync pulls new library items into the database.
func (s *AppService) Sync(full bool) (store.SyncResult, error) {
	if s.db == nil || s.auth == nil {
		return store.SyncResult{}, fmt.Errorf("no auth in database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	res, err := s.db.Sync(ctx, audible.New(s.auth), full)
	if err != nil {
		return res, err
	}
	emit("sync:done", map[string]any{"fetched": res.Fetched, "new": res.New, "full": res.Full})
	return res, nil
}

// Reconcile links files in the library dir to DB records.
func (s *AppService) Reconcile() (store.ReconcileResult, error) {
	if s.db == nil {
		return store.ReconcileResult{}, fmt.Errorf("database not open")
	}
	res, err := s.db.Reconcile(s.cfg.LibraryDir)
	if err != nil {
		return res, err
	}
	emit("reconcile:done", map[string]any{
		"scanned": res.Scanned, "linked": res.Linked,
		"unmatched": res.Unmatched, "missing": res.Missing,
	})
	return res, nil
}

// StartLogin creates a PKCE session and returns the Amazon URL.
func (s *AppService) StartLogin(marketplace string) (string, error) {
	if marketplace == "" {
		marketplace = s.configSnapshot().Marketplace
	}
	if marketplace == "" {
		marketplace = defaultMarketplace
	}
	sess, err := audible.NewLoginSession(marketplace, false)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.login = sess
	s.mu.Unlock()
	return sess.URL, nil
}

// maplandingHint is the next step, repeated wherever a pasted sign-in URL is
// rejected so the message itself tells the user what to do.
const maplandingHint = " After you sign in, the browser stops on an amazon.com/ap/maplanding address: copy the whole address-bar URL and paste it here."

// normalizeMaplanding validates a pasted sign-in redirect and returns the
// authorization code. Browsers, chat apps and terminals add whitespace,
// wrapping, quotes, or extra query parameters, so those are accepted; anything
// that is not the Amazon maplanding step is rejected with a message that says
// what to do next.
func normalizeMaplanding(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	text = strings.Trim(text, "\"'<>")
	// A wrapped paste puts spaces or newlines in the middle of the URL.
	text = strings.Join(strings.Fields(text), "")
	if text == "" {
		return "", fmt.Errorf("Paste the address-bar URL from the Amazon page first.%s", maplandingHint)
	}
	if !strings.Contains(strings.ToLower(text), "maplanding") {
		return "", fmt.Errorf("That doesn't look like the Amazon sign-in page.%s", maplandingHint)
	}
	code, err := audible.AuthorizationCode(text)
	if err != nil || code == "" {
		return "", fmt.Errorf("That sign-in link has expired or was already used. Choose Start over, sign in again, and paste the new URL.")
	}
	return code, nil
}

// FinishLogin registers the device and stores it in the database.
func (s *AppService) FinishLogin(responseURL, marketplace string) (string, error) {
	s.mu.Lock()
	sess := s.login
	s.mu.Unlock()
	if sess == nil {
		return "", fmt.Errorf("The sign-in session ended. Choose Sign in again to get a fresh Amazon link.")
	}
	code, err := normalizeMaplanding(responseURL)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	af, err := audible.Register(ctx, sess, code)
	if err != nil {
		return "", fmt.Errorf("Amazon did not accept that sign-in: %v. Choose Start over and sign in again.", err)
	}
	mp := audible.Marketplaces[sess.Marketplace]
	if ab, err := audible.FetchActivationBytes(ctx, af, mp.Domain); err == nil {
		af.ActivationBytes = ab
	}
	if s.db == nil {
		return "", fmt.Errorf("database not open")
	}
	if err := s.db.SaveAuth(af, sess.Marketplace); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.login = nil
	// The marketplace the device was registered against is now the one to use.
	s.cfg.Marketplace = sess.Marketplace
	s.mu.Unlock()
	_ = s.saveConfig()
	s.reloadAuth()
	return af.CustomerInfo.Name, nil
}

// OpenURL opens a URL in the system browser.
func (s *AppService) OpenURL(url string) error {
	return application.Get().Browser.OpenURL(url)
}

// ListLibrary returns DB-backed parent items with local status.
func (s *AppService) ListLibrary() ([]LibraryRow, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not open")
	}
	books, err := s.db.ListBooks()
	if err != nil {
		return nil, err
	}
	rows := make([]LibraryRow, 0, len(books))
	for _, b := range books {
		if b.ContentType == "Podcast" {
			continue
		}
		item := b.ToItem()
		_, _, aaxOK := audible.PickAAXCodec(item)
		rows = append(rows, LibraryRow{
			ASIN:       b.ASIN,
			Title:      b.Title,
			Author:     first(b.Authors),
			Delivery:   b.DeliveryType,
			RuntimeMin: b.RuntimeMin,
			AAXC:       true,
			AAX:        aaxOK,
			Status:     b.Status,
			Path:       b.OutputPath,
		})
	}
	return rows, nil
}

// ListParts returns DB-backed AudioPart rows, syncing them on first use.
func (s *AppService) ListParts(parentASIN string) ([]LibraryRow, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not open")
	}
	parts, err := s.db.PartItems(parentASIN)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 && s.auth != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		parts, err = s.db.SyncParts(ctx, audible.New(s.auth), parentASIN)
		if err != nil {
			return nil, err
		}
	}
	dbParts, _ := s.db.ListParts(parentASIN)
	meta := map[string]store.Part{}
	for _, p := range dbParts {
		meta[p.ASIN] = p
	}
	rows := make([]LibraryRow, 0, len(parts))
	for i, c := range parts {
		_, _, aaxOK := audible.PickAAXCodec(c)
		row := LibraryRow{
			ASIN:       c.ASIN,
			ParentASIN: parentASIN,
			Title:      c.Title,
			Delivery:   "AudioPart",
			RuntimeMin: c.RuntimeLengthMin,
			AAXC:       true,
			AAX:        aaxOK,
			Status:     "new",
			Part:       i + 1,
		}
		if row.Title == "" {
			row.Title = fmt.Sprintf("Part %02d", i+1)
		}
		if p, ok := meta[c.ASIN]; ok {
			row.Status = p.Status
			row.Path = p.OutputPath
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// Run starts the pipeline in the background.
func (s *AppService) Run(asins []string, all, dryRun bool, since string) error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return fmt.Errorf("a run is already in progress")
	}
	if s.db == nil || s.auth == nil {
		s.mu.Unlock()
		return fmt.Errorf("no auth in database")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.running = true
	s.logs = nil
	s.lastErr = ""
	cfg := s.cfg
	db := s.db
	auth := s.auth
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.running = false
			s.cancel = nil
			s.mu.Unlock()
		}()
		client := audible.New(auth)
		full := db.GetMeta("last_library_sync") == ""
		if res, err := db.Sync(ctx, client, full); err != nil {
			emit("run:log", "sync warning: "+err.Error())
		} else {
			emit("run:log", fmt.Sprintf("library sync: %d fetched, %d new", res.Fetched, res.New))
		}

		p, err := pipeline.New(pipeline.Config{
			LibraryDir:  cfg.LibraryDir,
			WorkDir:     cfg.WorkDir,
			StatePath:   cfg.StatePath,
			Marketplace: cfg.Marketplace,
			Prefer:      cfg.Prefer,
			Naming:      cfg.Naming,
			Store:       db,
			Auth:        auth,
		})
		if err != nil {
			s.finishRun(RunSummary{Error: err.Error()})
			return
		}
		p.Logf = func(format string, args ...any) { s.logf(format, args...) }
		results, err := p.Run(ctx, pipeline.RunOptions{
			ASINs:  asins,
			All:    all,
			Since:  since,
			DryRun: dryRun,
			Progress: func(current, total int, title string) {
				emit("run:progress", map[string]any{
					"current": current, "total": total, "title": title,
				})
			},
		})
		sum := RunSummary{}
		if err != nil {
			sum.Error = err.Error()
			emit("run:log", "ERROR: "+err.Error())
		}
		for _, r := range results {
			switch r.Status {
			case pipeline.StatusDone:
				sum.Done++
			case pipeline.StatusSkipped:
				sum.Skipped++
			case pipeline.StatusFailed:
				sum.Failed++
			}
		}
		s.finishRun(sum)
	}()
	return nil
}

func (s *AppService) finishRun(sum RunSummary) {
	emit("run:done", sum)
	if s.sched != nil {
		// Refresh the next-run label now that the run released the guard.
		s.sched.Reload()
	}
}

// Stop cancels the current run.
func (s *AppService) Stop() error {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	return nil
}

// Reveal opens the containing folder.
func (s *AppService) Reveal(path string) error {
	if path == "" {
		return nil
	}
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		return openPath(path)
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", "-R", path).Start()
	case "windows":
		return exec.Command("explorer", "/select,", path).Start()
	default:
		return openPath(filepath.Dir(path))
	}
}

func openPath(path string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", path).Start()
	case "windows":
		return exec.Command("explorer", path).Start()
	default:
		return exec.Command("xdg-open", path).Start()
	}
}

// Verify returns structural information about an M4B.
func (s *AppService) Verify(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	boxes, err := mp4.Parse(data)
	if err != nil {
		return nil, err
	}
	ftyp := mp4.Top(boxes, "ftyp")
	moov := mp4.Top(boxes, "moov")
	if ftyp == nil || moov == nil {
		return nil, fmt.Errorf("not an MP4")
	}
	audio := mp4.Track(moov, data, "soun")
	if audio == nil {
		return nil, fmt.Errorf("no audio track")
	}
	samples, err := mp4.Samples(data, audio.Find("stbl"))
	if err != nil {
		return nil, err
	}
	dur, _ := mp4.Duration(data, moov.Find("mvhd"))
	chapters := 0
	if text := mp4.Track(moov, data, "text"); text != nil {
		if ch, err := mp4.Samples(data, text.Find("stbl")); err == nil {
			chapters = len(ch)
		}
	}
	return map[string]any{
		"file":     path,
		"brand":    string(data[ftyp.Offset+8 : ftyp.Offset+12]),
		"duration": dur,
		"samples":  len(samples),
		"chapters": chapters,
		"cover":    moov.Find("covr") != nil,
		"bytes":    len(data),
	}, nil
}

func emit(name string, data ...any) {
	app := application.Get()
	if app == nil {
		return
	}
	app.Event.Emit(name, data...)
}

func first(v []string) string {
	if len(v) > 0 {
		return v[0]
	}
	return ""
}
